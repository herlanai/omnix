package studio

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/herlanai/omnix/artifact"
	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/research"
)

func TestTablePagingAndCharts(t *testing.T) {
	ctx := t.Context()
	table, err := data.Parse(strings.NewReader("name,value,comment\nA,5,"+strings.Repeat("x", 14000)+"\nB,20,"+strings.Repeat("y", 14000)+"\n"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(Config{Dir: t.TempDir(), Tables: map[string]*data.Table{"test": table}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.selectRows(ctx, selectInput{Table: "test"})
	if err != nil || rows.Next != 1 || rows.Matched != 2 || len(rows.Rows) != 1 || len(rows.Rows[0][2]) != 14000 {
		t.Fatal("truncated a row", err)
	}
	if _, err = s.selectRows(ctx, selectInput{Table: "missing"}); err == nil {
		t.Error("unknown table")
	}
	a, err := s.analyze(ctx, analyzeInput{Table: "test", Query: data.Query{Op: "sum", Column: "value", Group: "name"}})
	if err != nil {
		t.Fatal(err)
	}
	name := a.Artifacts[0].Location
	page, err := s.readAnalysis(ctx, pageInput{Analysis: name, Offset: 1})
	if err != nil || len(page) != 1 || page[0].Label != "A" {
		t.Fatal(page, err)
	}
	if _, err = s.readAnalysis(ctx, pageInput{Analysis: name, Offset: 2}); err == nil {
		t.Fatal("bad page")
	}
	if _, err = s.exportWorkbook(ctx, exportInput{Analysis: name}); err != nil {
		t.Fatal(err)
	}
	img, err := s.chartImage(ctx, chartInput{Analysis: name, Title: "Totals"})
	if err != nil {
		t.Fatal(err)
	}
	slides, err := s.makeDeck(ctx, deckInput{Title: "Totals", Slides: []slideInput{{Title: "One", Image: img.Artifacts[0].Location}, {Title: "Two", Analysis: name}}})
	if err != nil || len(slides.Artifacts) != 1 {
		t.Fatal(slides, err)
	}
	if _, err = s.chartVideo(ctx, animateInput{Analysis: name, Title: "Totals", Seconds: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.exportWorkbook(ctx, exportInput{Analysis: img.Artifacts[0].Location}); err == nil {
		t.Fatal("wrong file kind")
	}
}

func TestEvidenceReferences(t *testing.T) {
	ctx := t.Context()
	s, err := Open(Config{Dir: t.TempDir(), Search: research.Local{{Title: "one", URL: "https://a.example.org/", Excerpt: "first"}, {Title: "two", URL: "https://b.example.org/", Excerpt: "second"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var parts []evidencePart
	for i := 1; i <= 2; i++ {
		word := []string{"one", "two"}[i-1]
		e, err := s.search(ctx, research.Request{Queries: []string{word}})
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, evidencePart{Evidence: e.Artifacts[0].Location, IDs: []string{"S1"}})
	}
	combined, err := s.mergeEvidence(ctx, mergeInput{parts})
	if err != nil {
		t.Fatal(err)
	}
	evidence := combined.Artifacts[0].Location
	got, err := s.readSource(ctx, sourceInput{Evidence: evidence, ID: "S2"})
	if err != nil || got.Title != "two" {
		t.Fatal(got, err)
	}
	section := research.Section{Heading: "Claim", Text: "The source mentions two.", Sources: []string{"S2"}}
	report, err := s.writeReport(ctx, reportInput{Evidence: evidence, Title: "Report", Sections: []research.Section{section}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.store.Verify(ctx, report.Artifacts[0]); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"S0", "S3", ""} {
		slide := slideInput{Title: "Claim", Body: "Claim text", Sources: []string{id}}
		if _, err = s.makeDeck(ctx, deckInput{Title: "Title", Evidence: evidence, Slides: []slideInput{slide}}); err == nil {
			t.Error("bad ID", id)
		}
	}
	parts[0].IDs = []string{"S9"}
	if _, err = s.mergeEvidence(ctx, mergeInput{parts}); err == nil {
		t.Error("invalid ID")
	}
	if _, err = s.mergeEvidence(ctx, mergeInput{}); err == nil {
		t.Error("invalid inputs")
	}
	if _, err = s.writeDocument(ctx, documentInput{Markdown: "   "}); err == nil {
		t.Error("empty document")
	}
	if _, err = currentTime(ctx, clockInput{Zone: "nonsense/xyz"}); err == nil {
		t.Error("invalid timezone")
	}
	if _, err = currentTime(ctx, clockInput{}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../../missing", fmt.Sprintf("evidence-%024d.json", 0)} {
		if _, err = s.readSource(ctx, sourceInput{Evidence: bad, ID: "S1"}); err == nil || errors.Is(err, artifact.ErrIntegrity) {
			t.Error(err)
		}
	}
}
