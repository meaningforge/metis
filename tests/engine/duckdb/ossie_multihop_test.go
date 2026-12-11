//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	native "github.com/duckdb/duckdb-go/v2"
	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/query"
	rendersql "github.com/meaningforge/metis/renderer/sql"
)

// Compare the two result bags on the same database, including NULLs and
// multiplicity. Read the reference SQL and data from the pinned upstream blobs.
func TestOssieMultihopReference(t *testing.T) {
	gitDir := ossieGitDir(t)
	path := filepath.Join(t.TempDir(), "upstream.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	defer db.Close()
	if _, err := db.Exec(pinnedQueryBlob(t, gitDir, "scott/scott.sql")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	// Compare the compiled and upstream results on the same snapshot.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	reportAndManager := []query.MetricRef{{Name: "reports"}, {Name: "report_salary"}, {Name: "employees"}, {Name: "salary"}}
	employeeAndPet := []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "pets"}, {Name: "pet_age"}}
	payroll := []query.MetricRef{{Name: "departments"}, {Name: "employees"}, {Name: "salary"}, {Name: "salary_per_department"}}
	for _, tc := range []struct {
		name, file string
		metrics    []query.MetricRef
		group      string
		filters    query.Predicate
		groups     int
	}{
		{"A1", "a01_grand_total.ost", []query.MetricRef{{Name: "salary"}, {Name: "employees"}}, "", nil, 1},
		{"A2", "a02_measure_per_group.ost", []query.MetricRef{{Name: "salary"}, {Name: "employees"}}, "emp.deptno", nil, 3},
		{"A3", "a03_where_before_measure.ost", []query.MetricRef{{Name: "salary"}, {Name: "employees"}}, "emp.deptno", query.Predicate{query.Leaf("emp.job", query.FilterNEQ, "CLERK")}, 3},
		{"A4", "a04_having_on_unselected_measure.ost", []query.MetricRef{{Name: "salary"}}, "emp.job", query.Predicate{query.Leaf("employees", query.FilterGT, "2")}, 3},
		{"A6", "a06_nulls_follow_aggregate.ost", []query.MetricRef{{Name: "employees"}, {Name: "commissioned"}, {Name: "commission"}, {Name: "average_commission"}}, "emp.deptno", nil, 3},
		{"A9", "a09_rollup_not_average_of_averages.ost", []query.MetricRef{{Name: "employees"}, {Name: "average_salary"}}, "emp.deptno", nil, 4},
		{"A10", "a10_cte_passes_measures_through.ost", []query.MetricRef{{Name: "salary"}, {Name: "employees"}}, "emp.deptno", query.Predicate{query.Leaf("emp.job", query.FilterIN, []string{"CLERK", "SALESMAN"})}, 3},
		{"A11", "a11_agg_in_where_subquery.ost", []query.MetricRef{{Name: "employees"}}, "emp.deptno", nil, 3},
		{"A12", "a12_aggregate_over_agg_values.ost", []query.MetricRef{{Name: "salary"}}, "emp.deptno", nil, 2},
		{"A14", "a14_agg_in_correlated_subquery.ost", []query.MetricRef{{Name: "employees"}}, "emp.deptno", nil, 3},
		{"A7", "a07_empty_input_set.ost", []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "average_salary"}}, "", query.Predicate{query.Leaf("emp.deptno", query.FilterEQ, "40")}, 1},
		{"B1", "b01_many_to_one_no_fan_out.ost", []query.MetricRef{{Name: "salary"}, {Name: "employees"}}, "dept.dname", nil, 3},
		{"B3", "b03_top_n_join_as_filter.ost", []query.MetricRef{{Name: "salary"}}, "emp.job", nil, 4},
		{"B6", "b06_range_join_fan_out.ost", []query.MetricRef{{Name: "employees"}, {Name: "grades"}}, "emp.deptno", matchedRows("emp.empno", "salgrade.grade"), 3},
		{"B13", "b13_cross_join_no_inflation.ost", []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "all_employees__employee_count"}, {Name: "all_employees__sum_salary"}}, "", matchedRows("emp.empno", "all_employees.empno"), 1},
		{"B13a", "b13_cross_join_no_inflation.ost", []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "all_pets__pet_count"}, {Name: "all_pets__sum_age"}}, "", matchedRows("emp.empno", "all_pets.pname"), 1},
		{"B19", "b19_nonunique_filter_no_fan_out.ost", []query.MetricRef{{Name: "salary"}}, "emp.job", query.Predicate{query.Leaf("colleague.job", query.FilterEQ, "SALESMAN")}, 3},
		{"B2", "b02_filter_on_joined_relation.ost", []query.MetricRef{{Name: "salary"}, {Name: "employees"}}, "emp.job", query.Predicate{query.Leaf("dept.loc", query.FilterEQ, "NEW YORK")}, 3},
		{"B4", "b04_one_side_counted_once.ost", []query.MetricRef{{Name: "departments"}, {Name: "employees"}}, "emp.job", nil, 5},
		{"B18", "b18_filter_restricts_one_side_measure.ost", []query.MetricRef{{Name: "departments"}, {Name: "employees"}}, "emp.job", query.Predicate{query.Leaf("emp.sal", query.FilterGT, "1000")}, 5},
		{"B5", "b05_manager_counted_once.ost", []query.MetricRef{{Name: "reports"}, {Name: "employees"}, {Name: "salary"}}, "report.job", matchedRows("report.empno", "emp.empno"), 4},
		{"B5a", "b05_manager_counted_once.ost", employeeAndPet, "pet.species", matchedRows("emp.empno", "pet.pname"), 3},
		{"B8", "b08_many_to_many_chasm_trap.ost", []query.MetricRef{{Name: "salary"}, {Name: "colleagues"}}, "emp.deptno", matchedRows("emp.empno", "colleague.empno"), 3},
		{"B8a", "b08_many_to_many_chasm_trap.ost", []query.MetricRef{{Name: "reports"}, {Name: "report_salary"}, {Name: "pets"}, {Name: "pet_age"}}, "pet.species", matchedRows("report.empno", "pet.pname"), 2},
		{"B9", "b09_inner_join_matched_rows.ost", reportAndManager, "", matchedRows("report.empno", "emp.empno"), 1},
		{"B9a", "b09_inner_join_matched_rows.ost", employeeAndPet, "", matchedRows("emp.empno", "pet.pname"), 1},
		{"B10", "b10_left_join_null_padding.ost", reportAndManager, "", query.Predicate{query.Leaf("report.empno", query.FilterIsNotNull, nil)}, 1},
		{"B10a", "b10_left_join_null_padding.ost", employeeAndPet, "", query.Predicate{query.Leaf("emp.empno", query.FilterIsNotNull, nil)}, 1},
		{"B11", "b11_right_join_keeps_non_managers.ost", reportAndManager, "", query.Predicate{query.Leaf("emp.empno", query.FilterIsNotNull, nil)}, 1},
		{"B11a", "b11_right_join_keeps_non_managers.ost", employeeAndPet, "", query.Predicate{query.Leaf("pet.pname", query.FilterIsNotNull, nil)}, 1},
		{"B12", "b12_full_join_each_row_once.ost", reportAndManager, "", nil, 1},
		{"B12a", "b12_full_join_each_row_once.ost", employeeAndPet, "", nil, 1},
		{"B7", "b07_three_way_join_fan_out.ost", []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "departments"}}, "grade", nil, 5},
		// B08b starts at bonus. Only bonus recipients belong to its population.
		{"B8b", "b08_many_to_many_chasm_trap.ost", []query.MetricRef{{Name: "salary"}, {Name: "bonuses"}, {Name: "bonus_amount"}, {Name: "pets"}}, "ename", query.Predicate{query.Leaf("bonus.job", query.FilterIsNotNull, nil)}, 2},
		{"B14", "b14_ratio_across_relations.ost", payroll, "", matchedRows("dept.deptno", "emp.empno"), 1},
		{"B15", "b15_left_join_changes_ratio.ost", payroll, "", query.Predicate{query.Leaf("dept.deptno", query.FilterIsNotNull, nil)}, 1},
		{"B16", "b16_on_filter_keeps_left_rows.ost", []query.MetricRef{{Name: "departments"}, {Name: "clerks"}, {Name: "clerk_payroll"}, {Name: "clerk_payroll_per_department"}}, "", query.Predicate{query.Leaf("dept.deptno", query.FilterIsNotNull, nil)}, 1},
		{"B17", "b17_left_join_empty_group.ost", []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "average_salary"}}, "dept.dname", query.Predicate{query.Leaf("departments", query.FilterGT, "0")}, 4},
		{"B20", "b20_having_on_one_side_measure.ost", []query.MetricRef{{Name: "departments"}}, "emp.job", query.Predicate{query.Leaf("departments", query.FilterGT, "1")}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := pinnedQueryBlob(t, gitDir, tc.file)
			_, section, ok := strings.Cut(script, "# "+tc.name+".")
			if !ok {
				t.Fatalf("missing upstream case %s", tc.name)
			}
			_, expansion, ok := strings.Cut(section, "> {_|\n")
			if !ok {
				t.Fatal("missing reference SQL")
			}
			reference, _, ok := strings.Cut(expansion, "\n|_} : string")
			if !ok {
				t.Fatal("unterminated reference SQL")
			}
			request := query.SemanticQuery{Project: "sales", Model: "scott_model", Metrics: tc.metrics, Filters: tc.filters}
			if tc.group != "" {
				request.Dimensions = []query.DimensionRef{{Name: tc.group}}
			}
			if tc.name == "A11" || tc.name == "A14" {
				request.Dimensions = append(request.Dimensions, query.DimensionRef{Name: "emp.sal"})
			}
			if tc.name == "B3" {
				request.TopN = &query.TopN{Dimension: "emp.deptno", Metric: "salary", Limit: 2}
			}
			switch tc.name {
			case "A4":
				n := 3
				request.Limit = &n
				request.OrderBy = []query.OrderBy{{Field: "salary", Direction: query.SortDesc}}
			case "A2", "A3", "B1", "B3", "B6", "B17", "B19":
				request.OrderBy = []query.OrderBy{{Field: tc.group, Direction: query.SortAsc}}
			}
			result, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: request, Dialect: "DUCKDB"})
			if err != nil {
				t.Fatal(err)
			}
			rendered := result.SqlRenderResult
			switch tc.name {
			case "A9", "A11", "A12", "A14":
				rendered = composeScopedQueries(t, rt.Compile, tc.name, request, rendered)
			}
			if tc.name == "B7" && !strings.Contains(rendered.SQL, `"emp"."sal" BETWEEN "salgrade"."losal" AND "salgrade"."hisal"`) {
				t.Fatalf("missing direct salary range join in B07 SQL:\n%s", rendered.SQL)
			}
			compareResultBags(t, tx, rendered, reference, tc.groups)
			if tc.name == "B18" {
				request.Filters = query.Predicate{query.Logical(query.PredicateNot, query.Leaf("emp.sal", query.FilterLTE, "1000"))}
				negated, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: request, Dialect: "DUCKDB"})
				if err != nil {
					t.Fatal(err)
				}
				compareResultBags(t, tx, negated.SqlRenderResult, reference, tc.groups)
			}
		})
	}
}

