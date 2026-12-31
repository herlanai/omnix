package data

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"strings"
)

// ParseXLSX reads a rectangular table from a named visible worksheet or,
// for an empty name, the first visible worksheet. Values are stored as raw
// text. Numeric date serials, percentages and other styles are not formatted.
// Formulas require cached results. No formulas, macros or links are executed.
func ParseXLSX(r io.Reader, sheet string) (*Table, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxBytes {
		return nil, errors.New("data: XLSX exceeds 16 MiB")
	}
	return workbook(b, sheet)
}

const maxExpanded = 64 << 20

type parts map[string]*zip.File

func openParts(b []byte) (parts, error) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) > 4096 {
		return nil, errors.New("data: invalid or oversized XLSX archive")
	}
	files := parts{}
	var total uint64
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !fs.ValidPath(f.Name) || strings.Contains(f.Name, "\\") || files[f.Name] != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > maxExpanded-total {
			return nil, errors.New("data: invalid XLSX part or total size exceeds 64 MiB")
		}
		total += f.UncompressedSize64
		files[f.Name] = f
	}
	return files, nil
}
func (p parts) load(name string) ([]byte, error) {
	f, ok := p[name]
	if !ok {
		return nil, fmt.Errorf("data: missing XLSX part %q", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
	if err != nil || uint64(len(b)) != f.UncompressedSize64 {
		return nil, errors.New("data: corrupt XLSX part")
	}
	return b, nil
}

func (p parts) resolve(sheet string) (string, string, error) {
	b, err := p.load("xl/workbook.xml")
	if err != nil {
		return "", "", err
	}
	var wb struct {
		Sheets []struct {
			Name  string `xml:"name,attr"`
			ID    string `xml:"id,attr"`
			State string `xml:"state,attr"`
		} `xml:"sheets>sheet"`
	}
	if len(b) > 2<<20 || xml.Unmarshal(b, &wb) != nil {
		return "", "", errors.New("data: invalid workbook metadata")
	}
	id := ""
	for _, s := range wb.Sheets {
		if (s.State == "" || s.State == "visible") && (sheet == "" || s.Name == sheet) {
			id, sheet = s.ID, s.Name
			break
		}
	}
	if id == "" {
		return "", "", errors.New("data: no matching visible worksheet")
	}
	b, err = p.load("xl/_rels/workbook.xml.rels")
	if err != nil {
		return "", "", err
	}
	var rels struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
			Mode   string `xml:"TargetMode,attr"`
		} `xml:"Relationship"`
	}
	if len(b) > 2<<20 || xml.Unmarshal(b, &rels) != nil {
		return "", "", errors.New("data: invalid workbook relationships")
	}
	for _, ref := range rels.Items {
		if ref.ID != id {
			continue
		}
		file := ref.Target
		if !strings.HasPrefix(file, "/") {
			file = "xl/" + file
		} else {
			file = strings.TrimPrefix(file, "/")
		}
		if (ref.Mode != "" && ref.Mode != "Internal") || !strings.HasSuffix(ref.Type, "/worksheet") || !fs.ValidPath(file) || !strings.HasPrefix(file, "xl/worksheets/") {
			return "", "", errors.New("data: unsupported worksheet relationship")
		}
		return file, sheet, nil
	}
	return "", "", errors.New("data: unresolved worksheet")
}

type richText struct {
	Text string `xml:"t"`
	Runs []struct {
		Text string `xml:"t"`
	} `xml:"r"`
}

func (s richText) String() string {
	if len(s.Runs) == 0 {
		return s.Text
	}
	var b strings.Builder
	for _, r := range s.Runs {
		b.WriteString(r.Text)
	}
	return b.String()
}

func (p parts) strings() ([]string, error) {
	const name = "xl/sharedStrings.xml"
	if p[name] == nil {
		return nil, nil
	}
	raw, err := p.load(name)
	if err != nil {
		return nil, err
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	var result []string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if el, ok := tok.(xml.StartElement); ok && el.Name.Local == "si" {
			var s richText
			if err := d.DecodeElement(&s, &el); err != nil {
				return nil, err
			}
			if len(result) >= maxCells {
				return nil, errors.New("data: too many shared strings")
			}
			result = append(result, s.String())
		}
	}
	return result, nil
}

