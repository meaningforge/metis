//go:build duckdb

package duckdb_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	native "github.com/duckdb/duckdb-go/v2"
	"github.com/meaningforge/metis/app/bootstrap"
	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/app/tooling/compatibility"
	"github.com/meaningforge/metis/execution/backend"
	duckdbbackend "github.com/meaningforge/metis/execution/backend/duckdb"
	"github.com/meaningforge/metis/query"
	rendersql "github.com/meaningforge/metis/renderer/sql"
	"github.com/meaningforge/metis/serrors"
)

func TestScopedAggregateOneToMany(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "sales.duckdb")
	conn, err := native.NewConnector(dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	_, err = db.Exec(`
	CREATE TABLE orders(shop VARCHAR, order_id INTEGER, amount INTEGER, PRIMARY KEY(shop, order_id));
	INSERT INTO orders VALUES ('A',1,100),('B',1,100),('A',2,NULL),('A',3,30),('A',4,100);
	CREATE TABLE items(shop VARCHAR, order_id INTEGER, category VARCHAR);
	INSERT INTO items VALUES ('A',1,'book'),('A',1,'book'),('A',1,'toy'),('B',1,'book'),('A',4,'book'),
		('A',2,'toy'),('A',2,'toy'),('A',2,NULL),('A',2,NULL),('A',9,'orphan');`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../../app/tooling/compatibility/testdata/scoped_join.json")
	if err != nil {
		t.Fatal(err)
	}
	runtime := scopedRuntime(t, raw, dbPath)
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		group   bool
		filters query.Predicate
		want    [][]any
	}{
		{"by_category", true, nil, [][]any{{"book", json.Number("300"), json.Number("3")}, {"toy", json.Number("100"), json.Number("1")}, {nil, nil, json.Number("0")}}},
		{"filtered", false, query.Predicate{query.Leaf("category", query.FilterIN, []string{"toy", "book"})}, [][]any{{json.Number("300"), json.Number("3")}}},
		{"empty", false, query.Predicate{query.Leaf("category", query.FilterEQ, "missing")}, [][]any{{nil, json.Number("0")}}},
		{"all_orders", false, nil, [][]any{{json.Number("330"), json.Number("4")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := query.SemanticQuery{Project: "sales", Model: "sales", Metrics: []query.MetricRef{{Name: "total"}, {Name: "priced_count"}}, Filters: tc.filters}
			if tc.group {
				q.Dimensions = []query.DimensionRef{{Name: "category"}}
				q.OrderBy = []query.OrderBy{{Field: "category", Direction: query.SortAsc}}
			}
			result, err := runtime.QueryMetrics.QueryMetrics(ctx, service.QueryMetricsRequest{Query: q})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(result.Rows, tc.want) {
				t.Fatalf("rows = %#v, want %#v", result.Rows, tc.want)
			}
		})
	}
	q := query.SemanticQuery{Project: "sales", Model: "sales", Metrics: []query.MetricRef{{Name: "total"}}, Dimensions: []query.DimensionRef{{Name: "category"}}}
	for _, dialect := range []rendersql.SQLDialect{"DUCKDB", "CLICKHOUSE", "DORIS"} {
		if _, err := runtime.Compile.Compile(ctx, service.CompileRequest{Query: q, Dialect: dialect}); err != nil {
			t.Fatalf("%s compile: %v", dialect, err)
		}
	}
	t.Run("both_sides", func(t *testing.T) {
		q := query.SemanticQuery{Project: "sales", Model: "sales", Metrics: []query.MetricRef{{Name: "total"}, {Name: "priced_count"}, {Name: "item_count"}}}
		three := json.Number("3")
		zero := json.Number("0")
		for _, tc := range []struct {
			name    string
			group   bool
			filters query.Predicate
			want    [][]any
		}{
			{"category", true, nil, [][]any{
				{"book", json.Number("300"), three, json.Number("4")},
				{"orphan", nil, zero, json.Number("1")},
				{"toy", json.Number("100"), json.Number("1"), three},
				{nil, nil, zero, json.Number("2")},
			}},
			{"total", false, nil, [][]any{{json.Number("330"), json.Number("4"), json.Number("10")}}},
			{"overlapping_or_branches", false, query.Predicate{query.Logical(query.PredicateOr,
				query.Leaf("category", query.FilterEQ, "book"),
				query.Logical(query.PredicateNot, query.Leaf("category", query.FilterEQ, "orphan")))},
				[][]any{{json.Number("300"), three, json.Number("7")}}},
			{"not_or_excludes_null", true, query.Predicate{query.Logical(query.PredicateNot, query.Logical(query.PredicateOr,
				query.Leaf("category", query.FilterEQ, "book"), query.Leaf("category", query.FilterEQ, "toy")))},
				[][]any{{"orphan", nil, zero, json.Number("1")}}},
			{"filtered_total", false, query.Predicate{query.Leaf("category", query.FilterEQ, "book")}, [][]any{{json.Number("300"), three, json.Number("4")}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				request := q
				request.Filters = tc.filters
				if tc.group {
					request.Dimensions = []query.DimensionRef{{Name: "category"}}
					request.OrderBy = []query.OrderBy{{Field: "category", Direction: query.SortAsc}}
				}
				for _, dialect := range []rendersql.SQLDialect{"CLICKHOUSE", "DORIS"} {
					if _, err := runtime.Compile.Compile(ctx, service.CompileRequest{Query: request, Dialect: dialect}); err != nil {
						t.Fatalf("%s compile: %v", dialect, err)
					}
				}
				result, err := runtime.QueryMetrics.QueryMetrics(ctx, service.QueryMetricsRequest{Query: request})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(result.Rows, tc.want) {
					t.Fatalf("rows = %#v, want %#v", result.Rows, tc.want)
				}
			})
		}
	})
	t.Run("metric_filters_after_aggregation", func(t *testing.T) {
		one := 1
		for _, tc := range []struct {
			name    string
			metric  string
			filters query.Predicate
			order   []query.OrderBy
			limit   *int
			want    [][]any
		}{
			{"hidden_same_home", "total", query.Predicate{query.Leaf("priced_count", query.FilterBetween, []string{"2", "3"})}, nil, nil,
				[][]any{{"book", json.Number("300")}}},
			{"missing_home_count_is_zero", "item_count", query.Predicate{query.Leaf("priced_count", query.FilterLTE, "0")}, []query.OrderBy{{Field: "category", Direction: query.SortAsc}}, nil,
				[][]any{{"orphan", json.Number("1")}, {nil, json.Number("2")}}},
			{"missing_home_sum_is_null_before_limit", "item_count", query.Predicate{query.Leaf("total", query.FilterGTE, "0")}, []query.OrderBy{{Field: "item_count", Direction: query.SortAsc}}, &one,
				[][]any{{"toy", json.Number("3")}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				request := query.SemanticQuery{Project: "sales", Model: "sales", Metrics: []query.MetricRef{{Name: tc.metric}},
					Dimensions: []query.DimensionRef{{Name: "category"}}, Filters: tc.filters, OrderBy: tc.order, Limit: tc.limit}
				result, err := runtime.QueryMetrics.QueryMetrics(ctx, service.QueryMetricsRequest{Query: request})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(result.Rows, tc.want) {
					t.Fatalf("rows = %#v, want %#v", result.Rows, tc.want)
				}
			})
		}
	})
	t.Run("unscoped_hidden_metric", func(t *testing.T) {
		// The order total is a plain model aggregate, while item_count still has a home.
		model := bytes.Replace(raw, []byte("AGG(orders.revenue)"), []byte("SUM(orders.amount)"), 1)
		rt := scopedRuntime(t, model, dbPath)
		request := query.SemanticQuery{Project: "sales", Model: "sales", Metrics: []query.MetricRef{{Name: "item_count"}},
			Filters: query.Predicate{query.Logical(query.PredicateNot, query.Leaf("category", query.FilterEQ, "toy")), query.Leaf("total", query.FilterGT, "0")}}
		_, err := rt.Compile.Compile(ctx, service.CompileRequest{Query: request, Dialect: "DUCKDB"})
		var apiErr *serrors.Error
		if !errors.As(err, &apiErr) || apiErr.Code != serrors.ErrInvalidQuery {
			t.Fatalf("expected unsupported multi-home filter, got %v", err)
		}
	})

	t.Run("count_star_includes_null_amount", func(t *testing.T) {
		model := bytes.Replace(raw, []byte("COUNT(amount)"), []byte("COUNT(*)"), 1)
		rt := scopedRuntime(t, model, dbPath)
		request := query.SemanticQuery{Project: "sales", Model: "sales", Metrics: []query.MetricRef{{Name: "priced_count"}, {Name: "item_count"}}, Filters: query.Predicate{query.Leaf("category", query.FilterEQ, "toy")}}
		result, err := rt.QueryMetrics.QueryMetrics(ctx, service.QueryMetricsRequest{Query: request})
		if err != nil {
			t.Fatal(err)
		}
		if want := [][]any{{json.Number("2"), json.Number("3")}}; !reflect.DeepEqual(result.Rows, want) {
			t.Fatalf("got %#v, want %#v", result.Rows, want)
		}
	})
	t.Run("missing_home_primary_key", func(t *testing.T) {
		noKey := bytes.Replace(raw, []byte(`"primary_key": ["shop", "order_id"]`), []byte(`"unique_keys": [["shop", "order_id"]]`), 1)
		other := scopedRuntime(t, noKey, dbPath)
		_, err := other.Compile.Compile(ctx, service.CompileRequest{Query: q, Dialect: "DUCKDB"})
		var apiErr *serrors.Error
		if !errors.As(err, &apiErr) || apiErr.Code != serrors.ErrUnsupportedRelationshipFanout {
			t.Fatalf("expected fanout rejection, got %v", err)
		}
	})

}

func scopedRuntime(t *testing.T, raw []byte, dbPath string) *bootstrap.Runtime {
	t.Helper()
	return scopedRuntimeWithBackend(t, raw, dbPath, duckdbbackend.New())
}
func scopedRuntimeWithBackend(t *testing.T, raw []byte, dbPath string, binding backend.Backend) *bootstrap.Runtime {
	t.Helper()
	root := t.TempDir()
	model, err := compatibility.MigrateSimple(raw)
	if err != nil {
		t.Fatal(err)
	}
	writeRuntimeFile(t, filepath.Join(root, "model.json"), model)
	writeRuntimeFile(t, filepath.Join(root, "project.yaml"), []byte("semantic_sources:\n  model:\n    path: ./model.json\n"))
	writeRuntimeFile(t, filepath.Join(root, "datasources.yaml"), []byte(fmt.Sprintf("warehouse:\n  type: duckdb\n  config:\n    path: %q\n  policy:\n    query_timeout: 30s\n    max_rows: 1000\n    max_bytes: 8388608\n    max_concurrency: 1\n", dbPath)))
	writeRuntimeFile(t, filepath.Join(root, "metis.yaml"), []byte("version: 1\nprojects:\n  sales:\n    path: ./project.yaml\n    data_source: warehouse\ndata_sources:\n  path: ./datasources.yaml\n"))
	backends, err := backend.NewBackendRegistry(binding)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := bootstrap.LoadRuntime(filepath.Join(root, "metis.yaml"), bootstrap.WithBackendRegistry(backends), bootstrap.WithLocalAllAccessProjectAuthorization())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Cleanup(func() { _ = runtime.Execution.Close(ctx) })
	return runtime
}
