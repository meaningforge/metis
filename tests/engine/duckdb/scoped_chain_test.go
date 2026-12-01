//go:build duckdb

package duckdb_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	native "github.com/duckdb/duckdb-go/v2"
	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/query"
	rendersql "github.com/meaningforge/metis/renderer/sql"
	"github.com/meaningforge/metis/serrors"
)

func TestScopedAggregateAcrossTwoFanouts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chain.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	_, err = db.Exec(`
CREATE TABLE orders(shop VARCHAR, order_id INTEGER, amount INTEGER, PRIMARY KEY(shop,order_id));
INSERT INTO orders VALUES ('A',1,100),('B',1,100),('A',2,100),('A',3,55),('A',4,NULL);
CREATE TABLE items(shop VARCHAR, order_id INTEGER, line INTEGER, units INTEGER, PRIMARY KEY(shop,order_id,line));
INSERT INTO items VALUES ('A',1,1,2),('A',1,2,2),('B',1,1,2),('A',2,1,2),('A',4,1,NULL),('A',1,3,7),('Z',9,1,8);
CREATE TABLE shipments(shipment_id INTEGER PRIMARY KEY, shop VARCHAR, order_id INTEGER, line INTEGER, band VARCHAR, weight INTEGER);
INSERT INTO shipments VALUES (1,'A',1,1,'red',1),(2,'A',1,1,'red',1),(3,'A',1,2,'red',1),(4,'A',1,2,'blue',4),
(5,'B',1,1,'red',1),(6,'A',2,1,'red',1),(7,'A',2,1,NULL,2),(8,'A',4,1,NULL,2),
(9,'Z',9,1,'isolated',3),(10,'X',0,9,'isolated',3),(11,'Y',9,9,'solo',5);`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/scoped_chain.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	ctx := context.Background()
	all := []query.MetricRef{{Name: "revenue"}, {Name: "order_count"}, {Name: "units"}, {Name: "item_count"}, {Name: "shipped_weight"}, {Name: "shipment_count"}}
	for _, tc := range []struct {
		name    string
		metrics []query.MetricRef
		group   bool
		filters query.Predicate
		want    string
	}{
		{"grouped", all, true, nil, `[["blue",100,1,2,1,4,1],["isolated",null,0,8,1,6,2],["red",300,3,8,4,5,5],["solo",null,0,null,0,5,1],[null,100,2,2,2,4,2]]`},
		{"only_order_home", all[:2], true, nil, `[["blue",100,1],["red",300,3],[null,100,2]]`},
		{"matching_either_band", all, false, query.Predicate{query.Leaf("band", query.FilterIN, []string{"red", "blue"})}, `[[300,3,8,4,9,6]]`},
		{"empty", all, false, query.Predicate{query.Leaf("band", query.FilterEQ, "green")}, `[[null,0,null,0,null,0]]`},
		{"all_home_rows", all, false, nil, `[[355,5,23,7,24,11]]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := query.SemanticQuery{Project: "sales", Model: "fulfillment", Metrics: tc.metrics, Filters: tc.filters}
			if tc.group {
				q.Dimensions = []query.DimensionRef{{Name: "band"}}
				q.OrderBy = []query.OrderBy{{Field: "band", Direction: query.SortAsc}}
			}
			for _, dialect := range []rendersql.SQLDialect{"CLICKHOUSE", "DORIS"} {
				if _, err := rt.Compile.Compile(ctx, service.CompileRequest{Query: q, Dialect: dialect}); err != nil {
					t.Fatal(err)
				}
			}
			result, err := rt.QueryMetrics.QueryMetrics(ctx, service.QueryMetricsRequest{Query: q})
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(result.Rows)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
	// A unique intermediate join target suffices to traverse it. To deduplicate
	// the intermediate table's own measure it must also declare its home identity.
	noItemKey := bytes.Replace(raw, []byte("primary_key: [shop, order_id, line]"), []byte("unique_keys: [[shop, order_id, line]]"), 1)
	withoutKey := scopedRuntime(t, noItemKey, path)
	parent := query.SemanticQuery{Project: "sales", Model: "fulfillment", Metrics: []query.MetricRef{{Name: "revenue"}}, Filters: query.Predicate{query.Leaf("band", query.FilterEQ, "red")}}
	result, err := withoutKey.QueryMetrics.QueryMetrics(ctx, service.QueryMetricsRequest{Query: parent})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rows) != 1 || len(result.Rows[0]) != 1 || result.Rows[0][0] != json.Number("300") {
		t.Fatalf("parent revenue across intermediate unique key: %v", result.Rows)
	}
	for _, name := range []string{"plain_revenue", "units"} {
		q := query.SemanticQuery{Project: "sales", Model: "fulfillment", Metrics: []query.MetricRef{{Name: name}}, Dimensions: []query.DimensionRef{{Name: "band"}}}
		_, err := withoutKey.Compile.Compile(ctx, service.CompileRequest{Query: q, Dialect: "DUCKDB"})
		var e *serrors.Error
		if !errors.As(err, &e) || e.Code != serrors.ErrUnsupportedRelationshipFanout {
			t.Fatalf("%s: expected fanout refusal, got %v", name, err)
		}
	}
}
