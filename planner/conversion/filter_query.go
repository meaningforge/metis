package conversion

import (
	"slices"
	"strings"

	"github.com/meaningforge/metis/planner/semanticplan"
	"github.com/meaningforge/metis/query"
	"github.com/meaningforge/metis/serrors"
	"github.com/meaningforge/metis/sqlplan"
)

// importBlocks moves an independent query graph into the outer plan with distinct IDs.
func importBlocks(outer, inner *sqlplan.Plan, name string) sqlplan.QueryBlockID {
	// IDs are internal to each plan. Keep aliases local to their original SQL scope.
	prefix := sqlplan.QueryBlockID(name + "/")
	for slices.ContainsFunc(outer.Blocks, func(b sqlplan.QueryBlock) bool { return strings.HasPrefix(string(b.ID), string(prefix)) }) {
		prefix += sqlplan.QueryBlockID(name + "/")
	}
	root := namespaceBlocks(inner, prefix)
	outer.Blocks = append(inner.Blocks, outer.Blocks...)
	return root
}

func namespaceBlocks(inner *sqlplan.Plan, prefix sqlplan.QueryBlockID) sqlplan.QueryBlockID {
	for i := range inner.Blocks {
		block := &inner.Blocks[i]
		block.ID = prefix + block.ID
		for j := range block.Inputs {
			block.Inputs[j].Block = prefix + block.Inputs[j].Block
		}
	}
	return prefix + inner.Root
}

// Bind source predicates before the enclosing query aggregates any home rows.
func bindFilterQuery(outer, inner *sqlplan.Plan, input query.Input[*semanticplan.SemanticPlan]) error {
	offset := len(inner.Blocks)
	root := importBlocks(outer, inner, string(input.Kind))
	bound := false
	for i := range outer.Blocks[offset:] {
		block := &outer.Blocks[offset+i]
		alias := string(input.Kind)
		taken := func(a string) bool {
			return block.From.Alias == a || slices.ContainsFunc(block.Inputs, func(in sqlplan.QueryInput) bool { return in.Alias == a }) || slices.ContainsFunc(block.Joins, func(j sqlplan.Join) bool { return j.Relation.Alias == a })
		}
		for taken(alias) {
			alias += "_"
		}
		sub := sqlplan.SubqueryPredicate{Input: alias}
		keep := block.Predicates[:0]
		for _, p := range block.Predicates {
			switch {
			case input.Kind == query.RankedMembers && p.Operator == query.FilterInRankedSet:
				sub.Left = p.Left
				sub.Operator = query.FilterIN
				sub.Column = input.Query.Groups[0].Name
			case input.Kind == query.MetricThreshold && p.Operator == query.FilterThreshold:
				if len(p.Values) != 1 {
					return serrors.Internal("missing metric threshold operator", nil)
				}
				op, ok := p.Values[0].(string)
				if !ok {
					return serrors.Internal("invalid metric threshold operator", nil)
				}
				sub.Left = p.Left
				sub.Operator = query.FilterOperator(op)
				sub.Column = input.Query.Projections[len(input.Query.Projections)-1].Name
			case input.Kind == query.MetricThreshold && p.Operator == query.FilterPartition:
				sub.OuterKey = p.Left
			default:
				keep = append(keep, p)
			}
		}
		block.Predicates = keep
		if sub.Left == nil && sub.OuterKey == nil {
			continue
		}
		if input.Kind == query.MetricThreshold && len(input.Query.Groups) > 0 {
			sub.InnerKey = input.Query.Groups[0].Name
		}
		if sub.Left == nil || (sub.OuterKey == nil) != (sub.InnerKey == "") {
			return &serrors.Error{Code: serrors.ErrInvalidQuery, Message: "comparison field and partition must be available in the same source population"}
		}
		block.Inputs = append(block.Inputs, sqlplan.QueryInput{Alias: alias, Block: root, Mode: sqlplan.QueryInputDerivedTable})
		block.SubqueryPredicates = append(block.SubqueryPredicates, sub)
		bound = true
	}
	if !bound {
		return &serrors.Error{Code: serrors.ErrInvalidQuery, Message: "subquery filter could not be placed on a source population"}
	}
	return nil
}
