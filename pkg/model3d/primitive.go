package model3d

import (
	"image/color"
	"math"
)

// A meridian runs counterclockwise in the radius/Y plane. Open profiles
// start and end on the axis. Closed profiles leave a hole through the solid.
type meridianPoint struct{ radius, y float64 }

// primitive builds a validated part in its local coordinate frame.
func primitive(p Part, segments int, tint color.NRGBA) Mesh {
	r, h := p.Radius, p.Height/2
	var path []meridianPoint
	switch p.Kind {
	case "box":
		x, y, z := p.Size.X/2, p.Size.Y/2, p.Size.Z/2
		m := Mesh{
			Vertices: []Vec3{
				{-x, -y, -z}, {x, -y, -z}, {x, y, -z}, {-x, y, -z},
				{-x, -y, z}, {x, -y, z}, {x, y, z}, {-x, y, z},
			},
			Faces: make([]Face, 0, 12),
		}
		for _, q := range [6][4]int{
			{0, 3, 2, 1}, {4, 5, 6, 7}, {0, 4, 7, 3},
			{1, 2, 6, 5}, {0, 1, 5, 4}, {3, 7, 6, 2},
		} {
			primitiveQuad(&m, tint, q[0], q[1], q[2], q[3])
		}
		return m
	case "cone":
		path = []meridianPoint{{0, -h}, {r, -h}, {0, h}}
	case "cylinder":
		path = []meridianPoint{{0, -h}, {r, -h}, {r, h}, {0, h}}
	case "tube":
		path = []meridianPoint{{p.Tube, -h}, {r, -h}, {r, h}, {p.Tube, h}}
	case "sphere":
		// Use an even number of latitude intervals to include the equator.
		stacks := 2 * ((segments + 3) / 4)
		path = make([]meridianPoint, stacks+1)
		for j := range path {
			s, c := sampleCircle(j, 2*stacks)
			path[j] = meridianPoint{r * s, -r * c}
		}
	case "torus":
		sides := max(8, 4*((segments+7)/8))
		path = make([]meridianPoint, sides)
		for j := range path {
			s, c := sampleCircle(j, sides)
			path[j] = meridianPoint{r + p.Tube*c, p.Tube * s}
		}
	default:
		return Mesh{}
	}
	return revolve(path, segments, tint)
}

// Return exact cardinal values so a pole is a point, not a tiny ring.
func sampleCircle(i, count int) (sin, cos float64) {
	if 4*i%count == 0 {
		cardinal := [...]float64{0, 1, 0, -1, 0}
		q := 4 * i / count
		return cardinal[q], cardinal[q+1]
	}
	return math.Sincos(2 * math.Pi * float64(i) / float64(count))
}

func revolve(path []meridianPoint, segments int, tint color.NRGBA) Mesh {
	// Each row is a ring, except the cap centers and poles which occupy
	// a single vertex each. Wrap both seams by index, never by duplication.
	offset := make([]int, len(path))
	n := 0
	for j, p := range path {
		offset[j] = n
		if p.radius == 0 {
			n++
		} else {
			n += segments
		}
	}
	m := Mesh{Vertices: make([]Vec3, n), Faces: make([]Face, 0, 2*n)}
	links := len(path)
	if path[0].radius == 0 {
		links--
	}
	index := func(j, i int) int {
		if path[j].radius == 0 {
			return offset[j]
		}
		return offset[j] + i
	}
	for i := range segments {
		s, c := sampleCircle(i, segments)
		for j, p := range path {
			if i == 0 || p.radius != 0 {
				m.Vertices[index(j, i)] = Vec3{p.radius * c, p.y, p.radius * s}
			}
		}
		next := (i + 1) % segments
		for j := range links {
			k := (j + 1) % len(path)
			primitiveQuad(&m, tint, index(j, i), index(k, i), index(k, next), index(j, next))
		}
	}
	return m
}

// The two angular samples coincide at an axis vertex, leaving one triangle.
func primitiveQuad(m *Mesh, tint color.NRGBA, a, b, c, d int) {
	if b != c {
		m.Faces = append(m.Faces, Face{[3]int{a, b, c}, tint})
	}
	if a != d {
		m.Faces = append(m.Faces, Face{[3]int{a, c, d}, tint})
	}
}
