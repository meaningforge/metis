package compatibility

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/meaningforge/metis/ossie"
)

// ApplyDBTReceipt reads the capture.py case format. The caller selects the
// invocation explicitly, because failed invocations can leave stale OSI bytes.
func (r *Report) ApplyDBTReceipt(raw []byte, name string) error {
	var capture struct {
		Cases map[string]struct {
			Exit        *int   `json:"dbt_exit"`
			Hash        string `json:"osi_sha256"`
			SourceHash  string `json:"source_sha256"`
			Diagnostics *[]struct {
				Data struct {
					Issue string `json:"issue_type"`
					Asset string `json:"element_name"`
				} `json:"data"`
				Info struct {
					Code string `json:"code"`
				} `json:"info"`
			} `json:"diagnostics"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &capture); err != nil {
		return err
	}
	c, ok := capture.Cases[name]
	if !ok || c.Exit == nil || *c.Exit != 0 || c.Hash != r.InputSHA256 || c.Diagnostics == nil {
		return fmt.Errorf("expected successful dbt case with matching artifact SHA-256 and diagnostics")
	}
	r.ProducerSourceSHA256 = c.SourceHash
	r.ConversionLoss = "none_reported"
	for _, d := range *c.Diagnostics {
		if d.Info.Code == "I078" || d.Data.Issue != "" {
			r.ConversionLoss = "reported"
			code := d.Data.Issue
			if code == "" {
				code = "DBT_CONVERTER_ISSUE"
			}
			r.Findings = append(r.Findings, Finding{Code: code, Asset: d.Data.Asset})
		}
	}
	return nil
}

// DBTReview records an author's reconciliation of a specific native export
// with its source definitions. Column names are physical source identifiers.
type DBTReview struct {
	TargetSources map[string]string                    `json:"target_sources,omitempty"`
	SourceSHA256  string                               `json:"source_sha256"`
	InputSHA256   string                               `json:"input_sha256"`
	Columns       map[string]map[string]ossie.DataType `json:"columns"`
	MetricTypes   map[string]ossie.DataType            `json:"metric_types"`
}

func MigrateDBT(raw, receipt, review []byte, name string) ([]byte, error) {
	r, _, err := Inspect(raw)
	if err != nil {
		return nil, err
	}
	if r.Version != "0.1.1" || r.Schema != "passed" {
		return nil, fmt.Errorf("expected a schema-valid native 0.1.1 export")
	}
	if err := r.ApplyDBTReceipt(receipt, name); err != nil {
		return nil, err
	}
	if r.ConversionLoss != "none_reported" {
		return nil, fmt.Errorf("dbt reported conversion loss: %v", r.Findings)
	}
	var fix DBTReview
	dec := json.NewDecoder(bytes.NewReader(review))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fix); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("expected one review document")
	}
	if fix.InputSHA256 != r.InputSHA256 || len(fix.SourceSHA256) != 64 || fix.SourceSHA256 != r.ProducerSourceSHA256 {
		return nil, fmt.Errorf("review does not match native export")
	}
	// Decode the shared model object only after checking the complete source schema.
	var src struct {
		Models   []ossie.SemanticModel `json:"semantic_model"`
		Dialects []string              `json:"dialects"`
		Vendors  []string              `json:"vendors"`
	}
	nativeDecoder := json.NewDecoder(bytes.NewReader(raw))
	nativeDecoder.UseNumber()
	if err := nativeDecoder.Decode(&src); err != nil {
		return nil, err
	}
	if len(src.Models) != 1 || len(src.Vendors) != 0 || len(src.Dialects) != 1 || src.Dialects[0] != "ANSI_SQL" {
		return nil, fmt.Errorf("expected one ANSI_SQL model without vendor declarations")
	}
	m := &src.Models[0]
	if len(m.CustomExtensions) > 0 || len(fix.Columns) != len(m.Datasets) || len(fix.MetricTypes) != len(m.Metrics) {
		return nil, fmt.Errorf("review must cover the complete model")
	}
	for dataset, table := range fix.TargetSources {
		if _, ok := fix.Columns[dataset]; !ok {
			return nil, fmt.Errorf("unknown dataset in target_sources: %s", dataset)
		}
		for _, p := range strings.Split(table, ".") {
			if !identifier.MatchString(p) {
				return nil, fmt.Errorf("invalid target source for %s", dataset)
			}
		}
	}
	for i := range m.Datasets {
		if err := restoreColumns(&m.Datasets[i], fix.Columns[m.Datasets[i].Name]); err != nil {
			return nil, err
		}
		if table, ok := fix.TargetSources[m.Datasets[i].Name]; ok {
			m.Datasets[i].Source = table
		}
	}
	for _, rel := range m.Relationships {
		if len(rel.CustomExtensions) > 0 {
			return nil, fmt.Errorf("unsupported relationship extension")
		}
		for i, c := range rel.FromColumns {
			if len(rel.ToColumns) != len(rel.FromColumns) || fix.Columns[rel.From][c] == "" || fix.Columns[rel.To][rel.ToColumns[i]] == "" {
				return nil, fmt.Errorf("unresolved relationship %s", rel.Name)
			}
		}
	}
	for i := range m.Metrics {
		metric := &m.Metrics[i]
		expr := metric.Expression.Dialects
		if len(metric.CustomExtensions) > 0 || len(expr) != 1 || expr[0].Dialect != ossie.DialectANSISQL || fix.MetricTypes[metric.Name] == "" {
			return nil, fmt.Errorf("unsupported or unreviewed metric %s", metric.Name)
		}
		agg, ok := ossie.ParseColumnAggregate(expr[0].Expression)
		if !ok || agg.Dataset == "" || (agg.Function != "COUNT" && agg.Function != "SUM") || fix.Columns[agg.Dataset][agg.Column] == "" {
			return nil, fmt.Errorf("unresolved simple aggregate %s", metric.Name)
		}
		metric.Datatype = fix.MetricTypes[metric.Name]
		input := fix.Columns[agg.Dataset][agg.Column]
		numeric := func(t ossie.DataType) bool {
			return t == ossie.DataTypeInteger || t == ossie.DataTypeDecimal || t == ossie.DataTypeFloat
		}
		if agg.Function == "COUNT" && metric.Datatype != ossie.DataTypeInteger || agg.Function == "SUM" && (!numeric(input) || !numeric(metric.Datatype)) {
			return nil, fmt.Errorf("invalid reviewed aggregate type for %s", metric.Name)
		}
	}
	out, err := json.MarshalIndent(ossie.Document{Version: ossie.SupportedSpecVersion, SemanticModel: src.Models}, "", "  ")
	if err != nil {
		return nil, err
	}
	target, _, err := Inspect(out)
	if err != nil {
		return nil, err
	}
	if target.Schema != "passed" || target.Load != "passed" {
		return nil, fmt.Errorf("invalid reviewed migration: %v", target.Findings)
	}
	return append(out, '\n'), nil
}

func restoreColumns(ds *ossie.Dataset, cols map[string]ossie.DataType) error {
	if len(cols) == 0 || len(ds.CustomExtensions) > 0 {
		return fmt.Errorf("unsupported or unreviewed dataset %s", ds.Name)
	}
	parts := strings.Split(ds.Source, ".")
	for j, p := range parts {
		if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
			p = p[1 : len(p)-1]
		}
		if !identifier.MatchString(p) {
			return fmt.Errorf("unsupported source %s", ds.Source)
		}
		parts[j] = p
	}
	ds.Source = strings.Join(parts, ".")
	present := map[string]string{}
	for j := range ds.Fields {
		f := &ds.Fields[j]
		expr := f.Expression.Dialects
		if len(f.CustomExtensions) > 0 || len(expr) != 1 || expr[0].Dialect != ossie.DialectANSISQL {
			return fmt.Errorf("unsupported field %s.%s", ds.Name, f.Name)
		}
		column := expr[0].Expression
		if !identifier.MatchString(column) || cols[column] == "" {
			return fmt.Errorf("unreviewed source column %s.%s", ds.Name, column)
		}
		f.Datatype = cols[column]
		present[f.Name] = column
	}
	for _, col := range slices.Sorted(maps.Keys(cols)) {
		if !identifier.MatchString(col) || cols[col] == "" {
			return fmt.Errorf("invalid reviewed column %s", col)
		}
		if p, ok := present[col]; ok {
			if p != col {
				return fmt.Errorf("field %s shadows source column", col)
			}
			continue
		}
		ds.Fields = append(ds.Fields, ossie.Field{Name: col, Datatype: cols[col], Expression: ossie.Expression{Dialects: []ossie.DialectExpression{{Dialect: ossie.DialectANSISQL, Expression: col}}}})
	}
	for _, key := range append([][]string{ds.PrimaryKey}, ds.UniqueKeys...) {
		for _, c := range key {
			if cols[c] == "" {
				return fmt.Errorf("unreviewed key %s.%s", ds.Name, c)
			}
		}
	}
	return nil
}
