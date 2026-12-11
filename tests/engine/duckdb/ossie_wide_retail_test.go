//go:build duckdb

package duckdb_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/meaningforge/metis/query"
	"go.yaml.in/yaml/v3"
)

func TestOssieWideRetailRatioAndEmptyInput(t *testing.T) {
	dir := ossieGitDir(t)
	read := func(path string) string {
		return pinnedOssieBlob(t, dir, ossieWideTableRevision, "wide_table/"+path)
	}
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
