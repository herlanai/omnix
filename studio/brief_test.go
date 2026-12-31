package studio

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
)

func TestBriefExportsSameSubset(t *testing.T) {
	table, err := data.Parse(strings.NewReader("name,n\nWest,43\nEast,12\nEast,32\nNorth,9\nWest,\nTest,-3\n"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, err := Open(Config{Dir: dir, Tables: map[string]*data.Table{"sales": table}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := data.Query{Op: "sum", Group: "name", Column: "n", Limit: 2, Filters: []data.Filter{{Column: "name", Op: "ne", Value: "Test"}}}
	o := BriefOptions{Table: "sales", Query: q, Formats: []string{"xlsx", "pptx", "png", "mp4"}, Seconds: 1}
	r, err := s.Brief(t.Context(), o)
	if err != nil || len(r.Calls) != 5 || len(r.Artifacts) != 5 || !strings.Contains(r.Answer, "5 of 6 rows matched, 1 missing") || !strings.Contains(r.Answer, "2 of 3 groups") {
		t.Fatal(r, err)
	}
	for i, kind := range []string{"analysis", "xlsx", "pptx", "image", "video"} {
		if r.Artifacts[i].Kind != kind {
			t.Fatal(r.Artifacts)
		}
	}
	a, err := readJSON[data.Report](t.Context(), s, "analysis", r.Artifacts[0].Location)
	if err != nil || a.GroupCount != 3 || len(a.Groups) != 2 || a.Groups[0].Label != "East" || a.Groups[0].Value != 44 || a.Groups[1].Value != 43 {
		t.Fatal(a, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, r.Artifacts[1].Location))
	if err != nil {
		t.Fatal(err)
	}
	workbook, err := data.Parse(bytes.NewReader(b), "xlsx")
	if err != nil || workbook.Len() != 2 || workbook.Page(0, 1)[0][1] != "44" {
		t.Fatal(workbook, err)
	}
	o.Formats = []string{"xlsx"}
	o.Language = "zh"
	o.Query.Limit = 0
	r, err = s.Brief(t.Context(), o)
	if err != nil || !strings.Contains(r.Answer, "缺失 1 个值") || len(r.Artifacts) != 2 {
		t.Fatal(r, err)
	}
}

func TestBriefScopeAndInvalidFormats(t *testing.T) {
	table, err := data.Parse(strings.NewReader("key\nA\n"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, err := Open(Config{Dir: dir, Tables: map[string]*data.Table{"t": table}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := omnix.WithAllowedTools(t.Context(), []string{"analyze_data"})
	if _, err = s.Brief(ctx, BriefOptions{Table: "t"}); err == nil {
		t.Error("ignored narrower host permissions")
	}
	for _, o := range []BriefOptions{{Table: "t", Language: "unknown"}, {Table: "t", Formats: []string{"png", "png"}}, {Table: "t", Formats: []string{"pdf"}}, {Table: "t", Seconds: 11}, {Table: "t", Query: data.Query{Limit: 11}}} {
		if _, err = s.Brief(t.Context(), o); err == nil {
			t.Error(o)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if _, err := s.Brief(t.Context(), BriefOptions{Table: "t", Query: data.Query{Group: "missing"}}); err == nil || errors.Is(err, omnix.ErrLimit) || !strings.Contains(err.Error(), "unknown column") {
		t.Fatal(err)
	}
}

func TestBriefLongLabelsRemainInFile(t *testing.T) {
	label := strings.Repeat("a", 40<<10)
	table, err := data.Parse(strings.NewReader("category\n"+label+"\n"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(Config{Dir: t.TempDir(), Tables: map[string]*data.Table{"t": table}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Brief(t.Context(), BriefOptions{Table: "t", Query: data.Query{Group: "category"}, Formats: []string{"json"}})
	if err != nil || len(r.Artifacts) != 1 || r.Steps != 2 {
		t.Fatal(r, err)
	}
	a, err := readJSON[data.Report](t.Context(), s, "analysis", r.Artifacts[0].Location)
	if err != nil || len(a.Groups) != 1 || a.Groups[0].Label != label {
		t.Fatal("label dropped", err)
	}
}
