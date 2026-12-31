// Package model3d builds, checks, renders and exports triangle meshes in
// pure Go. The construction frame is right handed, Y up, in millimetres.
package model3d

import (
	"errors"
	"fmt"
	"image/color"
	"math"
)

type Vec3 struct{ X, Y, Z float64 }

func (a Vec3) Add(b Vec3) Vec3      { return Vec3{a.X + b.X, a.Y + b.Y, a.Z + b.Z} }
func (a Vec3) Sub(b Vec3) Vec3      { return Vec3{a.X - b.X, a.Y - b.Y, a.Z - b.Z} }
func (a Vec3) Scale(k float64) Vec3 { return Vec3{a.X * k, a.Y * k, a.Z * k} }
func (a Vec3) Dot(b Vec3) float64   { return a.X*b.X + a.Y*b.Y + a.Z*b.Z }
func (a Vec3) Cross(b Vec3) Vec3 {
	return Vec3{a.Y*b.Z - a.Z*b.Y, a.Z*b.X - a.X*b.Z, a.X*b.Y - a.Y*b.X}
}
func (a Vec3) Length() float64 { return math.Sqrt(a.Dot(a)) }
func (a Vec3) Unit() Vec3 {
	if l := a.Length(); l > 0 {
		return a.Scale(1 / l)
	}
	return Vec3{}
}
func (a Vec3) within(limit float64) bool {
	return math.Abs(a.X) <= limit && math.Abs(a.Y) <= limit && math.Abs(a.Z) <= limit
}

type Face struct {
	Vertices [3]int
	Color    color.NRGBA
}
type Mesh struct {
	Vertices []Vec3
	Faces    []Face
}

// Part is an origin-centred solid. Size gives full box dimensions. Rotation
// applies degrees around X, Y and Z in that order, before translating.
type Part struct {
	Kind     string         `json:"kind"`
	Size     Vec3           `json:"size,omitzero"`
	Radius   float64        `json:"radius,omitempty"`
	Height   float64        `json:"height,omitempty"`
	Tube     float64        `json:"tube,omitempty"`
	Position Vec3           `json:"position,omitzero"`
	Rotation Vec3           `json:"rotation,omitzero"`
	Color    string         `json:"color,omitempty"`
	Op       string         `json:"op,omitempty"`
	Profile  []ProfilePoint `json:"profile,omitempty"`
	Repeat   *Pattern       `json:"repeat,omitempty"`
}

const MaxFaces = 250000

func (m Mesh) Validate() error {
	if len(m.Vertices) == 0 || len(m.Faces) == 0 {
		return errors.New("model3d: empty mesh")
	}
	if len(m.Vertices) > MaxFaces*2 || len(m.Faces) > MaxFaces {
		return errors.New("model3d: mesh limit exceeded")
	}
	for i, v := range m.Vertices {
		if !v.within(1e6) {
			return fmt.Errorf("model3d: invalid vertex %d", i)
		}
	}
	for i, f := range m.Faces {
		for _, j := range f.Vertices {
			if j < 0 || j >= len(m.Vertices) {
				return fmt.Errorf("model3d: invalid index in face %d", i)
			}
		}
		a, b, c := m.Vertices[f.Vertices[0]], m.Vertices[f.Vertices[1]], m.Vertices[f.Vertices[2]]
		if b.Sub(a).Cross(c.Sub(a)).Length() == 0 {
			return fmt.Errorf("model3d: degenerate face %d", i)
		}
	}
	return nil
}

func (m Mesh) Bounds() (lo, hi Vec3) {
	for i, v := range m.Vertices {
		if i == 0 {
			lo, hi = v, v
			continue
		}
		lo = Vec3{min(lo.X, v.X), min(lo.Y, v.Y), min(lo.Z, v.Z)}
		hi = Vec3{max(hi.X, v.X), max(hi.Y, v.Y), max(hi.Z, v.Z)}
	}
	return
}
