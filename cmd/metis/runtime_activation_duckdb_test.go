//go:build duckdb

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meaningforge/metis/app/auth"
	"github.com/meaningforge/metis/app/hosting"
	"github.com/meaningforge/metis/app/service/source"
	"github.com/meaningforge/metis/execution"
	duckdbfixture "github.com/meaningforge/metis/tests/engine/duckdb/fixture"
	"github.com/meaningforge/metis/tests/engine/fixture"
)

// Confirm the operator-owned generation API changes actual REST query results,
// not just readiness. Nothing mounts a new public activation route.
func TestCoreSemanticActivationAndRollbackChangesLiveDuckDBQuery(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "metis.duckdb")
	ctx := context.Background()
	writer, err := duckdbfixture.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.PrepareFixture(ctx, fixture.AnalyticsWorkflows); err != nil {
		_ = writer.Close(ctx)
		t.Fatal(err)
	}
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	baseline := fixture.AnalyticsModelYAML
	updated := strings.Replace(baseline, "SUM(events.amount)", "MAX(events.amount)", 1)
	if updated == baseline {
		t.Fatal("fixture metric expression was not changed")
	}
	writeServeFile(t, filepath.Join(dir, "workflow.ossie.yaml"), baseline)
	sourceConfig := "semantic_sources:\n  workflow:\n    path: ./workflow.ossie.yaml\n"
	writeServeFile(t, filepath.Join(dir, "project.yaml"), sourceConfig)
	writeServeFile(t, filepath.Join(dir, "datasources.yaml"), fmt.Sprintf("warehouse:\n  type: duckdb\n  config:\n    path: %q\n  policy:\n    query_timeout: 5s\n    max_rows: 10\n    max_bytes: 1024\n    max_concurrency: 4\n", dbPath))
	deployment := filepath.Join(dir, "metis.yaml")
	writeServeFile(t, deployment, "projects:\n  analytics:\n    path: ./project.yaml\n    data_source: warehouse\n  sibling:\n    path: ./project.yaml\n    data_source: warehouse\ndata_sources:\n  path: ./datasources.yaml\n")
	runtime, err := loadServeRuntime(deployment)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	verifier, err := auth.NewStaticAPIKeyVerifier("test-query-token")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := hosting.NewHTTPHandler(runtime, hosting.HTTPOptions{Verifier: verifier})
	if err != nil {
		t.Fatal(err)
	}
	assertResult := func(project, want string) {
		t.Helper()
		body := fmt.Sprintf(`{"query":{"project":%q,"model":"workflow","metrics":[{"name":"total_revenue"}]}}`, project)
		req := httptest.NewRequest(http.MethodPost, "/v1/query-metrics", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer test-query-token")
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, req)
		var result struct {
			Rows [][]string `json:"rows"`
		}
		if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &result) != nil ||
			len(result.Rows) != 1 || len(result.Rows[0]) != 1 || result.Rows[0][0] != want {
			t.Fatalf("%s: want %s, got HTTP %d %s", project, want, reply.Code, reply.Body)
		}
	}
	config, err := execution.LoadProjectConfig([]byte(sourceConfig))
	if err != nil {
		t.Fatal(err)
	}
	load := func(project, yaml string) (*source.ProjectSource, error) {
		return source.LoadProjectDocuments(project, config, []source.SourceDocument{
			{Source: "workflow", Path: "workflow.ossie.yaml", Content: []byte(yaml)},
		})
	}
	activation := auth.WithPrincipal(ctx, &auth.Principal{SubjectID: "test-host", Scopes: []string{auth.ScopeSemanticActivate}})
	activate := func(candidate *source.ProjectSource, expected uint64) error {
		_, err := runtime.Generations.Replace(activation, "analytics", candidate.Manifest, candidate.Bundle.ContentDigest, expected)
		return err
	}
	assertResult("analytics", "12.5")
	assertResult("sibling", "12.5")
	first := runtime.Current("analytics")
	next, err := load("analytics", updated)
	if err != nil {
		t.Fatal(err)
	}
	if err := activate(next, first.ID); err != nil {
		t.Fatal(err)
	}
	current := runtime.Current("analytics")
	if current.ID != first.ID+1 || current.ContentDigest() != next.Bundle.ContentDigest {
		t.Fatal("activation receipt mismatch")
	}
	assertResult("analytics", "7.25")
	if _, err := load("analytics", "semantic_model: ["); err == nil {
		t.Fatal("invalid source was accepted")
	}
	initial, err := load("analytics", baseline)
	if err != nil {
		t.Fatal(err)
	}
	if initial.Bundle.ContentDigest != first.ContentDigest() {
		t.Fatal("reassembled baseline does not match the bootstrapped source identity")
	}
	if err := activate(initial, first.ID); err == nil {
		t.Fatal("stale activation was accepted")
	}
	foreign, err := load("sibling", baseline)
	if err != nil {
		t.Fatal(err)
	}
	if err := activate(foreign, current.ID); err == nil {
		t.Fatal("foreign project model was accepted")
	}
	if current != runtime.Current("analytics") {
		t.Fatal("a failed operation changed the active generation")
	}
	assertResult("analytics", "7.25")
	assertResult("sibling", "12.5")
	if err := activate(initial, current.ID); err != nil {
		t.Fatal(err)
	}
	assertResult("analytics", "12.5")
	if restored := runtime.Current("analytics"); restored.ID != current.ID+1 || restored.ContentDigest() != initial.Bundle.ContentDigest {
		t.Fatal("rollback did not activate the original semantic source as a new generation")
	}
	// Exercise the new private HTTP contract against the same live query handler.
	activationVerifier, err := auth.NewStaticAPIKeyVerifier("test-activation-token")
	if err != nil {
		t.Fatal(err)
	}
	private, err := hosting.NewModelActivationHandler(runtime, "analytics", activationVerifier)
	if err != nil {
		t.Fatal(err)
	}
	handle := func(h http.Handler, method, project, token, expected, yaml string, want int) string {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"files": []map[string]string{{"path": "workflow.ossie.yaml", "content": yaml}}})
		req := httptest.NewRequest(method, "/v1/model?project="+project, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if expected != "" {
			req.Header.Set("If-Match", expected)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s %s: got %d %s, want %d", method, project, out.Code, out.Body, want)
		}
		return out.Header().Get("ETag")
	}
	token := "test-activation-token"
	handle(handler, "GET", "analytics", "test-query-token", "", "", 404)
	handle(private, "GET", "analytics", "test-query-token", "", "", 401)
	handle(private, "GET", "sibling", token, "", "", 404)
	before := handle(private, "GET", "analytics", token, "", "", 200)
	after := handle(private, "PUT", "analytics", token, before, updated, 200)
	assertResult("analytics", "7.25")
	handle(private, "PUT", "analytics", token, before, baseline, 412)
	handle(private, "PUT", "analytics", token, after, "semantic_model: [", 422)
	if got := handle(private, "GET", "analytics", token, "", "", 200); got != after {
		t.Fatal("rejected private activation changed generation")
	}
	restarted, err := hosting.NewModelActivationHandler(runtime, "analytics", activationVerifier)
	if err != nil {
		t.Fatal(err)
	}
	handle(restarted, "PUT", "analytics", token, after, baseline, 412)
	assertResult("analytics", "7.25")
	if got := handle(private, "PUT", "analytics", token, after, baseline, 200); got == after || got == before {
		t.Fatal("private rollback must return a newer generation")
	}
	assertResult("analytics", "12.5")
	assertResult("sibling", "12.5")

}
