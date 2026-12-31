package data

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type Filter struct {
	Column string `json:"column"`
	Op     string `json:"op" enum:"eq,ne,contains,gt,ge,lt,le"`
	Value  string `json:"value"`
}

type Query struct {
	Op      string   `json:"op" enum:"count,distinct,sum,mean,min,max,median,p90,stddev"`
	Column  string   `json:"column,omitempty" doc:"Required unless op=count."`
	Group   string   `json:"group,omitempty" doc:"Group by a column, or omit for one result."`
	Filters []Filter `json:"filters,omitempty" doc:"All filters must match. Numeric inequalities require numbers."`
	Order   string   `json:"order,omitempty" enum:"desc,asc,key,input" doc:"Defaults to descending value."`
	Limit   int      `json:"limit,omitempty" doc:"Top groups to include, 1..1000. Default 100."`
}

type Group struct {
	Label   string  `json:"label"`
	Value   float64 `json:"value"`
	Samples int     `json:"samples"`
}

type Report struct {
	SourceSheet  string  `json:"source_sheet,omitempty"`
	Query        Query   `json:"query"`
	SourceSHA256 string  `json:"source_sha256"`
	Rows         int     `json:"rows"`
	Matched      int     `json:"matched"`
	Missing      int     `json:"missing"`
	GroupCount   int     `json:"group_count"`
	Groups       []Group `json:"groups"`
}

type predicate func([]string) (bool, error)

func number(s string) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, errors.New("expected a finite number")
	}
	return n, nil
}

func (t *Table) filter(f Filter) (predicate, error) {
	i := slices.Index(t.cols, f.Column)
	if i < 0 {
		return nil, fmt.Errorf("data: unknown filter column %q", f.Column)
	}
	switch f.Op {
	case "eq":
		return func(row []string) (bool, error) { return row[i] == f.Value, nil }, nil
	case "ne":
		return func(row []string) (bool, error) { return row[i] != f.Value, nil }, nil
	case "contains":
		s := strings.ToLower(f.Value)
		return func(row []string) (bool, error) { return strings.Contains(strings.ToLower(row[i]), s), nil }, nil
	case "lt", "le", "gt", "ge":
		rhs, err := number(f.Value)
		if err != nil {
			return nil, err
		}
		return func(row []string) (bool, error) {
			if strings.TrimSpace(row[i]) == "" {
				return false, nil
			}
			v, err := number(row[i])
			if err != nil {
				return false, err
			}
			switch f.Op {
			case "lt":
				return v < rhs, nil
			case "le":
				return v <= rhs, nil
			case "gt":
				return v > rhs, nil
			default:
				return v >= rhs, nil
			}
		}, nil
	}
	return nil, fmt.Errorf("data: unknown filter %q", f.Op)
}

type aggregate struct {
	Group
	sum, correction, mean, m2, low, high float64
	values                               []float64
	distinct                             map[string]struct{}
}

func (g *aggregate) add(op, cell string) error {
	g.Samples++
	switch op {
	case "count":
		return nil
	case "distinct":
		if g.distinct == nil {
			g.distinct = map[string]struct{}{}
		}
		g.distinct[cell] = struct{}{}
		return nil
	}
	n, err := number(cell)
	if err != nil {
		return err
	}
	if op == "median" || op == "p90" {
		g.values = append(g.values, n)
	}
	if g.Samples == 1 {
		g.low = n
		g.high = n
	}
	g.low = min(g.low, n)
	g.high = max(g.high, n)
	// Neumaier compensated sum and Welford's online population variance.
	t := g.sum + n
	if math.Abs(g.sum) >= math.Abs(n) {
		g.correction += (g.sum - t) + n
	} else {
		g.correction += (n - t) + g.sum
	}
	g.sum = t
	delta := n - g.mean
	g.mean += delta / float64(g.Samples)
	g.m2 += delta * (n - g.mean)
	return nil
}

