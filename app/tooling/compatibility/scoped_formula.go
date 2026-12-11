package compatibility

import (
	"fmt"
	"regexp"

	"github.com/meaningforge/metis/ossie"
)

const operandName = `([a-z_][a-z0-9_]*)`

var scopedOperand = regexp.MustCompile(`AGG\(` + operandName + `\.` + operandName + `\)`)

// Map only declared local measures. Dataset and metric names may themselves
// contain double underscores, so splitting a flattened name is ambiguous.
func scopedMetricNames(scopes []*metricScopes) map[string]string {
	names := map[string]string{}
	for _, scope := range scopes {
		for _, name := range scope.Locals {
			names[scope.Dataset+"__"+name] = scope.Dataset + "." + name
		}
		for name := range scope.Refs {
			names[name] = "" // An alias can inherit a filter. AGG references a local.
		}
	}
	return names
}

func translateScopedFormula(m map[string]any, sql string, operands map[string]string, forward bool) (bool, error) {
	native := sql
	if !forward {
		native = scopedOperand.ReplaceAllString(sql, "${1}__${2}")
	}
	formula, ok := ossie.ParseScopedFormula(native)
	if !ok {
		return false, nil
	}
	left, right := operands[formula.Left], operands[formula.Right]
	if left == "" || right == "" {
		return true, fmt.Errorf("metric %v references an unknown scoped operand", m["name"])
	}
	left, right = "AGG("+left+")", "AGG("+right+")"
	var portable string
	switch formula.Operation {
	case ossie.ScopedRatio:
		if m["datatype"] != nil && m["datatype"] != "Float" {
			return true, fmt.Errorf("metric %v requires a floating ratio", m["name"])
		}
		portable = "CAST(" + left + " AS DOUBLE) / " + right
	case ossie.ScopedSum:
		portable = left + " + " + right
	case ossie.ScopedSumWithZero:
		portable = left + " + COALESCE(" + right + ", 0)"
	}
	if forward {
		m["expression"] = map[string]any{"sql": portable}
	} else {
		if portable != sql {
			return true, fmt.Errorf("metric %v requires declared AGG operands", m["name"])
		}
		rows(m["expression"].(map[string]any), "dialects")[0]["expression"] = native
	}
	return true, nil
}
