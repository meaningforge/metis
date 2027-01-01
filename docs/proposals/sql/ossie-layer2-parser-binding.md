# RFC (number pending): L2-B: Relational SQL Parser and Measure Type System

- **Status:** Draft
- **Owners:** TBD during review
- **Created:** 2026-12-20
- **Last updated:** 2026-12-20
- **Scope:** SQL frontend; P0; depends on L2-A catalog contract
- **Supersedes:** None

Metis baseline: [e14da9b1](https://github.com/meaningforge/metis/commit/e14da9b1c4eed03d0368750cfd87d943d1d1a9a9). Normative target (draft, not GA): [Ossie relational semantics](https://github.com/apache/ossie/blob/1ecb21569a283871cc74cef7e2195e2b69f8d338/core-spec/relational_semantics.md). Competitive reference, not normative: [MetricFlow v2 SQL compiler](https://github.com/dbt-labs/metricflow/blob/393baf42cc2f5592a72f4cd5748d6c9765145b33/packages/metricflow/src/metricflow_sql/compiler/compiler.py).

## Summary
Introduce a native Go statement frontend that binds SQL queries against the semantic catalog. Reuse existing expression AST and typed function analysis where possible.

## Motivation
`expression/semantic_types.go` models scalar types and aggregation state, not a distinct unevaluated measure type. Existing structured SemanticQuery cannot represent arbitrary relational query blocks. The DuckDB export is not a general statement binder.

## Design
Start with a parser spike comparing incremental statement grammar on the existing lexer/parser against a compatible Go parser; decide based on supported grammar, source spans, dependency footprint and AST interoperability. No Python sidecar or regex SQL rewrite. Parse a single read-only query into typed statement AST: SELECT, FROM, explicit JOIN/ON, WHERE, GROUP BY, HAVING, ORDER BY, LIMIT, CTE and derived/scalar subqueries. Extend to grouping sets and scalar set operators for full draft coverage. Separate portable expression validation from statement parsing. Bind relations and columns bottom-up with lexical scope, aliases, shadowing, correlated references and deterministic identifier normalization. Use distinct Scalar<T> and Measure<T> categories; an evaluated measure is an ordinary scalar, with optional provenance evidence. AGG accepts only a bound measure reference; METRIC defines an unevaluated aggregate expression only as a complete unaggregated select item. Preserve type, home identity and source lineage through intermediate projections and CTEs. Reject bare measures in aggregated lists, ordinary functions/operators on measures, measure keys/predicates, AGG outside aggregate context, nested same-level aggregates, and DISTINCT/set operations carrying unevaluated measures. Reject top-level unevaluated measures in the initial profile. Reject unsupported clauses, unknown functions and multiple statements before lowering. Diagnostics reuse serrors/caller_action and precise source spans; new stable codes require review.

## Alternatives
Translate arbitrary SQL into SemanticQuery flags: rejected because scopes and explicit joins cannot be preserved. Embed SQLGlot: not selected for native Go runtime.

## Rollout and migration
Add an experimental frontend; do not broaden Layer 1 expression acceptance or change existing REST/MCP schemas. Support standard SQL first; no PER/WITH FILL syntax.

## Test and acceptance criteria
- SUM(measure), MAX(COALESCE(measure,0)), AGG(field), measure predicates and bare grouped measures fail at analysis with spans.
- Nested CTE alias renaming retains measure identity; scalar AGG result supports ordinary arithmetic.
- CTE shadowing and self-join aliases resolve independently; generated names cannot capture user names.
- Fuzz malformed SQL; no panic, unbound identifier or raw-SQL escape.

## Documentation updates
Native expression parser, public contract, SQL grammar and capability profile.