func (g *aggregate) result(op string) float64 {
	switch op {
	case "count":
		return float64(g.Samples)
	case "distinct":
		return float64(len(g.distinct))
	case "sum":
		return g.sum + g.correction
	case "mean":
		return (g.sum + g.correction) / float64(g.Samples)
	case "stddev":
		return math.Sqrt(max(0, g.m2/float64(g.Samples)))
	case "min":
		return g.low
	case "max":
		return g.high
	default:
		sort.Float64s(g.values)
		if op == "p90" {
			return g.values[(9*g.Samples+9)/10-1]
		}
		m := g.Samples / 2
		if g.Samples%2 == 1 {
			return g.values[m]
		}
		return g.values[m-1]/2 + g.values[m]/2
	}
}

// Analyze applies AND filters, skips empty measure cells and fails on other
// non-numeric cells in numeric operations. p90 uses nearest rank, stddev
// divides by N. Empty groups with no valid samples are omitted.
func (t *Table) Analyze(ctx context.Context, q Query) (Report, error) {
	var zero Report
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if q.Op == "" {
		q.Op = "count"
	}
	if q.Order == "" {
		q.Order = "desc"
	}
	if q.Limit == 0 {
		q.Limit = 100
	}
	if q.Limit < 1 || q.Limit > 1000 || len(q.Filters) > 16 {
		return zero, errors.New("data: invalid limit or too many filters")
	}
	if !slices.Contains([]string{"count", "distinct", "sum", "mean", "min", "max", "median", "p90", "stddev"}, q.Op) ||
		!slices.Contains([]string{"desc", "asc", "key", "input"}, q.Order) {
		return zero, errors.New("data: invalid operation or order")
	}
	measure, group := slices.Index(t.cols, q.Column), slices.Index(t.cols, q.Group)
	if q.Op != "count" && measure < 0 || q.Column != "" && measure < 0 || q.Group != "" && group < 0 {
		return zero, fmt.Errorf("data: unknown column, available %v", t.cols)
	}
	if q.Op == "count" && q.Column != "" {
		return zero, errors.New("data: count counts rows, omit column")
	}
	match, err := t.filters(q.Filters)
	if err != nil {
		return zero, err
	}
	q.Filters = slices.Clone(q.Filters)
	out := Report{Query: q, SourceSHA256: t.hash, SourceSheet: t.sheet, Rows: len(t.rows)}
	var groups []*aggregate
	byKey := map[string]*aggregate{}
	for i, row := range t.rows {
		if i%512 == 0 && ctx.Err() != nil {
			return zero, ctx.Err()
		}
		ok, err := match(row)
		if err != nil {
			return zero, fmt.Errorf("data: filter row %d: %w", i+1, err)
		}
		if !ok {
			continue
		}
		out.Matched++
		cell := ""
		if measure >= 0 {
			cell = row[measure]
			if strings.TrimSpace(cell) == "" {
				out.Missing++
				continue
			}
		}
		key := "Total"
		if group >= 0 {
			key = row[group]
		}
		g := byKey[key]
		if g == nil {
			if len(groups) >= 50000 {
				return zero, errors.New("data: group cardinality exceeds 50000")
			}
			g = &aggregate{Group: Group{Label: key}}
			byKey[key] = g
			groups = append(groups, g)
		}
		if err := g.add(q.Op, cell); err != nil {
			return zero, fmt.Errorf("data: column %q row %d: %w", q.Column, i+1, err)
		}
	}
	if len(groups) == 0 {
		return zero, errors.New("data: no matching samples")
	}
	for _, g := range groups {
		g.Value = g.result(q.Op)
		if math.IsInf(g.Value, 0) || math.IsNaN(g.Value) {
			return zero, errors.New("data: numeric overflow")
		}
		out.Groups = append(out.Groups, g.Group)
	}
	if q.Order != "input" {
		sort.Slice(out.Groups, func(i, j int) bool {
			a, b := out.Groups[i], out.Groups[j]
			if q.Order == "key" || a.Value == b.Value {
				return a.Label < b.Label
			}
			if q.Order == "asc" {
				return a.Value < b.Value
			}
			return a.Value > b.Value
		})
	}
	out.GroupCount = len(out.Groups)
	out.Groups = out.Groups[:min(out.GroupCount, q.Limit)]
	return out, ctx.Err()
}
