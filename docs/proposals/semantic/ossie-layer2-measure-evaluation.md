# RFC (number pending): L2-C: Relational Measure Evaluation and Row Identity

- **Status:** Draft
- **Owners:** TBD during review
- **Created:** 2026-12-20
- **Last updated:** 2026-12-20
- **Scope:** Semantic planning and lowering; P0; depends on L2-A/B contracts
- **Supersedes:** None

Metis baseline: [e14da9b1](https://github.com/meaningforge/metis/commit/e14da9b1c4eed03d0368750cfd87d943d1d1a9a9). Normative target (draft, not GA): [Ossie relational semantics](https://github.com/apache/ossie/blob/1ecb21569a283871cc74cef7e2195e2b69f8d338/core-spec/relational_semantics.md). Competitive reference, not normative: [MetricFlow v2 SQL compiler](https://github.com/dbt-labs/metricflow/blob/393baf42cc2f5592a72f4cd5748d6c9765145b33/packages/metricflow/src/metricflow_sql/compiler/compiler.py).

## Summary
Generalize existing identity-aware aggregation into relational measure evaluation with Ossie G1/G2 and stable field domains.

## Motivation
`planner/conversion/scoped_aggregate.go` deduplicates compatible direct measures at home key plus output grain; `scoped_multi_home.go` aligns branches via full joins and supports limited formulas. That is not interchangeable with explicit Layer 2 join semantics. `sqlplan/plan.go` already has query blocks, CTE inputs, joins and typed expressions but requires additional relational operators.

## Design
Extend the existing typed semantic planning/lowering boundaries, not a second engine. Bind a relation instance identity separately from dataset identity (self joins); each measure carries defining source lineage, identity tuple, presence evidence and typed aggregate operands. Derived measures retain component identities separately. Define input set per output group as distinct valid source identities from the caller's joined/filtered population. Preserve ordinary SQL bag semantics for raw aggregates. Build output group domain independently of measure selection; for each measure deduplicate by group and complete source identity, then evaluate its definition, align to the domain using null-safe group equality, and apply scalar expressions/HAVING/sort/limit after evaluation. Empty input is aggregate-specific (COUNT=0, SUM/AVG=NULL); null-padded identities never contribute. Grand totals and grouping sets recompute at requested grain rather than summing detail values. Preserve explicit JOIN type and ON vs WHERE; never infer an extra join from selected measure. Use source identity proof (declared validated non-null unique key or a proven stable query-local identity); reject unprovable cases in the initial profile. Do not silently merge distinct rows of equal value. Arbitrary join predicates, right/full/cross joins, scalar and correlated subqueries, measure-relation sources, query-local METRIC and multi-home derived measures are required for eventual draft coverage; admit in bounded increments. For mixed raw aggregate and AGG, compute each at its correct population. Renderer capability checks reject unsupported lowering. Reuse existing proof/evidence, MetricEvaluationPlan algebra, SQLPlan and Renderer where their contracts fit; extend only where relational semantics cannot be represented. Optimize with proven key constraints only; grouping sets/branch sharing optional after correctness.

## Alternatives
DuckDB STRUCT/list macro as production representation: rejected as dialect-specific. Always aggregate each fact before joins: rejected because it can change explicit join membership. SQLGlot-style unrestricted AST rewrite: not adopted as a replacement for typed proof boundaries.

## Rollout and migration
Single relation then explicit joins, CTE propagation, derived/multi-home, then remaining mandatory operators. Keep legacy structured planner functional; share evaluation primitives incrementally after equivalence tests.

## Test and acceptance criteria
- Two orders of 100 with 2 and 1 matching items: raw SUM=300, SUM DISTINCT=100, AGG=200.
- Two independent facts with many-to-many join: each measure counts its own source once; INNER vs LEFT changes domain as written.
- Null-padded COUNT=0, SUM=NULL; actual NULL group remains; repeated equal values with distinct keys remain.
- Adding an AGG does not change FROM membership or grouping domain before HAVING; self-join and nested CTE retain independent identities.
- Test reference expansions and all admitted renderer capabilities under L2-E.

## Documentation updates
Aggregation algebra/fanout safety, semantic plan, typed SQLPlan and planner package responsibility specs.
