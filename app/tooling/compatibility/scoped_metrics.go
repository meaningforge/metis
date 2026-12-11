package compatibility

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/meaningforge/metis/ossie"
)

// The 0.2 runtime exposes model-level metrics. Keep only the scope and AGG
// edges that cannot be inferred from their executable aggregate expressions.
type metricScopes ossie.MetricScopes

var metricRef = regexp.MustCompile(`^AGG\(([a-z_][a-z0-9_]*)\.([a-z_][a-z0-9_]*)\)$`)

func portableSQL(metric map[string]any) string {
	expr, _ := metric["expression"].(map[string]any)
	if len(expr) != 1 {
		return ""
	}
	sql, _ := expr["sql"].(string)
	return sql
}

func flattenDatasetMetrics(model map[string]any) ([]*metricScopes, error) {
	var scopes []*metricScopes
	for _, ds := range rows(model, "datasets") {
		if _, ok := ds["metrics"]; !ok {
			continue
		}
		scope, err := flattenHomeMetrics(model, ds)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			scopes = append(scopes, scope)
		}
	}
	return scopes, nil
}

func flattenHomeMetrics(model, ds map[string]any) (*metricScopes, error) {
	dataset := ds["name"].(string)
	meta := &metricScopes{Kind: ossie.MetricScopeKind, Dataset: dataset, Refs: map[string]string{}}
	taken := map[string]bool{}
	for _, f := range rows(ds, "fields") {
		taken[f["name"].(string)] = true
	}
	root := rows(model, "metrics")
	rootNames := map[string]bool{}
	for _, m := range root {
		rootNames[m["name"].(string)] = true
	}
	locals := map[string]map[string]any{}
	for _, m := range rows(ds, "metrics") {
		filter, err := takeScopedDefinitionFilter(m, false)
		if err != nil {
			return nil, err
		}
		if err := checkPortableAsset(m); err != nil {
			return nil, err
		}
		if filter != nil {
			m["custom_extensions"] = filter
		}
		name := m["name"].(string)
		target := dataset + "__" + name
		if taken[name] || rootNames[target] {
			return nil, fmt.Errorf("scoped metric name collision: %s.%s", dataset, name)
		}
		taken[name] = true
		sql := portableSQL(m)
		if sql == "COUNT(*)" {
			// A primary key is non-null. Counting any of its columns binds COUNT(*)
			// to this dataset in 0.2, even in a model with multiple datasets.
			key, _ := ds["primary_key"].([]any)
			if len(key) == 0 {
				return nil, fmt.Errorf("COUNT(*) on %s requires a home primary key", dataset)
			}
			column := key[0].(string)
			if meta.CountRows == nil {
				meta.CountRows = map[string]string{}
			}
			meta.CountRows[name] = column
			sql = "COUNT(" + column + ")"
		}
		agg, ok := ossie.ParseColumnAggregate(sql)
		if !ok || agg.Dataset != "" {
			return nil, fmt.Errorf("unsupported scoped aggregate %s.%s", dataset, name)
		}
		m["name"] = target
		m["expression"] = map[string]any{"sql": agg.SQL(dataset)}
		locals[name] = m
		meta.Locals = append(meta.Locals, name)
	}
	delete(ds, "metrics")
	if len(locals) == 0 {
		return nil, nil
	}
	for _, m := range root {
		ref := metricRef.FindStringSubmatch(portableSQL(m))
		if ref == nil || ref[1] != dataset {
			continue
		}
		local := locals[ref[2]]
		if local == nil {
			return nil, fmt.Errorf("unresolved dataset metric %s.%s", ref[1], ref[2])
		}
		if local["datatype"] != m["datatype"] {
			return nil, fmt.Errorf("AGG alias %v must match its measure's output type", m["name"])
		}
		if filter := local["custom_extensions"]; filter != nil {
			m["custom_extensions"] = filter
		}
		meta.Refs[m["name"].(string)] = ref[2]
		m["expression"] = maps.Clone(local["expression"].(map[string]any))
	}
	list, _ := model["metrics"].([]any)
	for _, name := range meta.Locals {
		list = append(list, locals[name])
	}
	model["metrics"] = list
	return meta, nil
}

