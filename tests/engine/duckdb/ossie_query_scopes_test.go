//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/compiler/artifact"
	duckdbbackend "github.com/meaningforge/metis/execution/backend/duckdb"
	"github.com/meaningforge/metis/execution/driver"
	"github.com/meaningforge/metis/query"
	rendersql "github.com/meaningforge/metis/renderer/sql"
)

// Observe exactly what the production runner sends to DuckDB.
type recordingFactory struct {
	driver.Factory
	statements []rendersql.SqlRenderResult
}

func (f *recordingFactory) OpenDataSource(ctx context.Context, r driver.OpenRequest) (driver.Runtime, error) {
	rt, err := f.Factory.OpenDataSource(ctx, r)
	if err != nil {
		return nil, err
	}
	return &recordingRuntime{rt, f}, nil
}

type recordingRuntime struct {
	driver.Runtime
	capture *recordingFactory
}

func (r *recordingRuntime) Acquire(ctx context.Context) (driver.Executor, error) {
	e, err := r.Runtime.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	return &recordingExecutor{e, r.capture}, nil
}

type recordingExecutor struct {
	driver.Executor
	capture *recordingFactory
}

func (e *recordingExecutor) Execute(ctx context.Context, q *artifact.CompiledQuery) (driver.ResultStream, error) {
	e.capture.statements = append(e.capture.statements, q.SqlRenderResult)
	return e.Executor.Execute(ctx, q)
}

func TestOssieQueryMetricsScopes(t *testing.T) {
	dir := ossieGitDir(t)
	path := filepath.Join(t.TempDir(), "query_scopes.duckdb")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(pinnedQueryBlob(t, dir, "scott/scott.sql")); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sql.Open("duckdb", path+"?access_mode=read_only")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	binding := duckdbbackend.New()
	capture := &recordingFactory{Factory: binding.DriverFactory}
	binding.DriverFactory = capture
	rt := scopedRuntimeWithBackend(t, raw, path, binding)
	for _, tc := range []struct {
		file, request, want string
		rows                int
	}{
		{"a11_agg_in_where_subquery", `{"metrics":[{"name":"employees"}],"dimensions":[{"name":"emp.deptno"}],"order_by":[{"field":"emp.deptno","direction":"asc"}],"metric_comparison":{"field":"emp.sal","operator":"gt","metric":"average_salary"}}`, `[[10,2],[20,3],[30,1]]`, 3},
		{"a14_agg_in_correlated_subquery", `{"metrics":[{"name":"employees"}],"dimensions":[{"name":"emp.deptno"}],"order_by":[{"field":"emp.deptno","direction":"asc"}],"metric_comparison":{"field":"emp.sal","operator":"gt","metric":"average_salary","partition_by":"emp.deptno"}}`, `[[10,1],[20,3],[30,2]]`, 3},
	} {
		t.Run(tc.file, func(t *testing.T) {
			var q query.SemanticQuery
			if err := json.Unmarshal([]byte(tc.request), &q); err != nil {
				t.Fatal(err)
			}
			q.Project, q.Model = "sales", "scott_model"
			capture.statements = nil
			result, err := rt.QueryMetrics.QueryMetrics(context.Background(), service.QueryMetricsRequest{Query: q})
			if err != nil {
				t.Fatal(err)
			}
			if len(capture.statements) != 1 || strings.Contains(capture.statements[0].SQL, ";") {
				t.Fatalf("expected one SQL statement, got %v", capture.statements)
			}
			got, err := json.Marshal(result.Rows)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("rows=%s, want %s", got, tc.want)
			}
			script := pinnedQueryBlob(t, dir, tc.file+".ost")
			_, section, ok := strings.Cut(script, "> {_|\n")
			if !ok {
				t.Fatal("missing upstream expansion")
			}
			reference, _, ok := strings.Cut(section, "\n|_} : string")
			if !ok {
				t.Fatal("unterminated upstream expansion")
			}
			compareResultBags(t, db, capture.statements[0], reference, tc.rows)
		})
	}
}
