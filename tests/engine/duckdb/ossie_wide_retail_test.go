//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/app/tooling/compatibility"
	"github.com/meaningforge/metis/query"
	"go.yaml.in/yaml/v3"
)

func retailOssieModel(t *testing.T, read func(string) string) []byte {
	t.Helper()
	var model struct {
		Version       string           `yaml:"version"`
		Name          string           `yaml:"name"`
		Description   string           `yaml:"description"`
		Datasets      []map[string]any `yaml:"datasets"`
		Relationships []map[string]any `yaml:"relationships"`
		Metrics       []map[string]any `yaml:"metrics"`
	}
	if err := yaml.Unmarshal([]byte(read("retail/retail_model.ossie.yaml")), &model); err != nil {
		t.Fatal(err)
	}
	// The shared upstream model also declares intentionally invalid metrics
	// for negative cases. Keep the original A08 definition and all local measures.
	var metrics []map[string]any
	for _, metric := range model.Metrics {
		if metric["name"] == "revenue_per_customer" {
			metrics = append(metrics, metric)
		}
	}
	if len(metrics) != 1 {
		t.Fatal("missing upstream revenue_per_customer")
	}
	model.Metrics = metrics
	raw, err := yaml.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOssieWideRetailRatioAndEmptyInput(t *testing.T) {
	dir := ossieGitDir(t)
	read := func(path string) string {
		return pinnedOssieBlob(t, dir, ossieWideTableRevision, "wide_table/"+path)
	}
	raw := retailOssieModel(t, read)
	f := newOssieFixture(t, raw, read("retail/retail.sql"))
	for _, tc := range []struct{ file, request, want, upstreamRow string }{
		{"a08_model_metric_components", `{"metrics":[{"name":"revenue_per_customer"}]}`, `[[162.5]]`, "|               162.50 |"},
		{"a15_unconnected_filter_false", `{"metrics":[{"name":"orders__total_revenue"},{"name":"tickets__ticket_count"}],"filters":{"kind":"false"}}`, `[[null,0]]`, "|               |            0 |"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			var q query.SemanticQuery
			if err := json.Unmarshal([]byte(tc.request), &q); err != nil {
				t.Fatal(err)
			}
			q.Project, q.Model = "sales", "retail_model"
			result, sql := f.execute(t, q)
			got, err := json.Marshal(result.Rows)
			if err != nil {
				t.Fatal(err)
			}
			_, table, ok := strings.Cut(read(tc.file+".ost"), "} : string\n")
			if !ok || !strings.Contains(table, "\n"+tc.upstreamRow+"\n") {
				t.Fatal("upstream expected result changed")
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
			if tc.file == "a15_unconnected_filter_false" && strings.Count(sql, "WHERE FALSE") != 2 {
				t.Fatalf("both independent inputs must apply FALSE before aggregation:\n%s", sql)
			}
		})
	}
	t.Run("ratio_components", func(t *testing.T) {
		q := query.SemanticQuery{Project: "sales", Model: "retail_model", Metrics: []query.MetricRef{{Name: "orders__total_revenue"}, {Name: "customers__customer_count"}, {Name: "revenue_per_customer"}}}
		f.check(t, q, `SELECT (SELECT SUM(amount) FROM retail.orders), (SELECT COUNT(*) FROM retail.customers), 162.5`, 1)
	})
}

func TestOssieWideRetailDimensions(t *testing.T) {
	dir := ossieGitDir(t)
	read := func(path string) string { return pinnedOssieBlob(t, dir, ossieWideTableRevision, "wide_table/"+path) }
	f := newOssieFixture(t, retailOssieModel(t, read), read("retail/retail.sql"))
	ddl, err := compatibility.DuckDBRelations(retailOssieModel(t, read))
	if err != nil {
		t.Fatal(err)
	}
	// The reference runs the original relational lowering against its own
	// model views. The QueryMetrics database only contains the upstream tables.
	ref, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	ref.SetMaxOpenConns(1)
	if _, err = ref.Exec(read("retail/retail.sql")); err != nil {
		t.Fatal(err)
	}
	if _, err = ref.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		dimensions []string
		filters    query.Predicate
		ordered    bool
		count      int
	}{
		{"a07_dimension_only", []string{"customers.region"}, nil, false, 3},
		{"a12_anchor_from_dimensions", []string{"orders.order_id", "customers.region"}, query.Predicate{query.Leaf("orders.amount", query.FilterGT, "100")}, true, 2},
		{"a12_anchor_from_dimensions", []string{"customers.region", "orders.order_id"}, query.Predicate{query.Leaf("orders.amount", query.FilterGT, "100")}, false, 2},
	} {
		t.Run(tc.name+"/"+tc.dimensions[0], func(t *testing.T) {
			req := service.AgentQueryMetricsRequest{ProjectID: "sales", Filters: tc.filters}
			for _, dim := range tc.dimensions {
				req.GroupBy = append(req.GroupBy, service.AgentGroupByParam{Name: "dimension:retail_model." + dim, Type: service.AgentGroupByDimension})
			}
			agent := service.NewAgentSemanticService(f.runtime.Discovery)
			request, err := agent.BuildQueryMetricsRequestContext(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			result, stmt := f.execute(t, request.Query)
			reference := upstreamExpansion(t, read(tc.name+".ost"))
			cols := []string{"region"}
			if tc.count == 2 {
				cols = []string{"order_id", "region"}
				if !tc.ordered {
					cols[0], cols[1] = cols[1], cols[0]
				}
				if !strings.Contains(stmt, `FROM "retail"."orders" AS "orders"`) || !strings.Contains(stmt, `LEFT JOIN "retail"."customers"`) || !strings.Contains(stmt, `WHERE "orders"."amount" > ?`) || !strings.Contains(stmt, "GROUP BY") {
					t.Fatalf("expected order anchor, a left lookup and a row filter before grouping:\n%s", stmt)
				}
			}
			rows, err := ref.Query("SELECT " + strings.Join(cols, ",") + " FROM (" + reference + ") upstream")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var want, got []string
			for rows.Next() {
				values := make([]any, len(cols))
				dest := make([]any, len(cols))
				for i := range dest {
					dest[i] = &values[i]
				}
				if err := rows.Scan(dest...); err != nil {
					t.Fatal(err)
				}
				want = append(want, wideRowKey(t, values))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			for _, row := range result.Rows {
				got = append(got, wideRowKey(t, row))
			}
			slices.Sort(want)
			slices.Sort(got)
			if len(got) != tc.count || !slices.Equal(got, want) {
				t.Fatalf("got %v, upstream %v", got, want)
			}
		})
	}
}