func takeScopeExtension(model map[string]any) ([]*metricScopes, error) {
	var scopes []*metricScopes
	seen := map[string]bool{}
	for _, ext := range rows(model, "custom_extensions") {
		if ext["vendor_name"] != string(ossie.MetisExtensionVendor) {
			return nil, nil
		}
		data := ext["data"].(string)
		var meta metricScopes
		dec := json.NewDecoder(strings.NewReader(data))
		dec.DisallowUnknownFields()
		if !json.Valid([]byte(data)) || dec.Decode(&meta) != nil || meta.Kind != ossie.MetricScopeKind {
			return nil, nil
		}
		if !identifier.MatchString(meta.Dataset) || len(meta.Locals) == 0 || seen[meta.Dataset] {
			return nil, fmt.Errorf("invalid or repeated metric scope for %q", meta.Dataset)
		}
		seen[meta.Dataset] = true
		scopes = append(scopes, &meta)
	}
	if len(scopes) > 0 {
		delete(model, "custom_extensions")
	}
	return scopes, nil
}

func (s metricScopes) restore(model map[string]any) error {
	var ds map[string]any
	for _, candidate := range rows(model, "datasets") {
		if candidate["name"] == s.Dataset {
			ds = candidate
			break
		}
	}
	if ds == nil {
		return fmt.Errorf("metric scope dataset changed")
	}
	for _, name := range s.ReversedRelationships {
		var found bool
		for _, rel := range rows(model, "relationships") {
			if rel["name"] == name {
				if rel["cardinality"] != nil {
					return fmt.Errorf("duplicate reversed relationship %s", name)
				}
				reverseRelationship(rel)
				rel["cardinality"] = "OneToMany"
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("missing reversed relationship %s", name)
		}
	}
	byName := map[string]map[string]any{}
	for _, m := range rows(model, "metrics") {
		byName[m["name"].(string)] = m
	}
	for name := range s.CountRows {
		if !slices.Contains(s.Locals, name) {
			return fmt.Errorf("unknown row-count measure %s", name)
		}
	}
	scopedNames := map[string]bool{}
	locals := map[string]map[string]any{}
	used := map[string]bool{}
	for _, f := range rows(ds, "fields") {
		used[f["name"].(string)] = true
	}
	var localMetrics []any
	for _, name := range s.Locals {
		runtimeName := s.Dataset + "__" + name
		m := byName[runtimeName]
		if !identifier.MatchString(name) || used[name] || m == nil {
			return fmt.Errorf("missing or conflicting scoped metric %s", name)
		}
		used[name] = true
		sql := portableSQL(m)
		agg, ok := ossie.ParseColumnAggregate(sql)
		if !ok || agg.Dataset != s.Dataset {
			return fmt.Errorf("invalid runtime aggregate for %s", runtimeName)
		}
		scopedNames[runtimeName] = true
		locals[name] = m
		restored := maps.Clone(m)
		restored["name"] = name
		localSQL := agg.SQL("")
		if column, ok := s.CountRows[name]; ok {
			key, _ := ds["primary_key"].([]any)
			if agg.Function != "COUNT" || agg.Column != column || !slices.Contains(key, any(column)) {
				return fmt.Errorf("row-count metric %s diverged from its home primary key", runtimeName)
			}
			localSQL = "COUNT(*)"
		}
		restored["expression"] = map[string]any{"sql": localSQL}
		localMetrics = append(localMetrics, restored)
	}
	for _, alias := range slices.Sorted(maps.Keys(s.Refs)) {
		name := s.Refs[alias]
		m, local := byName[alias], locals[name]
		if scopedNames[alias] || m == nil || local == nil || portableSQL(m) != portableSQL(local) || m["datatype"] != local["datatype"] {
			return fmt.Errorf("AGG alias %s diverged from scoped metric %s", alias, name)
		}
		if !reflect.DeepEqual(m["nonportable_extensions"], local["nonportable_extensions"]) {
			return fmt.Errorf("AGG alias %s has a different definition filter from its scoped metric", alias)
		}
		delete(m, "nonportable_extensions")
		m["expression"] = map[string]any{"sql": "AGG(" + s.Dataset + "." + name + ")"}
	}
	var root []any
	for _, m := range rows(model, "metrics") {
		if !scopedNames[m["name"].(string)] {
			root = append(root, m)
		}
	}
	ds["metrics"] = localMetrics
	if len(root) == 0 {
		delete(model, "metrics")
	} else {
		model["metrics"] = root
	}
	return nil
}
