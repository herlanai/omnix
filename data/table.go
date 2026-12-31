// Package data analyzes small, explicitly supplied XLSX, CSV, JSON and JSONL tables.
// No SQL server, script engine or model-generated code is involved.
package data

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	MaxBytes   = 16 << 20
	MaxRows    = 200000
	maxColumns = 256
	maxCells   = 2000000
)

// Table is immutable after parsing. Missing/null values are represented by
// empty cells. Numeric calculations use float64, not fixed-point currency.
type Table struct {
	sheet string
	cols  []string
	rows  [][]string
	hash  string
}

func (t *Table) Columns() []string { return slices.Clone(t.cols) }
func (t *Table) Len() int          { return len(t.rows) }

// Sheet is the selected worksheet name for XLSX files and empty for text input.
func (t *Table) Sheet() string  { return t.sheet }
func (t *Table) SHA256() string { return t.hash }

// Page returns independent copies of zero-based rows in input order.
func (t *Table) Page(offset, count int) [][]string {
	if offset < 0 || offset >= len(t.rows) || count < 1 {
		return nil
	}
	rows := make([][]string, min(count, len(t.rows)-offset))
	for i := range rows {
		rows[i] = slices.Clone(t.rows[offset+i])
	}
	return rows
}

func Parse(r io.Reader, format string) (*Table, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimPrefix(format, "."), "xlsx") {
		if len(raw) > MaxBytes {
			return nil, errors.New("data: XLSX exceeds 16 MiB")
		}
		return workbook(raw, "")
	}
	if len(raw) > MaxBytes || !utf8.Valid(raw) {
		return nil, errors.New("data: input must be UTF-8 and at most 16 MiB")
	}
	t := &Table{hash: fmt.Sprintf("%x", sha256.Sum256(raw))}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	switch strings.ToLower(strings.TrimPrefix(format, ".")) {
	case "csv", "tsv":
		reader := csv.NewReader(bytes.NewReader(raw))
		if strings.EqualFold(strings.TrimPrefix(format, "."), "tsv") {
			reader.Comma = '\t'
		}
		t.cols, err = reader.Read()
		if err != nil {
			return nil, fmt.Errorf("data: header: %w", err)
		}
		for i, c := range t.cols {
			t.cols[i] = strings.TrimSpace(c)
			if t.cols[i] == "" || slices.Contains(t.cols[:i], t.cols[i]) {
				return nil, errors.New("data: blank or duplicate CSV column")
			}
		}
		if len(t.cols) > maxColumns {
			return nil, errors.New("data: too many columns")
		}
		for {
			row, err := reader.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if err = t.append(row); err != nil {
				return nil, err
			}
		}
	case "json":
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
			return nil, errors.New("data: expected JSON array")
		}
		for d.More() {
			if err := t.object(d); err != nil {
				return nil, err
			}
		}
		if _, err = d.Token(); err != nil {
			return nil, err
		}
		if _, err = d.Token(); err != io.EOF {
			return nil, errors.New("data: trailing JSON")
		}
	case "jsonl", "ndjson":
		scanner := bufio.NewScanner(bytes.NewReader(raw))
		scanner.Buffer(make([]byte, 4096), MaxBytes+1)
		for line := 1; scanner.Scan(); line++ {
			if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
				continue
			}
			d := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
			d.UseNumber()
			if err = t.object(d); err != nil {
				return nil, fmt.Errorf("line %d: %w", line, err)
			}
			if _, err = d.Token(); err != io.EOF {
				return nil, fmt.Errorf("data: trailing JSON on line %d", line)
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("data: expected csv, tsv, xlsx, json or jsonl")
	}
	if len(t.rows) == 0 {
		return nil, errors.New("data: empty table")
	}
	return t, nil
}

func (t *Table) append(row []string) error {
	if len(t.rows) >= MaxRows || len(t.cols)*(len(t.rows)+1) > maxCells {
		return errors.New("data: table exceeds row or cell limit")
	}
	t.rows = append(t.rows, row)
	return nil
}

func (t *Table) object(d *json.Decoder) error {
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("data: expected a flat JSON object")
	}
	fields := make(map[string]string)
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if _, dup := fields[name]; !ok || strings.TrimSpace(name) == "" || dup || len(fields) >= maxColumns {
			return errors.New("data: invalid, duplicate or excessive JSON fields")
		}
		val, err := d.Token()
		if err != nil {
			return err
		}
		switch v := val.(type) {
		case nil:
			fields[name] = ""
		case bool, string, json.Number:
			fields[name] = fmt.Sprint(v)
		default:
			return errors.New("data: nested JSON cells are unsupported")
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if t.cols == nil {
		if len(fields) == 0 {
			return errors.New("data: empty first object")
		}
		for k := range fields {
			t.cols = append(t.cols, k)
		}
		sort.Strings(t.cols)
	}
	row := make([]string, len(t.cols))
	for i, c := range t.cols {
		row[i] = fields[c]
		delete(fields, c)
	}
	if len(fields) > 0 {
		return fmt.Errorf("data: new column after first row at row %d", len(t.rows)+1)
	}
	return t.append(row)
}
