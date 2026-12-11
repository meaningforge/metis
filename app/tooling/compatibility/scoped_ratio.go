package compatibility

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/meaningforge/metis/ossie"
)

const localRef = `[a-z_][a-z0-9_]*\.[a-z_][a-z0-9_]*`

var portableRatio = regexp.MustCompile(`^CAST\(AGG\((` + localRef + `)\) AS DOUBLE\) / AGG\((` + localRef + `)\)$`)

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

func translateRatio(m map[string]any, sql string, operands map[string]string, forward bool) (bool, error) {
	var numerator, denominator string
	if forward {
		var ok bool
		numerator, denominator, ok = ossie.ParseFloatingMetricRatio(sql)
		if !ok {
			return false, nil
		}
		numerator, denominator = operands[numerator], operands[denominator]
	} else {
		match := portableRatio.FindStringSubmatch(sql)
		if match == nil {
			return false, nil
		}
		numerator = strings.Replace(match[1], ".", "__", 1)
		denominator = strings.Replace(match[2], ".", "__", 1)
		if operands[numerator] != match[1] || operands[denominator] != match[2] {
			return true, fmt.Errorf("metric %v references an unknown scoped ratio operand", m["name"])
		}
	}
	if numerator == "" || denominator == "" || (m["datatype"] != nil && m["datatype"] != "Float") {
		return true, fmt.Errorf("metric %v requires two scoped measures and a floating ratio", m["name"])
	}
	if forward {
		m["expression"] = map[string]any{"sql": "CAST(AGG(" + numerator + ") AS DOUBLE) / AGG(" + denominator + ")"}
	} else {
		rows(m["expression"].(map[string]any), "dialects")[0]["expression"] = "CAST(" + numerator + " AS DOUBLE) / " + denominator
	}
	return true, nil
}
