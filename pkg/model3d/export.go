package model3d

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"math"
	"strings"
)

// Export encodes a self-contained mesh. GLB uses metres, Y up, with up to
// 4096 glTF materials. OBJ and binary STL carry geometry in millimetres,
// Z up. All three preserve winding and use flat normals.
func (m Mesh) Export(format string) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "glb":
		return m.glb()
	case "obj":
		return m.obj(), nil
	case "stl":
		return m.stl()
	default:
		return nil, errors.New("model3d: expected glb, obj or stl")
	}
}

// A +90 degree rotation about X changes the up axis without reflection.
func zUp(p Vec3) Vec3 { return Vec3{p.X, -p.Z, p.Y} }

func (m Mesh) obj() []byte {
	var b bytes.Buffer
	b.WriteString("# OmniX OBJ, millimetres, Z up\n")
	for _, v := range m.Vertices {
		p := zUp(v)
		fmt.Fprintf(&b, "v %g %g %g\n", p.X, p.Y, p.Z)
	}
	for _, face := range m.Faces {
		i := face.Vertices
		a, v, w := m.Vertices[i[0]], m.Vertices[i[1]], m.Vertices[i[2]]
		n := zUp(v.Sub(a).Cross(w.Sub(a)).Unit())
		fmt.Fprintf(&b, "vn %g %g %g\n", n.X, n.Y, n.Z)
	}
	for j, face := range m.Faces {
		i := face.Vertices
		fmt.Fprintf(&b, "f %d//%d %d//%d %d//%d\n", i[0]+1, j+1, i[1]+1, j+1, i[2]+1, j+1)
	}
	return b.Bytes()
}

func appendVector(dst []byte, v Vec3) []byte {
	for _, x := range [...]float64{v.X, v.Y, v.Z} {
		dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(float32(x)))
	}
	return dst
}

// Compute the normal from the positions the reader actually gets. At large
// coordinates a narrow triangle can collapse during float32 quantization.
func (m Mesh) binaryTriangle(face Face, metres bool) ([3]Vec3, Vec3, error) {
	var p [3]Vec3
	for i, index := range face.Vertices {
		v := m.Vertices[index]
		if metres {
			v = v.Scale(0.001)
		} else {
			v = zUp(v)
		}
		p[i] = Vec3{float64(float32(v.X)), float64(float32(v.Y)), float64(float32(v.Z))}
	}
	n := p[1].Sub(p[0]).Cross(p[2].Sub(p[0])).Unit()
	if n == (Vec3{}) {
		return p, n, errors.New("model3d: triangle collapsed at float32 precision")
	}
	return p, n, nil
}

func (m Mesh) stl() ([]byte, error) {
	b := make([]byte, 80, 84+50*len(m.Faces))
	copy(b, "OmniX binary STL, millimetres, Z up")
	b = binary.LittleEndian.AppendUint32(b, uint32(len(m.Faces)))
	for _, f := range m.Faces {
		p, n, err := m.binaryTriangle(f, false)
		if err != nil {
			return nil, err
		}
		b = appendVector(b, n)
		for _, v := range p {
			b = appendVector(b, v)
		}
		b = binary.LittleEndian.AppendUint16(b, 0) // no vendor-specific facet color
	}
	return b, nil
}

