package query

import (
	"encoding/json"
	"fmt"
)

type TimeGrain string

const (
	TimeGrainYear    TimeGrain = "year"
	TimeGrainQuarter TimeGrain = "quarter"
	TimeGrainMonth   TimeGrain = "month"
	TimeGrainWeek    TimeGrain = "week"
	TimeGrainDay     TimeGrain = "day"
	TimeGrainHour    TimeGrain = "hour"
)

type MetricRef struct {
	Name string `json:"name"`
}
type DimensionRef struct {
	Name  string     `json:"name"`
	Grain *TimeGrain `json:"grain,omitempty"`
}

type FilterOperator string

const (
	// FilterInRankedSet is the resolver's row-membership predicate for TopN.
	// Public requests supply a top_n specification with both the key and score.
	FilterThreshold   FilterOperator = "metric_threshold"
	FilterPartition   FilterOperator = "threshold_partition"
	FilterInRankedSet FilterOperator = "in_ranked_set"
	FilterEQ          FilterOperator = "eq"
	FilterNEQ         FilterOperator = "neq"
	FilterGT          FilterOperator = "gt"
	FilterGTE         FilterOperator = "gte"
	FilterLT          FilterOperator = "lt"
	FilterLTE         FilterOperator = "lte"
	FilterIN          FilterOperator = "in"
	FilterNotIn       FilterOperator = "not_in"
	FilterBetween     FilterOperator = "between"
	FilterIsNull      FilterOperator = "is_null"
	FilterIsNotNull   FilterOperator = "is_not_null"
)

type Filter struct {
	Field        string         `json:"field" jsonschema:"Canonical metric or dimension ref returned by semantic discovery."`
	Operator     FilterOperator `json:"operator" jsonschema:"One of eq, neq, gt, gte, lt, lte, in, not_in, between, is_null, or is_not_null. between is inclusive and requires a two-item value array; in and not_in require an array; null operators omit value."`
	Value        any            `json:"value,omitempty" jsonschema:"String literal or flat string array. The resolver interprets literals using the referenced semantic field datatype; dates and timestamps use ISO-8601."`
	Kind         PredicateKind  `json:"-"`
	Relationship string         `json:"-"`
	Children     []Filter       `json:"-"`
}

type PredicateKind string

const (
	PredicateTrue   PredicateKind = "true"
	PredicateFalse  PredicateKind = "false"
	PredicateAnd    PredicateKind = "and"
	PredicateOr     PredicateKind = "or"
	PredicateNot    PredicateKind = "not"
	PredicateExists PredicateKind = "exists"
)

// Predicate is the single public filters contract. Its top-level slice is an
// implicit AND for Go construction; JSON always uses one tagged node.
type Predicate []Filter

func Logical(kind PredicateKind, children ...Filter) Filter {
	return Filter{Kind: kind, Children: append([]Filter(nil), children...)}
}

func Leaf(field string, operator FilterOperator, value any) Filter {
	return Filter{Field: field, Operator: operator, Value: value}
}

// Exists retains source rows with at least one related target row matching
// where. Semantic admission intentionally remains Resolver-owned.
func Exists(relationship string, where Filter) Filter {
	return Filter{Kind: PredicateExists, Relationship: relationship, Children: []Filter{where}}
}

func (f *Filter) UnmarshalJSON(data []byte) error {
	type filterJSON struct {
		Field    string          `json:"field"`
		Operator FilterOperator  `json:"operator"`
		Value    json.RawMessage `json:"value"`
	}
	var raw filterJSON
	if err := strictUnmarshal(data, &raw); err != nil {
		return err
	}
	value, err := decodeFilterValue(raw.Value)
	if err != nil {
		return err
	}
	f.Field = raw.Field
	f.Operator = raw.Operator
	f.Value = value
	return nil
}

