package compatibility

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/meaningforge/metis/ossie"
)

// DuckDBRelations emits a standalone DuckDB relational binding of the dataset
// measures accepted by the 0.3 scope adapter. It does not open a database.
func DuckDBRelations(raw []byte) (string, error) {
	native, err := MigrateSimple(raw)
	if err != nil {
		return "", err
	}
	doc, err := ossie.NewLoader().Load(native)
	if err != nil {
		return "", fmt.Errorf("DuckDB relational export requires a 0.3.0.dev0 model: %w", err)
	}
	model := doc.SemanticModel[0]
	locals := map[string][]string{}
	for _, ext := range model.CustomExtensions {
		var scope ossie.MetricScopes
		if ext.VendorName == ossie.MetisExtensionVendor && json.Unmarshal([]byte(ext.Data), &scope) == nil && scope.Kind == ossie.MetricScopeKind {
			locals[scope.Dataset] = scope.Locals
		}
	}
	metrics := map[string]*ossie.Metric{}
	for i := range model.Metrics {
		m := &model.Metrics[i]
		metrics[m.Name] = m
	}

	// Names have passed MigrateSimple's identifier checks. Quote each component
	// so names that are also DuckDB keywords remain identifiers.
	quote := func(name string) string { return `"` + name + `"` }
	var ddl strings.Builder
	schema := quote(model.Name)
	fmt.Fprintf(&ddl, "BEGIN TRANSACTION;\nCREATE SCHEMA %s;\n", schema)
	// The single-label enum makes the operation available at bind time even
	// for empty groups. list_aggregate selects DuckDB's native result type.
	fmt.Fprintf(&ddl, `CREATE MACRO %s.agg(measure) AS
  list_aggregate(
    coalesce(list_transform(list(DISTINCT measure), lambda item: struct_extract(item, 'val')), []),
    enum_first(cast_to_type(NULL, first(measure).op))::VARCHAR
  );
`, schema)
	for _, ds := range model.Datasets {
		fields := make([]string, 0, len(ds.Fields)+len(locals[ds.Name]))
		for _, f := range ds.Fields {
			source := f.Expression.Dialects[0].Expression
			projection := "src." + quote(source)
			if column, ok := ossie.YearColumn(source); ok {
				projection = "YEAR(src." + quote(column) + ")"
			}
			fields = append(fields, projection+" AS "+quote(f.Name))
		}
		if len(locals[ds.Name]) > 0 && len(ds.PrimaryKey) == 0 {
			return "", fmt.Errorf("dataset %s requires a primary key for relational AGG", ds.Name)
		}
		keys := make([]string, len(ds.PrimaryKey))
		for i, k := range ds.PrimaryKey {
			keys[i] = "src." + quote(k)
		}
		for _, name := range locals[ds.Name] {
			m := metrics[ds.Name+"__"+name]
			if m == nil || len(m.CustomExtensions) > 0 {
				return "", fmt.Errorf("unsupported relational measure %s.%s with additional semantics", ds.Name, name)
			}
			a, ok := ossie.ParseColumnAggregate(m.Expression.Dialects[0].Expression)
			if !ok || a.Dataset != ds.Name {
				return "", fmt.Errorf("invalid relational measure %s.%s", ds.Name, name)
			}
			input := "src." + quote(a.Column)
			if a.Function == "AVG" {
				input = "CAST(" + input + " AS DOUBLE)"
			}
			op := "'" + strings.ToLower(a.Function) + "'"
			fields = append(fields, fmt.Sprintf("struct_pack(op := %s::ENUM(%s), id := row(%s), val := %s) AS %s", op, op, strings.Join(keys, ", "), input, quote(name)))
		}
		if len(fields) == 0 {
			return "", fmt.Errorf("empty relational dataset %s", ds.Name)
		}
		parts := strings.Split(ds.Source, ".")
		if len(parts) == 1 {
			// Keep a bare physical source in main after the model becomes the
			// search path, even when its dataset has the same name.
			parts = []string{"main", ds.Source}
		}
		for i, p := range parts {
			parts[i] = quote(p)
		}
		fmt.Fprintf(&ddl, "CREATE VIEW %s.%s AS\nSELECT\n  %s\nFROM %s AS src;\n", schema, quote(ds.Name), strings.Join(fields, ",\n  "), strings.Join(parts, "."))
	}
	fmt.Fprintf(&ddl, "COMMIT;\nSET search_path = '%s,main';\n", model.Name)
	return ddl.String(), nil
}
