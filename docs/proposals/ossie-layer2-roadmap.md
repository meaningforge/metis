# Ossie Layer 2 runtime — RFC series

Draft roadmap, 2026-12-20. Numbers assigned during review according to the RFC contribution guide.

Metis baseline: [e14da9b1](https://github.com/meaningforge/metis/commit/e14da9b1c4eed03d0368750cfd87d943d1d1a9a9). Normative target (draft, not GA): [Ossie relational semantics](https://github.com/apache/ossie/blob/1ecb21569a283871cc74cef7e2195e2b69f8d338/core-spec/relational_semantics.md). Competitive reference, not normative: [MetricFlow v2 SQL compiler](https://github.com/dbt-labs/metricflow/blob/393baf42cc2f5592a72f4cd5748d6c9765145b33/packages/metricflow/src/metricflow_sql/compiler/compiler.py).

## Decision
Ossie-first, SQL-first, deterministic and conformance-first. Preserve existing Layer 3 structured APIs, analytics runtime, Go implementation and renderer/runner boundaries. Layer 1 is the portable expression language underlying the query interfaces. Layer 2 explicit relational SQL and Layer 3 automatic query planning have distinct frontend semantics but share evaluation primitives. Do not force Layer 3 through SQL text or build a second engine.

## Proposals
- [L2-A: Native Ossie 0.3 Model and Measure Catalog](semantic/ossie-layer2-native-model.md) — Semantic model and manifest; P0
- [L2-B: Relational SQL Parser and Measure Type System](sql/ossie-layer2-parser-binding.md) — SQL frontend; P0; depends on L2-A catalog contract
- [L2-C: Relational Measure Evaluation and Row Identity](semantic/ossie-layer2-measure-evaluation.md) — Semantic planning and lowering; P0; depends on L2-A/B contracts
- [L2-D: Governed Semantic SQL Interface](interfaces/ossie-layer2-governed-sql.md) — Application services and discovery; P0; depends on L2-A/B/C
- [L2-E: Executable Ossie Layer 2 Conformance](tooling/ossie-layer2-executable-conformance.md) — Testing and correctness; P0; starts in parallel with L2-A/B/C
- [L2-F: Unified Query Composition and Advanced SQL](semantic/ossie-layer2-query-composition.md) — Query composition; P1 for optional enhancements; mandatory operators remain conformance blockers

## Sequencing
M0: pinned conformance inventory and parser spike (L2-E/B). M1: catalog and single-table SQL (A/B/C). M2: explicit joins, identity propagation and derived measures (B/C/E). M3: governed service and metadata (D/E). M4: complete required operator coverage and optional composition (F). P0 is the experimental usable profile, not a claim of complete C1–C6 conformance. Full conformance is a separate gate, including required operators even when implemented after M3.

## Review boundaries
No production code changes in this PR. Static review only; tests not rerun. No private competitor syntax, Python sidecar, federation, new cloud requirements or database protocol server in initial scope. Draft spec and capability profile must be pinned; exact Go type and API names remain review decisions.
