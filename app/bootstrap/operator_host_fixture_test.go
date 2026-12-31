package bootstrap_test

// Local qualification only. The driver executes Core-rendered SQL against
// independent SQLite fixture files using Python's standard library. Doris SQL
// compatibility is limited to the tested SELECT; this is not a Doris deployment.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/meaningforge/metis/app/auth"
	"github.com/meaningforge/metis/app/bootstrap"
	runtime "github.com/meaningforge/metis/app/service/runtime"
	"github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/app/service/source"
	"github.com/meaningforge/metis/compiler/artifact"
	"github.com/meaningforge/metis/execution"
	"github.com/meaningforge/metis/execution/backend"
	"github.com/meaningforge/metis/execution/datasource"
	"github.com/meaningforge/metis/execution/driver"
	"github.com/meaningforge/metis/query"
	"github.com/meaningforge/metis/renderer/doris"
	"github.com/meaningforge/metis/serrors"
)

type fixtureFactory struct{}

func (fixtureFactory) DataSourceType() datasource.Type { return "doris" }
func (fixtureFactory) ValidateConfig(c map[string]string) error {
	if c["path"] == "" {
		return errors.New("fixture path required")
	}
	return nil
}
func (fixtureFactory) OpenDataSource(_ context.Context, r driver.OpenRequest) (driver.Runtime, error) {
	return fixtureRuntime{r.Config["path"]}, nil
}

type fixtureRuntime struct{ path string }

func (r fixtureRuntime) Acquire(context.Context) (driver.Executor, error) {
	return fixtureExecutor{r.path}, nil
}
func (fixtureRuntime) Close(context.Context) error { return nil }

type fixtureExecutor struct{ path string }

func (fixtureExecutor) Close() error { return nil }
func (e fixtureExecutor) Execute(ctx context.Context, c *artifact.CompiledQuery) (driver.ResultStream, error) {
	args := []any{}
	for _, p := range c.SqlRenderResult.Parameters {
		args = append(args, p.Value)
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	// Read-only physical target, independent from the model and expected output.
	cmd := exec.CommandContext(ctx, "python3", "-c", `import sqlite3,sys,json
db=sqlite3.connect(':memory:',uri=True)
db.execute('ATTACH DATABASE ? AS analytics',('file:'+sys.argv[1]+'?mode=ro',))
print(json.dumps(db.execute(sys.argv[2],json.loads(sys.argv[3])).fetchall()))`, e.path, c.SqlRenderResult.SQL, string(encoded))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("fixture SQL %q: %w: %s", c.SqlRenderResult.SQL, err, out)
	}
	var rows [][]any
	decoder := json.NewDecoder(bytes.NewReader(out))
	decoder.UseNumber()
	if err = decoder.Decode(&rows); err != nil {
		return nil, err
	}
	return &fixtureStream{rows: rows}, nil
}

type fixtureStream struct{ rows [][]any }

func (s *fixtureStream) Next(context.Context) ([]any, error) {
	if len(s.rows) == 0 {
		return nil, io.EOF
	}
	r := s.rows[0]
	s.rows = s.rows[1:]
	return r, nil
}
func (*fixtureStream) Close() error { return nil }

const fixtureProject = "qa"

type fixtureRelease struct {
	ID       string
	Binding  string
	Model    string
	Content  string
	Manifest string
}
type fixtureStamp struct {
	Release           fixtureRelease
	Epoch, Generation uint64
}
type fixtureAdmission struct {
	ctx        context.Context
	generation *runtime.Generation
	stamp      fixtureStamp
}
type fixtureHost struct {
	mu       sync.Mutex
	dir      string
	backends *backend.BackendRegistry
	current  *bootstrap.Runtime
	stamp    fixtureStamp
	old      []*bootstrap.Runtime
}

