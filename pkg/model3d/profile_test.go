package model3d

import (
	"encoding/json"
	"math"
	"testing"
)

func TestProfileSolids(t *testing.T) {
	for _, tt := range []struct {
		p      []ProfilePoint
		hole   bool
		volume float64
	}{
		{[]ProfilePoint{{4, 0}, {4, 10}}, false, 160 * math.Pi},
		{[]ProfilePoint{{0, 10}, {4, 10}, {4, 0}, {0, 0}}, false, 160 * math.Pi},
		{[]ProfilePoint{{4, 0}, {0, 10}}, false, 160 * math.Pi / 3},
		{[]ProfilePoint{{4, 0}, {2, 0}, {2, 10}, {4, 10}, {4, 0}}, true, 120 * math.Pi},
	} {
		_, r, err := Build(t.Context(), Spec{Segments: 96, Parts: []Part{{Kind: "revolve", Profile: tt.p}}})
		euler := r.Vertices - r.Triangles/2
		if err != nil || !r.Closed || r.Shells != 1 || r.SizeMM != (Vec3{8, 10, 8}) || euler != map[bool]int{false: 2, true: 0}[tt.hole] || math.Abs(r.VolumeMM3/tt.volume-1) > .001 {
			t.Errorf("profile %v: %+v %v", tt.p, r, err)
		}
	}
}

func TestProfileRejectsDegeneracy(t *testing.T) {
	for i, p := range [][]ProfilePoint{
		nil, {{1, 0}}, {{0, 0}, {0, 4}}, {{2, 0}, {2, 0}, {1, 4}},
		{{2, 0}, {0, 1}, {4, 2}}, {{3, 0}, {-2, 4}}, {{1, 0}, {math.NaN(), 1}},
		{{3, 0}, {1, 3}, {1, 0}, {3, 3}, {3, 0}}, {{3, 0}, {3, 4}, {3, 2}, {2, 6}},
	} {
		if _, err := profilePath(p); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	for _, raw := range []string{"[1]", "[1,2,3]", "[null,4]"} {
		if json.Unmarshal([]byte(raw), new(ProfilePoint)) == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	profile := Part{Kind: "revolve", Profile: []ProfilePoint{{4, 0}, {4, 10}}}
	if _, _, err := Build(t.Context(), Spec{Parts: []Part{profile, {Kind: "sphere", Radius: 1, Op: "union"}}}); err == nil {
		t.Error("unsupported CSG accepted")
	}
}

func TestPatternsTransformAndLimit(t *testing.T) {
	p := Part{Kind: "box", Size: Vec3{2, 3, 4}, Position: Vec3{0, 0, 10}, Repeat: &Pattern{Count: 4, Around: "y"}}
	check := func(shells int, size Vec3) {
		t.Helper()
		_, r, err := Build(t.Context(), Spec{Parts: []Part{p}})
		if err != nil || r.SizeMM != size || !r.Closed || r.Shells != shells || r.VolumeMM3 != float64(24*shells) {
			t.Fatalf("%+v, %v", r, err)
		}
	}
	check(4, Vec3{24, 3, 24}) // The local +Z also rotates to +X.
	p.Repeat = &Pattern{Count: 3, Step: &Vec3{Y: -7}}
	check(3, Vec3{2, 17, 4})
	for _, pattern := range []*Pattern{
		{Count: 1, Around: "z"}, {Count: 3, Around: "other"}, {Count: 2}, {Count: 2, Step: &Vec3{}},
		{Count: 3, Step: &Vec3{Y: 1}, Around: "x"}, {Count: 3, Step: &Vec3{Y: 90000}}, {Count: 65, Around: "x"},
	} {
		p.Repeat = pattern
		if _, _, err := Build(t.Context(), Spec{Parts: []Part{p, p}}); err == nil {
			t.Errorf("accepted invalid pattern %+v", pattern)
		}
	}
}
