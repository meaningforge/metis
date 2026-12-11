package query

import (
	"fmt"
	"slices"
	"strings"
)

// MetricRow evaluates a numeric metric at its own grain. AverageOver takes
// the arithmetic mean of the completed dimension groups.
type MetricRow struct {
	Label       string `json:"label"`
	Metric      string `json:"metric"`
	AverageOver string `json:"average_over,omitempty"`
}

func (r *MetricRow) UnmarshalJSON(data []byte) error {
	type fields MetricRow
	return strictUnmarshal(data, (*fields)(r))
}

// ResultSet describes the final table after independent aggregate queries.
// An empty Rows slice denotes grouped rows followed by a grand total.
type ResultSet struct {
	Rows    []MetricRow
	OrderBy []OrderBy
	Limit   *int
}

func (s *ResultSet) Clone() *ResultSet {
	if s == nil {
		return nil
	}
	c := *s
	c.Rows = slices.Clone(s.Rows)
	c.OrderBy = slices.Clone(s.OrderBy)
	if s.Limit != nil {
		n := *s.Limit
		c.Limit = &n
	}
	return &c
}

// ResultBranches returns ordinary semantic queries on the same population.
// Final ordering and limits are applied only after all branches are combined.
func (q SemanticQuery) ResultBranches() ([]SemanticQuery, *ResultSet, error) {
	if !q.IncludeTotal && q.MetricRows == nil {
		return nil, nil, nil
	}
	if q.Intent != "" {
		return nil, nil, fmt.Errorf("aggregate result sets require metric queries")
	}
	base := q
	base.IncludeTotal = false
	base.MetricRows = nil
	base.OrderBy = nil
	base.Limit = nil
	result := (&ResultSet{Rows: q.MetricRows, OrderBy: q.OrderBy, Limit: q.Limit}).Clone()
	var branches []SemanticQuery
	columns := map[string]bool{}
	if q.IncludeTotal {
		if q.MetricRows != nil || len(q.Dimensions) == 0 || len(q.Metrics) == 0 {
			return nil, nil, fmt.Errorf("include_total requires grouped metrics")
		}
		total := base
		total.Dimensions = nil
		branches = []SemanticQuery{base, total}
		for _, d := range q.Dimensions {
			columns[d.Name] = true
		}
		for _, m := range q.Metrics {
			columns[m.Name] = true
		}
	} else {
		if len(q.MetricRows) == 0 || len(q.Metrics) != 0 || len(q.Dimensions) != 0 {
			return nil, nil, fmt.Errorf("metric_rows requires its own metric and grain for each row")
		}
		columns["metric"], columns["amount"] = true, true
		for _, row := range q.MetricRows {
			if strings.TrimSpace(row.Label) == "" || row.Metric == "" {
				return nil, nil, fmt.Errorf("metric row requires label and metric")
			}
			b := base
			b.Metrics = []MetricRef{{Name: row.Metric}}
			if row.AverageOver != "" {
				b.Dimensions = []DimensionRef{{Name: row.AverageOver}}
			}
			branches = append(branches, b)
		}
	}
	for _, order := range q.OrderBy {
		if !columns[order.Field] || (order.Direction != SortAsc && order.Direction != SortDesc) {
			return nil, nil, fmt.Errorf("invalid final result order %q", order.Field)
		}
	}
	return branches, result, nil
}
