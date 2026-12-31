// Package ooxml writes deterministic Open Packaging Convention containers.
package ooxml

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"
)

const (
	Prefix       = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	R            = `http://schemas.openxmlformats.org/officeDocument/2006/relationships`
	RelNS        = `http://schemas.openxmlformats.org/package/2006/relationships`
	TypesNS      = `http://schemas.openxmlformats.org/package/2006/content-types`
	Spreadsheet  = `http://schemas.openxmlformats.org/spreadsheetml/2006/main`
	WorkbookMIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

func Escape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

type Rel struct{ Kind, Path string }

func Rels(links ...Rel) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<Relationships xmlns="%s">`, RelNS)
	for i, r := range links {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="%s/%s" Target="%s"/>`, i+1, R, r.Kind, Escape(r.Path))
	}
	b.WriteString("</Relationships>")
	return b.String()
}

type Package struct {
	files map[string][]byte
	types map[string]string
}

func New() *Package { return &Package{files: map[string][]byte{}, types: map[string]string{}} }
func (p *Package) Add(path, mime string, body []byte) {
	p.files[path] = body
	if mime != "" {
		p.types[path] = mime
	}
}
func (p *Package) XML(path, mime, body string) { p.Add(path, mime, []byte(Prefix+body)) }

func (p *Package) Bytes() ([]byte, error) {
	names := make([]string, 0, len(p.files))
	for name := range p.files {
		if name != "[Content_Types].xml" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var types strings.Builder
	fmt.Fprintf(&types, `<Types xmlns="%s"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`, TypesNS)
	for _, name := range names {
		if mime := p.types[name]; mime != "" {
			fmt.Fprintf(&types, `<Override PartName="/%s" ContentType="%s"/>`, Escape(name), Escape(mime))
		}
	}
	types.WriteString("</Types>")
	p.XML("[Content_Types].xml", "", types.String())
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range append([]string{"[Content_Types].xml"}, names...) {
		f, err := w.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err = f.Write(p.files[name]); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
