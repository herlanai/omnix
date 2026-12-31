package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herlanai/omnix/examples/model3d/samples"
	"github.com/herlanai/omnix/pkg/model3d"
)

func TestSampleMeshes(t *testing.T) {
	for _, name := range []string{"", "flange", "vase"} {
		raw, err := readSpec("", name)
		if err != nil {
			t.Fatal(err)
		}
		var spec model3d.Spec
		if err := json.Unmarshal(raw, &spec); err != nil {
			t.Fatal(err)
		}
		_, report, err := model3d.Build(t.Context(), spec)
		if err != nil || !report.Closed || report.BadEdges != 0 {
			t.Fatalf("%q: %+v, %v", name, report, err)
		}
		if name == "flange" {
			// A connected, closed triangulated surface with one central
			// hole and six bolt holes has V - F/2 = 2 - 2*7.
			if report.Shells != 1 || report.CellMM == 0 || report.Vertices-report.Triangles/2 != -12 {
				t.Fatalf("expected seven through holes, got %+v", report)
			}
		} else if name == "vase" {
			if report.Shells != 41 || report.SizeMM.Y != 119 {
				t.Fatalf("missing vase detail: %+v", report)
			}
		} else if string(raw) != samples.Rocket || report.Shells != len(spec.Parts) || report.CellMM != 0 {
			t.Fatalf("default assembly lost its independent parts: %+v", report)
		}
	}
}

func TestExportAndReuse(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "box.json")
	const doc = `{"parts":[{"kind":"box","size":[5,6,7],"position":[3,5,-2],"color":"#bb7521"}]}`
	if err := os.WriteFile(input, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "models", "one")
	var log bytes.Buffer
	if err := run(t.Context(), []string{"-input", input, "-size", "144", "-out", out}, &log); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), filepath.Join(out, "preview.png")) {
		t.Fatalf("missing preview path in %q", log.String())
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if got := read("model.json"); string(got) != doc {
		t.Fatal("editable input changed")
	}
	var report model3d.Report
	if err := json.Unmarshal(read("report.json"), &report); err != nil || report.VolumeMM3 != 210 || report.Triangles != 12 {
		t.Fatalf("bad report %+v, %v", report, err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(read("preview.png")))
	if err != nil || cfg.Width != 144 || cfg.Height != 144 {
		t.Fatalf("bad preview %+v, %v", cfg, err)
	}
	if data := read("model.glb"); len(data) < 12 || string(data[:4]) != "glTF" || int(binary.LittleEndian.Uint32(data[8:])) != len(data) {
		t.Fatal("invalid GLB header")
	}
	if data := read("model.stl"); len(data) != 84+12*50 || binary.LittleEndian.Uint32(data[80:]) != 12 {
		t.Fatal("incorrect binary STL triangles")
	}
	if bytes.Count(read("model.obj"), []byte("\nf ")) != 12 {
		t.Fatal("incomplete OBJ")
	}
	// The editable file can be used as the input of a separate build.
	in := filepath.Join(out, "model.json")
	if err := run(t.Context(), []string{"-input", in, "-out", filepath.Join(dir, "two"), "-size", "128"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"-input", in, "-out", out}, io.Discard); !errors.Is(err, os.ErrExist) || string(read("model.json")) != doc {
		t.Fatalf("existing directory not protected: %v", err)
	}
}

func TestFailedBuildDoesNotPublish(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out")
	input := filepath.Join(dir, "bad.json")
	for _, doc := range []string{
		"{", "\xff", strings.Repeat(" ", 128<<10+1),
		`{"parts":[{"kind":"box","size":[1,2]}]}`,
		`{"parts":[{"kind":"sphere","radius":5,"output":"unexpected"}]}`,
	} {
		if err := os.WriteFile(input, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), []string{"-input", input, "-out", target}, io.Discard); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, []string{"-out", target}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	m, r, err := model3d.Build(t.Context(), model3d.Spec{Parts: []model3d.Part{{Kind: "cone", Radius: 2, Height: 5}}})
	if err != nil {
		t.Fatal(err)
	}
	// Fail encoding the last metadata file after all geometry has been written.
	r.VolumeMM3 = math.NaN()
	if _, err := writeBundle(t.Context(), target, nil, m, r, 128); err == nil {
		t.Fatal("expected report encoding failure")
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial output remained: %v", err)
	}
}
