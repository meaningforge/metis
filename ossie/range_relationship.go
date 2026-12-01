package ossie

import (
	"encoding/json"
	"fmt"
	"strings"
)

const RangeRelationshipKind = "range_relationship"

// RangeRelationship decodes a model-level METIS extension into a graph edge.
// Core relationships remain equality joins for every reader of the document.
func RangeRelationship(ext CustomExtension) (*Relationship, error) {
	if ext.VendorName != MetisExtensionVendor {
		return nil, nil
	}
	var tag struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(ext.Data), &tag); err != nil || tag.Kind != RangeRelationshipKind {
		return nil, nil
	}
	var spec struct {
		Kind  string `json:"kind"`
		Name  string `json:"name"`
		From  string `json:"from"`
		To    string `json:"to"`
		Value string `json:"value"`
		Lower string `json:"lower"`
		Upper string `json:"upper"`
	}
	dec := json.NewDecoder(strings.NewReader(ext.Data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return nil, err
	}
	if spec.Name == "" || spec.From == "" || spec.To == "" || spec.From == spec.To || spec.Value == "" || spec.Lower == "" || spec.Upper == "" {
		return nil, fmt.Errorf("range relationship requires a name, distinct datasets, and value/lower/upper fields")
	}
	return &Relationship{Name: spec.Name, From: spec.From, To: spec.To, Between: true,
		FromColumns: []string{spec.Value}, ToColumns: []string{spec.Lower, spec.Upper}, CustomExtensions: []CustomExtension{ext}}, nil
}

// EffectiveRelationships adds validated nonportable edges to the runtime graph.
func EffectiveRelationships(m *SemanticModel) ([]*Relationship, error) {
	rels := make([]*Relationship, 0, len(m.Relationships))
	for i := range m.Relationships {
		rels = append(rels, &m.Relationships[i])
	}
	for _, ext := range m.CustomExtensions {
		rel, err := RangeRelationship(ext)
		if err != nil {
			return nil, err
		}
		if rel != nil {
			rels = append(rels, rel)
		}
	}
	return rels, nil
}

func validateRangeOperand(ds Dataset, name string) error {
	for _, field := range ds.Fields {
		if field.Name != name {
			continue
		}
		switch field.Datatype {
		case DataTypeInteger, DataTypeDecimal, DataTypeFloat:
		default:
			return fmt.Errorf("range operand %s.%s must be numeric", ds.Name, name)
		}
		for _, form := range field.Expression.Dialects {
			if form.Expression != name {
				return fmt.Errorf("range operand %s.%s must be an identity-bound column", ds.Name, name)
			}
		}
		return nil
	}
	return fmt.Errorf("range operand %s.%s does not exist", ds.Name, name)
}
