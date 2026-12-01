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

var scopedRuntimeAggregate = regexp.MustCompile(`^(SUM|COUNT)\(([a-z_][a-z0-9_]*)\.([a-z_][a-z0-9_]*)\)$`)

// ScopedAggregate recognizes only the exact executable aggregate shared by
// the selected metric and its declared local measure in the migrated model.
func ScopedAggregate(model *SemanticModel, dataset, metric, sql string) (function, column string, ok bool) {
	match := scopedRuntimeAggregate.FindStringSubmatch(sql)
	if model == nil || match == nil || match[2] != dataset {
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
				return match[1], match[3], true
			}
		}
	}
	return "", "", false
}
