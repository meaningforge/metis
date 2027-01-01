# RFC (number pending): L2-A: Native Ossie 0.3 Model and Measure Catalog

- **Status:** Draft
- **Owners:** TBD during review
- **Created:** 2026-12-20
- **Last updated:** 2026-12-20
- **Scope:** Semantic model and manifest; P0
- **Supersedes:** None

Metis baseline: [e14da9b1](https://github.com/meaningforge/metis/commit/e14da9b1c4eed03d0368750cfd87d943d1d1a9a9). Normative target (draft, not GA): [Ossie relational semantics](https://github.com/apache/ossie/blob/1ecb21569a283871cc74cef7e2195e2b69f8d338/core-spec/relational_semantics.md). Competitive reference, not normative: [MetricFlow v2 SQL compiler](https://github.com/dbt-labs/metricflow/blob/393baf42cc2f5592a72f4cd5748d6c9765145b33/packages/metricflow/src/metricflow_sql/compiler/compiler.py).

## Summary
Admit pinned Ossie 0.3 draft models natively and preserve dataset-scoped measures as typed catalog objects, without making the draft a stable public promise.

## Motivation
`ossie/schema.go` pins 0.2.0.dev0; `app/tooling/compatibility/scoped_metrics.go` flattens scoped measures into model metrics and records vendor metadata. `ossie/metric_scopes.go` recognizes a narrow regex-based aggregate subset. This is useful migration machinery but not a general relational model.

## Design
Generate schema bindings from a pinned upstream revision. Keep versioned decoding at the loader boundary; normalize supported 0.2 and 0.3 documents into one internal catalog, retaining canonical project/model/dataset/field identity, source kind, key tuples, nullability, declared measure result type, typed expression and dependency edges. Do not flatten scoped names into synthetic model metric names as the authority. Model-scoped metrics remain Layer 3 assets and do not automatically become Layer 2 columns. Resolve derived measure dependencies in a DAG; reject cycles, unresolved references, collisions and unsupported source shapes at activation. Support table sources first; add measure-relation sources in coordination with L2-C, with explicit source identity and dependency preservation. Keep generation immutable and atomically replaceable; no new model administration HTTP API. Distinguish identity evidence (unique non-null key) from informational relationship cardinality. No assumption of uniqueness from cardinality alone.

## Alternatives
Keep extending the 0.2 flattening adapter: rejected as a long-term authority. Replace all existing model APIs in one step: rejected because compatibility is valuable.

## Rollout and migration
Dual-read supported versions via explicit adapters; keep existing 0.2 fixtures and public query refs stable. Fail closed on lossy conversion; preserve existing reviewed import receipts. Pin draft revision and advertise exact supported subset, not full 0.3 conformance.

## Test and acceptance criteria
- Native 0.3 dataset measures with identical local names in two datasets remain distinct.
- Composite keys, field/measure name collision, derived cycles and unsupported sources have deterministic diagnostics.
- Existing 0.2 compile/execution regressions remain unchanged; failed activation leaves old generation active.
- Schema-derived bindings and manifest generation are deterministic.

## Documentation updates
Semantic model, Ossie compatibility, asset authoring and runtime activation specs.
