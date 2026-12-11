package ossie

import (
	"encoding/json"
	"fmt"
	"strings"
)

func decodeManyToManyRelationship(ext CustomExtension) (*Relationship, error) {
	var spec struct {
		Kind        string   `json:"kind"`
		Name        string   `json:"name"`
		From        string   `json:"from"`
		FromColumns []string `json:"from_columns"`
		To          string   `json:"to"`
		ToColumns   []string `json:"to_columns"`
	}
	dec := json.NewDecoder(strings.NewReader(ext.Data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return nil, err
	}
	if spec.Name == "" || spec.From == "" || spec.To == "" || spec.From == spec.To {
		return nil, fmt.Errorf("many-to-many relationship requires a name and distinct dataset roles")
	}
	if len(spec.FromColumns) == 0 || len(spec.FromColumns) != len(spec.ToColumns) {
		return nil, fmt.Errorf("many-to-many relationship requires aligned equality columns")
	}
	return &Relationship{
		Name: spec.Name, From: spec.From, FromColumns: spec.FromColumns,
		To: spec.To, ToColumns: spec.ToColumns, ManyToMany: true,
		CustomExtensions: []CustomExtension{ext},
	}, nil
}

func validateManyToManyColumns(ds Dataset, columns []string) error {
	seen := map[string]bool{}
	for _, column := range columns {
		if seen[column] {
			return fmt.Errorf("repeated join column %s.%s", ds.Name, column)
		}
		seen[column] = true
		field := fieldByName(&ds, column)
		if field == nil {
			return fmt.Errorf("unknown join column %s.%s", ds.Name, column)
		}
		for _, form := range field.Expression.Dialects {
			if form.Expression != column {
				return fmt.Errorf("join field %s.%s must be bound to the column of the same name", ds.Name, column)
			}
		}
	}
	return nil
}
