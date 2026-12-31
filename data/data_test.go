package data_test

import (
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/herlanai/omnix/data"
)

func TestSurvey(t *testing.T) {
	f, err := os.Open("../docs/research/agents.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	table, err := data.Parse(f, "csv")
	if err != nil {
		t.Fatal(err)
	}
	r, err := table.Analyze(t.Context(), data.Query{Group: "license"})
	if err != nil || r.Rows != 100 || r.Matched != 100 || !reflect.DeepEqual(r.Groups, []data.Group{
		{Label: "MIT", Value: 57, Samples: 57}, {Label: "Apache-2.0", Value: 40, Samples: 40},
		{Label: "AGPL-3.0", Value: 2, Samples: 2}, {Label: "MPL-2.0", Value: 1, Samples: 1},
	}) {
		t.Fatal(r, err)
	}
	for col, want := range map[string]float64{"repository": 100, "revision": 100, "readme_url": 100, "license_url": 100, "category": 8} {
		r, err = table.Analyze(t.Context(), data.Query{Op: "distinct", Column: col})
		if err != nil || r.Groups[0].Value != want {
			t.Fatal(col, r, err)
		}
	}
}

func TestFormatsAndStatistics(t *testing.T) {
	for format, raw := range map[string]string{
		"csv":  "\ufeffa,b\nN,4\nn,2\nN,1\nn,\nS,9\n",
		"tsv":  "a\tb\nN\t4\nn\t2\nN\t1\nn\t\nS\t9\n",
		"json": `[{"b":4,"a":"N"},{"b":"2","a":"n"},{"a":"N","b":1},{"a":"n"},{"a":"S","b":9}]`,
		"jsonl": `{"b":4,"a":"N"}
{"b":"2","a":"n"}
{"a":"N","b":1}
{"a":"n","b":null}
{"a":"S","b":9}`,
	} {
		table, err := data.Parse(strings.NewReader(raw), format)
		if err != nil {
			t.Fatal(format, err)
		}
		page := table.Page(0, 2)
		page[0][0] = "X"
		for op, want := range map[string]float64{"sum": 7, "distinct": 3, "mean": 7.0 / 3, "min": 1, "max": 4, "p90": 4, "median": 2, "stddev": math.Sqrt(14.0 / 9)} {
			r, err := table.Analyze(t.Context(), data.Query{Op: op, Column: "b", Filters: []data.Filter{{Column: "a", Op: "contains", Value: "N"}}})
			if err != nil || r.Rows != 5 || r.Matched != 4 || r.Missing != 1 || r.Groups[0].Samples != 3 || math.Abs(r.Groups[0].Value-want) > 1e-12 {
				t.Fatal(format, op, r, err)
			}
		}
		r, err := table.Analyze(t.Context(), data.Query{Group: "a", Limit: 1, Filters: []data.Filter{{Column: "b", Op: "ge", Value: "2"}}})
		if err != nil || r.Matched != 3 || r.GroupCount != 3 || len(r.Groups) != 1 || r.Groups[0].Label != "N" {
			t.Fatal(r, err)
		}
	}
}

func TestBadTablesAndQueries(t *testing.T) {
	for _, s := range []string{"a,a\n1,2", "a, b\n1", "a\n", ",b\n2,3"} {
		if _, err := data.Parse(strings.NewReader(s), "csv"); err == nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{`[{"a":1,"a":2}]`, `[{"a":1},{"b":2}]`, `[{"a":[] }]`, `[]`, `[{"a":1}]{}`} {
		if _, err := data.Parse(strings.NewReader(s), "json"); err == nil {
			t.Fatal(s)
		}
	}
	table, err := data.Parse(strings.NewReader("a\nNaN\n1"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []data.Query{{Column: "a", Op: "sum"}, {Op: "raw"}, {Group: "b"}, {Column: "a", Op: "count"}, {Limit: -1}} {
		if _, err := table.Analyze(t.Context(), q); err == nil {
			t.Fatal(q)
		}
	}
}

func TestSelectRows(t *testing.T) {
	tab, err := data.Parse(strings.NewReader("label,score,area\na,10,A\nb,4,A\nc,,A\nd,10,A\ne,99,B\n"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	q := data.Selection{Filters: []data.Filter{{Column: "area", Op: "eq", Value: "A"}}, Sort: "score", Order: "desc", Numeric: true, Columns: []string{"score", "label"}, Limit: 2}
	r, err := tab.Select(t.Context(), q)
	if err != nil || !reflect.DeepEqual(r.Rows, [][]string{{"10", "a"}, {"10", "d"}}) || !reflect.DeepEqual(r.Indices, []int{1, 4}) || r.Next != 2 || r.Matched != 4 {
		t.Fatal(r, err)
	}
	r.Rows[0][0] = "changed"
	if tab.Page(0, 1)[0][1] != "10" {
		t.Fatal("projection mutated source")
	}
	q.Offset = r.Next
	r, err = tab.Select(t.Context(), q)
	if err != nil || r.Next != 0 || !reflect.DeepEqual(r.Indices, []int{2, 3}) {
		t.Fatal(r, err)
	}
	q.Offset = math.MaxInt
	r, err = tab.Select(t.Context(), q)
	if err != nil || len(r.Rows) > 0 {
		t.Fatal(r, err)
	}
	for _, bad := range []data.Selection{{Order: "desc"}, {Columns: []string{"label", "label"}}, {Columns: []string{"unknown"}}, {Sort: "label", Numeric: true}, {Sort: "unknown"}, {Offset: -1}, {Limit: 101}} {
		if _, err = tab.Select(t.Context(), bad); err == nil {
			t.Error(bad)
		}
	}
}
