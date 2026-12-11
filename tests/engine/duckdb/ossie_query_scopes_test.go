//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meaningforge/metis/app/bootstrap"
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

type ossieQueryFixture struct {
	runtime   *bootstrap.Runtime
	capture   *recordingFactory
	reference *sql.DB
}

func newOssieQueryFixture(t *testing.T, dir string) ossieQueryFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return newOssieFixture(t, raw, pinnedQueryBlob(t, dir, "scott/scott.sql"))
}

func newOssieFixture(t *testing.T, raw []byte, seed string) ossieQueryFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "query_scopes.duckdb")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(seed); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sql.Open("duckdb", path+"?access_mode=read_only")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	binding := duckdbbackend.New()
	capture := &recordingFactory{Factory: binding.DriverFactory}
	binding.DriverFactory = capture
	rt := scopedRuntimeWithBackend(t, raw, path, binding)
	return ossieQueryFixture{rt, capture, db}
}

// Compare the returned API rows directly to the upstream expansion. Every
// multi-row case orders its groups, so this also checks order and multiplicity.
func (f ossieQueryFixture) check(t *testing.T, q query.SemanticQuery, reference string, count int) (*service.QueryMetricsResult, string) {
	t.Helper()
	result, statement := f.execute(t, q)
	if len(result.Rows) != count {
		t.Fatalf("got %d rows, want %d", len(result.Rows), count)
	}
	rows, err := f.reference.Query(reference)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	for rows.Next() {
		if i >= count || len(result.Rows[i]) != len(cols) {
			t.Fatalf("unexpected upstream result shape at row %d", i)
		}
		values := make([]any, len(cols))
		dest := make([]any, len(cols))
		for j := range dest {
			dest[j] = &values[j]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for j, want := range values {
			got := result.Rows[i][j]
			// QueryMetrics exposes exact decimals as text and integers as JSON numbers.
			if (got == nil) != (want == nil) || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("row %d column %s: got %v, upstream %v", i, cols[j], got, want)
			}
		}
		i++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if i != count {
		t.Fatalf("upstream returned %d rows, want %d", i, count)
	}
	return result, statement
}

func (f ossieQueryFixture) execute(t *testing.T, q query.SemanticQuery) (*service.QueryMetricsResult, string) {
	t.Helper()
	f.capture.statements = nil
	result, err := f.runtime.QueryMetrics.QueryMetrics(context.Background(), service.QueryMetricsRequest{Query: q})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.capture.statements) != 1 || strings.Contains(f.capture.statements[0].SQL, ";") {
		t.Fatalf("expected one SQL statement, got %v", f.capture.statements)
	}
	return result, f.capture.statements[0].SQL
}

func upstreamExpansion(t *testing.T, script string) string {
	t.Helper()
	_, section, ok := strings.Cut(script, "> {_|\n")
	if !ok {
		t.Fatal("missing upstream expansion")
	}
	reference, _, ok := strings.Cut(section, "\n|_} : string")
	if !ok {
		t.Fatal("unterminated upstream expansion")
	}
	return reference
}

