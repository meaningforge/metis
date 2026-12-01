package conversion

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/meaningforge/metis/planner/semanticplan"
	"github.com/meaningforge/metis/serrors"
	"github.com/meaningforge/metis/sqlplan"
)

func scopedAdmission(node semanticplan.SemanticPlanNode) *semanticplan.FanoutAdmissionEvidence {
	source, ok := semanticplan.NodeSourceState(node)
	if ok && len(source.PopulationPreservationEvidence) == 1 {
		a := source.PopulationPreservationEvidence[0].Admission
		if a != nil && len(a.HomeKey) > 0 {
			return a
		}
	}
	return nil
}

// The inner block applies relation policies, joins and filters at joined-row
// grain. Its GROUP BY retains exactly one contribution per home key and actual
// output group, including a home row in each distinct group it belongs to.
func scopedAggregateSQLPlan(plan *semanticplan.SemanticPlan, dialect string) (*sqlplan.Plan, error) {
	unsupported := &serrors.Error{Code: serrors.ErrUnsupportedRelationshipFanout, Message: "cross-table scoped aggregates require a common home dataset, filtered scan and grouping"}
	if semanticplan.RequiresComposedPlan(plan) {
		return nil, unsupported
	}
	shape, err := singleScanShape(plan)
	if err != nil {
		return nil, err
	}
	first := scopedAdmission(plan.Nodes[0])
	if first == nil {
		return nil, unsupported
	}
	shape.Projections = nil
	shape.Sorts = nil
	shape.Limit = nil
	rows, err := buildSQLPlanBlockFromQueryShape(shape, dialect)
	if err != nil {
		return nil, err
	}
	const alias = "home_rows"
	rows.ID = alias
	outer := sqlplan.QueryBlock{
		ID:     "root",
		From:   sqlplan.RelationRef{Input: &sqlplan.InputRef{Alias: alias}, Alias: alias},
		Inputs: []sqlplan.QueryInput{{Alias: alias, Block: rows.ID, Mode: sqlplan.QueryInputDerivedTable}},
		Limit:  plan.Output.Limit,
	}
	outputs := map[string]sqlplan.Expr{}
	for i, group := range shape.Groups {
		name := fmt.Sprintf("g%d", i)
		rows.Projections = append(rows.Projections, sqlplan.Projection{Expr: rows.GroupBy[i], Alias: name})
		col := sqlplan.ColumnRef{Table: alias, Name: name}
		outputs[group.Name] = col
		outer.GroupBy = append(outer.GroupBy, col)
	}
	for _, key := range first.HomeKey {
		rows.GroupBy = append(rows.GroupBy, sqlplan.ColumnRef{Table: shape.Root.Name, Name: key})
	}
	for i, node := range plan.Nodes {
		a := scopedAdmission(node)
		source, ok := semanticplan.NodeSourceState(node)
		if !ok || node.Kind() != semanticplan.SemanticPlanNodeSourceAggregate || a == nil || !slices.Equal(a.HomeKey, first.HomeKey) || !reflect.DeepEqual(source.Joins, shape.Joins) {
			return nil, unsupported
		}
		input := sqlplan.ColumnRef{Table: shape.Root.Name, Name: a.InputColumn}
		name := fmt.Sprintf("v%d", i)
		rows.GroupBy = append(rows.GroupBy, input)
		rows.Projections = append(rows.Projections, sqlplan.Projection{Expr: input, Alias: name})
		outputs[node.NodeBase().ID] = sqlplan.FunctionCallExpr{Name: a.Aggregation, Args: []sqlplan.Expr{sqlplan.ColumnRef{Table: alias, Name: name}}}
	}
	for _, p := range plan.Output.Projections {
		expr, ok := outputs[p.Name]
		if !ok {
			return nil, unsupported
		}
		outer.Projections = append(outer.Projections, sqlplan.Projection{Expr: expr, Alias: p.Name})
	}
	for _, s := range plan.Output.OrderBy {
		expr, ok := outputs[s.Name]
		if !ok {
			return nil, unsupported
		}
		outer.OrderBy = append(outer.OrderBy, sqlplan.Order{Expr: expr, Direction: s.Direction})
	}
	return &sqlplan.Plan{Root: outer.ID, Blocks: []sqlplan.QueryBlock{rows, outer}}, nil
}