func fixtureIdentity(model string) (*source.ProjectSource, error) {
	cfg, err := execution.LoadProjectConfig([]byte("semantic_sources:\n  orders: {path: orders.yaml}\n"))
	if err != nil {
		return nil, err
	}
	return source.LoadProjectDocuments(fixtureProject, cfg, []source.SourceDocument{{Source: "orders", Path: "orders.yaml", Content: []byte(model)}})
}
func fixtureModel(expr string) string {
	return fmt.Sprintf(`version: "0.2.0.dev0"
semantic_model:
  - name: sales
    datasets:
      - name: orders
        source: analytics.orders
        fields:
          - name: value
            datatype: Decimal
            expression: {dialects: [{dialect: ANSI_SQL, expression: value}]}
    metrics:
      - name: order_count
        datatype: Decimal
        expression: {dialects: [{dialect: ANSI_SQL, expression: "%s"}]}
`, expr)
}
func (h *fixtureHost) stage(id, binding, model string) (fixtureRelease, error) {
	if binding != "A" && binding != "B" {
		return fixtureRelease{}, errors.New("unknown operator binding")
	}
	s, err := fixtureIdentity(model)
	if err != nil {
		return fixtureRelease{}, err
	}
	if !s.Quality.Publishable {
		return fixtureRelease{}, errors.New("not publishable")
	}
	return fixtureRelease{id, binding, model, s.Bundle.ContentDigest, s.Manifest.Digest}, nil
}
func (h *fixtureHost) build(r fixtureRelease) (*bootstrap.Runtime, error) {
	s, err := fixtureIdentity(r.Model)
	if err != nil {
		return nil, err
	}
	if s.Bundle.ContentDigest != r.Content || s.Manifest.Digest != r.Manifest || !s.Quality.Publishable {
		return nil, errors.New("identity mismatch")
	}
	if r.Binding != "A" && r.Binding != "B" {
		return nil, errors.New("unknown binding")
	}
	maxRows, maxBytes := int64(100), int64(65536)
	return bootstrap.NewRuntime(context.Background(), bootstrap.RuntimeInput{
		DefaultProject: fixtureProject,
		Projects:       map[string]bootstrap.ProjectInput{fixtureProject: {Config: s.Config, Documents: s.Bundle.Documents, DataSource: "warehouse"}},
		DataSources:    map[string]datasource.DataSource{"warehouse": {Type: "doris", Config: map[string]string{"path": filepath.Join(h.dir, r.Binding+".sqlite")}, Policy: datasource.DataSourcePolicy{QueryTimeout: "5s", MaxRows: &maxRows, MaxBytes: &maxBytes}}},
	}, bootstrap.WithBackendRegistry(h.backends))
}
func (h *fixtureHost) persist(r fixtureRelease) error {
	// Atomic rename is sufficient for this process-restart fixture; no fsync
	// crash-durability claim. Journal retains only active release, not history.
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	p := filepath.Join(h.dir, "active.json")
	if err = os.WriteFile(p+".next", b, 0600); err != nil {
		return err
	}
	return os.Rename(p+".next", p)
}
func (h *fixtureHost) restart() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Independent runtime reconstructed from exact committed bytes. A failed
	// reload must not leave a serving slot with misleading release identity.
	if h.current != nil {
		h.old = append(h.old, h.current)
		h.current = nil
	}
	b, err := os.ReadFile(filepath.Join(h.dir, "active.json"))
	if err != nil {
		return err
	}
	var r fixtureRelease
	if err = json.Unmarshal(b, &r); err != nil {
		return err
	}
	return h.restoreLocked(r)
}
func (h *fixtureHost) restoreLocked(r fixtureRelease) error {
	h.closeAdmissionLocked()
	next, err := h.build(r)
	if err != nil {
		return err
	}
	h.current = next
	h.stamp = fixtureStamp{r, h.stamp.Epoch + 1, next.Current(fixtureProject).ID}
	return nil
}
func (h *fixtureHost) closeAdmissionLocked() {
	if h.current != nil {
		h.old = append(h.old, h.current)
		h.current = nil
	}
}
func (h *fixtureHost) activate(ctx context.Context, r fixtureRelease, expected fixtureStamp) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activateLocked(ctx, r, expected, func(stamp fixtureStamp) error { return h.persist(stamp.Release) })
}

