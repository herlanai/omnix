package model3d

import "math"

// Report describes the indexed shells. Closed verifies exactly two opposite
// incident directed edges per edge, not self intersections or printability.
// Volume is signed and sums the shells, including overlaps in assemblies.
type Report struct {
	Vertices  int     `json:"vertices"`
	Triangles int     `json:"triangles"`
	Shells    int     `json:"shells"`
	Closed    bool    `json:"closed"`
	BadEdges  int     `json:"bad_edges"`
	SizeMM    Vec3    `json:"size_mm"`
	AreaMM2   float64 `json:"area_mm2"`
	VolumeMM3 float64 `json:"volume_mm3"`
	CellMM    float64 `json:"cell_mm,omitempty"`
}

func (m Mesh) Inspect() (Report, error) {
	if err := m.Validate(); err != nil {
		return Report{}, err
	}
	lo, hi := m.Bounds()
	r := Report{Vertices: len(m.Vertices), Triangles: len(m.Faces), SizeMM: hi.Sub(lo)}
	parent := make([]int, r.Vertices)
	for i := range parent {
		parent[i] = i
	}
	root := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	type usage struct{ n, balance int }
	edges := make(map[[2]int]usage, len(m.Faces)*3/2)
	for _, f := range m.Faces {
		for k, a := range f.Vertices {
			b := f.Vertices[(k+1)%3]
			parent[root(a)] = root(b)
			dir := 1
			if a > b {
				a, b = b, a
				dir = -1
			}
			key := [2]int{a, b}
			u := edges[key]
			edges[key] = usage{u.n + 1, u.balance + dir}
		}
		a, b, c := m.Vertices[f.Vertices[0]], m.Vertices[f.Vertices[1]], m.Vertices[f.Vertices[2]]
		n := b.Sub(a).Cross(c.Sub(a))
		r.AreaMM2 += n.Length() / 2
		r.VolumeMM3 += n.Dot(a.Sub(lo)) / 6
	}
	for _, u := range edges {
		if u.n != 2 || u.balance != 0 {
			r.BadEdges++
		}
	}
	for i, p := range parent {
		if i == p {
			r.Shells++
		}
	}
	r.Closed = r.BadEdges == 0
	r.VolumeMM3 = math.Round(r.VolumeMM3*1e9) / 1e9
	return r, nil
}
