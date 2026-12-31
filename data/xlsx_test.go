package data_test

import (
	"archive/zip"
	"bytes"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/herlanai/omnix/data"
)

func TestWorkbookRoundTrip(t *testing.T) {
	source, err := data.Parse(strings.NewReader("category\nA\nA\nB\nC\n"), "csv")
	if err != nil {
		t.Fatal(err)
	}
	report, err := source.Analyze(t.Context(), data.Query{Op: "count", Group: "category", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := report.Workbook()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := data.Parse(bytes.NewReader(raw), ".xlsx")
	if err != nil || parsed.Sheet() != "Data" || parsed.Len() != 2 || !slices.Equal(parsed.Columns(), []string{"category", "count", "Share"}) {
		t.Fatal(parsed, err)
	}
	combined, err := parsed.Analyze(t.Context(), data.Query{Op: "sum", Column: "Share"})
	if err != nil || combined.SourceSheet != "Data" || math.Abs(combined.Groups[0].Value-.75) > 1e-12 {
		t.Fatal(combined, err)
	}
}

func sheetFixture(t *testing.T, row, rel string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(path, value string) {
		f, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	add("xl/workbook.xml", `<workbook xmlns:r="remote"><sheets><sheet name="Private" state="hidden" r:id="a"/><sheet name="Data" r:id="b"/></sheets></workbook>`)
	add("xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="a" Type="x/worksheet" Target="worksheets/hide.xml"/><Relationship Id="b" Type="x/worksheet" Target="`+rel+`"/></Relationships>`)
	add("xl/sharedStrings.xml", `<sst><si><t>region</t></si><si><r><t>华</t></r><r><t>东</t></r></si></sst>`)
	add("xl/worksheets/main.xml", `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="B1" t="str"><v>flag</v></c><c r="C1" t="inlineStr"><is><t>total</t></is></c></row><row>`+row+`</row></sheetData></worksheet>`)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func TestSheetSelectionAndSparseCells(t *testing.T) {
	const row = `<c r="A2" t="s"><v>1</v></c><c r="C2"><f>3+4</f><v>7</v></c>`
	for _, name := range []string{"Data", ""} {
		table, err := data.ParseXLSX(sheetFixture(t, row, "/xl/worksheets/main.xml"), name)
		if err != nil || table.Len() != 1 || !slices.Equal(table.Page(0, 1)[0], []string{"华东", "", "7"}) {
			t.Fatal(table, err)
		}
	}
	for _, name := range []string{"Private", "bad"} {
		if _, err := data.ParseXLSX(sheetFixture(t, row, "worksheets/main.xml"), name); err == nil {
			t.Fatal(name)
		}
	}
	for _, bad := range []string{`<c t="s"><v>7</v></c>`, `<c t="e"><v>#REF!</v></c>`, `<c><f>A1</f></c>`, `<c r="C2"><v>1</v></c><c r="B2"><v>2</v></c>`, `<c r="D2"><v>1</v></c>`, `<c t="b"><v>3</v></c>`} {
		if _, err := data.ParseXLSX(sheetFixture(t, bad, "worksheets/main.xml"), "Data"); err == nil {
			t.Fatal(bad)
		}
	}
	for _, link := range []string{"https://example.org/remote", "../worksheets/main.xml", "/xl/worksheets/../main.xml"} {
		if _, err := data.ParseXLSX(sheetFixture(t, row, link), ""); err == nil {
			t.Fatal(link)
		}
	}
}
