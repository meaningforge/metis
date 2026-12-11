//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	native "github.com/duckdb/duckdb-go/v2"
	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/query"
)

func TestCrossAndNonuniqueFilterPopulations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "populations.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	defer db.Close()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scott;
	CREATE TABLE scott.emp(empno INTEGER PRIMARY KEY, deptno INTEGER, job VARCHAR, sal DECIMAL(8,2));
	CREATE TABLE scott.pet(pname VARCHAR PRIMARY KEY, age INTEGER);`)
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	q := query.SemanticQuery{Project: "sales", Model: "scott_model",
		Metrics: []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "all_pets__pet_count"}, {Name: "all_pets__sum_age"}},
		Filters: matchedRows("emp.empno", "all_pets.pname")}
	result, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: "DUCKDB"})
	if err != nil {
		t.Fatal(err)
	}
	checkCross := func(want string) {
		t.Helper()
		compareResultBags(t, db, result.SqlRenderResult, want, 1)
	}
	empty := "VALUES (0,NULL,0,NULL)"
	checkCross(empty)
	exec(`INSERT INTO scott.emp VALUES (1,10,'SALESMAN',100),(2,10,'SALESMAN',100),(3,10,'CLERK',50),
		(4,20,'CLERK',999),(5,NULL,'SALESMAN',400),(6,NULL,'CLERK',777)`)
	checkCross(empty)
	exec(`INSERT INTO scott.pet VALUES ('A',3),('B',3),('C',NULL)`)
	checkCross("VALUES (6,2426,3,6)")

	q.Metrics = []query.MetricRef{{Name: "employees"}, {Name: "salary"}}
	q.Dimensions = []query.DimensionRef{{Name: "emp.job"}}
	q.Filters = query.Predicate{query.Leaf("colleague.job", query.FilterEQ, "SALESMAN")}
	filtered, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: q, Dialect: "DUCKDB"})
	if err != nil {
		t.Fatal(err)
	}
	// The two salespeople in department 10 each match both filter rows.
	// Their equal wages both contribute. NULL department keys never match.
	compareResultBags(t, db, filtered.SqlRenderResult, "VALUES ('SALESMAN',2,200),('CLERK',1,50)", 2)
	exec("DELETE FROM scott.emp")
	checkCross(empty)
}
