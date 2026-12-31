package demo

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herlanai/omnix"
)

func TestOfflineStudio(t *testing.T) {
	dir := t.TempDir()
	var events []omnix.Event
	r, err := Run(t.Context(), Options{Dir: dir, Observe: func(e omnix.Event) { events = append(events, e) }})
	if err != nil {
		t.Fatalf("%v, %+v", err, r)
	}
	if r.Steps != 3 || len(r.Calls) != 8 || len(r.Artifacts) != 8 || !strings.Contains(r.Answer, "100 个项目") || !strings.Contains(r.Answer, "6 个仓库") || events[len(events)-1].Kind != "done" {
		t.Fatalf("%+v", r)
	}
	kinds := map[string]int{}
	for _, f := range r.Artifacts {
		kinds[f.Kind]++
		raw, err := os.ReadFile(filepath.Join(dir, f.Location))
		if err != nil || int64(len(raw)) != f.Bytes || fmt.Sprintf("%x", sha256.Sum256(raw)) != f.SHA256 {
			t.Fatalf("invalid receipt %+v: %v", f, err)
		}
		switch f.Kind {
		case "pptx", "xlsx":
			z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
			if err != nil {
				t.Fatal(err)
			}
			if f.Kind == "pptx" {
				for _, name := range []string{"ppt/charts/chart3.xml", "ppt/charts/chart2.xml", "ppt/slides/slide5.xml", "ppt/notesSlides/notesSlide5.xml"} {
					if _, err := z.Open(name); err != nil {
						t.Fatal(err)
					}
				}
			}
		case "image":
			im, err := png.DecodeConfig(bytes.NewReader(raw))
			if err != nil || im.Width != 1280 || im.Height != 720 {
				t.Fatal(im, err)
			}
		case "video":
			if !bytes.Contains(raw, []byte("avc1")) || !bytes.Contains(raw, []byte("moov")) {
				t.Fatal("invalid movie")
			}
		case "report":
			if !bytes.Contains(raw, []byte("PPTAgent")) || !bytes.Contains(raw, []byte("earendil-works/pi")) {
				t.Fatal(string(raw))
			}
		}
	}
	if len(kinds) != 7 || kinds["analysis"] != 2 {
		t.Fatal(kinds)
	}
}