// Shared admission barrier for legacy fixture and journal replay scenario.
func (h *fixtureHost) activateLocked(ctx context.Context, r fixtureRelease, expected fixtureStamp, commit func(fixtureStamp) error) error {
	if h.current == nil || h.stamp != expected {
		return errors.New("stale host stamp")
	}
	// Fixture-owned operator grant; no network authentication or SaaS policy claim.
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok || p.SubjectID != "fixture-operator" || !p.HasScope(auth.ScopeSemanticActivate) {
		return errors.New("operator grant required")
	}
	s, err := fixtureIdentity(r.Model)
	if err != nil {
		return err
	}
	if !s.Quality.Publishable || r.Content != s.Bundle.ContentDigest || r.Manifest != s.Manifest.Digest {
		return errors.New("identity mismatch")
	}
	if r.Binding == h.stamp.Release.Binding {
		generation, err := h.current.Generations.Replace(ctx, fixtureProject, s.Manifest, s.Bundle.ContentDigest, expected.Generation)
		if err != nil {
			return err
		}
		nextStamp := fixtureStamp{r, expected.Epoch, generation.ID}
		if err = commit(nextStamp); err != nil {
			h.closeAdmissionLocked()
			return err
		}
		h.stamp = nextStamp
	} else {
		next, err := h.build(r)
		if err != nil {
			return err
		}
		nextStamp := fixtureStamp{r, expected.Epoch + 1, next.Current(fixtureProject).ID}
		if err = commit(nextStamp); err != nil {
			next.Close(context.Background())
			h.closeAdmissionLocked()
			return err
		}
		h.old = append(h.old, h.current)
		h.current = next
		h.stamp = nextStamp
	}
	return nil
}
func (h *fixtureHost) admit(ctx context.Context) (fixtureAdmission, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.current == nil {
		return fixtureAdmission{}, errors.New("no serving runtime")
	}
	pinned := h.current.Generations.Pin(ctx)
	g, ok, err := runtime.FromContext(pinned, fixtureProject)
	if err != nil {
		return fixtureAdmission{}, err
	}
	if !ok {
		return fixtureAdmission{}, errors.New("generation unavailable")
	}
	if g.ID != h.stamp.Generation || g.ContentDigest() != h.stamp.Release.Content || g.SemanticManifest.Digest != h.stamp.Release.Manifest {
		return fixtureAdmission{}, errors.New("generation identity mismatch")
	}
	return fixtureAdmission{pinned, g, h.stamp}, nil
}
func (a fixtureAdmission) execute() (string, string, error) {
	result, err := a.generation.QueryMetrics.QueryMetrics(a.ctx, semantic.QueryMetricsRequest{Query: query.SemanticQuery{Project: fixtureProject, Model: "sales", Metrics: []query.MetricRef{{Name: "order_count"}}}})
	if err != nil {
		return "", "", err
	}
	if result.Count != 1 || len(result.Rows) != 1 {
		return "", "", fmt.Errorf("unexpected rows: %#v", result)
	}
	return fmt.Sprint(result.Rows[0][0]), result.QueryID, nil
}
func TestLocalOperatorHostActivationFixture(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("local operator host qualification requires Python 3 with SQLite: %v", err)
	}
	if out, err := exec.Command("python3", "-c", "import sqlite3").CombinedOutput(); err != nil {
		t.Skipf("local operator host qualification requires Python SQLite: %v: %s", err, out)
	}
	dir := t.TempDir()
	for _, v := range []struct {
		id   string
		rows int
	}{{"A", 3}, {"B", 7}} {
		out, err := exec.Command("python3", "-c", `import sqlite3,sys
db=sqlite3.connect(sys.argv[1]);db.execute('CREATE TABLE orders(value INTEGER NOT NULL)')
db.executemany('INSERT INTO orders VALUES (?)',[(0,)]+[(1,)]*(int(sys.argv[2])-1));db.commit()`, filepath.Join(dir, v.id+".sqlite"), fmt.Sprint(v.rows)).CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	backends, err := backend.NewBackendRegistry(backend.Backend{Type: "doris", Renderer: doris.New(), DriverFactory: fixtureFactory{}})
	if err != nil {
		t.Fatal(err)
	}
	h := &fixtureHost{dir: dir, backends: backends}
	defer func() {
		if h.current != nil {
			h.current.Close(context.Background())
		}
		for _, r := range h.old {
			r.Close(context.Background())
		}
	}()
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{SubjectID: "fixture-operator", Scopes: []string{auth.ScopeSemanticExecute, auth.ScopeSemanticActivate}})
	stage := func(id, b, m string) fixtureRelease {
		t.Helper()
		r, e := h.stage(id, b, m)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	r1 := stage("r1", "A", fixtureModel("COUNT(orders.value)"))
	r2 := stage("r2", "A", fixtureModel("COUNT(CASE WHEN orders.value = 1 THEN orders.value ELSE NULL END)"))
	if r1.Content == r2.Content || r1.Manifest == r2.Manifest {
		t.Fatal("model identities unchanged")
	}
	if err = h.persist(r1); err != nil {
		t.Fatal(err)
	}
	if err = h.restart(); err != nil {
		t.Fatal(err)
	}
	admit := func() fixtureAdmission {
		t.Helper()
		a, e := h.admit(ctx)
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	seen := map[string]bool{}
	assert := func(a fixtureAdmission, want string, release fixtureRelease, epoch, generation uint64) {
		t.Helper()
		got, id, e := a.execute()
		if e != nil {
			t.Fatal(e)
		}
		if got != want || id == "" || seen[id] || a.stamp != (fixtureStamp{release, epoch, generation}) {
			t.Fatalf("got=%s id=%s stamp=%+v want=%s e/g=%d/%d", got, id, a.stamp, want, epoch, generation)
		}
		seen[id] = true
		t.Logf("release=%s binding=%s count=%s epoch=%d generation=%d query_id=%s content=%s manifest=%s", release.ID, release.Binding, got, epoch, generation, id, release.Content, release.Manifest)
	}
	activate := func(r fixtureRelease) {
		t.Helper()
		if e := h.activate(ctx, r, h.stamp); e != nil {
			t.Fatal(e)
		}
	}
	pinned := admit()
	assert(admit(), "3", r1, 1, 1)
	activate(r2)
	assert(admit(), "2", r2, 1, 2)
	assert(pinned, "3", r1, 1, 1)
	if err = h.activate(ctx, r1, pinned.stamp); err == nil {
		t.Fatal("stale host CAS accepted")
	}
	s, _ := fixtureIdentity(r1.Model)
	_, err = h.current.Generations.Replace(ctx, fixtureProject, s.Manifest, s.Bundle.ContentDigest, 1)
	var se *serrors.Error
	if !errors.As(err, &se) || se.Code != serrors.ErrSemanticGenerationConflict {
		t.Fatalf("Core stale CAS: %v", err)
	}
	if err = h.restart(); err != nil {
		t.Fatal(err)
	}
	assert(admit(), "2", r2, 2, 1)
	rollback := stage("rollback-r1", "A", r1.Model)
	activate(rollback)
	assert(admit(), "3", rollback, 2, 2)
	// Identical YAML and model identities, but distinct actual SQLite targets.
	b := stage("binding-B", "B", rollback.Model)
	if b.Manifest != rollback.Manifest || b.Content != rollback.Content || b.Model != rollback.Model {
		t.Fatal("binding-only proof is not identical")
	}
	pinnedA := admit()
	if err = h.activate(context.Background(), b, h.stamp); err == nil {
		t.Fatal("unauthenticated binding accepted")
	}
	assert(admit(), "3", rollback, 2, 2)
	activate(b)
	assert(admit(), "7", b, 3, 1)
	assert(pinnedA, "3", rollback, 2, 2)
	if err = h.restart(); err != nil {
		t.Fatal(err)
	}
	assert(admit(), "7", b, 4, 1)
	ra := stage("rollback-A", "A", b.Model)
	activate(ra)
	assert(admit(), "3", ra, 5, 1)

	// Malformed models and a tampered identity must neither commit nor serve.
	if _, err = h.stage("invalid", "A", "bad: [yaml"); err == nil {
		t.Fatal("invalid model staged")
	}
	tampered := r2
	tampered.Content = r1.Content
	if err = h.activate(ctx, tampered, h.stamp); err == nil {
		t.Fatal("tampered candidate accepted")
	}
	if err = h.activate(ctx, b, pinnedA.stamp); err == nil {
		t.Fatal("stale binding CAS accepted")
	}
	assert(admit(), "3", ra, 5, 1)

	// Two concurrent activation attempts with the exact same expected stamp:
	// the host slot and actual Core generation advance only once.
	concurrent := stage("concurrent-r2", "A", r2.Model)
	expected := h.stamp
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { <-start; results <- h.activate(ctx, concurrent, expected) }()
	}
	close(start)
	wins := 0
	for i := 0; i < 2; i++ {
		if e := <-results; e == nil {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("expected one CAS winner, got %d", wins)
	}
	assert(admit(), "2", concurrent, 5, 2)

	// Committed package corruption causes fail-closed restart, not serving the
	// old runtime under an inaccurate release. Exercise controlled recovery.
	corrupt := concurrent
	corrupt.Manifest = "invalid"
	if err = h.persist(corrupt); err != nil {
		t.Fatal(err)
	}
	if err = h.restart(); err == nil {
		t.Fatal("corrupt committed package restarted")
	}
	if _, err = h.admit(ctx); err == nil {
		t.Fatal("served stale runtime after failed reload")
	}
	if err = h.persist(concurrent); err != nil {
		t.Fatal(err)
	}
	if err = h.restart(); err != nil {
		t.Fatal(err)
	}
	assert(admit(), "2", concurrent, 6, 1)

	t.Run("journal replay and controlled restart", func(t *testing.T) {
		h.testJournal(t, ctx, concurrent, ra, b)
	})
}

// Journal is a bounded test-only single-slot record. A rename replaces active,
// committed sequence, pending immutable request and historical terminal receipt
// together. No fsync/power-loss, multiprocess lock, or actual crash claim.
type fixtureOperation struct {
	ID               string
	ExpectedSequence uint64
	ExpectedRelease  fixtureRelease
	Release          fixtureRelease
}
type fixtureReceipt struct {
	Operation fixtureOperation
	Sequence  uint64
	AtSwap    fixtureStamp
}
type fixtureJournal struct {
	Active   fixtureRelease
	Sequence uint64
	Pending  *fixtureOperation
	Done     map[string]fixtureReceipt
}

func (h *fixtureHost) writeJournal(j fixtureJournal) error {
	b, e := json.Marshal(j)
	if e != nil {
		return e
	}
	if len(b) > 128*1024 || len(j.Done) > 8 {
		return errors.New("fixture journal limit")
	}
	p := filepath.Join(h.dir, "journal.json")
	if e = os.WriteFile(p+".next", b, 0600); e != nil {
		return e
	}
	return os.Rename(p+".next", p)
}
func (h *fixtureHost) readJournal() (fixtureJournal, error) {
	var j fixtureJournal
	b, e := os.ReadFile(filepath.Join(h.dir, "journal.json"))
	if e != nil {
		return j, e
	}
	if len(b) > 128*1024 {
		return j, errors.New("fixture journal limit")
	}
	e = json.Unmarshal(b, &j)
	if e == nil && (j.Done == nil || len(j.Done) > 8) {
		e = errors.New("invalid journal history")
	}
	return j, e
}
func (h *fixtureHost) restartJournal() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeAdmissionLocked()
	j, e := h.readJournal()
	if e != nil {
		return e
	}
	// Pending before-commit request has no terminal receipt. Rebuild only the
	// durable active release, not the uncommitted candidate.
	return h.restoreLocked(j.Active)
}

