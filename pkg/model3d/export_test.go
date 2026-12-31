package model3d_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/model3d"
)

func exampleMesh() model3d.Mesh {
	blue := color.NRGBA{R: 1, G: 128, B: 255, A: 255}
	red := color.NRGBA{R: 255, A: 128}
	return model3d.Mesh{
		Vertices: []model3d.Vec3{
			{Y: 1000, Z: 250}, {X: 2000, Y: 1000, Z: 250}, {X: 2000, Y: 1000, Z: -750},
			{Y: 1000, Z: -750}, {Y: 1500, Z: 250},
		},
		Faces: []model3d.Face{
			{Vertices: [3]int{0, 1, 2}, Color: blue},
			{Vertices: [3]int{0, 4, 1}, Color: red},
			{Vertices: [3]int{0, 2, 3}, Color: blue},
			{Vertices: [3]int{0, 3, 4}, Color: blue},
		},
	}
}

func export(t *testing.T, format string) []byte {
	t.Helper()
	m := exampleMesh()
	b, err := m.Export(format)
	if err != nil {
		t.Fatal(err)
	}
	again, err := m.Export(format)
	if err != nil || !bytes.Equal(b, again) {
		t.Fatal("non-deterministic export", err)
	}
	return b
}

func readPoint(b []byte) [3]float64 {
	var p [3]float64
	for i := range p {
		p[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:])))
	}
	return p
}

func TestExportGLB(t *testing.T) {
	b := export(t, "glb")
	word := func(start int) int { return int(binary.LittleEndian.Uint32(b[start:])) }
	if len(b) < 28 || string(b[:4]) != "glTF" || word(4) != 2 || word(8) != len(b) || string(b[16:20]) != "JSON" {
		t.Fatal("invalid GLB header")
	}
	end := 20 + word(12)
	if end%4 != 0 || end+8 > len(b) || string(b[end+4:end+8]) != "BIN\x00" || word(end)%4 != 0 || end+8+word(end) != len(b) {
		t.Fatal("invalid GLB chunk sizes or alignment")
	}
	bin := b[end+8:]
	var glb struct {
		Asset  struct{ Version string }
		Scene  int
		Scenes []struct{ Nodes []int }
		Nodes  []struct{ Mesh int }
		Meshes []struct {
			Primitives []struct {
				Attributes              map[string]int
				Material, Mode, Indices int
			}
		}
		Materials []struct {
			AlphaMode            string
			PBRMetallicRoughness struct{ BaseColorFactor [4]float64 }
		}
		Buffers []struct {
			ByteLength int
			URI        string
		}
		BufferViews []struct{ Buffer, ByteOffset, ByteStride, ByteLength, Target int }
		Accessors   []struct {
			BufferView, ByteOffset, Count, ComponentType int
			Type                                         string
			Min, Max                                     [3]float64
		}
	}
	if err := json.Unmarshal(b[20:end], &glb); err != nil {
		t.Fatal(err)
	}
	if glb.Asset.Version != "2.0" || glb.Scene != 0 || len(glb.Scenes) != 1 || !slices.Equal(glb.Scenes[0].Nodes, []int{0}) || len(glb.Nodes) != 1 || glb.Nodes[0].Mesh != 0 || len(glb.Meshes) != 1 || len(glb.Meshes[0].Primitives) != 2 || len(glb.Materials) != 2 {
		t.Fatal("expected two primitives in one default scene")
	}
	if len(glb.Buffers) != 1 || glb.Buffers[0].ByteLength != len(bin) || glb.Buffers[0].URI != "" {
		t.Fatal("GLB must be self-contained")
	}
	blue := glb.Materials[0].PBRMetallicRoughness.BaseColorFactor
	red := glb.Materials[1].PBRMetallicRoughness.BaseColorFactor
	if math.Abs(blue[0]-0.0003035269835) > 1e-10 || math.Abs(blue[1]-0.2158605001) > 1e-10 || blue[2] != 1 || blue[3] != 1 ||
		red != [4]float64{1, 0, 0, 128.0 / 255} || glb.Materials[1].AlphaMode != "BLEND" {
		t.Fatalf("unexpected linear material colors %v, %v", blue, red)
	}
	for _, v := range glb.BufferViews {
		if v.Buffer != 0 || v.ByteOffset < 0 || v.ByteOffset%4 != 0 || v.ByteLength <= 0 || v.ByteLength > len(bin)-v.ByteOffset {
			t.Fatal("invalid buffer view", v)
		}
	}
	mesh := exampleMesh()
	for g, prim := range glb.Meshes[0].Primitives {
		posID, ok := prim.Attributes["POSITION"]
		if !ok || prim.Material != g || prim.Mode != 4 {
			t.Fatal("bad primitive", prim)
		}
		pos, norm, indices := glb.Accessors[posID], glb.Accessors[prim.Attributes["NORMAL"]], glb.Accessors[prim.Indices]
		vertices, elems := glb.BufferViews[pos.BufferView], glb.BufferViews[indices.BufferView]
		if vertices.Target != 34962 || vertices.ByteStride != 24 || vertices.ByteLength != pos.Count*24 || pos.Type != "VEC3" || pos.ComponentType != 5126 ||
			norm.Type != "VEC3" || norm.ComponentType != 5126 || norm.BufferView != pos.BufferView || pos.ByteOffset != 0 || norm.ByteOffset != 12 || pos.Count != norm.Count {
			t.Fatal("invalid interleaved positions and normals")
		}
		// Two coplanar blue triangles share corners. Their perpendicular
		// neighbor needs three separate corners for its hard edge.
		if g == 0 && (pos.Count != 7 || pos.Min != [3]float64{0, 1, -0.75} || pos.Max != [3]float64{2, 1.5, 0.25}) {
			t.Fatal("incorrect sharing or bounds", pos)
		}
		faces := [][]int{{0, 2, 3}, {1}}[g]
		if elems.Target != 34963 || indices.Type != "SCALAR" || indices.ComponentType != 5125 || indices.Count != 3*len(faces) || elems.ByteLength != indices.Count*4 {
			t.Fatal("invalid index accessor")
		}
		for i, face := range faces {
			n := [4][3]float64{{0, 1, 0}, {0, 0, -1}, {0, 1, 0}, {1, 0, 0}}[face]
			for j, src := range mesh.Faces[face].Vertices {
				index := int(binary.LittleEndian.Uint32(bin[elems.ByteOffset+indices.ByteOffset+(3*i+j)*4:]))
				if index < 0 || index >= pos.Count {
					t.Fatal("invalid index", index)
				}
				record := bin[vertices.ByteOffset+vertices.ByteStride*index:]
				p := mesh.Vertices[src]
				if readPoint(record) != [3]float64{p.X / 1000, p.Y / 1000, p.Z / 1000} || readPoint(record[norm.ByteOffset:]) != n {
					t.Fatalf("wrong position, winding, scale or normal in face %d", face)
				}
			}
		}
	}
}

