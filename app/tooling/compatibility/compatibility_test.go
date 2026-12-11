package compatibility

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func fixture(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPinnedUpstreamRoundTrip(t *testing.T) {
	raw := fixture(t, "testdata/minimal.json")
	current, err := MigrateSimple(raw)
	if err != nil {
		t.Fatal(err)
	}
	report, doc, err := Inspect(current)
	if err != nil || doc == nil || report.Load != "passed" || report.Schema != "passed" {
		t.Fatalf("%+v %v", report, err)
	}
	out, err := MigrateSimple(current)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err = json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatal("lost upstream model content")
	}
	for _, expr := range []string{"AGG(orders.order_count)", "COUNT(orders.missing)", "COUNT(source.order_id)"} {
		input := bytes.Replace(raw, []byte("COUNT(orders.order_id)"), []byte(expr), 1)
		if _, err := MigrateSimple(input); err == nil {
			t.Fatalf("accepted %s", expr)
		}
	}
}

func TestCapturedLossAndReview(t *testing.T) {
	dir := "../../../tests/conformance/upstream/dbt"
	receipt := fixture(t, filepath.Join(dir, "evidence/acceptance.json"))
	review := fixture(t, filepath.Join(dir, "basic-review.json"))
	for _, name := range []string{"basic", "window", "visibility"} {
		raw := fixture(t, filepath.Join(dir, "evidence", name, "osi_document.json"))
		r, _, err := Inspect(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err = r.ApplyDBTReceipt(receipt, name); err != nil {
			t.Fatal(err)
		}
		if r.Schema != "passed" || r.Load != "unsupported_version" {
			t.Fatalf("%+v", r)
		}
		if err := r.ApplyDBTReceipt(receipt, "invalid"); err == nil {
			t.Fatal("accepted failed invocation")
		}
		out, err := MigrateDBT(raw, receipt, review, name)
		if name == "basic" {
			if err != nil {
				t.Fatal(err)
			}
			target, _, err := Inspect(out)
			if err != nil || target.Load != "passed" {
				t.Fatalf("%+v %v", target, err)
			}
			if _, err = MigrateDBT(raw, receipt, bytes.Replace(review, []byte(r.InputSHA256), []byte("stale"), 1), name); err == nil {
				t.Fatal("accepted stale review")
			}
		} else if err == nil || !strings.Contains(err.Error(), "conversion loss") || r.ConversionLoss != "reported" {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestBadDocuments(t *testing.T) {
	for _, input := range []string{"", "version: unknown", "version: 0.3.0.dev0\nsemantic_model: []", "version: 0.3.0.dev0\n---\nversion: 0.1.1", "version: 0.1.1\nversion: 0.3.0.dev0"} {
		r, _, err := Inspect([]byte(input))
		if err != nil || r.Schema == "passed" || len(r.Findings) == 0 {
			t.Fatalf("%q: %+v %v", input, r, err)
		}
	}
}

func TestMigrationPreservesJSONContextAndRejectsNonportableExtensions(t *testing.T) {
	raw := fixture(t, "testdata/minimal.json")
	const exact = "0.10000000000000000000001"
	withContext := bytes.Replace(raw, []byte(`"name": "minimal",`), []byte(`"name":"minimal","ai_context":{"weight":`+exact+`},`), 1)
	out, err := MigrateSimple(withContext)
	if err != nil || !bytes.Contains(out, []byte(exact)) {
		t.Fatalf("lost exact metadata: %v", err)
	}
	extended := bytes.Replace(raw, []byte(`"name": "minimal",`), []byte(`"name":"minimal","nonportable_extensions":[{"vendor_name":"EXAMPLE","data":{"mode":"required"}}],`), 1)
	r, _, err := Inspect(extended)
	if err != nil || r.Schema != "passed" {
		t.Fatalf("upstream schema: %+v %v", r, err)
	}
	r.CheckMigration(extended)
	if r.Migration.Status != "unsupported" || !strings.Contains(r.Migration.Detail, "nonportable_extensions") {
		t.Fatalf("%+v", r.Migration)
	}
}

func TestScopedMetricMigration(t *testing.T) {
	raw := fixture(t, "testdata/scoped.json")
	runtime, err := MigrateSimple(raw)
	if err != nil {
		t.Fatal(err)
	}
	exported, err := MigrateSimple(runtime)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(exported, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("scope round trip changed the model: %s", exported)
	}
	for _, tc := range []struct {
		input    []byte
		old, new string
	}{
		{raw, "AGG(orders.revenue)", "AGG(orders.amount)"},
		{raw, "AGG(orders.revenue)", "AGG(other.revenue)"},
		{raw, "SUM(amount)", "SUM(other.amount)"},
		{raw, "SUM(amount)", "AGG(source.measure)"},
		{raw, `"name":"total"`, `"name":"orders__revenue"`},
		{raw, `"name":"revenue"`, `"name":"amount"`},
		{runtime, "SUM(orders.amount)", "COUNT(orders.amount)"},
	} {
		input := bytes.Replace(tc.input, []byte(tc.old), []byte(tc.new), 1)
		if bytes.Equal(input, tc.input) {
			t.Fatalf("missing test substitution %s", tc.old)
		}
		if _, err := MigrateSimple(input); err == nil {
			t.Fatalf("accepted %s -> %s", tc.old, tc.new)
		}
	}
}

func TestScopedOneToManyRoundTrip(t *testing.T) {
	raw := fixture(t, "testdata/scoped_join.json")
	raw = bytes.Replace(raw, []byte("COUNT(amount)"), []byte("COUNT(*)"), 1)
	runtime, err := MigrateSimple(raw)
	if err != nil {
		t.Fatal(err)
	}
	output, err := MigrateSimple(runtime)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("cross-table round trip changed model: %s", output)
	}
}

func TestModelRelationshipMigration(t *testing.T) {
	raw := fixture(t, "../../../tests/engine/duckdb/testdata/scott_multihop.yaml")
	native, err := MigrateSimple(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := MigrateSimple(native)
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := yaml.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("relationship declarations changed on round trip: %s", out)
	}

	for _, tc := range []struct{ old, replacement string }{
		{"name: employee_pairs, from: emp, to: all_employees", "name: employee_pairs, from: emp, to: emp"},
		{"name: employee_pairs, from: emp", "name: employee_pairs, from_columns: [empno], from: emp"},
		{"upper: hisal", "typo: hisal"},
		{"upper: hisal", "upper: missing"},
		{"value: sal", "value: ename"},
		{"name: emp_salary_grade", "name: emp_to_dept"},
		{"from: emp, value", "from: salgrade, value"},
		{"to: salgrade, lower", "to: missing, lower"},
		{"lower: losal, ", ""},
		{"expression: {sql: hisal}", "expression: {sql: another_bound}"},
		{"to: colleague, to_columns", "to: colleague, typo"},
		{"to: colleague, to_columns: [deptno]", "to: colleague, to_columns: [deptno, empno]"},
		{"from_columns: [deptno], to: colleague, to_columns: [deptno]", "from_columns: [deptno, deptno], to: colleague, to_columns: [deptno, empno]"},
		{"to: colleague, to_columns: [deptno]", "to: colleague, to_columns: [missing]"},
		{"to: colleague,", "to: emp,"},
		{"name: department_colleagues", "name: report_to_manager"},
		{"name: mgr, datatype: Integer, expression: {sql: mgr}", "name: mgr, datatype: Integer, expression: {sql: manager_id}"},
	} {
		t.Run(tc.replacement, func(t *testing.T) {
			input := bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1)
			if _, err := MigrateSimple(input); err == nil {
				t.Fatalf("accepted invalid model with %q changed to %q", tc.old, tc.replacement)
			}
		})
	}
}

func TestFloatingAverageRejectsInvalidInputs(t *testing.T) {
	raw := fixture(t, "../../../tests/engine/duckdb/testdata/scott_multihop.yaml")
	for _, tc := range []struct{ before, after string }{
		{"AVG(CAST(sal AS DOUBLE))", "AVG(CAST(ename AS DOUBLE))"},
		{"AVG(CAST(sal AS DOUBLE))", "AVG(CAST(missing AS DOUBLE))"},
		{"AVG(CAST(sal AS DOUBLE))", "AVG(CAST(sal AS INTEGER))"},
		{"AVG(CAST(sal AS DOUBLE))", "AVG(CAST(emp.sal AS DOUBLE))"},
		{"datatype: Float", "datatype: Integer"},
	} {
		t.Run(tc.after, func(t *testing.T) {
			changed := bytes.ReplaceAll(raw, []byte(tc.before), []byte(tc.after))
			if _, err := MigrateSimple(changed); err == nil {
				t.Fatalf("accepted %s", tc.after)
			}
		})
	}
}

func TestScopedFormulaAndFilterMigration(t *testing.T) {
	raw := fixture(t, "../../../tests/engine/duckdb/testdata/scott_multihop.yaml")
	for _, tc := range []struct{ before, after string }{
		{"AGG(emp.sum_sal) AS DOUBLE", "AGG(emp.missing) AS DOUBLE"},
		{"/ AGG(dept.dept_count)", "/ AGG(dept.missing)"},
		{"salary_per_department, datatype: Float", "salary_per_department, datatype: Integer"},
		{"AGG(emp.sum_sal) + AGG(emp.sum_comm)", "AGG(emp.sum_sal) + AGG(emp.missing)"},
		{"COALESCE(AGG(emp.sum_comm), 0)", "COALESCE(emp__sum_comm, 0)"},
		{"EXTRACT(YEAR FROM hiredate)", "EXTRACT(YEAR FROM emp.hiredate)"},
		{"kind: definition_filter, filters:", "kind: definition_filter, typo:"},
		{"kind: definition_filter, filters:", "kind: definition_filter, stage: post_aggregation, filters:"},
		{"field: employee_job, operator: eq", "field: unknown_job, operator: eq"},
	} {
		t.Run(tc.after, func(t *testing.T) {
			changed := bytes.Replace(raw, []byte(tc.before), []byte(tc.after), 1)
			if _, err := MigrateSimple(changed); err == nil {
				t.Fatalf("accepted %s", tc.after)
			}
		})
	}
	native, err := MigrateSimple(raw)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(native, &doc); err != nil {
		t.Fatal(err)
	}
	for _, m := range rows(rows(doc, "semantic_model")[0], "metrics") {
		if m["name"] == "clerks" {
			delete(m, "custom_extensions")
		}
	}
	edited, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := MigrateSimple(edited); err == nil || !strings.Contains(err.Error(), "different definition filter") {
		t.Fatalf("re-export of divergent AGG alias returned %v", err)
	}
}

func TestDuckDBRelationsRequiresRepresentableHomeMeasures(t *testing.T) {
	for _, tc := range []struct{ path, reason string }{
		{"testdata/scoped.json", "requires a primary key"},
		{"../../../tests/engine/duckdb/testdata/scott_multihop.yaml", "additional semantics"},
	} {
		sql, err := DuckDBRelations(fixture(t, tc.path))
		if sql != "" || err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("%s: expected no DDL and %q, got %q, %v", tc.path, tc.reason, sql, err)
		}
	}
}
