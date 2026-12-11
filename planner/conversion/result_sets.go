package conversion

import (
	"fmt"

	"github.com/meaningforge/metis/planner/semanticplan"
	"github.com/meaningforge/metis/sqlplan"
)

func combineResultBranches(plan *semanticplan.SemanticPlan, branches []*sqlplan.Plan) (*sqlplan.Plan, error) {
	layout := plan.ResultSet
	metricRows := len(layout.Rows) > 0
	if (metricRows && len(branches) != len(layout.Rows)) || (!metricRows && len(branches) != 2) {
		return nil, fmt.Errorf("result branch count does not match output contract")
	}
	schema, err := BuildOutputSchema(plan)
	if err != nil {
		return nil, err
	}
	combined := &sqlplan.Plan{Root: "result"}
	output := sqlplan.QueryBlock{ID: combined.Root, From: sqlplan.RelationRef{Alias: "combined"}, Limit: layout.Limit}
	for _, c := range schema.Columns {
		output.Projections = append(output.Projections, sqlplan.Projection{Expr: sqlplan.ColumnRef{Table: "combined", Name: c.Name}, Alias: c.Name})
	}
	for _, o := range layout.OrderBy {
		output.OrderBy = append(output.OrderBy, sqlplan.Order{Expr: sqlplan.ColumnRef{Table: "combined", Name: o.Field}, Direction: o.Direction})
	}
	for i, branch := range branches {
		name := fmt.Sprintf("result_%d", i)
		root := namespaceBlocks(branch, sqlplan.QueryBlockID(name+"/"))
		combined.Blocks = append(combined.Blocks, branch.Blocks...)
		arm := sqlplan.QueryBlock{ID: sqlplan.QueryBlockID(name), Inputs: []sqlplan.QueryInput{{Alias: "data", Block: root, Mode: sqlplan.QueryInputDerivedTable}}, From: sqlplan.RelationRef{Input: &sqlplan.InputRef{Alias: "data"}, Alias: "data"}}
		if metricRows {
			row := layout.Rows[i]
			column := sqlplan.ColumnRef{Table: "data", Name: row.Metric}
			var amount sqlplan.Expr = sqlplan.CastExpr{Expr: column, Type: sqlplan.CastDouble}
			if row.AverageOver != "" {
				amount = sqlplan.FloatAverageExpr{Column: column}
			}
			arm.Projections = []sqlplan.Projection{{BoundLabel: row.Label, Alias: "metric"}, {Expr: amount, Alias: "amount"}}
		} else {
			for _, p := range plan.Projections {
				var expr sqlplan.Expr = sqlplan.ColumnRef{Table: "data", Name: p.Name}
				if i == 1 && p.Kind == semanticplan.ProjectionDimension {
					expr = sqlLiteral("NULL")
				}
				arm.Projections = append(arm.Projections, sqlplan.Projection{Expr: expr, Alias: p.Name})
			}
		}
		combined.Blocks = append(combined.Blocks, arm)
		output.Inputs = append(output.Inputs, sqlplan.QueryInput{Alias: name, Block: arm.ID, Mode: sqlplan.QueryInputDerivedTable})
		output.From.UnionAll = append(output.From.UnionAll, sqlplan.InputRef{Alias: name})
	}
	combined.Blocks = append(combined.Blocks, output)
	return combined, nil
}
