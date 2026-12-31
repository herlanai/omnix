package model3d

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/herlanai/omnix/pkg/tools"
)

func TestAssemblyAndInspection(t *testing.T) {
	m, r, err := Build(t.Context(), Spec{Parts: []Part{{Kind: "box", Size: Vec3{2, 3, 4}, Position: Vec3{8, -9, 1}, Rotation: Vec3{0, 0, 90}, Color: "#ad3159"}}})
	if err != nil || math.Abs(r.SizeMM.X-3) > 1e-10 || math.Abs(r.SizeMM.Y-2) > 1e-10 || r.SizeMM.Z != 4 || r.VolumeMM3 != 24 || r.AreaMM2 != 52 || !r.Closed || r.Shells != 1 || r.CellMM != 0 {
		t.Fatalf("box %+v %v", r, err)
	}
	f := m.Faces[0]
	if f.Color.R != 0xad || f.Color.B != 0x59 {
		t.Fatal("lost color")
	}
	m.Faces = m.Faces[1:]
	if open, err := m.Inspect(); err != nil || open.Closed || open.BadEdges != 3 {
		t.Fatal(open, err)
	}
	f.Vertices[1], f.Vertices[2] = f.Vertices[2], f.Vertices[1]
	m.Faces = append(m.Faces, f)
	if flipped, err := m.Inspect(); err != nil || flipped.Closed || flipped.BadEdges != 3 {
		t.Fatal(flipped, err)
	}
}

func TestCSG(t *testing.T) {
	base := Part{Kind: "box", Size: Vec3{40, 20, 40}}
	for _, tc := range []struct {
		name   string
		tool   Part
		volume float64
		genus  int
	}{
		{"bore", Part{Kind: "cylinder", Radius: 8, Height: 30, Op: "subtract"}, 32000 - 20*math.Pi*64, 1},
		{"side hole", Part{Kind: "cylinder", Radius: 5, Height: 60, Rotation: Vec3{90, 0, 0}, Op: "subtract"}, 32000 - 40*math.Pi*25, 1},
		{"union", Part{Kind: "box", Size: Vec3{20, 20, 40}, Position: Vec3{20, 0, 0}, Op: "union"}, 40000, 0},
		{"intersect", Part{Kind: "box", Size: Vec3{20, 20, 40}, Position: Vec3{20, 0, 0}, Op: "intersect"}, 8000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, r, err := Build(t.Context(), Spec{Parts: []Part{base, tc.tool}})
			if err != nil || !r.Closed || r.Shells != 1 || r.CellMM <= 0 || math.Abs(r.VolumeMM3-tc.volume) > .02*tc.volume {
				t.Fatalf("CSG report %+v, expected volume %.3f, error %v", r, tc.volume, err)
			}
			// Euler characteristic distinguishes a real through-hole from a
			// solid presenting a dark disc or two shallow indentations.
			if euler := r.Vertices - r.Triangles/2; euler != 2-2*tc.genus {
				t.Fatalf("unexpected topology %d", euler)
			}
			if _, err := m.Export("glb"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBuildRejectsInvalidOrInvisibleParts(t *testing.T) {
	base := Part{Kind: "box", Size: Vec3{20, 30, 40}}
	for i, s := range []Spec{
		{}, {Parts: make([]Part, 129)}, {Parts: []Part{base}, Segments: 129},
		{Parts: []Part{{Kind: "tube", Radius: 4, Tube: 5, Height: 1}}},
		{Parts: []Part{{Kind: "sphere", Radius: math.Inf(1)}}},
		{Parts: []Part{{Kind: "cone", Height: 1, Radius: 2, Rotation: Vec3{Y: math.NaN()}}}},
		{Parts: []Part{{Kind: "cylinder", Height: 10, Radius: 3, Op: "subtract"}}},
		{Parts: []Part{base, {Kind: "sphere", Radius: 3, Position: Vec3{X: 100}, Op: "subtract"}}},
		{Parts: []Part{base, {Kind: "sphere", Radius: 100, Op: "subtract"}}},
	} {
		if m, _, err := Build(t.Context(), s); err == nil || len(m.Faces) != 0 {
			t.Errorf("invalid case %d accepted", i)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := Build(ctx, Spec{Parts: []Part{base}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestStudioTransactionalTool(t *testing.T) {
	var studio Studio
	p := tools.NewPipeline().WithTool(studio.Tool())
	run := func(args map[string]any) *tools.ToolCallResult {
		return p.Run(t.Context(), &tools.ToolCallRequest{Tool: ToolName, Input: args}, nil)
	}
	if _, _, ok := studio.Latest(); ok {
		t.Fatal("new studio already has an artifact")
	}
	sphere := map[string]any{"kind": "sphere", "radius": 4}
	if res := run(map[string]any{"parts": []any{sphere}}); res.IsError {
		t.Fatal(res.Error)
	}
	m, r, ok := studio.Latest()
	if !ok || r.Vertices == 0 {
		t.Fatal(r)
	}
	m.Vertices[0] = Vec3{999, 999, 999}
	for _, bad := range []map[string]any{
		{"parts": []any{sphere}, "path": "/tmp/out.stl"},
		{"parts": []any{map[string]any{"kind": "sphere", "radius": 0}}},
		{"parts": []any{map[string]any{"kind": "box", "size": []float64{3, 4}}}},
	} {
		if !run(bad).IsError {
			t.Fatal("invalid build succeeded")
		}
	}
	next, r2, ok := studio.Latest()
	if !ok || r != r2 || reflect.DeepEqual(m.Vertices, next.Vertices) {
		t.Fatal("failed revision modified the last mesh")
	}
}