func decodeFilterValue(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if string(raw) == "null" {
		return nil, fmt.Errorf("filter value must be omitted instead of null")
	}
	var scalar string
	if err := json.Unmarshal(raw, &scalar); err == nil {
		return scalar, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err == nil {
		values := make([]string, len(items))
		for i := range items {
			if err := json.Unmarshal(items[i], &values[i]); err != nil || string(items[i]) == "null" {
				return nil, fmt.Errorf("filter array values must be strings")
			}
		}
		return values, nil
	}
	return nil, fmt.Errorf("filter value must be a string or flat string array")
}

type SortDirection string

const (
	SortAsc  SortDirection = "asc"
	SortDesc SortDirection = "desc"
)

type OrderBy struct {
	Field     string        `json:"field"`
	Direction SortDirection `json:"direction"`
}

type QueryIntent string

const QueryIntentDistinctValues QueryIntent = "distinct_values"

// TopN restricts source rows to the highest-scoring members of a dimension.
// Ranking is independent of the outer filters and output grain.
type TopN struct {
	Dimension string `json:"dimension" jsonschema:"Dimension whose members are ranked."`
	Metric    string `json:"metric" jsonschema:"Metric used to score each member, highest first."`
	Limit     int    `json:"limit" jsonschema:"Positive maximum number of members."`
}

// RankingQuery defines the independent grouped relation used for membership.
func (n TopN) RankingQuery(project, model string) SemanticQuery {
	return SemanticQuery{
		Project: project, Model: model,
		Dimensions: []DimensionRef{{Name: n.Dimension}},
		Metrics:    []MetricRef{{Name: n.Metric}},
		OrderBy:    []OrderBy{{Field: n.Metric, Direction: SortDesc}, {Field: n.Dimension, Direction: SortAsc}},
		Limit:      &n.Limit,
	}
}

func (n *TopN) UnmarshalJSON(data []byte) error {
	type fields TopN
	return strictUnmarshal(data, (*fields)(n))
}

// Input describes a separately evaluated relation used by an enclosing query.
type InputKind string

const ResultBranch InputKind = "result_branch"

const (
	RankedMembers   InputKind = "ranked_members"
	MetricThreshold InputKind = "metric_threshold"
)

type Input[T any] struct {
	Kind  InputKind
	Query T
}

// MetricComparison compares each source row to a metric over an independent population.
// PartitionBy correlates that population to the outer row using ordinary SQL equality.
type MetricComparison struct {
	Field       string         `json:"field"`
	Operator    FilterOperator `json:"operator"`
	Metric      string         `json:"metric"`
	PartitionBy string         `json:"partition_by,omitempty"`
}

func (c *MetricComparison) UnmarshalJSON(data []byte) error {
	type fields MetricComparison
	return strictUnmarshal(data, (*fields)(c))
}
func (c MetricComparison) ThresholdQuery(project, model string) SemanticQuery {
	q := SemanticQuery{Project: project, Model: model, Metrics: []MetricRef{{Name: c.Metric}}}
	if c.PartitionBy != "" {
		q.Dimensions = []DimensionRef{{Name: c.PartitionBy}}
	}
	return q
}
func (op FilterOperator) ComparisonSQL() (string, bool) {
	switch op {
	case FilterEQ:
		return "=", true
	case FilterNEQ:
		return "<>", true
	case FilterLT:
		return "<", true
	case FilterLTE:
		return "<=", true
	case FilterGT:
		return ">", true
	case FilterGTE:
		return ">=", true
	}
	return "", false
}

type SemanticQuery struct {
	PreserveMetricRows bool              `json:"preserve_metric_rows,omitempty"`
	IncludeTotal       bool              `json:"include_total,omitempty"`
	MetricRows         []MetricRow       `json:"metric_rows,omitempty"`
	MetricComparison   *MetricComparison `json:"metric_comparison,omitempty"`
	TopN               *TopN             `json:"top_n,omitempty"`
	Project            string            `json:"project"`
	Model              string            `json:"model"`
	Intent             QueryIntent       `json:"intent,omitempty"`
	Metrics            []MetricRef       `json:"metrics,omitempty"`
	Dimensions         []DimensionRef    `json:"dimensions,omitempty"`
	Filters            Predicate         `json:"filters,omitempty"`
	OrderBy            []OrderBy         `json:"order_by,omitempty"`
	Limit              *int              `json:"limit,omitempty"`
}

// UnmarshalJSON keeps physical output selection outside semantic identity.
// CompileRequest.dialect is the only compile-only physical-output selector.
func (q *SemanticQuery) UnmarshalJSON(data []byte) error {
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	allowed := map[string]bool{"project": true, "model": true, "intent": true, "metrics": true, "dimensions": true, "filters": true, "order_by": true, "limit": true, "top_n": true, "metric_comparison": true, "preserve_metric_rows": true, "include_total": true, "metric_rows": true}
	for field := range fields {
		if !allowed[field] {
			return fmt.Errorf("semantic query contains unknown field %q", field)
		}
	}
	for _, field := range []string{"target", "execution_binding"} {
		value, ok := fields[field]
		if ok && len(value) != 0 && string(value) != "null" {
			return fmt.Errorf("semantic query %s is not supported; use dialect on the compile request", field)
		}
	}
	type semanticQueryJSON SemanticQuery
	var decoded semanticQueryJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*q = SemanticQuery(decoded)
	return nil
}
