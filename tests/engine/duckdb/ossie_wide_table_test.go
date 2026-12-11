//go:build duckdb

package duckdb_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/meaningforge/metis/app/auth"
	"github.com/meaningforge/metis/app/service/policy"
	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/query"
)

const ossieWideTableRevision = "f13900ad3edd6f141eb9030dabd16609236c74db"

func TestOssieWideTableStores(t *testing.T) {
	dir := ossieGitDir(t)
	read := func(path string) string {
		return pinnedOssieBlob(t, dir, ossieWideTableRevision, "wide_table/"+path)
	}
	seed := read("stores/stores.sql")
	fixtures := map[string]ossieQueryFixture{}
	for _, name := range []string{"stores_model", "stores_ambiguous_model"} {
		fixtures[name] = newOssieFixture(t, []byte(read("stores/"+name+".ossie.yaml")), seed)
	}
	for _, file := range []string{
		"a16_shared_dimensions_stores", "a17_unmatched_home_null_group",
		"a18_anchor_with_metric", "a19_sales_by_year", "a20_filter_on_sale_year",
		"a21_single_path_on_ambiguous_model", "a23_unmatched_non_null_key",
	} {
		t.Run(file, func(t *testing.T) {
			script := read(file + ".ost")
			_, call, ok := strings.Cut(script, `executeLower("`)
			if !ok {
				t.Fatal("missing executeLower")
			}
			model, call, ok := strings.Cut(call, `", `)
			if !ok {
				t.Fatal("missing model")
			}
			input, _, ok := strings.Cut(call, ");")
			if !ok {
				t.Fatal("missing query")
			}
			var request struct {
				Dimensions, Metrics []string
				Filters             []string
			}
			decoder := json.NewDecoder(strings.NewReader(input))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&request); err != nil {
				t.Fatal(err)
			}
			q := query.SemanticQuery{PreserveMetricRows: true, Project: "sales", Model: model}
			for _, dim := range request.Dimensions {
				q.Dimensions = append(q.Dimensions, query.DimensionRef{Name: dim})
			}
			for _, metric := range request.Metrics {
				q.Metrics = append(q.Metrics, query.MetricRef{Name: strings.Replace(metric, ".", "__", 1)})
			}
			for _, filter := range request.Filters {
				field, value, ok := strings.Cut(filter, " = ")
				if !ok {
					t.Fatalf("unsupported reference filter %q", filter)
				}
				q.Filters = append(q.Filters, query.Leaf(field, query.FilterEQ, value))
			}
			result, _ := fixtures[model].execute(t, q)
			_, table, ok := strings.Cut(script, "|_} : string\n")
			if !ok {
				t.Fatal("missing expected result")
			}
			header := true
			var expected, actual []string
			for _, line := range strings.Split(table, "\n") {
				if !strings.HasPrefix(line, "|") {
					continue
				}
				cells := strings.Split(strings.Trim(line, "|"), "|")
				if len(cells) != len(result.Schema.Columns) {
					t.Fatalf("upstream row width %d, schema width %d", len(cells), len(result.Schema.Columns))
				}
				values := make([]any, len(cells))
				for i, cell := range cells {
					cell = strings.TrimSpace(cell)
					if header {
						name := result.Schema.Columns[i].Name
						if name != cell && !strings.HasSuffix(name, "."+cell) && !strings.HasSuffix(name, "__"+cell) {
							t.Fatalf("column %d: got %s, upstream %s", i, name, cell)
						}
					} else if cell == `""` {
						values[i] = ""
					} else if cell != "" {
						values[i] = cell
					}
				}
				if header {
					header = false
					continue
				}
				expected = append(expected, wideRowKey(t, values))
			}
			if header {
				t.Fatal("missing upstream result header")
			}
			for _, row := range result.Rows {
				values := make([]any, len(row))
				for i, v := range row {
					if v != nil {
						values[i] = fmt.Sprint(v)
					}
				}
				actual = append(actual, wideRowKey(t, values))
			}
			slices.Sort(actual)
			slices.Sort(expected)
			if !slices.Equal(actual, expected) {
				t.Fatalf("rows=%v, upstream=%v", actual, expected)
			}
		})
	}
	t.Run("restricted_customer_population", func(t *testing.T) {
		f := fixtures["stores_model"]
		f.runtime.Compile.WithDataAccessPolicy(eastCustomerPolicy{})
		ctx := auth.WithPrincipal(context.Background(), &auth.Principal{TenantID: "tenant", SubjectID: "subject", APIKeyID: "key", Scopes: []string{auth.ScopeAll}})
		agent := service.NewAgentSemanticService(f.runtime.Discovery)
		request, err := agent.BuildQueryMetricsRequestContext(ctx, service.AgentQueryMetricsRequest{ProjectID: "sales", PreserveMetricRows: true, OutputMetrics: []string{"metric:stores_model.store_sales__total_sales"}, GroupBy: []service.AgentGroupByParam{{Name: "dimension:stores_model.customers.region", Type: service.AgentGroupByDimension}}})
		if err != nil {
			t.Fatal(err)
		}
		if !request.Query.PreserveMetricRows {
			t.Fatal("agent lost the requested metric population")
		}
		r, err := f.runtime.QueryMetrics.QueryMetrics(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Rows) != 1 || wideRowKey(t, r.Rows[0]) != `["EAST",150]` {
			t.Fatalf("restricted sales = %v", r.Rows)
		}
	})
}

func wideRowKey(t *testing.T, row []any) string {
	t.Helper()
	key, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return string(key)
}

type eastCustomerPolicy struct{}

func (eastCustomerPolicy) Evaluate(_ context.Context, r policy.Request) (policy.Decision, error) {
	out := policy.Decision{Effect: policy.Constrained}
	for _, s := range r.Sources {
		constraint := policy.SourceConstraint{Dataset: s.Dataset}
		if s.Dataset.Dataset == "customers" {
			constraint.RowPredicates = []policy.Predicate{{Field: policy.FieldRef{Dataset: s.Dataset, Field: "region"}, Operator: query.FilterEQ, Values: []any{"EAST"}}}
		}
		out.Sources = append(out.Sources, constraint)
	}
	return out, nil
}
