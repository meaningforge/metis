# RFC (number pending): L2-D: Governed Semantic SQL Interface

- **Status:** Draft
- **Owners:** TBD during review
- **Created:** 2026-12-20
- **Last updated:** 2026-12-20
- **Scope:** Application services and discovery; P0; depends on L2-A/B/C
- **Supersedes:** None

Metis baseline: [e14da9b1](https://github.com/meaningforge/metis/commit/e14da9b1c4eed03d0368750cfd87d943d1d1a9a9). Normative target (draft, not GA): [Ossie relational semantics](https://github.com/apache/ossie/blob/1ecb21569a283871cc74cef7e2195e2b69f8d338/core-spec/relational_semantics.md). Competitive reference, not normative: [MetricFlow v2 SQL compiler](https://github.com/dbt-labs/metricflow/blob/393baf42cc2f5592a72f4cd5748d6c9765145b33/packages/metricflow/src/metricflow_sql/compiler/compiler.py).

## Summary
Expose compile and execution of semantic SQL through existing Go service boundaries, CLI, REST and MCP. No separate process.

## Motivation
`app/service/semantic/compile.go` and `query_metrics.go` currently accept structured intent. MetricFlow v2 exposes SQL compile and query surfaces. Metis should reuse its authorization and execution contracts, not expose raw database SQL.

## Design
Proposed experimental operations CompileSQL and QuerySQL, with Validate/Explain sharing one preparation path. Request contains project/model context, semantic SQL and typed bound parameters; compile-only accepts explicit target dialect, execution resolves target from deployment binding. No caller-supplied physical SQL, datasource credentials or policy. Compile returns existing CompiledQuery artifact (physical SQL, parameters, OutputSchema, warnings); execute returns bounded normalized result matching existing rows/schema conventions, not physical SQL. Resolve authorized project before exposing model data; use a single immutable generation, collect all assets/measure dependencies, authorize discovery/compile/execute independently. Bind one policy decision across the whole workload before optimization per ADR-0017; relation-local predicates before JOIN, never final WHERE injection. No principal in Core planner; no optional security fallback on policy errors. Validate final physical table/column lineage against the authorized workload; reject unmodeled sources, DDL/DML, multiple statements, external reads and unsafe functions. One datasource per execution; reject federation. Apply existing runner limits/timeouts/cancellation/normalization. Do not allow raw OpaqueExpr from caller.
Provide semantic catalog discovery of relation columns and measure type markers, names/types/descriptions/keys and directional relationship hints; filter before results. SQL DESCRIBE or information_schema-compatible metadata through governed service is required for C6; full JDBC/ODBC wire protocol deferred. Capability advertises pinned spec and supported operators. Diagnostics use existing stable error taxonomy; no hidden asset leakage.

## Alternatives
Expose warehouse SQL proxy or independent Python server: rejected. Require BI wire protocol before validating engine semantics: deferred.

## Rollout and migration
Offline compile prototype first; governed execution disabled until security and result gates pass. Additive experimental operations; existing query_metrics, attribution and compare contracts unchanged.

## Test and acceptance criteria
- Unauthorized project/field/measure/CTE dependency rejected without warehouse execution; metadata cannot leak it.
- Row policies on outer-join inputs preserve null extension; filters cannot be lifted by windows or optimizer.
- Same authorized snapshot for all branches; no execution on missing policy or cross-source routing.
- Compile and execute use same renderer choice; limits and Decimal result precision preserved.
- DESCRIBE marks measure separately from scalar, hidden assets omitted.

## Documentation updates
Public contract, project authorization, data access policy, MCP/REST/CLI and runtime capability specs.