type fixtureFault string

const (
	noFault             fixtureFault = ""
	beforeJournalCommit fixtureFault = "before-commit"
	afterJournalCommit  fixtureFault = "after-commit-before-response"
)

func (h *fixtureHost) journalActivate(ctx context.Context, op fixtureOperation, fault fixtureFault) (fixtureReceipt, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var zero fixtureReceipt
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok || p.SubjectID != "fixture-operator" || !p.HasScope(auth.ScopeSemanticActivate) {
		return zero, errors.New("operator grant required")
	}
	if op.ID == "" || len(op.ID) > 64 {
		return zero, errors.New("request ID required")
	}
	j, e := h.readJournal()
	if e != nil {
		return zero, e
	}
	if old, ok := j.Done[op.ID]; ok {
		if old.Operation != op {
			return zero, errors.New("request ID reused with altered payload")
		}
		// Return the historical terminal receipt even after supersession, with no
		// second activation, no new generation, and no re-label of current status.
		return old, nil
	}
	if h.current == nil || h.stamp.Release != j.Active || j.Active != op.ExpectedRelease || j.Sequence != op.ExpectedSequence {
		return zero, errors.New("stale durable activation identity")
	}
	if j.Pending != nil && *j.Pending != op {
		return zero, errors.New("different pending request")
	}
	if len(j.Done) >= 8 {
		return zero, errors.New("fixture journal history limit")
	}
	// Validate model identity and binding before durable pending write.
	verified, e := h.stage(op.Release.ID, op.Release.Binding, op.Release.Model)
	if e != nil || verified != op.Release {
		return zero, errors.New("invalid staged payload")
	}
	j.Pending = &op
	if e = h.writeJournal(j); e != nil {
		return zero, e
	}
	var receipt fixtureReceipt
	e = h.activateLocked(ctx, op.Release, h.stamp, func(next fixtureStamp) error {
		// The actual Core generation has been built, admission remains locked.
		// A simulated failed commit closes admission and preserves old durable
		// identity. It must not pretend that the candidate became Active.
		if fault == beforeJournalCommit {
			return errors.New("simulated pre-commit failure")
		}
		receipt = fixtureReceipt{op, j.Sequence + 1, next}
		j.Sequence++
		j.Active = op.Release
		j.Pending = nil
		j.Done[op.ID] = receipt
		return h.writeJournal(j)
	})
	if e != nil {
		return zero, e
	}
	if fault == afterJournalCommit {
		// Simulate response lost and runtime unavailable until controlled rebuild.
		h.closeAdmissionLocked()
		return zero, errors.New("simulated lost response after commit")
	}
	return receipt, nil
}
func (h *fixtureHost) testJournal(t *testing.T, ctx context.Context, initial, rollback, binding fixtureRelease) {
	t.Helper()
	if e := h.writeJournal(fixtureJournal{Active: initial, Done: map[string]fixtureReceipt{}}); e != nil {
		t.Fatal(e)
	}
	runtimeStamp := func() fixtureStamp { return h.stamp }
	expectQuery := func(want string, release fixtureRelease) {
		t.Helper()
		a, e := h.admit(ctx)
		if e != nil {
			t.Fatal(e)
		}
		got, id, e := a.execute()
		if e != nil || got != want || a.stamp.Release != release || id == "" {
			t.Fatalf("query got=%s id=%s stamp=%+v err=%v", got, id, a.stamp, e)
		}
		t.Logf("journal SQL release=%s count=%s incarnation=%d generation=%d query_id=%s", release.ID, got, a.stamp.Epoch, a.stamp.Generation, id)
	}
	first := fixtureOperation{"op-1", 0, initial, rollback}
	expectQuery("2", initial)
	if _, e := h.journalActivate(ctx, first, beforeJournalCommit); e == nil {
		t.Fatal("precommit fault did not fail")
	}
	if _, e := h.admit(ctx); e == nil {
		t.Fatal("admitted after precommit failure")
	}
	disk, e := h.readJournal()
	if e != nil || disk.Active != initial || disk.Sequence != 0 || disk.Pending == nil || *disk.Pending != first || len(disk.Done) != 0 {
		t.Fatalf("precommit journal mismatch: %+v %v", disk, e)
	}
	if e = h.restartJournal(); e != nil {
		t.Fatal(e)
	}
	expectQuery("2", initial)
	changed := first
	changed.Release = binding
	if _, e = h.journalActivate(ctx, changed, noFault); e == nil {
		t.Fatal("altered pending request accepted")
	}
	afterRestart := runtimeStamp()
	receipt1, e := h.journalActivate(ctx, first, noFault)
	if e != nil {
		t.Fatal(e)
	}
	if receipt1.Sequence != 1 || receipt1.AtSwap.Epoch != afterRestart.Epoch || receipt1.AtSwap.Generation != afterRestart.Generation+1 {
		t.Fatalf("receipt 1 %+v", receipt1)
	}
	expectQuery("3", rollback)
	stamp1 := runtimeStamp()
	again, e := h.journalActivate(ctx, first, noFault)
	if e != nil || again != receipt1 || runtimeStamp() != stamp1 {
		t.Fatal("exact retry mutated current generation")
	}

	second := fixtureOperation{"op-2", 1, rollback, binding}
	if _, e = h.journalActivate(ctx, second, afterJournalCommit); e == nil {
		t.Fatal("postcommit simulated loss did not fail")
	}
	if _, e = h.admit(ctx); e == nil {
		t.Fatal("admitted before postcommit recovery")
	}
	disk, e = h.readJournal()
	if e != nil || disk.Active != binding || disk.Sequence != 2 || disk.Pending != nil || len(disk.Done) != 2 {
		t.Fatalf("committed journal mismatch: %+v %v", disk, e)
	}
	receipt2 := disk.Done[second.ID]
	if receipt2.Operation != second || receipt2.Sequence != 2 || receipt2.AtSwap.Generation != 1 || receipt2.AtSwap.Epoch != stamp1.Epoch+1 {
		t.Fatalf("receipt 2 %+v", receipt2)
	}
	if e = h.restartJournal(); e != nil {
		t.Fatal(e)
	}
	expectQuery("7", binding)
	stamp2 := runtimeStamp()
	if stamp2.Epoch != receipt2.AtSwap.Epoch+1 || stamp2.Generation != 1 {
		t.Fatal("restart did not use fresh runtime incarnation")
	}
	again, e = h.journalActivate(ctx, second, noFault)
	if e != nil || again != receipt2 || runtimeStamp() != stamp2 {
		t.Fatal("lost-response replay caused second swap")
	}
	earlier, e := h.journalActivate(ctx, first, noFault)
	if e != nil || earlier != receipt1 || runtimeStamp() != stamp2 {
		t.Fatal("superseded operation replay mutated active")
	}
	if _, e = h.journalActivate(ctx, changed, noFault); e == nil {
		t.Fatal("altered committed ID accepted")
	}
	stale := fixtureOperation{"stale", 1, rollback, initial}
	if _, e = h.journalActivate(ctx, stale, noFault); e == nil {
		t.Fatal("new stale operation accepted")
	}
	expectQuery("7", binding)
	final, e := h.readJournal()
	if e != nil || final.Sequence != 2 || len(final.Done) != 2 || final.Done[first.ID] != receipt1 || final.Done[second.ID] != receipt2 {
		t.Fatal("terminal history mutated")
	}
	t.Logf("durable sequence 0→1→2; exact historical receipts survived runtime incarnation changes %d→%d→%d", afterRestart.Epoch, receipt2.AtSwap.Epoch, stamp2.Epoch)
}
