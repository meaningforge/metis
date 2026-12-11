package compatibility

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/meaningforge/metis/ossie"
	"go.yaml.in/yaml/v3"
)

// This subset has the same field resolution and aggregate semantics in both
// snapshots. A general ANSI expression is not portable OSSIE_SQL_2026.
var identifier = regexp.MustCompile("^[a-z_][a-z0-9_]*$")
var extractYear = regexp.MustCompile(`^EXTRACT\(YEAR FROM ([a-z_][a-z0-9_]*)\)$`)

func rows(obj map[string]any, key string) []map[string]any {
	raw, _ := obj[key].([]any)
	var out []map[string]any
	for _, v := range raw {
		out = append(out, v.(map[string]any))
	}
	return out
}

func translateExpression(asset map[string]any, forward bool) (string, error) {
	e := asset["expression"].(map[string]any)
	var sql string
	if forward {
		ds := rows(e, "dialects")
		if len(ds) != 1 || ds[0]["dialect"] != "ANSI_SQL" {
			return "", fmt.Errorf("%v requires one ANSI_SQL expression", asset["name"])
		}
		sql = ds[0]["expression"].(string)
		asset["expression"] = map[string]any{"sql": sql}
	} else {
		if len(e) != 1 || e["sql"] == nil {
			return "", fmt.Errorf("%v requires a single portable sql expression", asset["name"])
		}
		sql = e["sql"].(string)
		asset["expression"] = map[string]any{"dialects": []any{map[string]any{"dialect": "ANSI_SQL", "expression": sql}}}
	}
	return sql, nil
}

// MigrateSimple converts one standalone model with identity-bound keys and simple
// column aggregate metrics. Unsupported constructs require an explicit model review.
func MigrateSimple(raw []byte) ([]byte, error) {
	r, _, err := Inspect(raw)
	if err != nil {
		return nil, err
	}
	if r.Schema != "passed" {
		return nil, fmt.Errorf("source must pass a pinned standalone core schema")
	}
	forward := r.Version == ossie.SupportedSpecVersion
	if !forward && r.Version != "0.3.0.dev0" {
		return nil, fmt.Errorf("no simple migration for %s", r.Version)
	}
	var obj map[string]any
	if json.Valid(raw) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&obj); err != nil {
			return nil, err
		}
	} else if err := yaml.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if forward {
		models := rows(obj, "semantic_model")
		if r.Load != "passed" || len(models) != 1 {
			return nil, fmt.Errorf("expected one loadable semantic model")
		}
		obj = models[0]
	} else {
		delete(obj, "version")
	}
	relationshipExtensions, err := takeRelationshipExtensions(obj, forward)
	if err != nil {
		return nil, err
	}
	var scopes []*metricScopes
	if forward {
		scopes, err = takeScopeExtension(obj)
	} else {
		scopes, err = flattenDatasetMetrics(obj)
	}
	if err != nil {
		return nil, err
	}
	if !forward && scopes != nil {
		for _, rel := range rows(obj, "relationships") {
			if rel["cardinality"] == "OneToMany" {
				reverseRelationship(rel)
				scopes[0].ReversedRelationships = append(scopes[0].ReversedRelationships, rel["name"].(string))
				delete(rel, "cardinality")
			}
		}
	}
	if err := translateModel(obj, forward, scopes); err != nil {
		return nil, err
	}
	var extensions []any
	if forward {
		if len(relationshipExtensions) > 0 {
			obj["nonportable_extensions"] = relationshipExtensions
		}
	} else {
		extensions = relationshipExtensions
	}
	for _, scope := range scopes {
		if forward {
			if err := scope.restore(obj); err != nil {
				return nil, err
			}
		} else {
			data, err := json.Marshal(scope)
			if err != nil {
				return nil, err
			}
			extensions = append(extensions, map[string]any{"vendor_name": "METIS", "data": string(data)})
		}
	}
	if len(extensions) > 0 {
		obj["custom_extensions"] = extensions
	}
	if forward {
		obj["version"] = "0.3.0.dev0"
	} else {
		obj = map[string]any{"version": ossie.SupportedSpecVersion, "semantic_model": []any{obj}}
	}
	output, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return nil, err
	}
	checked, _, err := Inspect(output)
	if err != nil {
		return nil, err
	}
	if checked.Schema != "passed" || (!forward && checked.Load != "passed") {
		return nil, fmt.Errorf("target validation failed: %v", checked.Findings)
	}
	return append(output, '\n'), nil
}

