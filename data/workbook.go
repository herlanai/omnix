package data

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/herlanai/omnix/internal/ooxml"
)

const WorkbookMIME = ooxml.WorkbookMIME

// Workbook exports editable label/value columns and either sample sizes or
// shares of matching rows for counts. The denominator includes omitted groups. Labels are
// always inline strings, so a category starting with '=' cannot be a formula.
func (r Report) Workbook() ([]byte, error) {
	if len(r.Groups) < 1 || len(r.Groups) > 1000 {
		return nil, errors.New("data: workbook expects 1..1000 groups")
	}
	p := ooxml.New()
	p.XML("_rels/.rels", "", ooxml.Rels(ooxml.Rel{Kind: "officeDocument", Path: "xl/workbook.xml"}))
	p.XML("xl/workbook.xml", WorkbookMIME+".main+xml", `<workbook xmlns="`+ooxml.Spreadsheet+`" xmlns:r="`+ooxml.R+`"><sheets><sheet name="Data" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	p.XML("xl/_rels/workbook.xml.rels", "", ooxml.Rels(ooxml.Rel{Kind: "worksheet", Path: "worksheets/sheet1.xml"}, ooxml.Rel{Kind: "styles", Path: "styles.xml"}))
	p.XML("xl/styles.xml", "application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml", `<styleSheet xmlns="`+ooxml.Spreadsheet+`">
<fonts count="2"><font><sz val="12"/><name val="Arial"/></font><font><b/><sz val="12"/><color rgb="FFFFFFFF"/><name val="Arial"/></font></fonts>
<fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FF056F67"/><bgColor indexed="64"/></patternFill></fill></fills>
<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>
<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>
<cellXfs count="3"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/><xf numFmtId="10" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs>
<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`)
	var b strings.Builder
	fmt.Fprintf(&b, `<worksheet xmlns="%s"><sheetPr><pageSetUpPr fitToPage="1"/></sheetPr><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" state="frozen"/></sheetView></sheetViews><sheetFormatPr defaultRowHeight="21"/><cols><col min="1" max="1" width="36" customWidth="1"/><col min="2" max="3" width="19" customWidth="1"/></cols><sheetData>`, ooxml.Spreadsheet)
	group := r.Query.Group
	if group == "" {
		group = "Category"
	}
	metric := r.Query.Op
	if metric == "" {
		metric = "Value"
	}
	if r.Query.Column != "" {
		metric += " (" + r.Query.Column + ")"
	}
	b.WriteString(`<row r="1" ht="26" customHeight="1">`)
	extra := "Samples"
	share := r.Query.Op == "count" && r.Matched > 0
	if share {
		extra = "Share"
	}
	for i, title := range []string{group, metric, extra} {
		fmt.Fprintf(&b, `<c r="%c1" s="1" t="inlineStr"><is><t>%s</t></is></c>`, 'A'+i, ooxml.Escape(title))
	}
	b.WriteString("</row>")
	for i, g := range r.Groups {
		if math.IsNaN(g.Value) || math.IsInf(g.Value, 0) || utf8.RuneCountInString(g.Label) > 16000 {
			return nil, errors.New("data: invalid workbook cell")
		}
		n := i + 2
		value, style := strconv.Itoa(g.Samples), 0
		if share {
			value = strconv.FormatFloat(g.Value/float64(r.Matched), 'g', -1, 64)
			style = 2
		}
		fmt.Fprintf(&b, `<row r="%d"><c r="A%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c><c r="B%d"><v>%s</v></c><c r="C%d" s="%d"><v>%s</v></c></row>`,
			n, n, ooxml.Escape(g.Label), n, strconv.FormatFloat(g.Value, 'g', -1, 64), n, style, value)
	}
	fmt.Fprintf(&b, `</sheetData><autoFilter ref="A1:C%d"/><pageMargins left="0.45" right="0.45" top="0.5" bottom="0.5" header="0.2" footer="0.2"/><pageSetup orientation="landscape" fitToWidth="1" fitToHeight="0"/></worksheet>`, len(r.Groups)+1)
	p.XML("xl/worksheets/sheet1.xml", "application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml", b.String())
	return p.Bytes()
}