func TestOssieQueryMetricsScopes(t *testing.T) {
	dir := ossieGitDir(t)
	fixture := newOssieQueryFixture(t, dir)
	for _, tc := range []struct {
		file, request, want string
		rows                int
	}{
		{"a09_rollup_not_average_of_averages", `{"metrics":[{"name":"employees"},{"name":"average_salary"}],"dimensions":[{"name":"emp.deptno"}],"include_total":true,"order_by":[{"field":"emp.deptno","direction":"asc"}]}`, `[[10,3,2916.6666666666665],[20,5,2175],[30,6,1566.6666666666667],[null,14,2073.214285714286]]`, 4},
		{"a12_aggregate_over_agg_values", `{"metric_rows":[{"label":"avg payroll per dept","metric":"salary","average_over":"emp.deptno"},{"label":"avg salary per emp","metric":"average_salary"}],"order_by":[{"field":"metric","direction":"asc"}]}`, `[["avg payroll per dept",9675],["avg salary per emp",2073.214285714286]]`, 2},
		{"a11_agg_in_where_subquery", `{"metrics":[{"name":"employees"}],"dimensions":[{"name":"emp.deptno"}],"order_by":[{"field":"emp.deptno","direction":"asc"}],"metric_comparison":{"field":"emp.sal","operator":"gt","metric":"average_salary"}}`, `[[10,2],[20,3],[30,1]]`, 3},
		{"a14_agg_in_correlated_subquery", `{"metrics":[{"name":"employees"}],"dimensions":[{"name":"emp.deptno"}],"order_by":[{"field":"emp.deptno","direction":"asc"}],"metric_comparison":{"field":"emp.sal","operator":"gt","metric":"average_salary","partition_by":"emp.deptno"}}`, `[[10,1],[20,3],[30,2]]`, 3},
	} {
		t.Run(tc.file, func(t *testing.T) {
			var q query.SemanticQuery
			if err := json.Unmarshal([]byte(tc.request), &q); err != nil {
				t.Fatal(err)
			}
			q.Project, q.Model = "sales", "scott_model"
			reference := upstreamExpansion(t, pinnedQueryBlob(t, dir, tc.file+".ost"))
			result, _ := fixture.check(t, q, reference, tc.rows)
			got, err := json.Marshal(result.Rows)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("rows=%s, want %s", got, tc.want)
			}

		})
	}
}

// A NULL department is a real detail group. UNION ALL must preserve it
// alongside the grand total, even when the projected results are identical.
func TestAggregateResultSetBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boundaries.duckdb")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE SCHEMA scott; CREATE TABLE scott.emp(empno INTEGER PRIMARY KEY,job VARCHAR,sal DECIMAL(8,2),deptno INTEGER);
 INSERT INTO scott.emp VALUES(1,'A',10,NULL),(2,'A',30,NULL),(3,'B',100,20);`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	n := 1
	for _, tc := range []struct {
		name string
		q    query.SemanticQuery
		want string
	}{
		{"real_null_and_total", query.SemanticQuery{IncludeTotal: true, Metrics: []query.MetricRef{{Name: "employees"}}, Dimensions: []query.DimensionRef{{Name: "emp.deptno"}}, Filters: query.Predicate{query.Leaf("emp.job", query.FilterEQ, "A")}}, `[[null,2],[null,2]]`},
		{"empty_total", query.SemanticQuery{IncludeTotal: true, Metrics: []query.MetricRef{{Name: "employees"}, {Name: "average_salary"}}, Dimensions: []query.DimensionRef{{Name: "emp.deptno"}}, Filters: query.Predicate{query.Leaf("emp.job", query.FilterEQ, "Z")}}, `[[null,0,null]]`},
		{"limit_after_union", query.SemanticQuery{IncludeTotal: true, Metrics: []query.MetricRef{{Name: "employees"}}, Dimensions: []query.DimensionRef{{Name: "emp.deptno"}}, OrderBy: []query.OrderBy{{Field: "employees", Direction: query.SortDesc}}, Limit: &n}, `[[null,3]]`},
		{"labels_filters_and_limit", query.SemanticQuery{MetricRows: []query.MetricRow{{Label: "dept's average", Metric: "salary", AverageOver: "emp.deptno"}, {Label: "employees", Metric: "average_salary"}}, Filters: query.Predicate{query.Leaf("emp.job", query.FilterEQ, "A")}, OrderBy: []query.OrderBy{{Field: "amount", Direction: query.SortDesc}}, Limit: &n}, `[["dept's average",40]]`},
		{"threshold_in_both_branches", query.SemanticQuery{MetricRows: []query.MetricRow{{Label: "A", Metric: "salary", AverageOver: "emp.deptno"}, {Label: "B", Metric: "average_salary"}}, MetricComparison: &query.MetricComparison{Field: "emp.sal", Metric: "average_salary", Operator: query.FilterGT}, OrderBy: []query.OrderBy{{Field: "metric", Direction: query.SortAsc}}}, `[["A",100],["B",100]]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.q.Project, tc.q.Model = "sales", "scott_model"
			result, err := rt.QueryMetrics.QueryMetrics(context.Background(), service.QueryMetricsRequest{Query: tc.q})
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(result.Rows)
			if err != nil || string(encoded) != tc.want {
				t.Fatalf("rows=%s, want %s (%v)", encoded, tc.want, err)
			}
		})
	}
}
