package model3d

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// Distances use the inverse rotation (transpose of the orthonormal basis).
// Only the sign and local interpolation near the zero set are required.
func (s solid) distance(v Vec3) float64 {
	q := v.Sub(s.Position)
	x, y, z := q.Dot(s.x), q.Dot(s.y), q.Dot(s.z)
	h := s.Height / 2
	switch s.Kind {
	case "box":
		return max(math.Abs(x)-s.Size.X/2, math.Abs(y)-s.Size.Y/2, math.Abs(z)-s.Size.Z/2)
	case "sphere":
		return math.Sqrt(x*x+y*y+z*z) - s.Radius
	}
	rho := math.Sqrt(x*x + z*z)
	switch s.Kind {
	case "torus":
		d := rho - s.Radius
		return math.Sqrt(d*d+y*y) - s.Tube
	case "tube":
		return max(rho-s.Radius, s.Tube-rho, math.Abs(y)-h)
	case "cone":
		return max(rho-s.Radius*(h-y)/s.Height, math.Abs(y)-h)
	default:
		return max(rho-s.Radius, math.Abs(y)-h)
	}
}

func (s solid) halfBounds() Vec3 {
	r, h := s.Radius, s.Height/2
	switch s.Kind {
	case "box":
		abs := func(v Vec3) Vec3 { return Vec3{math.Abs(v.X), math.Abs(v.Y), math.Abs(v.Z)} }
		return abs(s.x).Scale(s.Size.X / 2).Add(abs(s.y).Scale(s.Size.Y / 2)).Add(abs(s.z).Scale(s.Size.Z / 2))
	case "sphere":
		return Vec3{r, r, r}
	case "torus":
		h = s.Tube
	}
	extent := func(d float64) float64 {
		x := r * math.Sqrt(max(0, 1-d*d))
		if s.Kind == "torus" {
			return x + s.Tube
		}
		return x + h*math.Abs(d)
	}
	return Vec3{extent(s.y.X), extent(s.y.Y), extent(s.y.Z)}
}

// Surface nets: each cell crossed by the surface owns one vertex at the
// mean of its edge intersections. Each sign-changing lattice edge joins four
// such vertices. Two layers of exterior samples close the boundary.
func contour(ctx context.Context, all []solid, resolution int) (Mesh, float64, error) {
	var lo, hi Vec3
	for i, s := range all {
		if s.Op == "subtract" || s.Op == "intersect" {
			continue
		}
		half := s.halfBounds()
		a, b := s.Position.Sub(half), s.Position.Add(half)
		if i == 0 {
			lo, hi = a, b
			continue
		}
		lo = Vec3{min(lo.X, a.X), min(lo.Y, a.Y), min(lo.Z, a.Z)}
		hi = Vec3{max(hi.X, b.X), max(hi.Y, b.Y), max(hi.Z, b.Z)}
	}
	span := hi.Sub(lo)
	pitch := max(span.X, span.Y, span.Z) / float64(resolution)
	// Centre the padded grid on the actual bounds. Half-cell offsets keep
	// the sides of axis-aligned boxes away from the lattice vertices.
	count := func(size float64) int { return int(math.Ceil(size/pitch)) + 4 }
	nx, ny, nz := count(span.X), count(span.Y), count(span.Z)
	n := nx * ny * nz
	if n*len(all) > 48_000_000 {
		return Mesh{}, 0, errors.New("model3d: reduce CSG resolution or number of parts")
	}
	grid := Vec3{float64(nx - 1), float64(ny - 1), float64(nz - 1)}
	origin := lo.Add(hi).Scale(.5).Sub(grid.Scale(pitch / 2))
	point := func(x, y, z int) Vec3 { return origin.Add(Vec3{float64(x), float64(y), float64(z)}.Scale(pitch)) }
	field := make([]float64, n)
	material := make([]uint8, n)
	touched := make([]bool, len(all))
	for z := range nz {
		if err := ctx.Err(); err != nil {
			return Mesh{}, 0, err
		}
		for y := range ny {
			for x := range nx {
				i := x + nx*(y+ny*z)
				v := point(x, y, z)
				value := math.Inf(1)
				for j := range all {
					s := &all[j]
					d := s.distance(v)
					switch s.Op {
					case "subtract":
						if value < 0 && d < 0 {
							touched[j] = true
						}
						value = max(value, -d)
					case "intersect":
						if value < 0 && d < 0 {
							touched[j] = true
						}
						value = max(value, d)
					default:
						if d < 0 {
							touched[j] = true
						}
						if d < value {
							value = d
							material[i] = uint8(j)
						}
					}
				}
				field[i] = value
			}
		}
	}
	for j, ok := range touched {
		if !ok {
			return Mesh{}, 0, fmt.Errorf("model3d: part %d has no sampled interior or misses the solid (%.4g mm cells), check placement or increase resolution", j+1, pitch)
		}
	}
	var mesh Mesh
	ids := make([]int, n)
	stride := [3]int{1, nx, nx * ny}
	axis := [3]Vec3{{X: pitch}, {Y: pitch}, {Z: pitch}}
	// Cells on the negative side of each coordinate axis have already
	// been processed, so connectivity needs no hash table or vertex welding.
	for z := range nz - 1 {
		if err := ctx.Err(); err != nil {
			return Mesh{}, 0, err
		}
		for y := range ny - 1 {
			for x := range nx - 1 {
				i := x + nx*(y+ny*z)
				var sum Vec3
				var crossings int
				for a, step := range stride {
					b, c := (a+1)%3, (a+2)%3
					for corner := range 4 {
						j := i + (corner&1)*stride[b] + (corner>>1)*stride[c]
						from, to := field[j], field[j+step]
						if (from < 0) == (to < 0) {
							continue
						}
						frac := from / (from - to)
						sum = sum.Add(axis[a].Scale(frac))
						if corner&1 != 0 {
							sum = sum.Add(axis[b])
						}
						if corner&2 != 0 {
							sum = sum.Add(axis[c])
						}
						crossings++
					}
				}
				if crossings == 0 {
					continue
				}
				ids[i] = len(mesh.Vertices)
				mesh.Vertices = append(mesh.Vertices, point(x, y, z).Add(sum.Scale(1/float64(crossings))))
				for a, step := range stride {
					if (field[i] < 0) == (field[i+step] < 0) {
						continue
					}
					b, c := stride[(a+1)%3], stride[(a+2)%3]
					k := i
					if field[i] >= 0 {
						b, c = c, b
						k += step
					}
					tint := all[material[k]].tint
					p, q, r, s := ids[i], ids[i-b], ids[i-b-c], ids[i-c]
					mesh.Faces = append(mesh.Faces, Face{[3]int{p, q, r}, tint}, Face{[3]int{p, r, s}, tint})
					if len(mesh.Faces) > MaxFaces {
						return Mesh{}, 0, errors.New("model3d: reduce resolution, too many triangles")
					}
				}
			}
		}
	}
	return mesh, pitch, nil
}
