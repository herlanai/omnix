package ooxml

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"testing"
)

func TestDeterministicPackageAndEscaping(t *testing.T) {
	const target = `folder/甲&"乙".xml`
	p := New()
	p.XML("z.xml", "application/xml", "<value>"+Escape("研究 & <数据>")+"</value>")
	p.XML("_rels/.rels", "", Rels(Rel{"worksheet", target}))
	p.Add("a.bin", "application/octet-stream", []byte{0, 1, 2})
	data, err := p.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	again, err := p.Bytes()
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("non-deterministic", err)
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range r.File {
		names = append(names, file.Name)
		f, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		switch file.Name {
		case "_rels/.rels":
			var links struct {
				Link []struct {
					ID     string `xml:"Id,attr"`
					Target string `xml:"Target,attr"`
				} `xml:"Relationship"`
			}
			if err := xml.Unmarshal(raw, &links); err != nil || len(links.Link) != 1 || links.Link[0].Target != target || links.Link[0].ID != "rId1" {
				t.Fatal(links, err)
			}
		case "z.xml":
			var value string
			if err := xml.Unmarshal(raw, &value); err != nil || value != "研究 & <数据>" {
				t.Fatal(value, err)
			}
		case "a.bin":
			if !bytes.Equal(raw, []byte{0, 1, 2}) {
				t.Fatal(raw)
			}
		case "[Content_Types].xml":
			var types struct {
				Parts []struct {
					Name string `xml:"PartName,attr"`
				} `xml:"Override"`
			}
			if err := xml.Unmarshal(raw, &types); err != nil || len(types.Parts) != 2 || types.Parts[0].Name != "/a.bin" || types.Parts[1].Name != "/z.xml" {
				t.Fatal(types, err)
			}
		}
	}
	if !slices.Equal(names, []string{"[Content_Types].xml", "_rels/.rels", "a.bin", "z.xml"}) {
		t.Fatal(names)
	}
}
