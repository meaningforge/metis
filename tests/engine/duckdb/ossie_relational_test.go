//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/app/tooling/compatibility"
	"github.com/meaningforge/metis/query"
	rendersql "github.com/meaningforge/metis/renderer/sql"
)

const ossieQueryRevision = "9628b7203ea944134e6ae3b62dacecc60ed6bb42"

func ossieGitDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("OSSIE_GIT_DIR")
	if dir == "" {
		t.Skip("set OSSIE_GIT_DIR to an Apache Ossie Git object database")
	}
	return dir
}

func pinnedQueryBlob(t *testing.T, dir, path string) string {
	t.Helper()
	raw, err := exec.Command("git", "--git-dir", dir, "cat-file", "blob", ossieQueryRevision+":compliance/query/"+path).Output()
	if err != nil {
		t.Fatalf("read pinned Ossie %s: %v", path, err)
	}
	return string(raw)
}

func TestOssieRelationalA(t *testing.T) {
	dir := ossieGitDir(t)
	db, err := sql.Open("duckdb", filepath.Join(t.TempDir(), "relational.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(pinnedQueryBlob(t, dir, "scott/scott.sql")); err != nil {
		t.Fatal(err)
	}
	ddl, err := compatibility.DuckDBRelations([]byte(pinnedQueryBlob(t, dir, "scott/scott_model.ossie.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file string
		rows int
	}{
		{"a01_grand_total", 1}, {"a02_measure_per_group", 3}, {"a03_where_before_measure", 3},
		{"a04_having_on_unselected_measure", 3}, {"a05_scalar_ops_on_measure_values", 3},
		{"a06_nulls_follow_aggregate", 3}, {"a07_empty_input_set", 1}, {"a08_group_by_all_skips_measures", 4},
		{"a09_rollup_not_average_of_averages", 4}, {"a10_cte_passes_measures_through", 3},
		{"a11_agg_in_where_subquery", 3}, {"a12_aggregate_over_agg_values", 2},
		{"a13_nested_ctes_pass_measures_through", 3}, {"a14_agg_in_correlated_subquery", 3},
		{"a15_null_measure_propagates", 3},
	} {
		t.Run(tc.file, func(t *testing.T) {
			script := pinnedQueryBlob(t, dir, tc.file+".ost")
			_, section, ok := strings.Cut(script, "\nexecuteExpand(\n")
			if !ok {
				t.Fatal("missing upstream measure query")
			}
			input, section, ok := strings.Cut(section, ");\n> {_|\n")
			if !ok {
				t.Fatal("missing reference expansion")
			}
			reference, _, ok := strings.Cut(section, "\n|_} : string")
			if !ok {
				t.Fatal("unterminated reference SQL")
			}
			// Capture the output position as well as row multiplicity. Each multi-row
			// A query orders its result, including A04 after HAVING and LIMIT.
			numbered := func(q string) string { return "SELECT row_number() OVER (), q.* FROM (" + q + ") q" }
			compareResultBags(t, db, rendersql.SqlRenderResult{SQL: numbered(input)}, numbered(reference), tc.rows)
		})
	}
}

func TestRelationalRegrouping(t *testing.T) {
	const model = `version: 0.3.0.dev0
name: staffing
datasets:
  - name: staff
    source: staff
    primary_key: [team, person]
    fields:
      - {name: team, datatype: Integer, expression: {sql: team}}
      - {name: person, datatype: Integer, expression: {sql: person}}
      - {name: office, datatype: String, expression: {sql: location}}
      - {name: pay, datatype: Decimal, expression: {sql: pay}}
    metrics:
      - {name: payroll, datatype: Decimal, expression: {sql: SUM(pay)}}
      - {name: headcount, datatype: Integer, expression: {sql: COUNT(*)}}
      - {name: paid, datatype: Integer, expression: {sql: COUNT(pay)}}
      - {name: mean_pay, datatype: Float, expression: {sql: AVG(CAST(pay AS DOUBLE))}}
`
	ddl, err := compatibility.DuckDBRelations([]byte(model))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("duckdb", filepath.Join(t.TempDir(), "regroup.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE staff(team INTEGER, person INTEGER, location VARCHAR, pay DECIMAL(18,4), PRIMARY KEY(team,person));
		INSERT INTO staff VALUES (1,1,'A',100),(1,2,'B',100),(2,1,'B',400),(3,1,NULL,NULL);`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	const ctes = `WITH copied AS (
		SELECT office, payroll AS wages, headcount, paid, mean_pay
		FROM staffing.staff CROSS JOIN range(2)
	), renamed AS (SELECT office AS site, wages, headcount, paid, mean_pay FROM copied) `
	for _, tc := range []struct {
		name, sql, want string
		rows            int
	}{
		{"nested_alias_and_regroup", ctes + `SELECT site, AGG(wages), AGG(headcount), AGG(paid), AGG(mean_pay) FROM renamed GROUP BY site`,
			"VALUES ('A',100,1,1,100),('B',500,2,2,250),(NULL,NULL,1,0,NULL)", 3},
		{"regroup_grand_total", ctes + `SELECT AGG(wages),AGG(headcount),AGG(paid),AGG(mean_pay) FROM renamed`, "VALUES (600,4,3,200)", 1},
		{"two_stage", ctes + `, offices AS (SELECT AGG(wages) total FROM renamed GROUP BY site) SELECT AVG(total) FROM offices`, "VALUES (300)", 1},
		{"correlated", `SELECT e.office,AGG(e.headcount) FROM staffing.staff e WHERE pay > (SELECT AGG(x.mean_pay) FROM staffing.staff x WHERE x.office=e.office) GROUP BY e.office`, "VALUES ('B',1)", 1},
		{"empty", ctes + `SELECT AGG(wages),AGG(headcount),AGG(paid),AGG(mean_pay) FROM renamed WHERE false`, "VALUES (NULL,0,0,NULL)", 1},
	} {
		t.Run(tc.name, func(t *testing.T) { compareResultBags(t, db, rendersql.SqlRenderResult{SQL: tc.sql}, tc.want, tc.rows) })
	}
}

// Each compiled query evaluates its measures at the requested grain. Compose
// the outputs in one statement so both evaluations see the same snapshot.
func composeScopedQueries(t *testing.T, compiler *service.CompileService, name string, request query.SemanticQuery, rendered rendersql.SqlRenderResult) rendersql.SqlRenderResult {
	t.Helper()
	inner := query.SemanticQuery{Project: request.Project, Model: request.Model, Metrics: []query.MetricRef{{Name: "average_salary"}}}
	if name == "A9" {
		inner.Metrics = request.Metrics
	}
	if name == "A14" {
		inner.Dimensions = []query.DimensionRef{{Name: "emp.deptno"}}
	}
	sub, err := compiler.Compile(context.Background(), service.CompileRequest{Query: inner, Dialect: "DUCKDB"})
	if err != nil {
		t.Fatal(err)
	}
	subSQL := sub.SqlRenderResult.SQL
	switch name {
	case "A9":
		rendered.SQL += " UNION ALL SELECT NULL, t.* FROM (" + subSQL + ") t"
	case "A12":
		rendered.SQL = "SELECT 'avg payroll per dept', AVG(CAST(d.payroll AS DOUBLE)) FROM (" + rendered.SQL + ") d(deptno,payroll) UNION ALL SELECT 'avg salary per emp', t.* FROM (" + subSQL + ") t"
	default:
		threshold := subSQL
		if name == "A14" {
			threshold = "SELECT t.mean_pay FROM (" + subSQL + ") t(deptno, mean_pay) WHERE t.deptno=e.deptno"
		}
		rendered.SQL = "SELECT e.deptno, SUM(e.headcount) FROM (" + rendered.SQL + ") e(deptno,pay,headcount) WHERE e.pay > (" + threshold + ") GROUP BY e.deptno"
	}
	rendered.Parameters = append(rendered.Parameters, sub.SqlRenderResult.Parameters...)
	return rendered
}
