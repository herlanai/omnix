package model3d

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
)

// ProfilePoint is [radius, y] in millimetres in the local meridian plane.
type ProfilePoint [2]float64

func (p *ProfilePoint) UnmarshalJSON(raw []byte) error {
	var v []*float64
	if err := json.Unmarshal(raw, &v); err != nil || len(v) != 2 || v[0] == nil || v[1] == nil {
		return errors.New("model3d: expected [radius,y] with two numbers")
	}
	*p = ProfilePoint{*v[0], *v[1]}
	return nil
}

// Open profiles close against the axis. Repeating a non-axis starting
// point closes an annular section instead. Normalize to counterclockwise
// before generating triangles, including when drawn from top to bottom.
func profilePath(points []ProfilePoint) ([]meridianPoint, error) {
	if len(points) < 2 || len(points) > 64 {
		return nil, errors.New("revolve needs 2..64 profile points")
	}
	ring := points[0] == points[len(points)-1]
	if ring {
		points = points[:len(points)-1]
	}
	path := make([]meridianPoint, 0, len(points)+2)
	if !ring && points[0][0] != 0 {
		path = append(path, meridianPoint{0, points[0][1]})
	}
	for i, p := range points {
		r, y := p[0], p[1]
		if !(r >= 0 && r <= 100000 && math.Abs(y) <= 100000) || (r > 0 && r < .01) {
			return nil, errors.New("invalid [radius,y] in revolve profile")
		}
		if r == 0 && (ring || i > 0 && i < len(points)-1) {
			return nil, errors.New("only the ends of an open profile can touch the axis")
		}
		path = append(path, meridianPoint{r, y})
	}
	if last := path[len(path)-1]; !ring && last.radius != 0 {
		path = append(path, meridianPoint{0, last.y})
	}
	n := len(path)
	if n < 3 {
		return nil, errors.New("revolve profile has no area")
	}
	var area float64
	for i, b := range path {
		a, c := path[(i+n-1)%n], path[(i+1)%n]
		if b == c || (orientation(a, b, c) == 0 && (a.radius-b.radius)*(c.radius-b.radius)+(a.y-b.y)*(c.y-b.y) > 0) {
			return nil, errors.New("duplicate or backtracking revolve edge")
		}
		area += orientation(path[0], b, c)
		for j := i + 2; j < n; j++ {
			if i == 0 && j == n-1 {
				continue
			}
			if profileCross(b, c, path[j], path[(j+1)%n]) {
				return nil, errors.New("revolve profile intersects itself")
			}
		}
	}
	if math.Abs(area) < 1e-10 {
		return nil, errors.New("revolve profile has no area")
	}
	if area < 0 {
		slices.Reverse(path)
	}
	return path, nil
}

func orientation(a, b, c meridianPoint) float64 {
	return (b.radius-a.radius)*(c.y-a.y) - (b.y-a.y)*(c.radius-a.radius)
}

func profileCross(a, b, c, d meridianPoint) bool {
	overlap := func(a, b, c, d float64) bool { return min(a, b) <= max(c, d) && min(c, d) <= max(a, b) }
	return overlap(a.radius, b.radius, c.radius, d.radius) && overlap(a.y, b.y, c.y, d.y) &&
		orientation(a, b, c)*orientation(a, b, d) <= 0 && orientation(c, d, a)*orientation(c, d, b) <= 0
}
