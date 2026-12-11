package ossie

import (
	"encoding/json"
	"fmt"
	"strings"
)

const CrossRelationshipKind = "cross_relationship"
const RangeRelationshipKind = "range_relationship"
const ManyToManyRelationshipKind = "many_to_many_relationship"

func modelRelationshipKind(ext CustomExtension) string {
	if ext.VendorName != MetisExtensionVendor {
		return ""
	}
	var tag struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal([]byte(ext.Data), &tag) != nil {
		return ""
	}
	return tag.Kind
}

// ModelRelationship decodes a model-level vendor edge without assigning it a
// cardinality from the portable Ossie relationship vocabulary.
func ModelRelationship(ext CustomExtension) (*Relationship, error) {
	switch modelRelationshipKind(ext) {
	case CrossRelationshipKind:
		return decodeCrossRelationship(ext)
	case RangeRelationshipKind:
		return decodeRangeRelationship(ext)
	case ManyToManyRelationshipKind:
		return decodeManyToManyRelationship(ext)
	default:
		return nil, nil
	}
}

func decodeCrossRelationship(ext CustomExtension) (*Relationship, error) {
	var spec struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
		From string `json:"from"`
		To   string `json:"to"`
	}
	dec := json.NewDecoder(strings.NewReader(ext.Data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return nil, err
	}
	if spec.Name == "" || spec.From == "" || spec.To == "" || spec.From == spec.To {
		return nil, fmt.Errorf("cross relationship requires a name and distinct dataset roles")
	}
	return &Relationship{Name: spec.Name, From: spec.From, To: spec.To, Cross: true, CustomExtensions: []CustomExtension{ext}}, nil
}

func RangeRelationship(ext CustomExtension) (*Relationship, error) {
	if modelRelationshipKind(ext) != RangeRelationshipKind {
		return nil, nil
	}
	return decodeRangeRelationship(ext)
}

func decodeRangeRelationship(ext CustomExtension) (*Relationship, error) {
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
		rel, err := ModelRelationship(ext)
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
