package compatibility

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/meaningforge/metis/ossie"
)

func checkMetricAsset(metric map[string]any, scoped, forward bool) error {
	if !scoped {
		return checkPortableAsset(metric)
	}
	if !forward {
		// The local and its aliases already carry the validated native filter
		// from flattenHomeMetrics. Check the remaining portable attributes.
		attrs := maps.Clone(metric)
		delete(attrs, "custom_extensions")
		return checkPortableAsset(attrs)
	}
	filter, err := takeScopedDefinitionFilter(metric, true)
	if err != nil {
		return err
	}
	if err := checkPortableAsset(metric); err != nil {
		return err
	}
	if filter != nil {
		metric["nonportable_extensions"] = filter
	}
	return nil
}

// Move one pre-aggregation definition filter between the reviewed extension
// formats. Keep the original payload, including its literal values, on export.
func takeScopedDefinitionFilter(metric map[string]any, forward bool) ([]any, error) {
	key := "nonportable_extensions"
	if forward {
		key = "custom_extensions"
	}
	if _, present := metric[key]; !present {
		return nil, nil
	}
	exts := rows(metric, key)
	if len(exts) != 1 || exts[0]["vendor_name"] != "METIS" || len(exts[0]) != 2 {
		return nil, fmt.Errorf("%v requires one METIS definition filter", metric["name"])
	}
	payload := exts[0]["data"]
	var raw []byte
	if forward {
		data, ok := payload.(string)
		if !ok || !json.Valid([]byte(data)) {
			return nil, fmt.Errorf("invalid definition filter on %v", metric["name"])
		}
		raw = []byte(data)
		if err := json.Unmarshal(raw, &payload); err != nil {
			return nil, err
		}
	} else {
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		payload = string(raw)
	}
	var spec ossie.MetricDefinitionFilterSpec
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil {
		return nil, err
	}
	if err := ossie.ValidateMetricDefinitionFilterSpec(spec); err != nil {
		return nil, err
	}
	if ossie.EffectiveMetricDefinitionFilterStage(spec) != ossie.MetricDefinitionFilterStagePreAggregation {
		return nil, fmt.Errorf("scoped definition filter on %v requires pre_aggregation", metric["name"])
	}
	delete(metric, key)
	return []any{map[string]any{"vendor_name": "METIS", "data": payload}}, nil
}