// Both primary keys are non-NULL on actual source rows. Requiring them on
// every home scan gives the matched-pair population of an inner join.
func matchedRows(leftKey, rightKey string) query.Predicate {
	return query.Predicate{query.Leaf(leftKey, query.FilterIsNotNull, nil), query.Leaf(rightKey, query.FilterIsNotNull, nil)}
}

func TestScopedOuterJoinTotalsWithoutMatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unmatched.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	_, err = db.Exec(`
		CREATE SCHEMA scott;
		CREATE TABLE scott.emp(empno INT PRIMARY KEY);
		INSERT INTO scott.emp VALUES (1);
		CREATE TABLE scott.pet(pname VARCHAR PRIMARY KEY, empno INT, age INT);
		INSERT INTO scott.pet VALUES ('Rex',99,0), ('Milo',NULL,NULL);`)
	if err != nil {
		db.Close()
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
	zero, one, two := json.Number("0"), json.Number("1"), json.Number("2")
	for _, tc := range []struct {
		name    string
		filters query.Predicate
		row     []any
	}{
		{"matched", matchedRows("emp.empno", "pet.pname"), []any{zero, zero, nil}},
		{"preserve_employees", query.Predicate{query.Leaf("emp.empno", query.FilterIsNotNull, nil)}, []any{one, zero, nil}},
		{"preserve_pets", query.Predicate{query.Leaf("pet.pname", query.FilterIsNotNull, nil)}, []any{zero, two, zero}},
		{"preserve_both", nil, []any{one, two, zero}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := query.SemanticQuery{Project: "sales", Model: "scott_model", Filters: tc.filters,
				Metrics: []query.MetricRef{{Name: "employees"}, {Name: "pets"}, {Name: "pet_age"}}}
			got, err := rt.QueryMetrics.QueryMetrics(context.Background(), service.QueryMetricsRequest{Query: q})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Rows, [][]any{tc.row}) {
				t.Fatalf("rows = %#v, want one row %#v", got.Rows, tc.row)
			}
		})
	}
}

func TestScopedAggregateEmployeeRoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	defer db.Close()
	_, err = db.Exec(`
		CREATE SCHEMA scott;
		CREATE TABLE scott.emp(empno INT PRIMARY KEY, mgr INT, job VARCHAR, sal DECIMAL(8,2), deptno INT);
		INSERT INTO scott.emp VALUES
			(1,NULL,'BOSS',500,42),(2,NULL,'BOSS',500,42),
			(3,1,'SALES',100,42),(4,1,'SALES',100,42),(5,2,'SALES',200,42),
			(6,99,'SALES',700,NULL),(7,NULL,'SALES',900,NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	t.Run("two_managers_with_equal_salaries", func(t *testing.T) {
		q := query.SemanticQuery{
			Project: "sales", Model: "scott_model",
			Metrics:    []query.MetricRef{{Name: "reports"}, {Name: "report_salary"}, {Name: "employees"}, {Name: "salary"}},
			Dimensions: []query.DimensionRef{{Name: "report.job"}},
			Filters:    matchedRows("report.empno", "emp.empno"),
		}
		got, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: "DUCKDB"})
		if err != nil {
			t.Fatal(err)
		}
		compareResultBags(t, db, got.SqlRenderResult, "VALUES ('SALES',3,400,2,1000)", 1)
	})
	q := query.SemanticQuery{
		Project: "sales", Model: "scott_model",
		Metrics: []query.MetricRef{{Name: "salary"}, {Name: "colleagues"}},
		Filters: matchedRows("emp.empno", "colleague.empno"),
	}
	t.Run("five_by_five_department", func(t *testing.T) {
		got, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: "DUCKDB"})
		if err != nil {
			t.Fatal(err)
		}
		compareResultBags(t, db, got.SqlRenderResult, "VALUES (1400,5)", 1)
	})
	t.Run("both_columns_of_composite_join", func(t *testing.T) {
		model := strings.Replace(string(raw), "from_columns: [deptno], to: colleague, to_columns: [deptno]",
			"from_columns: [deptno, empno], to: colleague, to_columns: [deptno, empno]", 1)
		rt := scopedRuntime(t, []byte(model), path)
		q.Filters = append(q.Filters, query.Leaf("colleague.empno", query.FilterEQ, "3"))
		got, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: "DUCKDB"})
		if err != nil {
			t.Fatal(err)
		}
		compareResultBags(t, db, got.SqlRenderResult, "VALUES (100,1)", 1)
	})
}

func parameterValues(rendered rendersql.SqlRenderResult) []any {
	var params []any
	for _, p := range rendered.Parameters {
		params = append(params, p.Value)
	}
	return params
}

func compareResultBags(t *testing.T, db interface{ QueryRow(string, ...any) *sql.Row }, rendered rendersql.SqlRenderResult, reference string, wantRows int) {
	t.Helper()
	comparison := "WITH actual AS (" + rendered.SQL + "), expected AS (" + reference + `) SELECT
		(SELECT count(*) FROM actual),
		(SELECT count(*) FROM (SELECT * FROM expected EXCEPT ALL SELECT * FROM actual)),
		(SELECT count(*) FROM (SELECT * FROM actual EXCEPT ALL SELECT * FROM expected))`
	var count, missing, extra int
	if err := db.QueryRow(comparison, parameterValues(rendered)...).Scan(&count, &missing, &extra); err != nil {
		t.Fatal(err)
	}
	if count != wantRows || missing != 0 || extra != 0 {
		t.Fatalf("groups=%d missing=%d extra=%d; SQL:\n%s", count, missing, extra, rendered.SQL)
	}
}

func TestSalaryRangeScopedAggregates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "overlap.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	defer db.Close()
	_, err = db.Exec(`
		CREATE SCHEMA scott;
		CREATE TABLE scott.dept(deptno INT PRIMARY KEY);
		INSERT INTO scott.dept VALUES (10),(20);
		CREATE TABLE scott.emp(empno INT PRIMARY KEY, deptno INT, ename VARCHAR, sal DECIMAL(8,2));
		INSERT INTO scott.emp VALUES (1,10,'A',100),(2,10,'B',100),(3,20,'C',200),(4,20,'D',300),
			(5,20,'E',99.99),(6,20,'F',300.01),(7,20,'G',NULL);
		CREATE TABLE scott.salgrade(grade INT PRIMARY KEY, losal INT, hisal INT);
		INSERT INTO scott.salgrade VALUES (1,100,200),(2,200,300),(3,200,200),
			(4,NULL,300),(5,100,NULL),(6,300,100);`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	homes := []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "departments"}}
	for _, tc := range []struct {
		name, group string
		metrics     []query.MetricRef
		filters     query.Predicate
		want        string
		rows        int
	}{
		{"overlapping_grades_mean", "", []query.MetricRef{{Name: "average_salary"}, {Name: "departments"}}, query.Predicate{query.Leaf("grade", query.FilterIN, []string{"1", "2", "3"})}, "VALUES (175,2)", 1},
		{"having_on_hidden_mean", "", []query.MetricRef{{Name: "departments"}}, query.Predicate{query.Leaf("grade", query.FilterIN, []string{"1", "2", "3"}), query.Leaf("average_salary", query.FilterLT, "180")}, "VALUES (2)", 1},
		{"empty_mean", "", []query.MetricRef{{Name: "average_salary"}}, query.Predicate{query.Leaf("grade", query.FilterEQ, "4")}, "VALUES (NULL::DOUBLE)", 1},
		{"inclusive_bounds", "grade", homes, nil, "VALUES (1,3,400,2),(2,2,500,1),(3,1,200,1)", 3},
		{"having_after_range_join", "grade", homes, query.Predicate{query.Leaf("departments", query.FilterGT, "1"), query.Leaf("employees", query.FilterGT, "2")}, "VALUES (1,3,400,2)", 1},
		{"empty_total_fails_having", "", homes, query.Predicate{query.Leaf("grade", query.FilterEQ, "4"), query.Leaf("departments", query.FilterGT, "0")}, "SELECT 0,NULL,0 WHERE FALSE", 0},
		{"overlap_total", "", homes, query.Predicate{query.Leaf("grade", query.FilterIN, []string{"1", "2", "3"})}, "VALUES (4,700,2)", 1},
		{"empty_ranges", "", homes, query.Predicate{query.Leaf("grade", query.FilterIN, []string{"4", "5", "6"})}, "VALUES (0,NULL,0)", 1},
		{"reverse_range", "ename", []query.MetricRef{{Name: "grades"}}, nil, "VALUES ('A',1),('B',1),('C',3),('D',1)", 4},
		{"reverse_total", "", []query.MetricRef{{Name: "grades"}}, query.Predicate{query.Leaf("emp.ename", query.FilterIN, []string{"A", "B", "C", "D"})}, "VALUES (3)", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := query.SemanticQuery{Project: "sales", Model: "scott_model", Metrics: tc.metrics, Filters: tc.filters}
			if tc.group != "" {
				q.Dimensions = []query.DimensionRef{{Name: tc.group}}
			}
			result, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: "DUCKDB"})
			if err != nil {
				t.Fatal(err)
			}
			compareResultBags(t, db, result.SqlRenderResult, tc.want, tc.rows)
		})
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	q := query.SemanticQuery{Project: "sales", Model: "scott_model", Metrics: []query.MetricRef{{Name: "average_salary"}},
		Filters: query.Predicate{query.Leaf("grade", query.FilterIN, []string{"1", "2", "3"})}}
	for _, tc := range []struct {
		dialect rendersql.SQLDialect
		average string
	}{
		{"CLICKHOUSE", "avgOrNull(toFloat64("}, {"DORIS", "AVG(CAST("},
	} {
		compiled, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: tc.dialect})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(compiled.SqlRenderResult.SQL, tc.average) {
			t.Fatalf("%s floating average missing in SQL: %s", tc.dialect, compiled.SqlRenderResult.SQL)
		}
	}
	result, err := rt.QueryMetrics.QueryMetrics(context.Background(), service.QueryMetricsRequest{Query: q})
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]any{{json.Number("175")}}; !reflect.DeepEqual(result.Rows, want) {
		t.Fatalf("average salary = %#v, want %#v", result.Rows, want)
	}
}

// Compile once, then change the winning department without changing the SQL.
func TestRankedDepartmentMembership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ranked.duckdb")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scott;
 CREATE TABLE scott.emp(empno INT PRIMARY KEY, job VARCHAR, sal DECIMAL(8,2), deptno INT);
 INSERT INTO scott.emp VALUES (1,'CLERK',100,10),(2,'BOSS',200,10),(3,'CLERK',300,20);`)
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	var q query.SemanticQuery
	err = json.Unmarshal([]byte(`{"project":"sales","model":"scott_model","metrics":[{"name":"salary"},{"name":"employees"}],"filters":{"kind":"filter","filter":{"field":"emp.job","operator":"eq","value":"CLERK"}},"top_n":{"dimension":"emp.deptno","metric":"salary","limit":1}}`), &q)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// The membership applies to both homes of a fan-out before either metric is aggregated.
	paired := q
	paired.Metrics = []query.MetricRef{{Name: "salary"}, {Name: "colleagues"}}
	paired.Filters = matchedRows("emp.empno", "colleague.empno")
	compiled, err := rt.Compile.Compile(ctx, service.CompileRequest{Query: paired, Dialect: "DUCKDB"})
	if err != nil {
		t.Fatal(err)
	}
	compareResultBags(t, db, compiled.SqlRenderResult, "VALUES (300,2)", 1)

	for _, dialect := range []rendersql.SQLDialect{"DORIS", "CLICKHOUSE", "DUCKDB"} {
		compiled, err := rt.Compile.Compile(ctx, service.CompileRequest{Query: q, Dialect: dialect})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(compiled.SqlRenderResult.SQL, " IN (SELECT ") {
			t.Fatalf("%s lacks membership subquery: %s", dialect, compiled.SqlRenderResult.SQL)
		}
		if dialect == "DUCKDB" {
			sql := compiled.SqlRenderResult
			// Departments tie at 300. Ranking sees BOSS even though the outer filter excludes that row.
			compareResultBags(t, db, sql, "VALUES (100,1)", 1)
			exec("INSERT INTO scott.emp VALUES (4,'CLERK',300,20)")
			compareResultBags(t, db, sql, "VALUES (600,2)", 1)
			exec("INSERT INTO scott.emp VALUES (5,'CLERK',900,NULL)")
			compareResultBags(t, db, sql, "VALUES (NULL,0)", 1)
			exec("DELETE FROM scott.emp")
			compareResultBags(t, db, sql, "VALUES (NULL,0)", 1)
		}
	}
	exec("INSERT INTO scott.emp VALUES (6,'CLERK',250,30)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	result, err := rt.QueryMetrics.QueryMetrics(ctx, service.QueryMetricsRequest{Query: q})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rows) != 1 || len(result.Rows[0]) != 2 || result.Rows[0][1] != json.Number("1") {
		t.Fatalf("execution returned %#v", result.Rows)
	}
}