// glTF stores the base color factor in linear light and uses straight alpha.
func gltfMaterial(c color.NRGBA) map[string]any {
	linear := func(channel uint8) float64 {
		v := float64(channel) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	material := map[string]any{
		"pbrMetallicRoughness": map[string]any{
			"baseColorFactor": [4]float64{linear(c.R), linear(c.G), linear(c.B), float64(c.A) / 255},
			"metallicFactor":  0, "roughnessFactor": 0.75,
		},
	}
	if c.A != 255 {
		material["alphaMode"] = "BLEND"
	}
	return material
}

func (m Mesh) glb() ([]byte, error) {
	// A primitive has one material. Preserve first-use ordering so a repeated
	// export has the same primitive, material and accessor numbers.
	byColor := make(map[color.NRGBA]int)
	var groups [][]int
	var materials []map[string]any
	for i, f := range m.Faces {
		group, exists := byColor[f.Color]
		if !exists {
			if len(groups) >= 4096 {
				return nil, errors.New("model3d: GLB material limit exceeded")
			}
			group = len(groups)
			byColor[f.Color] = group
			groups = append(groups, nil)
			materials = append(materials, gltfMaterial(f.Color))
		}
		groups[group] = append(groups[group], i)
	}

	var views, accessors, primitives []map[string]any
	var bin []byte
	for material, group := range groups {
		// A vertex on two hard edges needs a distinct normal on each side.
		type corner struct {
			index  int
			normal Vec3
		}
		seen := make(map[corner]uint32)
		indices := make([]uint32, 0, 3*len(group))
		start := len(bin)
		var lo, hi [3]float64
		for _, j := range group {
			f := m.Faces[j]
			points, normal, err := m.binaryTriangle(f, true)
			if err != nil {
				return nil, err
			}
			for i, p := range points {
				key := corner{f.Vertices[i], normal}
				index, ok := seen[key]
				if !ok {
					index = uint32(len(seen))
					seen[key] = index
					for dim, x := range [3]float64{p.X, p.Y, p.Z} {
						if index == 0 || x < lo[dim] {
							lo[dim] = x
						}
						if index == 0 || x > hi[dim] {
							hi[dim] = x
						}
					}
					bin = appendVector(bin, p)
					bin = appendVector(bin, normal)
				}
				indices = append(indices, index)
			}
		}
		// Interleave POSITION and NORMAL. Uint32 indices keep every following
		// view aligned and also work above the unsigned-short index limit.
		view, acc := len(views), len(accessors)
		views = append(views,
			map[string]any{"buffer": 0, "byteOffset": start, "byteLength": len(bin) - start, "byteStride": 24, "target": 34962},
			map[string]any{"buffer": 0, "byteOffset": len(bin), "byteLength": len(indices) * 4, "target": 34963})
		for _, i := range indices {
			bin = binary.LittleEndian.AppendUint32(bin, i)
		}
		accessors = append(accessors,
			map[string]any{"bufferView": view, "componentType": 5126, "type": "VEC3", "count": len(seen), "min": lo, "max": hi},
			map[string]any{"bufferView": view, "byteOffset": 12, "componentType": 5126, "type": "VEC3", "count": len(seen)},
			map[string]any{"bufferView": view + 1, "componentType": 5125, "type": "SCALAR", "count": len(indices)})
		primitives = append(primitives, map[string]any{
			"attributes": map[string]int{"POSITION": acc, "NORMAL": acc + 1},
			"indices":    acc + 2, "material": material, "mode": 4,
		})
	}
	doc, err := json.Marshal(map[string]any{
		"asset": map[string]string{"version": "2.0", "generator": "OmniX"},
		"scene": 0, "scenes": []any{map[string]any{"nodes": []int{0}}},
		"nodes":     []any{map[string]int{"mesh": 0}},
		"meshes":    []any{map[string]any{"primitives": primitives}},
		"buffers":   []any{map[string]int{"byteLength": len(bin)}},
		"materials": materials, "bufferViews": views, "accessors": accessors,
	})
	if err != nil {
		return nil, err
	}
	for len(doc)%4 != 0 {
		doc = append(doc, ' ')
	}
	size := 12 + 8 + len(doc) + 8 + len(bin)
	out := make([]byte, 0, size)
	out = append(out, "glTF"...)
	out = binary.LittleEndian.AppendUint32(out, 2)
	out = binary.LittleEndian.AppendUint32(out, uint32(size))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(doc)))
	out = append(out, "JSON"...)
	out = append(out, doc...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(bin)))
	out = append(out, "BIN\x00"...)
	return append(out, bin...), nil
}
