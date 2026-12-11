package compatibility

import (
	"encoding/json"

	"github.com/meaningforge/metis/ossie"
)

// Convert only recognized model relationship declarations. Other vendor state stays in
// the source document for the ordinary migration checks to review.
func takeRelationshipExtensions(model map[string]any, forward bool) ([]any, error) {
	key := "nonportable_extensions"
	if forward {
		key = "custom_extensions"
	}
	var converted, remaining []any
	for _, ext := range rows(model, key) {
		var data []byte
		if forward {
			data = []byte(ext["data"].(string))
		} else {
			var err error
			data, err = json.Marshal(ext["data"])
			if err != nil {
				return nil, err
			}
		}
		rel, err := ossie.ModelRelationship(ossie.CustomExtension{VendorName: ossie.Vendor(ext["vendor_name"].(string)), Data: string(data)})
		if err != nil {
			return nil, err
		}
		if rel == nil {
			remaining = append(remaining, ext)
			continue
		}
		if forward {
			var spec map[string]any
			if err := json.Unmarshal(data, &spec); err != nil {
				return nil, err
			}
			ext["data"] = spec
		} else {
			ext["data"] = string(data)
		}
		converted = append(converted, ext)
	}
	if len(converted) > 0 {
		if len(remaining) > 0 {
			model[key] = remaining
		} else {
			delete(model, key)
		}
	}
	return converted, nil
}
