//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	native "github.com/duckdb/duckdb-go/v2"
	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/query"
	rendersql "github.com/meaningforge/metis/renderer/sql"
)

func TestScopedPayrollAcrossFanouts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "payroll.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	defer db.Close()
	_, err = db.Exec(`
		CREATE SCHEMA scott;
		CREATE TABLE scott.dept(deptno INT PRIMARY KEY, dname VARCHAR);
		INSERT INTO scott.dept VALUES (10,'SALES'),(20,'SALES'),(30,'SUPPORT'),(40,'EMPTY'),(50,NULL);
		CREATE TABLE scott.emp(empno INT PRIMARY KEY, deptno INT, job VARCHAR, sal DECIMAL(8,2));
		INSERT INTO scott.emp VALUES (1,10,'CLERK',100),(2,10,'CLERK',100),(3,20,'MANAGER',200),
			(4,30,'MANAGER',0),(5,99,'CLERK',999),(6,50,'CLERK',NULL);
		CREATE TABLE scott.pet(pname VARCHAR PRIMARY KEY, empno INT);
		INSERT INTO scott.pet VALUES ('A',1),('B',1),('C',1),('D',2),('E',3),('F',3),('G',5);`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	occupiedWithPets := matchedRows("dept.deptno", "pet.pname")
	preserveDepartments := query.Predicate{query.Leaf("dept.deptno", query.FilterIsNotNull, nil)}
	for _, tc := range []struct {
		name    string
		metrics []query.MetricRef
		group   string
		filters query.Predicate
		want    string
		rows    int
	}{
		// Six matched pairs contain three employees across two departments. Two employees earn the same wage.
		{"ratio_after_both_fanouts", []query.MetricRef{{Name: "departments"}, {Name: "employees"}, {Name: "salary"}, {Name: "salary_per_department"}}, "", occupiedWithPets, "VALUES (2,3,400,200)", 1},
		{"filtered_and_unfiltered", []query.MetricRef{{Name: "clerk_payroll_per_department"}, {Name: "salary_per_department"}, {Name: "clerks"}}, "", occupiedWithPets, "VALUES (100,200,2)", 1},
		{"employee_measures_only", []query.MetricRef{{Name: "clerks"}, {Name: "employees"}}, "", occupiedWithPets, "VALUES (2,3)", 1},
		{"all_departments", []query.MetricRef{{Name: "departments"}, {Name: "clerks"}, {Name: "clerk_payroll_per_department"}, {Name: "salary_per_department"}}, "", preserveDepartments, "VALUES (5,3,40,80)", 1},
		{"department_groups", []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "average_salary"}}, "dept.dname", query.Predicate{query.Leaf("departments", query.FilterGT, "0")}, "VALUES ('SALES',3,400,400::DOUBLE/3),('SUPPORT',1,0,0),('EMPTY',0,NULL,NULL),(NULL,1,NULL,NULL)", 4},
		{"grouped_ratio", []query.MetricRef{{Name: "clerk_payroll_per_department"}, {Name: "salary_per_department"}}, "dept.dname", preserveDepartments, "VALUES ('SALES',100,200),('SUPPORT',NULL,0),('EMPTY',NULL,NULL),(NULL,NULL,NULL)", 4},
		{"filter_on_hidden_ratio", []query.MetricRef{{Name: "employees"}}, "dept.dname", query.Predicate{query.Leaf("dept.deptno", query.FilterIsNotNull, nil), query.Leaf("clerk_payroll_per_department", query.FilterGT, "99")}, "VALUES ('SALES',3)", 1},
		{"empty_total", []query.MetricRef{{Name: "salary_per_department"}}, "", query.Predicate{query.Leaf("dept.deptno", query.FilterEQ, "999")}, "VALUES (NULL::DOUBLE)", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := query.SemanticQuery{Project: "sales", Model: "scott_model", Metrics: tc.metrics, Filters: tc.filters}
			if tc.group != "" {
				q.Dimensions = []query.DimensionRef{{Name: tc.group}}
			}
			compiled, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: "DUCKDB"})
			if err != nil {
				t.Fatal(err)
			}
			compareResultBags(t, db, compiled.SqlRenderResult, tc.want, tc.rows)
		})
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	q := query.SemanticQuery{Project: "sales", Model: "scott_model", Metrics: []query.MetricRef{{Name: "salary_per_department"}}, Filters: occupiedWithPets}
	for _, dialect := range []rendersql.SQLDialect{"CLICKHOUSE", "DORIS"} {
		if _, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: dialect}); err != nil {
			t.Fatalf("%s: %v", dialect, err)
		}
	}
	got, err := rt.QueryMetrics.QueryMetrics(context.Background(), service.QueryMetricsRequest{Query: q})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Rows, [][]any{{json.Number("200")}}) {
		t.Fatalf("salary per department = %#v", got.Rows)
	}
}
