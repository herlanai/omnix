package model3d

import (
	"fmt"
	"image/color"
	"math"
	"testing"
)

func TestPrimitiveSolids(t *testing.T) {
	tint := color.NRGBA{R: 75, G: 201, B: 106, A: 150}
	for _, tc := range []struct {
		part   Part
		half   Vec3
		euler  int
		onAxis int
	}{
		{Part{Kind: "box", Size: Vec3{2, 4, 6}}, Vec3{1, 2, 3}, 2, 0},
		{Part{Kind: "sphere", Radius: 2}, Vec3{2, 2, 2}, 2, 2},
		{Part{Kind: "cylinder", Radius: 2, Height: 7}, Vec3{2, 3.5, 2}, 2, 2},
		{Part{Kind: "cone", Radius: 2, Height: 7}, Vec3{2, 3.5, 2}, 2, 2},
		{Part{Kind: "torus", Radius: 3, Tube: .5}, Vec3{3.5, .5, 3.5}, 0, 0},
		{Part{Kind: "tube", Radius: 3, Tube: 2, Height: 1}, Vec3{3, .5, 3}, 0, 0},
	} {
		for _, segments := range []int{8, 13, 32, 128} {
			p := tc.part
			t.Run(fmt.Sprintf("%s/%d", p.Kind, segments), func(t *testing.T) {
				m := primitive(p, segments, tint)
				if err := m.Validate(); err != nil {
					t.Fatal(err)
				}
				if segments%4 == 0 {
					lo, hi := m.Bounds()
					if lo != tc.half.Scale(-1) || hi != tc.half {
						t.Fatalf("unexpected bounds %v to %v", lo, hi)
					}
				}
				points := make(map[Vec3]bool)
				axis := 0
				for _, v := range m.Vertices {
					if points[v] {
						t.Fatalf("duplicate vertex %v", v)
					}
					points[v] = true
					r := math.Hypot(v.X, v.Z)
					if r == 0 {
						axis++
					}
					switch p.Kind {
					case "sphere":
						if math.Abs(v.Length()-p.Radius) > 1e-12 {
							t.Fatalf("vertex off sphere %v", v)
						}
					case "torus":
						if math.Abs(math.Hypot(r-p.Radius, v.Y)-p.Tube) > 1e-12 {
							t.Fatalf("vertex off torus %v", v)
						}
					case "tube":
						if math.Min(math.Abs(r-p.Radius), math.Abs(r-p.Tube)) > 1e-12 {
							t.Fatalf("unexpected tube radius %g", r)
						}
					}
				}
				if axis != tc.onAxis {
					t.Fatalf("expected %d axis vertices, got %d", tc.onAxis, axis)
				}
				checkPrimitiveFaces(t, p, m, tint, segments, tc.euler)
			})
		}
	}
}

func checkPrimitiveFaces(t *testing.T, p Part, m Mesh, tint color.NRGBA, segments, euler int) {
	t.Helper()
	var volume float64
	oriented := make(map[[2]int]bool)
	for _, f := range m.Faces {
		if f.Color != tint {
			t.Fatalf("wrong tint on %v", f)
		}
		for j, from := range f.Vertices {
			edge := [2]int{from, f.Vertices[(j+1)%3]}
			if oriented[edge] {
				t.Fatalf("duplicate directed edge %v", edge)
			}
			oriented[edge] = true
		}
		a, b, c := m.Vertices[f.Vertices[0]], m.Vertices[f.Vertices[1]], m.Vertices[f.Vertices[2]]
		n := b.Sub(a).Cross(c.Sub(a))
		volume += a.Dot(n) / 6
		// Convex primitives contain the origin. For the two annular
		// primitives, use a point on the centerline inside the material.
		inside := Vec3{}
		if p.Kind == "torus" || p.Kind == "tube" {
			radius := p.Radius
			if p.Kind == "tube" {
				radius = (p.Radius + p.Tube) / 2
			}
			inside = Vec3{X: a.X, Z: a.Z}.Unit().Scale(radius)
		}
		if n.Dot(a.Sub(inside)) <= 0 {
			t.Fatalf("face %v is not outward", f.Vertices)
		}
	}
	for e := range oriented {
		if !oriented[[2]int{e[1], e[0]}] {
			t.Fatalf("open edge %v", e)
		}
	}
	if chi := len(m.Vertices) - len(oriented)/2 + len(m.Faces); chi != euler {
		t.Fatalf("Euler characteristic %d, expected %d", chi, euler)
	}
	want := facetedVolume(p, segments, len(m.Vertices))
	if math.Abs(volume-want) > 1e-10*want {
		t.Fatalf("signed volume %.12g, expected %.12g", volume, want)
	}
}

// Expected volume of the polygonal solids, including the finite sampling
// error. A sphere is a stack of frusta. For a torus integrate outer minus
// inner regular polygon areas through the polygonal cross section.
func facetedVolume(p Part, segments, vertices int) float64 {
	area := func(n int, r float64) float64 {
		return float64(n) * math.Sin(2*math.Pi/float64(n)) * r * r / 2
	}
	base := area(segments, p.Radius)
	switch p.Kind {
	case "box":
		return p.Size.X * p.Size.Y * p.Size.Z
	case "cone":
		return base * p.Height / 3
	case "cylinder":
		return base * p.Height
	case "tube":
		return (base - area(segments, p.Tube)) * p.Height
	case "torus":
		return 2 * area(segments, 1) * p.Radius * area(vertices/segments, p.Tube)
	case "sphere":
		stacks := 1 + (vertices-2)/segments
		return base * p.Radius * 2 / 3 * (1 + math.Cos(math.Pi/float64(stacks)))
	default:
		panic(p.Kind)
	}
}