type cell struct {
	Ref     string   `xml:"r,attr"`
	Type    string   `xml:"t,attr"`
	Formula *string  `xml:"f"`
	Raw     *string  `xml:"v"`
	Inline  richText `xml:"is"`
}

func (c cell) value(dict []string) (string, error) {
	if c.Formula != nil && c.Raw == nil {
		return "", errors.New("formula has no cached result, recalculate before export")
	}
	text := ""
	if c.Raw != nil {
		text = *c.Raw
	}
	switch c.Type {
	case "inlineStr":
		return c.Inline.String(), nil
	case "s":
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 || n >= len(dict) {
			return "", errors.New("invalid shared string reference")
		}
		return dict[n], nil
	case "b":
		switch text {
		case "0":
			return "false", nil
		case "1":
			return "true", nil
		}
		return "", errors.New("invalid boolean value")
	case "str", "d":
		return text, nil
	case "", "n":
		if text != "" {
			if _, err := number(text); err != nil {
				return "", err
			}
		}
		return text, nil
	case "e":
		return "", errors.New("cell contains an Excel error")
	default:
		return "", errors.New("unsupported cell type")
	}
}

func index(ref string, next int) (int, error) {
	if ref == "" {
		return next, nil
	}
	n, i := 0, 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		n = n*26 + int(ref[i]-'A') + 1
		if n > 16384 {
			return 0, errors.New("invalid cell address")
		}
		i++
	}
	row, err := strconv.Atoi(ref[i:])
	if n == 0 || err != nil || row < 1 || row > 1048576 || n-1 < next {
		return 0, errors.New("invalid or unordered cell address")
	}
	return n - 1, nil
}

func workbook(b []byte, sheet string) (*Table, error) {
	p, err := openParts(b)
	if err != nil {
		return nil, err
	}
	name, selected, err := p.resolve(sheet)
	if err != nil {
		return nil, err
	}
	dict, err := p.strings()
	if err != nil {
		return nil, err
	}
	raw, err := p.load(name)
	if err != nil {
		return nil, err
	}
	t := &Table{sheet: selected, hash: fmt.Sprintf("%x", sha256.Sum256(b))}
	if err = t.sheetRows(xml.NewDecoder(bytes.NewReader(raw)), dict); err != nil {
		return nil, err
	}
	if len(t.rows) == 0 {
		return nil, errors.New("data: empty worksheet")
	}
	return t, nil
}

func (t *Table) sheetRows(d *xml.Decoder, dict []string) error {
	inData, inRow := false, false
	var row []string
	next, total := 0, 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "sheetData":
				inData = true
			case "row":
				if !inData || inRow {
					return errors.New("data: invalid worksheet row")
				}
				row = nil
				inRow = true
				next = 0
			case "c":
				if !inRow {
					return errors.New("data: cell outside a row")
				}
				var c cell
				if err := d.DecodeElement(&c, &el); err != nil {
					return err
				}
				col, err := index(c.Ref, next)
				if err != nil {
					return err
				}
				next = col + 1
				text, err := c.value(dict)
				if err != nil {
					return fmt.Errorf("data: cell %q: %w", c.Ref, err)
				}
				if text == "" {
					continue
				}
				total += len(text)
				if total > maxExpanded || col >= maxColumns || t.cols != nil && col >= len(t.cols) {
					return errors.New("data: worksheet exceeds limits or contains data beyond the header")
				}
				for len(row) <= col {
					row = append(row, "")
				}
				row[col] = text
			}
		case xml.EndElement:
			switch el.Name.Local {
			case "sheetData":
				inData = false
			case "row":
				inRow = false
				if len(row) == 0 {
					continue
				}
				if t.cols == nil {
					for i, v := range row {
						v = strings.TrimSpace(v)
						if v == "" || slices.Contains(row[:i], v) {
							return errors.New("data: blank or duplicate XLSX column")
						}
						row[i] = v
					}
					t.cols = row
				} else {
					for len(row) < len(t.cols) {
						row = append(row, "")
					}
					if err := t.append(row); err != nil {
						return err
					}
				}
			}
		}
	}
}
