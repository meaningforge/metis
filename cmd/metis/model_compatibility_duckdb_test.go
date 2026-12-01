//go:build duckdb

package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
	"github.com/meaningforge/metis/app/tooling/compatibility"
	"github.com/meaningforge/metis/ossie"
)

func TestMigratedDBTRevenueByRegion(t *testing.T) {
	dir := "../../tests/conformance/upstream/dbt"
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	out, err := compatibility.MigrateDBT(read("evidence/basic/osi_document.json"), read("evidence/acceptance.json"), read("basic-review.json"), "basic")
	if err != nil {
		t.Fatal(err)
	}
	portable, err := compatibility.MigrateSimple(out)
	if err != nil {
		t.Fatal(err)
	}
	runtimeModel, err := compatibility.MigrateSimple(portable)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ossie.NewLoader().Load(runtimeModel)
	if err != nil {
		t.Fatal(err)
	}
	req := QueryRequest{Metrics: []string{"revenue"}, Dimensions: []Dimension{NewDimension("region")}}
	compiled, err := Compile(context.Background(), doc, "DUCKDB", req, false)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("duckdb", filepath.Join(t.TempDir(), "demo.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"orders", "customers"} {
		if _, err = db.Exec("CREATE TABLE " + table + " AS " + string(read("project/models/"+table+".sql"))); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Query("SELECT region, CAST(revenue AS VARCHAR) FROM (" + compiled.SQL + ") ORDER BY region")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, expected := range [][2]string{{"APAC", "120.000000000000000000"}, {"EMEA", "80.000000000000000000"}} {
		var region, amount string
		if !rows.Next() {
			t.Fatalf("missing %s: %v", expected[0], rows.Err())
		}
		if err := rows.Scan(&region, &amount); err != nil {
			t.Fatal(err)
		}
		if region != expected[0] || amount != expected[1] {
			t.Fatalf("got %s %s, want %v", region, amount, expected)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected result rows", rows.Err())
	}
}

func TestScopedAGGUsesGroupingAndNullSemantics(t *testing.T) {
	raw, err := os.ReadFile("../../app/tooling/compatibility/testdata/scoped.json")
	if err != nil {
		t.Fatal(err)
	}
	model, err := compatibility.MigrateSimple(raw)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ossie.NewLoader().Load(model)
	if err != nil {
		t.Fatal(err)
	}
	req := QueryRequest{Metrics: []string{"total", "count_priced"}, Dimensions: []Dimension{NewDimension("region")}}
	for _, dialect := range []string{"CLICKHOUSE", "DORIS"} {
		if _, err := Compile(context.Background(), doc, dialect, req, false); err != nil {
			t.Fatalf("%s: %v", dialect, err)
		}
	}
	c, err := Compile(context.Background(), doc, "DUCKDB", req, false)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE orders(region VARCHAR, amount INTEGER); INSERT INTO orders VALUES ('A',10),('A',10),('A',NULL),('B',NULL)"); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT region, total, count_priced FROM (" + c.SQL + ") ORDER BY region")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, want := range []struct {
		region string
		sum    sql.NullInt64
		count  int
	}{{"A", sql.NullInt64{Int64: 20, Valid: true}, 2}, {"B", sql.NullInt64{}, 0}} {
		var region string
		var sum sql.NullInt64
		var count int
		if !rows.Next() {
			t.Fatalf("missing group %s: %v", want.region, rows.Err())
		}
		if err := rows.Scan(&region, &sum, &count); err != nil {
			t.Fatal(err)
		}
		if region != want.region || sum != want.sum || count != want.count {
			t.Fatalf("got %s %v %d, want %+v", region, sum, count, want)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected rows", rows.Err())
	}
}
