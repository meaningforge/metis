package hosting

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/meaningforge/metis/app/auth"
	"github.com/meaningforge/metis/app/bootstrap"
	"github.com/meaningforge/metis/app/service/runtime"
	"github.com/meaningforge/metis/app/service/source"
	"github.com/meaningforge/metis/execution"
	"github.com/meaningforge/metis/serrors"
)

const maxActivationBytes = 1 << 20

var activationPathSegment = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

type activationFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type activationState struct {
	Project       string `json:"project"`
	Generation    string `json:"generation"`
	ContentDigest string `json:"content_digest"`
}

// NewModelActivationHandler binds a private operator transport to one Project.
// Do not mount it on the public REST or MCP listener. Its verifier is dedicated
// to this Project, separate from the public query API verifier.
func NewModelActivationHandler(r *bootstrap.Runtime, project string, verifier auth.APIKeyVerifier) (http.Handler, error) {
	if r == nil || r.Generations == nil || verifier == nil || project == "" || r.Configs[project] == nil || r.Current(project) == nil {
		return nil, errors.New("model activation requires a configured project and separate verifier")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	epoch := hex.EncodeToString(nonce[:])
	gate := make(chan struct{}, 1)
	respond := func(w http.ResponseWriter, code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
	reject := func(w http.ResponseWriter, status int, code string) {
		respond(w, status, map[string]string{"code": code})
	}
	writeState := func(w http.ResponseWriter, generation *runtime.Generation) {
		version := fmt.Sprintf("%s-%d", epoch, generation.ID)
		w.Header().Set("ETag", `"`+version+`"`)
		respond(w, 200, activationState{project, version, generation.ContentDigest()})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if req.URL.Path != "/v1/model" {
			reject(w, 404, "not_found")
			return
		}
		header := req.Header.Values("Authorization")
		if len(header) != 1 {
			reject(w, 401, "unauthorized")
			return
		}
		token, ok := strings.CutPrefix(header[0], "Bearer ")
		if !ok || token == "" {
			reject(w, 401, "unauthorized")
			return
		}
		principal, err := verifier.Verify(req.Context(), token)
		if err != nil || principal == nil || !principal.HasScope(auth.ScopeSemanticActivate) {
			reject(w, 401, "unauthorized")
			return
		}
		projects := req.URL.Query()["project"]
		if len(projects) != 1 || projects[0] != project {
			reject(w, 404, "project_not_found")
			return
		}
		if req.Method == http.MethodGet {
			writeState(w, r.Current(project))
			return
		}
		if req.Method != http.MethodPut {
			w.Header().Set("Allow", "GET, PUT")
			reject(w, 405, "method_not_allowed")
			return
		}
		format, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil || format != "application/json" {
			reject(w, 415, "json_required")
			return
		}
		expected := req.Header.Values("If-Match")
		if len(expected) != 1 {
			reject(w, 428, "generation_required")
			return
		}
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		default:
			reject(w, 503, "activation_busy")
			return
		}
		cur := r.Current(project)
		if expected[0] != fmt.Sprintf(`"%s-%d"`, epoch, cur.ID) {
			reject(w, 412, "generation_conflict")
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, 6*maxActivationBytes+16*1024))
		decoder.DisallowUnknownFields()
		var payload struct {
			Files []activationFile `json:"files"`
		}
		if err := decoder.Decode(&payload); err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				reject(w, 413, "bundle_too_large")
				return
			}
			reject(w, 400, "invalid_bundle")
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			reject(w, 400, "invalid_bundle")
			return
		}
		config, docs, valid := activationDocuments(r.Configs[project], payload.Files)
		if !valid {
			reject(w, 400, "invalid_bundle")
			return
		}
		candidate, err := source.LoadProjectDocuments(project, config, docs)
		if err != nil || !candidate.Quality.Publishable {
			reject(w, 422, "model_not_publishable")
			return
		}
		if cur.ContentDigest() == candidate.Bundle.ContentDigest && r.Current(project) == cur {
			writeState(w, cur)
			return
		}
		ctx := auth.WithPrincipal(req.Context(), principal)
		next, err := r.Generations.Replace(ctx, project, candidate.Manifest, candidate.Bundle.ContentDigest, cur.ID)
		if err != nil {
			var failure *serrors.Error
			if errors.As(err, &failure) && failure.Code == serrors.ErrSemanticGenerationConflict {
				reject(w, 412, "generation_conflict")
				return
			}
			reject(w, 422, "model_activation_rejected")
			return
		}
		writeState(w, next)
	}), nil
}

func activationDocuments(base *execution.ProjectConfig, files []activationFile) (*execution.ProjectConfig, []source.SourceDocument, bool) {
	if len(files) == 0 || len(files) > 32 {
		return nil, nil, false
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	config := *base
	config.SemanticSources = make(map[string]execution.SemanticSourceConfig, len(files))
	docs := make([]source.SourceDocument, 0, len(files))
	total := 0
	for i, f := range files {
		total += len(f.Content)
		path := strings.ToLower(f.Path)
		if len(f.Path) > 240 || (!strings.HasSuffix(path, ".yaml") && !strings.HasSuffix(path, ".yml")) ||
			len(f.Content) > 256*1024 || total > maxActivationBytes || strings.ContainsRune(f.Content, 0) ||
			(i > 0 && files[i-1].Path == f.Path) {
			return nil, nil, false
		}
		for _, part := range strings.Split(f.Path, "/") {
			if !activationPathSegment.MatchString(part) {
				return nil, nil, false
			}
		}
		name := fmt.Sprintf("source_%02d", i+1)
		config.SemanticSources[name] = execution.SemanticSourceConfig{Path: "./source/" + f.Path}
		docs = append(docs, source.SourceDocument{Source: name, Path: "source/" + f.Path, Content: []byte(f.Content)})
	}
	return &config, docs, true
}