func TestExportSTLAndOBJ(t *testing.T) {
	mesh := exampleMesh()
	stl := export(t, "stl")
	if len(stl) != 84+50*len(mesh.Faces) || int(binary.LittleEndian.Uint32(stl[80:])) != len(mesh.Faces) {
		t.Fatal("invalid binary STL size")
	}
	obj := strings.Split(strings.TrimSpace(string(export(t, "obj"))), "\n")
	if len(obj) != 1+len(mesh.Vertices)+2*len(mesh.Faces) {
		t.Fatal("unexpected OBJ layout")
	}
	parse := func(line, prefix string) [3]float64 {
		t.Helper()
		var pt [3]float64
		if _, err := fmt.Sscanf(line, prefix+" %f %f %f", &pt[0], &pt[1], &pt[2]); err != nil {
			t.Fatal(err)
		}
		return pt
	}
	for i, f := range mesh.Faces {
		record := stl[84+50*i:]
		n := [4][3]float64{{0, 0, 1}, {0, 1, 0}, {0, 0, 1}, {1, 0, 0}}[i]
		if readPoint(record) != n || binary.LittleEndian.Uint16(record[48:]) != 0 || parse(obj[1+len(mesh.Vertices)+i], "vn") != n {
			t.Fatalf("wrong Z-up normal or STL attribute in face %d", i)
		}
		fields := strings.Fields(obj[1+len(mesh.Vertices)+len(mesh.Faces)+i])
		if len(fields) != 4 || fields[0] != "f" {
			t.Fatal("invalid OBJ triangle")
		}
		for j, index := range f.Vertices {
			v := mesh.Vertices[index]
			want := [3]float64{v.X, -v.Z, v.Y}
			if fields[j+1] != fmt.Sprintf("%d//%d", index+1, i+1) || parse(obj[1+index], "v") != want || readPoint(record[12+12*j:]) != want {
				t.Fatalf("incorrect Z-up vertex or winding in face %d", i)
			}
		}
	}
}

func TestExportRejectsInvalidMeshes(t *testing.T) {
	m := exampleMesh()
	if _, err := m.Export("unsupported"); err == nil {
		t.Fatal("unknown format accepted")
	}
	m.Faces[0].Vertices[1] = -1
	for _, format := range []string{"glb", "obj", "stl"} {
		if data, err := m.Export(format); err == nil || len(data) > 0 {
			t.Fatal("invalid mesh exported as", format)
		}
	}
	m = exampleMesh()
	m.Vertices[0].X = 2000 - 0.000001
	for _, format := range []string{"glb", "stl"} {
		if data, err := m.Export(format); err == nil || len(data) > 0 {
			t.Fatal("triangle lost at float32 precision", format)
		}
	}
	m = exampleMesh()
	f := m.Faces[0]
	m.Faces = make([]model3d.Face, 4097)
	for i := range m.Faces {
		f.Color = color.NRGBA{R: uint8(i >> 8), G: uint8(i), A: 255}
		m.Faces[i] = f
	}
	if _, err := m.Export("glb"); err == nil {
		t.Fatal("material budget ignored")
	}
}
