package model3d

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"math"
	"strconv"
)

// Spec is a complete, declarative build. With no explicit operations it
// assembles distinct shells. Supplying an operation opts into sampled CSG.
type Spec struct {
	Parts      []Part `json:"parts"`
	Segments   int    `json:"segments,omitempty"`
	Resolution int    `json:"resolution,omitempty"`
}

func (v Vec3) MarshalJSON() ([]byte, error) { return json.Marshal([3]float64{v.X, v.Y, v.Z}) }
func (v *Vec3) UnmarshalJSON(data []byte) error {
	var a []*float64
	if err := json.Unmarshal(data, &a); err != nil || len(a) != 3 || a[0] == nil || a[1] == nil || a[2] == nil {
		return errors.New("model3d: expected [x,y,z] with three numbers")
	}
	*v = Vec3{*a[0], *a[1], *a[2]}
	return nil
}

type solid struct {
	Part
	x, y, z Vec3
	tint    color.NRGBA
	path    []meridianPoint
}

func (s solid) world(v Vec3) Vec3 {
	return s.Position.Add(s.x.Scale(v.X)).Add(s.y.Scale(v.Y)).Add(s.z.Scale(v.Z))
}

func prepare(p Part) (solid, error) {
	if !p.Position.within(100000) || !p.Rotation.within(36000) {
		return solid{}, errors.New("position or rotation out of range")
	}
	switch p.Op {
	case "", "union", "subtract", "intersect":
	default:
		return solid{}, errors.New("op must be union, subtract or intersect")
	}
	positive := func(n float64) bool { return n >= 0.01 && n <= 100000 }
	var valid bool
	var path []meridianPoint
	if p.Profile != nil && p.Kind != "revolve" {
		return solid{}, errors.New("profile requires kind revolve")
	}
	switch p.Kind {
	case "box":
		valid = positive(p.Size.X) && positive(p.Size.Y) && positive(p.Size.Z) && p.Radius == 0 && p.Height == 0 && p.Tube == 0
	case "revolve":
		var err error
		path, err = profilePath(p.Profile)
		if err != nil {
			return solid{}, err
		}
		valid = p.Height == 0 && p.Radius == 0 && p.Tube == 0
	case "sphere":
		valid = positive(p.Radius) && p.Height == 0 && p.Tube == 0
	case "cylinder", "cone":
		valid = positive(p.Radius) && positive(p.Height) && p.Tube == 0
	case "torus":
		valid = positive(p.Radius) && positive(p.Tube) && p.Tube < p.Radius && p.Height == 0
	case "tube":
		valid = positive(p.Radius) && positive(p.Tube) && p.Tube < p.Radius && positive(p.Height)
	default:
		return solid{}, fmt.Errorf("unknown kind %.48q", p.Kind)
	}
	if !valid || p.Kind != "box" && p.Size != (Vec3{}) {
		return solid{}, fmt.Errorf("invalid %s dimensions, use only dimensions for this shape (0.01..100000 mm, tube < radius)", p.Kind)
	}
	tint := color.NRGBA{R: 39, G: 161, B: 157, A: 255}
	if p.Color != "" {
		if len(p.Color) != 7 || p.Color[0] != '#' {
			return solid{}, errors.New("expected #RRGGBB color")
		}
		rgb, err := strconv.ParseUint(p.Color[1:], 16, 24)
		if err != nil {
			return solid{}, errors.New("invalid color")
		}
		tint = color.NRGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), 255}
	}
	a := p.Rotation.Scale(math.Pi / 180)
	sx, cx := math.Sincos(a.X)
	sy, cy := math.Sincos(a.Y)
	sz, cz := math.Sincos(a.Z)
	return solid{Part: p, tint: tint, path: path,
		x: Vec3{cz * cy, sz * cy, -sy},
		y: Vec3{cz*sy*sx - sz*cx, sz*sy*sx + cz*cx, cy * sx},
		z: Vec3{cz*sy*cx + sz*sx, sz*sy*cx - cz*sx, cy * cx}}, nil
}

// Build validates all parameters, then checks winding and shared edges.
// On failure it returns no partial model. It never writes to a filesystem.
func Build(ctx context.Context, spec Spec) (Mesh, Report, error) {
	if err := ctx.Err(); err != nil {
		return Mesh{}, Report{}, err
	}
	if len(spec.Parts) == 0 || len(spec.Parts) > 128 {
		return Mesh{}, Report{}, errors.New("model3d: expected 1..128 parts")
	}
	if spec.Segments == 0 {
		spec.Segments = 48
	}
	if spec.Resolution == 0 {
		spec.Resolution = 64
	}
	if spec.Segments < 8 || spec.Segments > 128 || spec.Resolution < 16 || spec.Resolution > 112 {
		return Mesh{}, Report{}, errors.New("model3d: segments must be 8..128 and resolution 16..112")
	}
	all := make([]solid, 0, len(spec.Parts))
	hasProfile := false
	csg := false
	for i, p := range spec.Parts {
		s, err := prepare(p)
		if err != nil {
			return Mesh{}, Report{}, fmt.Errorf("model3d: part %d: %w", i+1, err)
		}
		if i == 0 && (p.Op == "subtract" || p.Op == "intersect") {
			return Mesh{}, Report{}, errors.New("model3d: start with a solid before cutting")
		}
		csg = csg || p.Op != ""
		hasProfile = hasProfile || s.path != nil
		all, err = s.appendCopies(all)
		if err != nil {
			return Mesh{}, Report{}, fmt.Errorf("model3d: part %d: %w", i+1, err)
		}
	}
	var m Mesh
	var cell float64
	if csg {
		if hasProfile {
			return Mesh{}, Report{}, errors.New("model3d: revolve is assembly-only, omit all op fields")
		}
		var err error
		m, cell, err = contour(ctx, all, spec.Resolution)
		if err != nil {
			return Mesh{}, Report{}, err
		}
	} else {
		for _, s := range all {
			if err := ctx.Err(); err != nil {
				return Mesh{}, Report{}, err
			}
			var p Mesh
			if s.path != nil {
				p = revolve(s.path, spec.Segments, s.tint)
			} else {
				p = primitive(s.Part, spec.Segments, s.tint)
			}
			if len(m.Faces)+len(p.Faces) > MaxFaces {
				return Mesh{}, Report{}, errors.New("model3d: too many faces, reduce segments or parts")
			}
			base := len(m.Vertices)
			for _, v := range p.Vertices {
				m.Vertices = append(m.Vertices, s.world(v))
			}
			for _, f := range p.Faces {
				for i := range f.Vertices {
					f.Vertices[i] += base
				}
				m.Faces = append(m.Faces, f)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return Mesh{}, Report{}, err
	}
	r, err := m.Inspect()
	if err != nil {
		return Mesh{}, Report{}, err
	}
	if !r.Closed || r.VolumeMM3 <= 0 {
		return Mesh{}, Report{}, fmt.Errorf("model3d: inconsistent mesh (%d bad edges), change resolution or increase feature thickness", r.BadEdges)
	}
	r.CellMM = cell
	if err := ctx.Err(); err != nil {
		return Mesh{}, Report{}, err
	}
	return m, r, nil
}
