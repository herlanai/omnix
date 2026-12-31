package model3d

import "errors"

// Pattern includes the original and exactly one of Step or Around. Array
// operations run in order at the source part's place in the CSG sequence.
type Pattern struct {
	Count  int    `json:"count"`
	Step   *Vec3  `json:"step,omitempty"`
	Around string `json:"around,omitempty"`
}

func (s solid) appendCopies(dst []solid) ([]solid, error) {
	p := s.Repeat
	count := 1
	var axis Vec3
	if p != nil {
		count = p.Count
		if count < 2 || count > 128 {
			return nil, errors.New("repeat count must be 2..128")
		}
		switch p.Around {
		case "x":
			axis.X = 1
		case "y":
			axis.Y = 1
		case "z":
			axis.Z = 1
		case "":
			if p.Step == nil || !p.Step.within(100000) || *p.Step == (Vec3{}) {
				return nil, errors.New("specify a non-zero repeat step or an axis")
			}
		default:
			return nil, errors.New("repeat around must be x, y or z")
		}
		if p.Step != nil && p.Around != "" {
			return nil, errors.New("use only one of step or around")
		}
	}
	if len(dst)+count > 128 {
		return nil, errors.New("more than 128 parts after repeats")
	}
	dst = append(dst, s)
	for i := 1; i < count; i++ {
		next := s
		if p.Step != nil {
			next.Position = s.Position.Add(p.Step.Scale(float64(i)))
		} else {
			sn, cs := sampleCircle(i, count)
			rotate := func(v Vec3) Vec3 {
				return v.Scale(cs).Add(axis.Cross(v).Scale(sn)).Add(axis.Scale((1 - cs) * v.Dot(axis)))
			}
			next.Position = rotate(s.Position)
			next.x, next.y, next.z = rotate(s.x), rotate(s.y), rotate(s.z)
		}
		if !next.Position.within(100000) {
			return nil, errors.New("repeat position out of range")
		}
		dst = append(dst, next)
	}
	return dst, nil
}
