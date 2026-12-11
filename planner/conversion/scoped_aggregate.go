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
	if ok {
		return source.ScopedFanoutAdmission()
	}
	return nil
}

// The inner block applies relation policies, joins and filters at joined-row
// grain. Its GROUP BY retains exactly one contribution per home key and actual
// output group, including a home row in each distinct group it belongs to.
func scopedAggregateSQLPlan(plan *semanticplan.SemanticPlan, dialect string) (*sqlplan.Plan, error) {
	// A metric filter needs completed aggregate values even for a single home.
	if needsScopedAlignment(plan.Nodes) || len(plan.Output.Predicates) > 0 {
		return scopedHomeOutputSQLPlan(plan, dialect)
	}
	if semanticplan.RequiresComposedPlan(plan) {
		return nil, scopedShapeError()
	}
	shape, err := singleScanShape(plan)
	if err != nil {
		return nil, err
	}
	blocks, outputs, err := scopedHomeBlocks(shape, plan.Nodes, dialect, "home_rows")
	if err != nil {
		return nil, err
	}
	outer := &blocks[len(blocks)-1]
	if err := setScopedOutput(outer, plan.Output, outputs); err != nil {
		return nil, err
	}
	return &sqlplan.Plan{Root: outer.ID, Blocks: blocks}, nil
}

func scopedShapeError() error {
	return &serrors.Error{Code: serrors.ErrUnsupportedRelationshipFanout, Message: "scoped AGG requires direct measures at compatible home and output grains"}
}

func scopedHomeBlocks(shape sqlQueryShape, nodes []semanticplan.SemanticPlanNode, dialect, alias string) ([]sqlplan.QueryBlock, map[string]sqlplan.Expr, error) {
	first := scopedAdmission(nodes[0])
	if first == nil {
		return nil, nil, scopedShapeError()
	}
	shape.Projections = nil
	shape.Sorts = nil
	shape.Limit = nil
	rows, err := buildSQLPlanBlockFromQueryShape(shape, dialect)
	if err != nil {
		return nil, nil, err
	}
	rows.ID = sqlplan.QueryBlockID(alias)
	outer := sqlplan.QueryBlock{
		ID:     "root",
		From:   sqlplan.RelationRef{Input: &sqlplan.InputRef{Alias: alias}, Alias: alias},
		Inputs: []sqlplan.QueryInput{{Alias: alias, Block: rows.ID, Mode: sqlplan.QueryInputDerivedTable}},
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
	for i, node := range nodes {
		a := scopedAdmission(node)
		source, ok := semanticplan.NodeSourceState(node)
		if !ok || node.Kind() != semanticplan.SemanticPlanNodeSourceAggregate || a == nil || !slices.Equal(a.HomeKey, first.HomeKey) || !reflect.DeepEqual(source.Joins, shape.Joins) {
			return nil, nil, scopedShapeError()
		}
		input := sqlplan.ColumnRef{Table: shape.Root.Name, Name: a.InputColumn}
		name := fmt.Sprintf("v%d", i)
		rows.GroupBy = append(rows.GroupBy, input)
		rows.Projections = append(rows.Projections, sqlplan.Projection{Expr: input, Alias: name})
		column := sqlplan.ColumnRef{Table: alias, Name: name}
		if a.Aggregation == "AVG" {
			outputs[node.NodeBase().ID] = sqlplan.FloatAverageExpr{Column: column}
		} else {
			outputs[node.NodeBase().ID] = sqlplan.FunctionCallExpr{Name: a.Aggregation, Args: []sqlplan.Expr{column}}
		}
	}
	return []sqlplan.QueryBlock{rows, outer}, outputs, nil
}

func setScopedOutput(outer *sqlplan.QueryBlock, output semanticplan.SemanticOutputContract, outputs map[string]sqlplan.Expr) error {
	outer.Limit = output.Limit
	for _, p := range output.Projections {
		expr, ok := outputs[p.Name]
		if !ok {
			return scopedShapeError()
		}
		outer.Projections = append(outer.Projections, sqlplan.Projection{Expr: expr, Alias: p.Name})
	}
	for _, s := range output.OrderBy {
		expr, ok := outputs[s.Name]
		if !ok {
			return scopedShapeError()
		}
		outer.OrderBy = append(outer.OrderBy, sqlplan.Order{Expr: expr, Direction: s.Direction})
	}
	return nil
}
