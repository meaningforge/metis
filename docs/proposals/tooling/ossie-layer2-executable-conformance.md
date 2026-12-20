# RFC (number pending): L2-E: Executable Ossie Layer 2 Conformance

- **Status:** Draft
- **Owners:** TBD during review
- **Created:** 2026-12-20
- **Last updated:** 2026-12-20
- **Scope:** Testing and correctness; P0; starts in parallel with L2-A/B/C
- **Supersedes:** None

Metis baseline: [e14da9b1](https://github.com/meaningforge/metis/commit/e14da9b1c4eed03d0368750cfd87d943d1d1a9a9). Normative target (draft, not GA): [Ossie relational semantics](https://github.com/apache/ossie/blob/1ecb21569a283871cc74cef7e2195e2b69f8d338/core-spec/relational_semantics.md). Competitive reference, not normative: [MetricFlow v2 SQL compiler](https://github.com/dbt-labs/metricflow/blob/393baf42cc2f5592a72f4cd5748d6c9765145b33/packages/metricflow/src/metricflow_sql/compiler/compiler.py).

## Summary
Make executable conformance a release gate, not a claim derived from SQL generation.

## Motivation
`tests/engine/duckdb/ossie_relational_test.go` runs A01–A15 via DuckDBRelations and native DuckDB macros against a pinned upstream revision. Structured-query equivalence tests in `ossie_query_scopes_test.go` exercise selected corresponding scenarios, not the new SQL frontend. The current upstream query tree includes A01–A16 and B01–B20 plus additional expression/negative fixtures. No new test execution was performed for this proposal.

## Design
Pin upstream commit and fixture hashes; ingest original SQL, YAML and independent reference expansion from upstream OST fixtures. Report test ID, normative criterion C1–C6, fixture revision, frontend, engine/version/session settings, capability admission, outcome and evidence. Compare actual production-compiled queries executed on DuckDB, Doris and ClickHouse against independent expected results on the same fixture/engine; also compare cross-engine results where semantics are portable. Use typed ordered comparison if ordering is defined (ties handled explicitly), otherwise multiset comparison including duplicates. Compare NULL vs absent vs zero, exact decimals, schema and documented float tolerance. Negative tests require correct failure phase, no execution and safe diagnostics. Track supported/pass/fail/unsupported/not-run separately; do not count rejection as a pass for required positive cases. Pin engine versions and settings, including ClickHouse join_use_nulls, timezone and week start. Test DST/week boundaries, unmatched vs empty string, decimal precision and division, GREATEST/LEAST NULL behavior, rounding and portable function mappings. Reuse existing A2SBench evidence conventions but keep deterministic conformance separate from agent scoring; no paid tests or production dependency on MetricFlow/OST. Add metamorphic tests for join duplication, aliases, CTE nesting, stable field domains and independent group totals. MetricFlow differential experiments are secondary and only compare shared admitted semantics; upstream spec is authority.

## Alternatives
Golden SQL only: insufficient. Hand-translated structured requests as proof of Layer 2: insufficient. Competitor output as sole oracle: rejected.

## Rollout and migration
Introduce capability inventory and baseline before implementation, update it as each stage lands. CI local DuckDB and explicit real-engine lanes; report unavailable engines honestly. Full conformance claim requires all mandatory cases including C6 metadata; experimental profiles list omissions.

## Test and acceptance criteria
- Original upstream SQL goes through production frontend, no manual SemanticQuery translation.
- A/B cases, illegal measure operations, raw vs semantic aggregate, null group, empty input, group domain invariance and policy negatives are covered.
- Fixed fixture repeated compilations yield deterministic SQL/artifact fingerprints.
- No silent skips or fabricated pass rates; existing Layer 3 conformance remains green.
- Cross-engine failures produce reproducible fixture, settings and query evidence.

## Documentation updates
Ossie compatibility matrix, executable corpus, real-engine conformance and release acceptance docs.
