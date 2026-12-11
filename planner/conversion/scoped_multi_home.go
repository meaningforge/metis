package conversion

import (
	"fmt"
	"slices"

	"github.com/meaningforge/metis/ossie"
	"github.com/meaningforge/metis/planner/semanticplan"
	"github.com/meaningforge/metis/sqlplan"
)

// Scoped formulas operate on completed aggregates at the output grain.
func scopedFormula(node semanticplan.SemanticPlanNode) (ossie.ScopedFormula, bool) {
	switch node.(type) {
	case semanticplan.JoinAggregatesNode, semanticplan.CrossJoinAggregatesNode, semanticplan.PostAggregateNode:
		_, resolved, ok := semanticplan.NodeMetricExpression(node)
		if ok && resolved.IsResolved() {
			return ossie.ParseScopedFormula(resolved.Source)
		}
	}
	return ossie.ScopedFormula{}, false
}

func needsScopedAlignment(nodes []semanticplan.SemanticPlanNode) bool {
	var first string
	align := false
	for _, node := range nodes {
		if _, ok := scopedFormula(node); ok {
			align = true
			continue
		}
		s, ok := node.(semanticplan.SourceAggregateNode)
		if !ok || s.Source.ScopedAggregation == "" {
			return false
		}
		if first == "" {
			first = s.Source.Root.Name
		}
		_, filtered, _ := ossie.MetricDefinitionFilter(s.Metric)
		align = align || s.Source.Root.Name != first || filtered
	}
	return align
}

// Evaluate each home scan at the requested grain before aligning its measures.
// FULL JOIN retains groups present in either population. A missing COUNT branch
// contributes zero and a missing SUM branch contributes NULL.
func scopedHomeOutputSQLPlan(plan *semanticplan.SemanticPlan, dialect string) (*sqlplan.Plan, error) {
	if plan.DenseCalendar != nil || plan.CustomDenseCalendar != nil || len(plan.RelationshipExistence) > 0 {
		return nil, scopedShapeError()
	}
	var scans []string
	nodesByScan := map[string][]semanticplan.SemanticPlanNode{}
	for _, node := range plan.Nodes {
		if _, ok := scopedFormula(node); ok {
			continue
		}
		source, ok := node.(semanticplan.SourceAggregateNode)
		if !ok || source.Source.ScopedAggregation == "" {
			return nil, scopedShapeError()
		}
		work, err := semanticplan.SourceScanWorkOfNode(node)
		if err != nil {
			return nil, err
		}
		id, err := work.Identity()
		if err != nil {
			return nil, err
		}
		// Filtered and unfiltered measures can share a home while requiring
		// different input rows.
		key := work.Root.Name + ":" + id
		if _, exists := nodesByScan[key]; !exists {
			scans = append(scans, key)
		}
		nodesByScan[key] = append(nodesByScan[key], node)
	}
	slices.Sort(scans)
	outputs := map[string]sqlplan.Expr{}
	root := sqlplan.QueryBlock{ID: "root"}
	var blocks []sqlplan.QueryBlock
	var relations []string
	for i, key := range scans {
		nodes := nodesByScan[key]
		alias := fmt.Sprintf("home_%d", i)
		var branch sqlplan.QueryBlock
		if scopedAdmission(nodes[0]) == nil {
			var err error
			branch, err = metricSourceNodesSQLPlanWithBoolean(nodes, dialect, plan.BooleanPredicates)
			if err != nil {
				return nil, err
			}
		} else {
			work, err := semanticplan.SourceScanWorkOfNode(nodes[0])
			if err != nil {
				return nil, err
			}
			shape := sqlQueryShape{Root: work.Root, Joins: work.Joins, Predicates: work.Predicates, Groups: work.OutputGrain, BooleanPredicates: plan.BooleanPredicates}
			homeBlocks, exprs, err := scopedHomeBlocks(shape, nodes, dialect, alias+"_rows")
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, homeBlocks[0])
			branch = homeBlocks[1]
			for _, group := range work.OutputGrain {
				branch.Projections = append(branch.Projections, sqlplan.Projection{Alias: group.Name, Expr: exprs[group.Name]})
			}
			for _, node := range nodes {
				name := node.NodeBase().ID
				branch.Projections = append(branch.Projections, sqlplan.Projection{Alias: name, Expr: exprs[name]})
			}
		}
		branch.ID = sqlplan.QueryBlockID(alias)
		blocks = append(blocks, branch)
		root.Inputs = append(root.Inputs, sqlplan.QueryInput{Alias: alias, Block: branch.ID, Mode: sqlplan.QueryInputDerivedTable})
		relations = append(relations, alias)
		for _, node := range nodes {
			name := node.NodeBase().ID
			var expr sqlplan.Expr = sqlplan.ColumnRef{Table: alias, Name: name}
			source, _ := semanticplan.NodeSourceState(node)
			if source.ScopedAggregation == "COUNT" {
				expr = zeroFilledSQLPlanExpr(expr)
			}
			outputs[name] = expr
		}
	}
	if err := configureSQLPlanRelationsWithEquality(&root, relations, plan.Groups, sqlplan.JoinFullOuter, sqlplan.NullSafeEqual); err != nil {
		return nil, err
	}
	for _, group := range plan.Groups {
		outputs[group.Name] = coalescedSQLPlanColumn(relations, group.Name)
	}
	for _, node := range plan.Nodes {
		formula, ok := scopedFormula(node)
		if !ok {
			continue
		}
		left, right := outputs[formula.Left], outputs[formula.Right]
		if left == nil || right == nil {
			return nil, scopedShapeError()
		}
		op := "+"
		switch formula.Operation {
		case ossie.ScopedRatio:
			op = "/"
			left = sqlplan.CastExpr{Expr: left, Type: sqlplan.CastDouble}
		case ossie.ScopedSumWithZero:
			right = zeroFilledSQLPlanExpr(right)
		}
		outputs[node.NodeBase().ID] = sqlplan.ParenthesizedExpr{Expr: sqlplan.BinaryExpr{Left: left, Operator: op, Right: right}}
	}
	// The same expression drives projection, sorting and filtering. In
	// particular, a missing COUNT branch has value zero after alignment.
	for _, predicate := range plan.Output.Predicates {
		left, ok := outputs[predicate.Name]
		if !ok {
			return nil, scopedShapeError()
		}
		if err := appendPostEvaluationPredicate(&root, predicate, left); err != nil {
			return nil, err
		}
	}
	if err := setScopedOutput(&root, plan.Output, outputs); err != nil {
		return nil, err
	}
	return &sqlplan.Plan{Root: root.ID, Blocks: append(blocks, root)}, nil
}
