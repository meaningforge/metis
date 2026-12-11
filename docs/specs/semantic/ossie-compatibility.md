# Ossie compatibility and migration

The offline commands check one standalone semantic-model document. Every
compatibility report identifies the exact input bytes by SHA-256 and names the
upstream schema revision used for validation.

| Declared version | Pinned Apache Ossie schema | Runtime path |
| --- | --- | --- |
| 0.1.1 | [faf5810](https://github.com/apache/ossie/blob/faf581054dcf7964d5fe0ceae7d6f415c8ce32a5/core-spec/osi-schema.json) | Schema inspection. Native dbt JSON from a successful capture can use the reviewed import below. |
| 0.2.0.dev0 | [88e0011](https://github.com/apache/ossie/blob/88e0011148283302c9a04cd0287e00e0b9d87354/core-spec/osi-schema.json) | Production loader. The optional query check invokes the existing compiler. |
| 0.3.0.dev0 | [9628b72](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/core-spec/ossie-schema.json) | Schema inspection and explicit migration of the subset below. |

The embedded schemas are verbatim copies. The upstream example used for the
round-trip test is [minimal.json at the same revision](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/examples/minimal.json).
When updating a development snapshot, review the schema and semantic specification
at the same SHA, update the pin and copied file together, and rerun the tests.

## Checking a document

`metis model compatibility --model FILE` emits JSON. `core_schema` checks the
upstream standalone JSON Schema, the optional `migration` field records the
explicit conversion path or its first blocking feature, and `metis_load` records the current production
loader result. Project assembly, ontology schemas and the upstream semantic
validator have separate validation paths. For a particular structured query,
add `--request-json FILE` to check all built-in renderers, or select one with
`--dialect DUCKDB`, `DORIS` or `CLICKHOUSE`. The report shows the compile outcome
for each requested target. Execution always reads `not_run` in this offline command.

Exit 0 requires a passing standalone schema, a successful runtime load, no
reported producer loss and success on all requested compiles. Exit 1 includes
unsupported versions or failed checks. Command usage errors exit 2.
Without a producer receipt, the producer-loss field reads `unknown`.

## Migrating a model

Use `metis model migrate --model FILE --to 0.2.0.dev0` or
`--to 0.3.0.dev0` to write a complete JSON document on stdout. Keep the source
file and write the output to a fresh path. Use JSON input for AI context containing
high-precision fractional numbers or timestamp strings that YAML would coerce. Both snapshots support the following
subset through the adapter:

- One semantic model containing ordinary named tables with lowercase SQL identifiers.
- Fields reading a single physical column. Grouping fields may use an alias
  or extract the integer calendar year from a source column.
  Key and metric input fields must use the identical field and column name.
- Model-level `COUNT(dataset.field)`, numeric `SUM(dataset.field)` and floating-point `AVG(CAST(dataset.field AS DOUBLE))`.
- Many-to-one relationships on aligned field lists with a declared matching
  primary or unique key on the target. An explicit ManyToOne value is
  represented by the default on re-export.

Each home dataset in a model of ordinary tables can define
`SUM(field)`, `COUNT(field)` and `AVG(CAST(field AS DOUBLE))` over identity-bound fields. The average accepts a numeric input and has type `Float` when an output type is declared. A scoped `COUNT(*)`
uses one non-null home primary-key column in 0.2 and restores the original
row-count expression on export. A model-level
metric may consist of a direct `AGG(dataset.metric)` reference with the same
declared output type (or both types omitted). For example, migrating
[the scoped sales fixture](../../../app/tooling/compatibility/testdata/scoped.json)
makes the dataset's `orders.revenue` available as `orders__revenue` in 0.2.
The model's `total` retains its name and computes that sum at the requested
grouping. A name collision stops migration.

The generated 0.2 model carries one METIS `ossie_metric_scope_v1` extension
per declaring dataset, recording its scoped names and AGG references. Keep this metadata
with the model to restore the original scope on export. The executable 0.2
metrics are independently editable. Re-export rejects a missing scoped metric
or an alias whose aggregate or datatype has diverged from its target.

For a scoped model, the bridge accepts an explicit `OneToMany` relationship
with a declared unique key on the one side. It reverses the column pairs for
the 0.2 relationship and restores their direction and cardinality on export.
The [orders and items fixture](../../../app/tooling/compatibility/testdata/scoped_join.json)
uses a composite order primary key. When a query groups or filters orders by
items, Métis applies the inner join and filters, groups by the full order key and
requested dimensions, then evaluates each scoped SUM or COUNT. Two equal-priced
orders both contribute. An order in two categories contributes once to each.
A total with a detail filter evaluates orders once across all matching items.

One query can request measures from several related tables. Each home dataset is
aggregated independently at the query grain. The engine aligns the branches by
all grouping keys, including NULL keys, retaining groups present on either side.
For a category represented only by unmatched items, the order count is zero,
the order sum is NULL, and the item count includes those items. Ungrouped
totals are computed directly at each home grain.

A measure can follow multiple ordinary relationships, including consecutive
one-to-many joins. Each home that fans out needs a declared primary key.
After all joins and filters for that home, one row per complete home key and
output group contributes to its SUM, COUNT or floating-point AVG. For example, in the
[three-table fixture](../../../tests/engine/duckdb/testdata/scoped_chain.yaml),
five red shipments belong to four items and three orders. A filter matching
both red and blue shipments includes an order spanning those bands once in the
ungrouped total.

Row filters run on each participating home scan before aggregation. A nested
`or` or `not` can filter fields of one related dataset when all measures in
the query are directly scoped. A home row matching multiple detail rows or
both arms of an `or` still contributes once per output group.

A query filter on a scoped measure runs after aggregation at the requested
grain. For measures from different tables, the filter uses the aligned values:
an absent COUNT contributes zero, and an absent SUM or AVG is NULL. A measure used
only for filtering can be omitted from the result columns. Ordering and limit
apply to the surviving groups. Ratios and sums of two scoped measures use their completed
aggregates. `AGG(emp.sum_sal) + AGG(emp.sum_comm)` propagates NULL commission.
`AGG(emp.sum_sal) + COALESCE(AGG(emp.sum_comm), 0)` treats missing commission
as zero. An integer dimension can use `EXTRACT(YEAR FROM hiredate)` to group
these measures by hiring year.

This implements the row identity rule from the upstream relational interface
within Métis semantic queries. See [Ossie relational semantics, sections 8–9](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/core-spec/relational_semantics.md).

The adapter checks both documents and rejects unhandled vendor extensions,
measure relations referenced with `AGG(source.measure)`, other cardinalities,
ambiguous key mappings and other expression forms. Supply ordinary base tables
as sources. Production loading of native 0.2 models retains its existing extension
behavior. The portable migration scope is narrower than the native planner.
Agent `get_model` identifies its runtime binding using `runtime_ossie_version`
and `runtime_ossie_schema`. These fields describe the model representation the
runtime consumes after migration.

## Running the Ossie relational A queries in DuckDB

`metis model export-duckdb --model FILE` prints SQL for a standalone 0.3
model in the migration subset above. Run the SQL in a scratch DuckDB database
that contains the model's physical tables. It creates a new schema named
after the model, one view per dataset, and an `agg` macro in that schema.
Single-component source names resolve in `main`. The script selects the model
schema on the current connection. On a later connection, select the same
search path before running queries that use unqualified `AGG`.

For example, from a checkout of the pinned Apache Ossie revision:

```sh
q=compliance/query
out=$(mktemp -d)
metis model export-duckdb --model "$q/scott/scott_model.ossie.yaml" > "$out/model.sql"
duckdb "$out/scott.duckdb" < "$q/scott/scott.sql"
duckdb "$out/scott.duckdb" < "$out/model.sql"
duckdb "$out/scott.duckdb" -c "SET search_path='scott_model,main';
  WITH staff AS (SELECT deptno, sum_sal AS payroll FROM scott_model.emp)
  SELECT deptno, AGG(payroll) FROM staff GROUP BY deptno ORDER BY deptno"
```

The views expose the declared fields and dataset measures. A measure carries
its complete primary key, its aggregate operation and its input value through
a CTE or subquery. At the requested group, `AGG` removes repeated contributions
from the same source row and applies the typed aggregate. Distinct employees
earning the same salary both contribute. COUNT of an empty input returns zero,
and SUM and AVG return NULL. Dataset measures require a declared primary key.
The exporter supports SUM, COUNT and floating-point AVG from the scope adapter.
It rejects local measures with additional extension semantics. Model-level
metric aliases remain available through structured semantic queries.

This DuckDB binding is intended for local relational SQL and conformance work.
It materializes the distinct contributions for each group. The service and its
project authorization and execution policies continue to use the structured
query compiler.

With `OSSIE_GIT_DIR` pointing to the pinned Git objects, run
`CGO_ENABLED=1 go test -tags duckdb ./tests/engine/duckdb -run 'TestOssieRelationalA|TestRelationalRegrouping' -count=1`.
The comparison executes the 15 original A queries and their pinned SQL
expansions on the same SCOTT data. In A10 and A13, passing measures through
one or three CTEs gives the same filtered payroll. In A12 the average of
department payroll totals is 9,675. The overall employee average is
29,025 / 14. A14 restricts each employee's comparison to their own
department's average.

## Wide table conformance

The separate wide table suite at Apache Ossie revision
`f13900ad3edd6f141eb9030dabd16609236c74db` contains 24 result cases and
28 expected-error cases. The stores batch covers A16–A21 and A23. It uses
the original stores data and both upstream models. Each test compares the
rows of a single `QueryMetrics` execution to the upstream result table,
retaining duplicates and NULLs. Output fields use Métis qualified names and
dataset metrics use the migrated `dataset__metric` name.

In a migrated scoped model, request a field by its qualified name, such as
`customers.region`. Set `"preserve_metric_rows": true` to retain home rows of scoped measures
across forward, unique dimension lookups. Their dimension values
are NULL, including when a non-NULL foreign key has no match. A row-access
restriction on the target still requires a permitted target row.

Retail A07 and A12 exercise queries with grouped dimensions and no metrics.
In a migrated scoped model, Core picks the projected dimension dataset that
can reach all other projected dimension datasets along forward relationship
paths. Filters do not choose the anchor. A12 begins at orders, looks up the
customer region with a left join, filters by order amount, and groups the
surviving order and region pairs.

Retail A08 evaluates revenue and customer count on separate home tables.
A model-level floating ratio can use a qualified SUM and COUNT(DISTINCT)
over a single-column primary key when equivalent unfiltered local measures
are declared. Migration normalizes this formula to two scoped AGG references.
Retail A15 uses `"filters": {"kind": "false"}` before aggregation on both
independent tables. The single result row contains NULL revenue and zero
tickets. The tests run both requests through `QueryMetrics` on upstream data.

Fetch the wide table revision into the object database used by the other
Ossie tests and run the stores cases:

```sh
git --git-dir="$OSSIE_GIT_DIR" fetch https://github.com/apache/ossie.git f13900ad3edd6f141eb9030dabd16609236c74db
CGO_ENABLED=1 go test -tags duckdb ./tests/engine/duckdb -run '^TestOssieWide(TableStores|Retail(RatioAndEmptyInput|Dimensions))$' -count=1
```

Upstream marks A16, A19, A20 and A21 with `skip` in its runner. The Métis
test executes all seven and uses the expected rows recorded in each script.
The [wide table suite](https://github.com/apache/ossie/tree/f13900ad3edd6f141eb9030dabd16609236c74db/compliance/wide_table)
also includes retail cases, validation order and relationship path errors.
The [relational suite](https://github.com/apache/ossie/tree/f13900ad3edd6f141eb9030dabd16609236c74db/compliance/query)
has additional scripts for ISO weekdays, joins without measures and a
semantic model used as a relation. Expression fixtures exercise the parser,
and portability fixtures exercise model converters.

## Comparing multi-hop results with Apache Ossie

With `OSSIE_GIT_DIR` pointing to an Apache Ossie Git object database containing
the pinned 0.3 revision, run
`CGO_ENABLED=1 go test -tags duckdb ./tests/engine/duckdb -run 'TestOssieMultihopReference|TestOssieQueryMetricsScopes|TestSalaryRangeScopedAggregates|TestScopedAggregateAcrossTwoFanouts|TestScopedAggregateEmployeeRoles|TestScopedOuterJoinTotalsWithoutMatches|TestScopedPayrollAcrossFanouts|TestCrossAndNonuniqueFilterPopulations' -count=1`.
Together, `TestOssieMultihopReference` and `TestOssieQueryMetricsScopes` cover
all 15 A queries and all 28 B queries (including subcases) at the pinned
revision. Each case calls `QueryMetrics` and records one statement at the
DuckDB driver. The test executes the upstream expansion independently and
compares the returned API rows in order, including NULLs and duplicates.
[A06](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/a06_nulls_follow_aggregate.ost)
counts a zero commission in the average and excludes NULL commissions.
[A07](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/a07_empty_input_set.ost)
returns one row with zero employees, NULL payroll and NULL average salary for an empty department. B07 joins the SCOTT base tables directly with
`emp.sal BETWEEN salgrade.losal AND salgrade.hisal`. B08b restricts the result
to bonus recipients and aligns the separate pet count by employee. In
[B20](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b20_having_on_one_side_measure.ost),
filtering jobs to more than one department keeps CLERK and MANAGER, each in
three departments. Four SALESMAN employees share a single department.
B02 filters employee measures by the joined department location. B04 counts
three departments containing clerks. In [B18](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b18_filter_restricts_one_side_measure.ost)
the salary filter leaves two clerks across two departments, both with
`sal > 1000` and with its equivalent `NOT (sal <= 1000)`.

Ossie B07 supplies its range in the query's `ON` clause. To reuse that
condition in Métis semantic queries, declare a model-level vendor extension
alongside the ordinary employee-to-department relationship.

```yaml
nonportable_extensions:
  - vendor_name: METIS
    data: {kind: range_relationship, name: emp_salary_grade, from: emp, value: sal, to: salgrade, lower: losal, upper: hisal}
```

The three operands must be numeric fields bound to source columns of the
same name. Both bounds are inclusive. A NULL operand or a reversed interval
produces no match. Intervals may overlap. A scoped employee metric contributes
once per employee in each matching group, and once per employee in a total
filtered to multiple grades. Department and grade metrics use their own primary
keys. The 0.2 and 0.3 migration preserves this Métis extension.
See the upstream [three-way join](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b07_three_way_join_fan_out.ost) and [chasm trap](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b08_many_to_many_chasm_trap.ost) cases.

### Self joins and many-to-many aggregates

Give each role a dataset name and bind both datasets to the same physical
table. In the [SCOTT fixture](../../../tests/engine/duckdb/testdata/scott_multihop.yaml),
`report` and `emp` both read `scott.emp` and declare `empno` as their primary
key. An ordinary relationship joins `report.mgr` to `emp.empno`. A semantic
query can then group by `report.job` and request both roles' measures.
To select the matched rows of an inner join, apply `is_not_null` filters on
both `report.empno` and `emp.empno`. These filters also apply when querying
totals without dimensions. In [B05](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b05_manager_counted_once.ost),
four salespeople have the same manager and contribute one manager salary of 2,850.
In [B09](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b09_inner_join_matched_rows.ost),
13 reports with a matching manager contribute 24,025 in salary, and their six
managers contribute 19,275.

When the equality columns can repeat on both sides, declare a model-level
Métis extension. The two lists pair by position and refer to source columns
of the same name as their declared fields.

```yaml
nonportable_extensions:
  - vendor_name: METIS
    data: {kind: many_to_many_relationship, name: department_colleagues, from: emp, from_columns: [deptno], to: colleague, to_columns: [deptno]}
```

The planner treats both directions as potentially multiplying rows. Each
scoped aggregate counts a home primary key once per output group. B08 uses
this edge for employees and colleagues in the same department. B08a uses the
same declaration on `report.mgr = pet.empno` to aggregate both wages and pet
ages by species. Migration preserves the declaration between 0.2 and 0.3.

### Ungrouped totals with unmatched rows

For an ungrouped query that requests measures from two related datasets,
choose which source rows contribute using the existing field filters. A
non-null primary-key filter on one role retains all its rows. Each measure
from the other role then sees only rows that match the preserved role.
Leaving both roles unfiltered gives each measure its full home population.
For the SCOTT employee-to-pet relationship, the pinned results are:

| Population | Fields filtered with `is_not_null` | Employee count | Pet count | Sum of pet ages |
| --- | --- | ---: | ---: | ---: |
| Inner (B09a) | `emp.empno`, `pet.pname` | 5 | 7 | 30 |
| Left (B10a), preserve employees | `emp.empno` | 14 | 7 | 30 |
| Right (B11a), preserve pets | `pet.pname` | 5 | 8 | 34 |
| Full (B12a), preserve both | None | 14 | 8 | 34 |

Each aggregate counts real input rows by its own primary key. When no pets
match a preserved employee, the matched pet count is zero and the matched
sum of ages is NULL. The same cases cover employees and managers in B09–B12.
See the upstream [left](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b10_left_join_null_padding.ost),
[right](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b11_right_join_keeps_non_managers.ost)
and [full outer join](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b12_full_join_each_row_once.ost) cases.

### Payroll per department and empty department groups

A 0.3 model can declare a floating-point ratio of two dataset measures. For
example, the SCOTT fixture defines the following metric.

```yaml
- name: salary_per_department
  datatype: Float
  expression: {sql: CAST(AGG(emp.sum_sal) AS DOUBLE) / AGG(dept.dept_count)}
```

Select the metric by name in a structured query. The numerator sums each
employee's salary once per output group. The denominator counts each department
once in that group. Dividing the completed aggregates also works when the
request returns only the ratio.

| Ossie case | Structured query population | Departments | Employees | Payroll | Payroll per department |
| --- | --- | ---: | ---: | ---: | ---: |
| B14 | Require both `dept.deptno` and `emp.empno` with `is_not_null` | 3 | 14 | 29,025 | 9,675 |
| B15 | Require only `dept.deptno` with `is_not_null` | 4 | 14 | 29,025 | 7,256.25 |
| B16 | Preserve departments as in B15 and use clerk measures | 4 | 4 | 4,150 | 1,037.50 |

For B16 the fixture models the employee condition in the left join's `ON`
clause using the METIS pre-aggregation `definition_filter` on the employee
count and payroll measures. Only employees whose job is CLERK contribute.
The department count includes departments with no clerks. Import and export
preserve the local filter and its effect on direct AGG aliases and ratios.

For B17, group by `dept.dname` and request `employees`, `salary` and
`average_salary`. Include the metric filter `departments > 0` to retain every
group supplied by the department table, including groups with no employee
rows. The department count can stay out of the projection. OPERATIONS returns
0 employees, NULL payroll and NULL average salary. An employee earning zero
contributes to headcount and yields zero payroll in an otherwise empty group.

The four pinned reference queries cover [matched departments](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b14_ratio_across_relations.ost),
[all departments](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b15_left_join_changes_ratio.ost),
[clerk payroll](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b16_on_filter_keeps_left_rows.ost)
and [grouped empty inputs](https://github.com/apache/ossie/blob/9628b7203ea944134e6ae3b62dacecc60ed6bb42/compliance/query/b17_left_join_empty_group.ost).

### Cartesian products and repeated filter keys

The pinned DuckDB comparison covers all 28 named scenarios in the 20 Ossie B
scripts. B13 and B13a declare a Cartesian product between two named dataset
roles using a model-level Métis extension. For example:

```yaml
nonportable_extensions:
  - vendor_name: METIS
    data: {kind: cross_relationship, name: employee_pet_pairs, from: emp, to: all_pets}
```

For an ungrouped product, require both roles' primary keys with
`is_not_null` so each home scan includes the other relation. The emitted
CROSS JOIN has no equality condition. Each scoped measure contributes once
per home primary key. The 14 employees and eight pets in B13a generate 112
pairs, with payroll 29,025 and pet ages totaling 34. If either relation is
empty, both counts are zero and both sums are NULL.

B19 filters `colleague.job = SALESMAN` through the nonunique department
key and groups salary by `emp.job`. Four matching salespeople in one
department contribute one membership match per employee after deduplication.
B01 uses the ordinary employee-to-department relationship and B06 groups the
salary-range match by department. B03 uses a single structured query with
`"top_n": {"dimension": "emp.deptno", "metric": "salary", "limit": 2}`.
Core ranks departments by total salary, selects at most two keys, and filters
employee rows by those keys before grouping by job. The rank and the outer
aggregation execute in one SQL statement and share a data-policy decision.
Outer query filters affect only the final population. Equal scores are ordered
by ascending dimension key. A selected NULL key matches no outer rows under
SQL membership semantics. The outer query's order and limit apply independently.


## Filtering rows against a metric

A structured query can compare a dimension value on each source row with
an aggregate from the same model. For example, request the employee count
grouped by department and include this field to count employees earning more
than their own department average (A14).

```json
{"metric_comparison":{"field":"emp.sal","operator":"gt","metric":"average_salary","partition_by":"emp.deptno"}}
```

Omit `partition_by` for the company-wide average (A11). The threshold uses its
own population and shares the outer query's data policy. Outer row filters
do not restrict the threshold. The partition uses SQL equality, so a NULL
partition key has no matching benchmark. A NULL salary or threshold does
not pass the comparison. Both scopes execute in one SQL statement.

## Grand totals and aggregation over group results

Use `"include_total": true` on a grouped metric query to return the detail
groups and one grand total. Core computes the total independently over the
same filtered population. A real NULL-key group and the grand total can both
appear. Ordering and the row limit apply to the combined result. A09 returns
14 employees with a company average of 29,025 / 14.

To return labeled numeric results at different grains, select `metric_rows`:

```json
{
  "metric_rows": [
    {"label": "avg payroll per dept", "metric": "salary", "average_over": "emp.deptno"},
    {"label": "avg salary per emp", "metric": "average_salary"}
  ],
  "order_by": [{"field": "metric", "direction": "asc"}]
}
```

The result columns are `metric` (string label) and `amount` (floating point).
Each row has its own aggregation grain. In A12 the first row averages the
completed department payrolls, giving 9,675. The second evaluates the
employee average directly. Shared row filters, metric comparisons and data
policies apply to each branch. These layouts execute in one SQL statement.
Run the four driver-level upstream comparisons with `OSSIE_GIT_DIR` set and
`CGO_ENABLED=1 go test -tags duckdb ./tests/engine/duckdb -run TestOssieQueryMetricsScopes -count=1`.

## Reproducing the dbt revenue case

Run from the repository root with the built CLI on PATH.

```sh
dir=tests/conformance/upstream/dbt
out=$(mktemp -d)
metis model migrate --to 0.2.0.dev0 \
  --model "$dir/evidence/basic/osi_document.json" \
  --dbt-receipt "$dir/evidence/acceptance.json" --dbt-case basic \
  --dbt-review "$dir/basic-review.json" > "$out/basic.json"
metis model migrate --model "$out/basic.json" --to 0.3.0.dev0 > "$out/portable.json"
metis model migrate --model "$out/portable.json" --to 0.2.0.dev0 > "$out/runtime.json"
metis query compile --model "$out/runtime.json" --dialect DUCKDB --metric revenue --dimension region
CGO_ENABLED=1 go test -tags duckdb ./cmd/metis -run '^TestMigratedDBTRevenueByRegion$' -count=1
```

A reviewer supplies physical column types and metric output types using the
original dbt model. The review names the SHA-256 of both that source and the
native export. The importer checks both against the selected successful capture,
rejects recorded converter losses, retains existing model definitions and adds
the reviewed fields. The review and capture are trusted author inputs. Supply
the capture for the intended generation, especially when a later failed dbt run
left an older export on disk.

The database regression uses the original dbt orders and customers fixtures.
APAC has orders of 50 and 70, and EMEA has one order of 80. The test executes
the compiled query after the reviewed import and portable round trip and checks
both regional totals. The export retains the three-part physical source names.
For a ClickHouse deployment, add the following property to a copy of the
review after confirming both physical tables contain the intended data:

```json
{"target_sources":{"orders":"demo.orders","customers":"demo.customers"}}
```

Repeat the import using that review and run `model compatibility` with the
regional revenue query. The two-part source names compile on all three built-in
dialects. Physical execution requires tables at the reviewed locations.

For the native window and visibility examples, use `model compatibility` with
the corresponding file, receipt and case. The report identifies the affected
assets from the producer diagnostics. A successful capture with no reported loss
still needs review before migration.
