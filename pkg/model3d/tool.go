package model3d

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"github.com/herlanai/omnix/pkg/tools"
)

const ToolName = "create_3d_model"

// Studio keeps only the most recent successful build in memory. Use one
// per agent task. The host decides which artifacts to publish and where.
type Studio struct {
	build  sync.Mutex
	mu     sync.RWMutex
	mesh   Mesh
	report Report
}

// Latest returns a detached snapshot. A failed revision doesn't replace it.
func (s *Studio) Latest() (Mesh, Report, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.mesh.Faces) == 0 {
		return Mesh{}, Report{}, false
	}
	return Mesh{Vertices: slices.Clone(s.mesh.Vertices), Faces: slices.Clone(s.mesh.Faces)}, s.report, true
}

// Tool accepts a complete model, never code, URLs, or host file paths.
// The result is intentionally small. No geometry or image enters the log.
func (s *Studio) Tool() *tools.Tool {
	vector := func(description string) *tools.JsonSchemaNode {
		return &tools.JsonSchemaNode{Type: tools.TypeArray, Description: description, Items: &tools.JsonSchemaNode{Type: tools.TypeNumber},
			MinItems: new(3), MaxItems: new(3)}
	}
	dim := &tools.JsonSchemaNode{Type: tools.TypeNumber, Minimum: new(0.01), Maximum: new(100000.0)}
	part := &tools.JsonSchemaNode{Type: tools.TypeObject, AdditionalProperties: new(false), Required: []string{"kind"},
		Properties: map[string]*tools.JsonSchemaNode{
			"kind":    {Type: tools.TypeString, Enum: []any{"box", "sphere", "cylinder", "cone", "torus", "tube", "revolve"}},
			"profile": {Type: tools.TypeArray, Description: "Revolve [radius,y] points around local Y. Open ends cap on axis. Repeat first point to close a hollow section. Assembly only.", MinItems: new(2), MaxItems: new(64), Items: &tools.JsonSchemaNode{Type: tools.TypeArray, MinItems: new(2), MaxItems: new(2), Items: &tools.JsonSchemaNode{Type: tools.TypeNumber}}},
			"repeat": {Type: tools.TypeObject, Description: "Copies including original, 128 total parts max. Use either step or around (evenly rotate position and orientation around world axis).", AdditionalProperties: new(false), Required: []string{"count"}, Properties: map[string]*tools.JsonSchemaNode{
				"count":  {Type: tools.TypeInteger, Minimum: new(2.0), Maximum: new(128.0)},
				"step":   vector("Offset per copy in mm."),
				"around": {Type: tools.TypeString, Enum: []any{"x", "y", "z"}},
			}},
			"size":   vector("Box only: full X,Y,Z dimensions in mm."),
			"radius": dim, "height": dim,
			"tube":     {Type: tools.TypeNumber, Description: "Torus minor radius or hollow tube inner radius, smaller than radius.", Minimum: dim.Minimum, Maximum: dim.Maximum},
			"position": vector("Centre [x,y,z] mm, Y up, +Z front. Default origin."),
			"rotation": vector("Rotate about local centre in degrees around X, then Y, then Z."),
			"color":    {Type: tools.TypeString, Pattern: "^#[0-9a-fA-F]{6}$"},
			"op":       {Type: tools.TypeString, Enum: []any{"union", "subtract", "intersect"}, Description: "Omit all ops for an assembly. Any op enables approximate CSG for all parts, evaluated in order, omitted ops then union."},
		}}
	schema := &tools.JsonSchemaNode{Type: tools.TypeObject, AdditionalProperties: new(false), Required: []string{"parts"}, Properties: map[string]*tools.JsonSchemaNode{
		"parts":      {Type: tools.TypeArray, Items: part, MinItems: new(1), MaxItems: new(128)},
		"segments":   {Type: tools.TypeInteger, Minimum: new(8.0), Maximum: new(128.0), Description: "Assembly radial segments (48)."},
		"resolution": {Type: tools.TypeInteger, Minimum: new(16.0), Maximum: new(112.0), Description: "CSG samples on the longest axis (64). Increase for small details."},
	}}
	return &tools.Tool{Name: ToolName, Schema: schema,
		Description: "Build a complete 3D model in millimetres. Box takes size, sphere radius, cylinder/cone radius and height, torus radius and tube, hollow tube radius, tube and height. Revolve takes profile. Axial shapes point up Y. Use only relevant dimensions. Check returned dimensions and shell count. Assembly volumes sum shells including overlaps. CSG is approximate. Correct errors by resubmitting the whole model.",
		Execute: func(ctx context.Context, args map[string]any) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := schema.Validate(args); err != nil {
				return nil, err
			}
			raw, err := json.Marshal(args)
			if err != nil || len(raw) > 128<<10 {
				return nil, errors.New("model3d: invalid or oversized specification")
			}
			var spec Spec
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&spec); err != nil {
				return nil, err
			}
			s.build.Lock()
			defer s.build.Unlock()
			m, r, err := Build(ctx, spec)
			if err != nil {
				return nil, err
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			s.mesh, s.report = m, r
			return r, nil
		}}
}
