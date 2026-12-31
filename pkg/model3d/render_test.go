package model3d

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestPNGShading(t *testing.T) {
	m := primitive(Part{Kind: "sphere", Radius: 2}, 48, color.NRGBA{39, 161, 157, 255})
	body, err := m.PNG(t.Context(), 256)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	green := func(x, y int) uint32 { _, g, _, _ := img.At(x, y).RGBA(); return g >> 8 }
	if green(80, 84) < green(172, 170)+35 {
		t.Fatal("expected a smoothly lit sphere")
	}
	if green(128, 226) > green(128, 248)-6 {
		t.Fatal("missing ground shadow")
	}
}

func TestPNGFramingAndMaterials(t *testing.T) {
	m := primitive(Part{Kind: "box", Size: Vec3{2, 3, 2}}, 16, color.NRGBA{200, 50, 30, 255})
	const size = 211
	body, err := m.PNG(t.Context(), size)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil || img.Bounds() != image.Rect(0, 0, size, size) {
		t.Fatalf("expected %d px PNG, got %v, %v", size, img, err)
	}
	ink, soft := image.Rectangle{}, 0
	colors := make(map[uint32]bool)
	for y := range size {
		for x := range size {
			r, g, b, a := img.At(x, y).RGBA()
			if a != 0xffff {
				t.Fatal("nonopaque PNG")
			}
			if r > 2*g && r > 2*b {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
				colors[r] = true
			}
			if r > g+0x800 && r < 2*g {
				soft++
			}
		}
	}
	if !ink.In(image.Rect(12, 9, size-12, size-9)) || max(ink.Dx(), ink.Dy()) < size*8/10 || len(colors) < 3 || soft < 30 {
		t.Fatalf("unexpected framing, shading or anti-aliasing: %v, %d shades, %d edge pixels", ink, len(colors), soft)
	}
	for i, v := range m.Vertices {
		m.Vertices[i] = v.Scale(32).Add(Vec3{13, -30, 50})
	}
	moved, err := m.PNG(t.Context(), size)
	if err != nil || !bytes.Equal(body, moved) {
		t.Fatalf("framing changed with position or uniform scale: %v", err)
	}
}

func TestPNGDepthOrdering(t *testing.T) {
	view := Vec3{.65, .55, 1}
	m := Mesh{
		Vertices: []Vec3{{-1, -1, 0}, {1, -1, 0}, {0, 1, 0}},
		Faces: []Face{
			{[3]int{0, 1, 2}, color.NRGBA{0, 200, 0, 255}},
			{[3]int{3, 4, 5}, color.NRGBA{0, 0, 200, 255}},
		},
	}
	for _, p := range m.Vertices {
		m.Vertices = append(m.Vertices, p.Add(view))
	}
	for range 2 {
		data, err := m.PNG(t.Context(), 128)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := img.At(64, 64).RGBA()
		if b < g+10000 || b < r+10000 {
			t.Fatalf("back face occludes front: %d %d %d", r, g, b)
		}
		m.Faces[0], m.Faces[1] = m.Faces[1], m.Faces[0]
	}
}

func TestPNGGuards(t *testing.T) {
	m := primitive(Part{Kind: "sphere", Radius: 2}, 48, color.NRGBA{50, 100, 100, 255})
	for _, n := range []int{-1, 127, 1601} {
		if body, err := m.PNG(t.Context(), n); err == nil || len(body) != 0 {
			t.Fatalf("accepted invalid size %d", n)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if body, err := m.PNG(ctx, 1600); !errors.Is(err, context.Canceled) || len(body) != 0 {
		t.Fatal("ignored cancellation")
	}
	if body, err := (Mesh{}).PNG(t.Context(), 128); err == nil || len(body) != 0 {
		t.Fatal("rendered invalid mesh")
	}
	r := newPreviewRaster(16)
	r.work = 20
	tri := [3]previewVertex{{pos: Vec3{-1e6, -1e6, 0}}, {pos: Vec3{1e6, -1e6, 0}}, {pos: Vec3{0, 1e6, 0}}}
	if err := r.draw(t.Context(), tri); err == nil {
		t.Fatal("ignored overdraw budget")
	}
}

func BenchmarkPNG(b *testing.B) {
	m := primitive(Part{Kind: "torus", Radius: 5, Tube: 2}, 128, color.NRGBA{39, 161, 157, 255})
	for b.Loop() {
		if _, err := m.PNG(b.Context(), 1600); err != nil {
			b.Fatal(err)
		}
	}
}