// Only identity-bound keys and measure inputs are portable across these two
// name-resolution contracts. Other projected fields may alias a source column.
type tableShape struct {
	fields map[string]string
	types  map[string]any
	keys   [][]any
}

// YAML's generic decoder rounds fractional numbers and coerces timestamps.
// JSON input keeps their exact representations through Decoder.UseNumber.
func checkContext(v any) error {
	switch value := v.(type) {
	case float64, time.Time:
		return fmt.Errorf("use JSON input to preserve fractional or timestamp metadata exactly")
	case map[string]any:
		for _, child := range value {
			if err := checkContext(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range value {
			if err := checkContext(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkPortableAsset(a map[string]any) error {
	if err := checkContext(a["ai_context"]); err != nil {
		return err
	}
	name, _ := a["name"].(string)
	if !identifier.MatchString(name) {
		return fmt.Errorf("unsupported asset identifier %q", name)
	}
	for _, k := range []string{"custom_extensions", "nonportable_extensions"} {
		if _, ok := a[k]; ok {
			return fmt.Errorf("%s.%s requires explicit review", name, k)
		}
	}
	return nil
}

func (t tableShape) identityKey(raw []any) error {
	if len(raw) == 0 {
		return fmt.Errorf("empty key")
	}
	seen := map[string]bool{}
	for _, v := range raw {
		name := v.(string)
		if t.fields[name] != name || seen[name] {
			return fmt.Errorf("unknown, aliased or repeated key %q", name)
		}
		seen[name] = true
	}
	return nil
}

func translateTable(ds map[string]any, forward bool) (tableShape, error) {
	t := tableShape{fields: map[string]string{}, types: map[string]any{}}
	if err := checkPortableAsset(ds); err != nil {
		return t, err
	}
	if _, ok := ds["metrics"]; ok {
		return t, fmt.Errorf("dataset-scoped metrics require scope-aware migration")
	}
	for _, part := range strings.Split(ds["source"].(string), ".") {
		if !identifier.MatchString(part) {
			return t, fmt.Errorf("source outside supported table-name subset")
		}
	}
	for _, f := range rows(ds, "fields") {
		if err := checkPortableAsset(f); err != nil {
			return t, err
		}
		name := f["name"].(string)
		sql, err := translateExpression(f, forward)
		if err != nil {
			return t, err
		}
		if !identifier.MatchString(sql) {
			if err := translateYearField(f, sql, forward); err != nil {
				return t, err
			}
		}
		if _, ok := t.fields[name]; ok {
			return t, fmt.Errorf("duplicate field %s", name)
		}
		t.fields[name] = sql
		t.types[name] = f["datatype"]
	}
	if pk, ok := ds["primary_key"].([]any); ok {
		t.keys = append(t.keys, pk)
	}
	if keys, ok := ds["unique_keys"].([]any); ok {
		for _, key := range keys {
			t.keys = append(t.keys, key.([]any))
		}
	}
	for _, key := range t.keys {
		if err := t.identityKey(key); err != nil {
			return t, err
		}
	}
	return t, nil
}

// The portable form is SQL-standard EXTRACT. The runtime expression parser
// recognizes the corresponding single-argument YEAR function.
func translateYearField(field map[string]any, sql string, forward bool) error {
	if field["datatype"] == "Integer" {
		if forward {
			if column, ok := ossie.YearColumn(sql); ok {
				field["expression"] = map[string]any{"sql": "EXTRACT(YEAR FROM " + column + ")"}
				return nil
			}
		} else if match := extractYear.FindStringSubmatch(sql); match != nil {
			rows(field["expression"].(map[string]any), "dialects")[0]["expression"] = "YEAR(" + match[1] + ")"
			return nil
		}
	}
	return fmt.Errorf("field %v requires a simple source column or integer year extraction", field["name"])
}

func reverseRelationship(rel map[string]any) {
	rel["from"], rel["to"] = rel["to"], rel["from"]
	rel["from_columns"], rel["to_columns"] = rel["to_columns"], rel["from_columns"]
}

func translateModel(obj map[string]any, forward bool, scopes []*metricScopes) error {
	if err := checkPortableAsset(obj); err != nil {
		return err
	}
	tables := map[string]tableShape{}
	for _, ds := range rows(obj, "datasets") {
		name := ds["name"].(string)
		if _, ok := tables[name]; ok {
			return fmt.Errorf("duplicate dataset %s", name)
		}
		t, err := translateTable(ds, forward)
		if err != nil {
			return err
		}
		tables[name] = t
	}
	for _, rel := range rows(obj, "relationships") {
		if err := checkPortableAsset(rel); err != nil {
			return err
		}
		if c, ok := rel["cardinality"]; ok && c != "ManyToOne" {
			return fmt.Errorf("unsupported relationship cardinality %v", c)
		}
		from, to := tables[rel["from"].(string)], tables[rel["to"].(string)]
		fk, pk := rel["from_columns"].([]any), rel["to_columns"].([]any)
		if err := from.identityKey(fk); err != nil {
			return err
		}
		unique := false
		for _, k := range to.keys {
			if reflect.DeepEqual(k, pk) {
				unique = true
				break
			}
		}
		if len(fk) != len(pk) || !unique {
			return fmt.Errorf("relationship %s requires aligned columns and a declared unique target key", rel["name"])
		}
		delete(rel, "cardinality") // ManyToOne is the upstream default.
	}
	if !forward {
		if err := normalizeColumnRatios(obj, tables, scopes); err != nil {
			return err
		}
	}
	names := scopedMetricNames(scopes)
	for _, m := range rows(obj, "metrics") {
		_, scoped := names[m["name"].(string)]
		if err := checkMetricAsset(m, scoped, forward); err != nil {
			return err
		}
		sql, err := translateExpression(m, forward)
		if err != nil {
			return err
		}
		if formula, err := translateScopedFormula(m, sql, names, forward); err != nil {
			return err
		} else if formula {
			continue
		}
		agg, ok := ossie.ParseColumnAggregate(sql)
		if !ok || agg.Dataset == "" {
			return fmt.Errorf("metric %v requires a qualified SUM, COUNT or AVG(CAST(field AS DOUBLE))", m["name"])
		}
		t := tables[agg.Dataset]
		dt := t.types[agg.Column]
		if t.fields[agg.Column] != agg.Column || (agg.Function != "COUNT" && dt != "Integer" && dt != "Decimal" && dt != "Float") {
			return fmt.Errorf("unsupported aggregate input %s.%s", agg.Dataset, agg.Column)
		}
		if agg.Function == "AVG" && m["datatype"] != nil && m["datatype"] != "Float" {
			return fmt.Errorf("floating average %v requires Float output", m["name"])
		}
	}
	return nil
}

// CheckMigration uses the same conversion and target validation as model migrate.
func (r *Report) CheckMigration(raw []byte) {
	if r.Schema != "passed" {
		return
	}
	if r.Version == "0.1.1" {
		status := "inspection_only"
		if r.ConversionLoss == "none_reported" {
			status = "requires_dbt_review"
		}
		if r.ConversionLoss == "reported" {
			status = "blocked_by_producer_loss"
		}
		r.Migration = &MigrationCheck{Target: ossie.SupportedSpecVersion, Status: status}
		return
	}
	target := ossie.SupportedSpecVersion
	if r.Version == target {
		target = "0.3.0.dev0"
	}
	check := MigrationCheck{Target: target, Status: "supported"}
	if _, err := MigrateSimple(raw); err != nil {
		check.Status = "unsupported"
		check.Detail = err.Error()
	}
	r.Migration = &check
}
