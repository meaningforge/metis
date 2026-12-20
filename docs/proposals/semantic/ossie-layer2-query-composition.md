# RFC (number pending): L2-F: Unified Query Composition and Advanced SQL

- **Status:** Draft
- **Owners:** TBD during review
- **Created:** 2026-12-20
- **Last updated:** 2026-12-20
- **Scope:** Query composition; P1 for optional enhancements; mandatory operators remain conformance blockers
- **Supersedes:** None

Metis baseline: [e14da9b1](https://github.com/meaningforge/metis/commit/e14da9b1c4eed03d0368750cfd87d943d1d1a9a9). Normative target (draft, not GA): [Ossie relational semantics](https://github.com/apache/ossie/blob/1ecb21569a283871cc74cef7e2195e2b69f8d338/core-spec/relational_semantics.md). Competitive reference, not normative: [MetricFlow v2 SQL compiler](https://github.com/dbt-labs/metricflow/blob/393baf42cc2f5592a72f4cd5748d6c9765145b33/packages/metricflow/src/metricflow_sql/compiler/compiler.py).

## Summary
Unify shared evaluation primitives after the initial relational profile and extend advanced SQL without introducing competitor-specific syntax prematurely.

## Motivation
MetricFlow v2 implements multi-grain PER, window and fill rules and constellations. Metis already has structured regrouping, calendars, cumulative and semi-additive planning. The gap is general composition rather than a need to duplicate every feature.

## Design
Reuse one catalog, type analysis, evaluation algebra, proof system, policy boundary, SQLPlan and renderers across Layer 2/3; each frontend retains its query semantics. Layer 3 automatic join resolution must not override explicit Layer 2 joins, and need not emit SQL text as an intermediate step. Use ordinary nested SELECT/CTE aggregation for multiple grains, standard window expressions for post-aggregation analysis, and explicit calendar relations for dense time series. Separate window input filters from output filters and never lift authorization predicates. Preserve non-additive metrics by recomputing at requested grain. Complete mandatory grouping sets/ROLLUP/CUBE, scalar set operations, correlated query and measure propagation under L2-B/C/E before claiming full conformance; optional evaluation controls, generalized fill and additional function support are P1. Do not add PER, WITH FILL, PARTITION BY EXCLUDING, constellation or private YAML syntax until justified by actual use and upstream direction. No federation or materialization engine.

## Alternatives
Force all Layer 3 through SQL strings: rejected. Add separate engine for SQL: rejected. Copy MetricFlow v2 extensions: deferred.

## Rollout and migration
After initial profile, use equivalence cases to migrate common internals without changing existing public API. Keep attribution/compare stable; do not expose them as arbitrary SQL until a separately reviewed contract exists.

## Test and acceptance criteria
- Customer totals 300 and 900 yield AVG=600, not order-level AVG; rollup recomputes correctly.
- Window over missing calendar days distinguishes three rows from three days; policy-restricted rows never enter window.
- Equivalent Layer 2 and Layer 3 intents yield matching typed results where join/filter semantics coincide.
- Existing attribution, compare, compile and query regressions unchanged.
- Optional features separately advertised; no premature GA or full conformance label.

## Documentation updates
Query composition, calendar/window semantics, Layer 3 compatibility and public contracts.
