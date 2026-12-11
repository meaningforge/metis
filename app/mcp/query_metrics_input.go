package mcp

import (
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	service "github.com/meaningforge/metis/app/service/semantic"
)

// queryMetricsInputSchema exposes only semantic intent. Physical placement is
// intentionally absent because it is derived from the resolved project.
func queryMetricsInputSchema() *jsonschema.Schema {
	schema, err := jsonschema.For[service.AgentQueryMetricsRequest](&jsonschema.ForOptions{})
	if err != nil {
		panic(fmt.Sprintf("build query_metrics MCP input schema: %v", err))
	}
	attachPredicateSchema(schema)
	minGroups := 1
	schema.OneOf = []*jsonschema.Schema{
		{Required: []string{"output_metrics"}},
		{Required: []string{"metric_rows"}},
		{Required: []string{"group_by"}, Properties: map[string]*jsonschema.Schema{"group_by": {MinItems: &minGroups}},
			Not: &jsonschema.Schema{AnyOf: []*jsonschema.Schema{{Required: []string{"output_metrics"}}, {Required: []string{"metric_rows"}}}}},
	}
	return schema
}
