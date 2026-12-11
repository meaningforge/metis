package conversion

import (
	"slices"
	"strings"

	"github.com/meaningforge/metis/query"
	"github.com/meaningforge/metis/serrors"
	"github.com/meaningforge/metis/sqlplan"
)

// The ranking is one independent query block graph. Bind each source-level
// membership predicate to its result before any home aggregates are computed.
func bindRankedSet(outer, ranked *sqlplan.Plan, key string) error {
	// IDs are internal to each plan. Keep aliases local to their original SQL scope.
	prefix := sqlplan.QueryBlockID("ranked/")
	for slices.ContainsFunc(outer.Blocks, func(b sqlplan.QueryBlock) bool { return strings.HasPrefix(string(b.ID), string(prefix)) }) {
		prefix += "ranked/"
	}
	for i := range ranked.Blocks {
		block := &ranked.Blocks[i]
		block.ID = prefix + block.ID
		for j := range block.Inputs {
			block.Inputs[j].Block = prefix + block.Inputs[j].Block
		}
	}
	bound := false
	for i := range outer.Blocks {
		b := &outer.Blocks[i]
		alias := "ranked_members"
		for slices.ContainsFunc(b.Inputs, func(input sqlplan.QueryInput) bool { return input.Alias == alias }) {
			alias += "_"
		}
		keep := b.Predicates[:0]
		for _, p := range b.Predicates {
			if p.Operator != query.FilterInRankedSet {
				keep = append(keep, p)
				continue
			}
			if len(b.Membership) == 0 {
				b.Inputs = append(b.Inputs, sqlplan.QueryInput{Alias: alias, Block: prefix + ranked.Root, Mode: sqlplan.QueryInputDerivedTable})
			}
			b.Membership = append(b.Membership, sqlplan.SetMembership{Left: p.Left, Input: alias, Column: key})
			bound = true
		}
		b.Predicates = keep
	}
	if !bound {
		return &serrors.Error{Code: serrors.ErrInvalidQuery, Message: "ranked membership could not be placed on a source population"}
	}
	outer.Blocks = append(ranked.Blocks, outer.Blocks...)
	return nil
}
