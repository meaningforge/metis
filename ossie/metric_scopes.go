package ossie

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

const MetricScopeKind = "ossie_metric_scope_v1"

// MetricScopes preserves the 0.3 home dataset and direct AGG references in a
// 0.2 model. ReversedRelationships records explicit OneToMany declarations.
type MetricScopes struct {
	Kind                  string            `json:"kind"`
	Dataset               string            `json:"dataset"`
	Locals                []string          `json:"locals"`
	Refs                  map[string]string `json:"refs,omitempty"`
	CountRows             map[string]string `json:"count_rows,omitempty"`
	ReversedRelationships []string          `json:"reversed_relationships,omitempty"`
}

// ColumnAggregate describes the single-input aggregates supported by the
// scope adapter. AVG uses Ossie's explicit floating-point operand.
type ColumnAggregate struct {
	Function string
	Dataset  string
	Column   string
}

const aggregateColumn = `(?:([a-z_][a-z0-9_]*)\.)?([a-z_][a-z0-9_]*)`

var simpleColumnAggregate = regexp.MustCompile(`^(SUM|COUNT)\(` + aggregateColumn + `\)$`)
var floatingAverage = regexp.MustCompile(`^AVG\(CAST\(` + aggregateColumn + ` AS DOUBLE\)\)$`)

// ScopedFormula combines two completed local measures at their requested grain.
type ScopedFormula struct {
	Left, Right string
	Operation   string
}

const (
	ScopedRatio       = "ratio"
	ScopedSum         = "sum"
	ScopedSumWithZero = "sum_with_zero"
)

const metricOperand = `([a-z_][a-z0-9_]*)`

var scopedFormulaPatterns = []struct {
	op string
	re *regexp.Regexp
}{
	{ScopedRatio, regexp.MustCompile(`^CAST\(` + metricOperand + ` AS DOUBLE\) / ` + metricOperand + `$`)},
	{ScopedSum, regexp.MustCompile(`^` + metricOperand + ` \+ ` + metricOperand + `$`)},
	{ScopedSumWithZero, regexp.MustCompile(`^` + metricOperand + ` \+ COALESCE\(` + metricOperand + `, 0\)$`)},
}

func ParseScopedFormula(sql string) (ScopedFormula, bool) {
	for _, pattern := range scopedFormulaPatterns {
		if m := pattern.re.FindStringSubmatch(sql); m != nil {
			return ScopedFormula{Left: m[1], Right: m[2], Operation: pattern.op}, true
		}
	}
	return ScopedFormula{}, false
}

var yearColumn = regexp.MustCompile(`^YEAR\(([a-z_][a-z0-9_]*)\)$`)

func YearColumn(sql string) (string, bool) {
	m := yearColumn.FindStringSubmatch(sql)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func ParseColumnAggregate(sql string) (ColumnAggregate, bool) {
	if m := simpleColumnAggregate.FindStringSubmatch(sql); m != nil {
		return ColumnAggregate{Function: m[1], Dataset: m[2], Column: m[3]}, true
	}
	if m := floatingAverage.FindStringSubmatch(sql); m != nil {
		return ColumnAggregate{Function: "AVG", Dataset: m[1], Column: m[2]}, true
	}
	return ColumnAggregate{}, false
}

// SQL binds the input to dataset, or leaves it local when dataset is empty.
func (a ColumnAggregate) SQL(dataset string) string {
	input := a.Column
	if dataset != "" {
		input = dataset + "." + input
	}
	if a.Function == "AVG" {
		input = "CAST(" + input + " AS DOUBLE)"
	}
	return a.Function + "(" + input + ")"
}

// HasMetricScopes identifies a model carrying upstream dataset-scoped measures.
func HasMetricScopes(model *SemanticModel) bool {
	for _, ext := range model.CustomExtensions {
		if ext.VendorName == MetisExtensionVendor {
			var scope MetricScopes
			if json.Unmarshal([]byte(ext.Data), &scope) == nil && scope.Kind == MetricScopeKind && len(scope.Locals) > 0 {
				return true
			}
		}
	}
	return false
}

// ScopedAggregate recognizes only the exact executable aggregate shared by
// the selected metric and its declared local measure in the migrated model.
func ScopedAggregate(model *SemanticModel, dataset, metric, sql string) (function, column string, ok bool) {
	agg, parsed := ParseColumnAggregate(sql)
	if model == nil || !parsed || agg.Dataset != dataset {
		return "", "", false
	}
	for _, ext := range model.CustomExtensions {
		if ext.VendorName != MetisExtensionVendor {
			continue
		}
		var scope MetricScopes
		if json.Unmarshal([]byte(ext.Data), &scope) != nil || scope.Kind != MetricScopeKind || scope.Dataset != dataset {
			continue
		}
		local, ref := scope.Refs[metric]
		if !ref {
			var qualified bool
			local, qualified = strings.CutPrefix(metric, dataset+"__")
			if !qualified {
				continue
			}
		}
		if !slices.Contains(scope.Locals, local) {
			continue
		}
		for _, m := range model.Metrics {
			forms := m.Expression.Dialects
			if m.Name == dataset+"__"+local && len(forms) == 1 && forms[0].Dialect == DialectANSISQL && forms[0].Expression == sql {
				return agg.Function, agg.Column, true
			}
		}
	}
	return "", "", false
}
