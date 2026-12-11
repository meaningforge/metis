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

// A COUNT(DISTINCT key) on a single-column primary key equals the row
// count on that dataset. Both components must be declared local measures
// with no definition filters, so each can execute at its own home grain.
var columnRatio = regexp.MustCompile(`^CAST\(SUM\(` + operandName + `\.` + operandName + `\) AS DOUBLE\) / COUNT\(DISTINCT ` + operandName + `\.` + operandName + `\)$`)

func normalizeColumnRatios(model map[string]any, tables map[string]tableShape, scopes []*metricScopes) error {
	byName := map[string]map[string]any{}
	for _, metric := range rows(model, "metrics") {
		byName[metric["name"].(string)] = metric
	}
	for _, metric := range rows(model, "metrics") {
		match := columnRatio.FindStringSubmatch(portableSQL(metric))
		if match == nil {
			continue
		}
		leftHome, leftColumn, rightHome, rightColumn := match[1], match[2], match[3], match[4]
		var left, right string
		for _, scope := range scopes {
			for _, local := range scope.Locals {
				operand := byName[scope.Dataset+"__"+local]
				if operand["custom_extensions"] != nil {
					continue
				}
				if scope.Dataset == leftHome && left == "" && portableSQL(operand) == "SUM("+leftHome+"."+leftColumn+")" {
					left = leftHome + "." + local
				}
				if scope.Dataset == rightHome && right == "" && scope.CountRows[local] == rightColumn {
					right = rightHome + "." + local
				}
			}
		}
		rightKeys := tables[rightHome].keys
		if left == "" || right == "" || len(rightKeys) == 0 || len(rightKeys[0]) != 1 || rightKeys[0][0] != rightColumn {
			return fmt.Errorf("metric %v requires declared SUM and row count components, with DISTINCT over a single-column primary key", metric["name"])
		}
		metric["expression"] = map[string]any{"sql": "CAST(AGG(" + left + ") AS DOUBLE) / AGG(" + right + ")"}
	}
	return nil
}
