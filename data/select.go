package data

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Selection projects individual rows. Sort is optional and stable. Numeric
// sorts put missing values last and report other malformed values as errors.
type Selection struct {
	Columns []string `json:"columns,omitempty" doc:"Unique columns to return. Defaults to all columns."`
	Filters []Filter `json:"filters,omitempty" doc:"All conditions must match."`
	Sort    string   `json:"sort,omitempty" doc:"Column to sort by, default input order."`
	Order   string   `json:"order,omitempty" enum:"asc,desc"`
	Numeric bool     `json:"numeric,omitempty" doc:"Compare sort values as numbers."`
	Offset  int      `json:"offset,omitempty" doc:"Zero-based position among the matched rows."`
	Limit   int      `json:"limit,omitempty" doc:"1..100 rows per page, default 10."`
}

type Rows struct {
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
	Indices []int      `json:"indices"`
	Matched int        `json:"matched"`
	Next    int        `json:"next_offset,omitempty"`
}

func (t *Table) filters(fs []Filter) (predicate, error) {
	if len(fs) > 16 {
		return nil, errors.New("data: too many filters")
	}
	var preds []predicate
	for _, v := range fs {
		pred, err := t.filter(v)
		if err != nil {
			return nil, err
		}
		preds = append(preds, pred)
	}
	return func(row []string) (bool, error) {
		for _, test := range preds {
			ok, err := test(row)
			if !ok || err != nil {
				return false, err
			}
		}
		return true, nil
	}, nil
}

// Select returns a page of matched rows plus one-based source record indices
// (excluding the header). These indices are independent of sorting.
func (t *Table) Select(ctx context.Context, q Selection) (Rows, error) {
	var out Rows
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if q.Limit == 0 {
		q.Limit = 10
	}
	if q.Limit < 1 || q.Limit > 100 || q.Offset < 0 || len(q.Columns) > len(t.cols) || q.Sort == "" && (q.Order != "" || q.Numeric) || q.Order != "" && q.Order != "asc" && q.Order != "desc" {
		return out, errors.New("data: invalid projection, sorting or page limits")
	}
	order := slices.Index(t.cols, q.Sort)
	if q.Sort != "" && order < 0 {
		return out, fmt.Errorf("data: unknown sort column %q", q.Sort)
	}
	match, err := t.filters(q.Filters)
	if err != nil {
		return out, err
	}
	if len(q.Columns) == 0 {
		q.Columns = t.cols
	}
	var cols []int
	for _, name := range q.Columns {
		i := slices.Index(t.cols, name)
		if i < 0 || slices.Contains(cols, i) {
			return out, fmt.Errorf("data: unknown or repeated column %q", name)
		}
		cols = append(cols, i)
	}
	type item struct {
		idx     int
		value   float64
		missing bool
	}
	var included []item
	for i, row := range t.rows {
		if i%512 == 0 && ctx.Err() != nil {
			return Rows{}, ctx.Err()
		}
		pass, err := match(row)
		if err != nil {
			return Rows{}, fmt.Errorf("data: filter row %d: %w", i+1, err)
		}
		if !pass {
			continue
		}
		entry := item{idx: i}
		if q.Numeric {
			if strings.TrimSpace(row[order]) == "" {
				entry.missing = true
			} else {
				entry.value, err = number(row[order])
				if err != nil {
					return Rows{}, fmt.Errorf("data: sort row %d: %w", i+1, err)
				}
			}
		}
		included = append(included, entry)
	}
	if order >= 0 {
		sort.SliceStable(included, func(i, j int) bool {
			a, b := included[i], included[j]
			if a.missing != b.missing {
				return b.missing
			}
			if q.Order == "desc" {
				a, b = b, a
			}
			if q.Numeric {
				return a.value < b.value
			}
			return t.rows[a.idx][order] < t.rows[b.idx][order]
		})
	}
	out.Columns = slices.Clone(q.Columns)
	out.Matched = len(included)
	start := min(q.Offset, out.Matched)
	end := min(start+q.Limit, out.Matched)
	if end < out.Matched {
		out.Next = end
	}
	for _, v := range included[start:end] {
		row := make([]string, len(cols))
		for i, column := range cols {
			row[i] = t.rows[v.idx][column]
		}
		out.Rows = append(out.Rows, row)
		out.Indices = append(out.Indices, v.idx+1)
	}
	return out, ctx.Err()
}
