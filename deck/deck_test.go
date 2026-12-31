package deck_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"image"
	"image/png"
	"io"
	"path"
	"strings"
	"testing"

	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/deck"
)

func inspect(t *testing.T, b []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := files[f.Name]; exists {
			t.Fatal("duplicate part", f.Name)
		}
		files[f.Name] = string(raw)
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			d := xml.NewDecoder(bytes.NewReader(raw))
			for {
				_, err := d.Token()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(f.Name, err)
				}
			}
		}
	}
	for name, body := range files {
		if !strings.HasSuffix(name, ".rels") {
			continue
		}
		var links struct {
			Refs []struct {
				Target string `xml:"Target,attr"`
			} `xml:"Relationship"`
		}
		if err := xml.Unmarshal([]byte(body), &links); err != nil {
			t.Fatal(err)
		}
		for _, r := range links.Refs {
			target := path.Join(path.Dir(path.Dir(name)), r.Target)
			if _, found := files[target]; !found {
				t.Errorf("broken reference from %s to %s", name, target)
			}
		}
	}
	return files
}

func TestNativeChartWorkbookAndNotes(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 10, 10))); err != nil {
		t.Fatal(err)
	}
	r := data.Report{Query: data.Query{Op: "sum", Column: "sales"}, Groups: []data.Group{{Label: "=1+1", Value: -2.25, Samples: 5}, {Label: "A < B", Value: 7, Samples: 2}}}
	d := deck.Presentation{Title: "A & B", Subtitle: "汉字", Slides: []deck.Slide{
		{Title: "Growth", Body: "Tracked", Chart: &r, Notes: []string{"https://go.dev/doc/?a&b"}},
		{Title: "Summary", Points: []string{"one", "two"}},
		{Title: "Image", Image: picture.Bytes()},
	}}
	b, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	b2, err := d.Bytes()
	if err != nil || !bytes.Equal(b, b2) {
		t.Fatal("nondeterministic", err)
	}
	files := inspect(t, b)
	workbook := inspect(t, []byte(files["ppt/embeddings/Data2.xlsx"]))
	sheet := workbook["xl/worksheets/sheet1.xml"]
	for _, part := range []string{"=1+1", "A &lt; B", "-2.25"} {
		if !strings.Contains(sheet, part) || !strings.Contains(files["ppt/charts/chart2.xml"], part) {
			t.Error("lost value", part)
		}
	}
	if strings.Contains(sheet, "<f>") || !strings.Contains(files["ppt/charts/chart2.xml"], "Data!$B$2:$B$3") ||
		!strings.Contains(files["ppt/notesSlides/notesSlide2.xml"], "a&amp;b") ||
		!strings.Contains(files["ppt/slides/slide1.xml"], "A &amp; B") || !strings.Contains(files["ppt/slides/slide4.xml"], "<p:pic>") {
		t.Fatal("missing native parts")
	}
}

func TestRejectsOverflow(t *testing.T) {
	for _, s := range []deck.Slide{{Title: "Too long", Body: strings.Repeat("试", 600)}, {Title: "Bad", Image: []byte("x")}, {Title: "Empty"}, {Title: "Mix", Points: []string{"a"}, Chart: &data.Report{}}} {
		if _, err := (deck.Presentation{Title: "Title", Slides: []deck.Slide{s}}).Bytes(); err == nil {
			t.Fatal("invalid slide accepted")
		}
	}
}
