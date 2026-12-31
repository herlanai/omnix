package model3d

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
)

// PNG produces a square, opaque product view of the mesh. The camera looks
// towards the origin from the upper right of the +Z side. Size is 128..1600.
func (m Mesh) PNG(ctx context.Context, size int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if size < 128 || size > 1600 {
		return nil, errors.New("model3d: PNG size must be between 128 and 1600")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	// An orthographic projection keeps dimensions comparable at every depth.
	// Fit the projected silhouette itself, leaving room for the ground shadow.
	view := Vec3{0.65, 0.55, 1}.Unit()
	right := Vec3{view.Z, 0, -view.X}.Unit()
	up := view.Cross(right)
	lo, hi := m.Bounds()
	center := lo.Add(hi).Scale(.5)
	project := func(p Vec3) Vec3 {
		d := p.Sub(center)
		return Vec3{d.Dot(right), -d.Dot(up), d.Dot(view)}
	}
	mn, mx := project(m.Vertices[0]), project(m.Vertices[0])
	for _, p := range m.Vertices {
		s := project(p)
		mn.X, mn.Y = min(mn.X, s.X), min(mn.Y, s.Y)
		mx.X, mx.Y = max(mx.X, s.X), max(mx.Y, s.Y)
	}
	span := max(mx.X-mn.X, mx.Y-mn.Y)
	if !(span > 0) {
		return nil, errors.New("model3d: mesh has no projected extent")
	}
	mid := mn.Add(mx).Scale(.5)
	projectPixel := func(p Vec3, width int) Vec3 {
		w := float64(width)
		return project(p).Sub(mid).Scale(.81 * w / span).Add(Vec3{.5 * w, .464 * w, 0})
	}

	// Four samples per pixel for thin edges. Shadow resolution is independent
	// of the output size since the contact patch is blurred before compositing.
	surface := newPreviewRaster(size * 2)
	shadow := newPreviewRaster(min(size, 384))
	normals := m.previewNormals()
	for i, f := range m.Faces {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var tri, ground [3]previewVertex
		for j, id := range f.Vertices {
			p := m.Vertices[id]
			n := normals.at(id, i)
			// Show thin sheets and open meshes from both sides.
			if normals.face[i].Dot(view) < 0 {
				n = n.Scale(-1)
			}
			tri[j] = previewVertex{projectPixel(p, surface.width), previewLight(n, view, f.Color, (p.Y-center.Y)/span)}
			height := p.Y - lo.Y
			q := projectPixel(Vec3{p.X + .11*height, lo.Y, p.Z - .08*height}, shadow.width)
			q.Z = -height
			ground[j] = previewVertex{q, Vec3{X: 255 / (1 + 8*height/span)}}
		}
		if err := surface.draw(ctx, tri); err != nil {
			return nil, err
		}
		if err := shadow.draw(ctx, ground); err != nil {
			return nil, err
		}
	}
	mask := shadow.softShadow()
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := range size {
			u, v := (float64(x)+.5)/float64(size), (float64(y)+.5)/float64(size)
			s := mask[int(v*float64(shadow.width))*shadow.width+int(u*float64(shadow.width))]
			gray := 244 + 5*v - 24*((u-.5)*(u-.5)+(v-.45)*(v-.45)) - s
			backdrop := Vec3{gray - 3, gray, gray + 4}
			index := y*2*surface.width + x*2
			var sum Vec3
			for _, at := range [4]int{index, index + 1, index + surface.width, index + surface.width + 1} {
				c := surface.pixels[at].color
				if c.A == 0 {
					sum = sum.Add(backdrop)
				} else {
					sum = sum.Add(Vec3{float64(c.R), float64(c.G), float64(c.B)})
				}
			}
			img.SetNRGBA(x, y, previewColor(sum.Scale(.25)))
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Smooth small changes in slope, while preserving sharp mechanical edges.
// Each face corner links to the next face sharing its vertex.
type previewNormals struct {
	first, next []int
	face        []Vec3
}

func (m Mesh) previewNormals() previewNormals {
	n := previewNormals{make([]int, len(m.Vertices)), make([]int, len(m.Faces)*3+1), make([]Vec3, len(m.Faces))}
	for i, f := range m.Faces {
		v := f.Vertices
		a, b, c := m.Vertices[v[0]], m.Vertices[v[1]], m.Vertices[v[2]]
		n.face[i] = b.Sub(a).Cross(c.Sub(a)).Unit()
		for k, j := range v {
			corner := 3*i + k + 1
			n.next[corner], n.first[j] = n.first[j], corner
		}
	}
	return n
}

func (n previewNormals) at(vertex, face int) Vec3 {
	normal, sum := n.face[face], Vec3{}
	// An untrusted mesh can attach every triangle to the same vertex.
	for corner, steps := n.first[vertex], 0; corner != 0; corner, steps = n.next[corner], steps+1 {
		if steps == 32 {
			return normal
		}
		adjacent := n.face[(corner-1)/3]
		if normal.Dot(adjacent) > .93 {
			sum = sum.Add(adjacent)
		}
	}
	return sum.Unit()
}

// Warm softbox, cool side fill and a narrow rim on grazing surfaces.
func previewLight(n, view Vec3, c color.NRGBA, height float64) Vec3 {
	key := Vec3{-.47, .71, .52}
	k := .54 + .12*n.Y + .57*max(0, n.Dot(key)) + .16*max(0, n.Dot(Vec3{.9, .28, -.34}))
	k += .13 * min(.5, max(-.5, height))
	spec := 48 * math.Pow(max(0, n.Dot(view.Add(key).Unit())), 22)
	rim := 28 * math.Pow(1-max(0, n.Dot(view)), 3)
	return Vec3{
		float64(c.R)*k + spec + rim,
		float64(c.G)*k + spec + rim + 2,
		float64(c.B)*k + spec + rim + 6,
	}
}

func previewColor(c Vec3) color.NRGBA {
	channel := func(v float64) uint8 { return uint8(min(255, max(0, v+.5))) }
	return color.NRGBA{channel(c.X), channel(c.Y), channel(c.Z), 255}
}

type previewVertex struct{ pos, rgb Vec3 }
type previewPixel struct {
	depth float32
	color color.NRGBA
}
type previewRaster struct {
	width  int
	pixels []previewPixel
	work   int
}

func newPreviewRaster(width int) previewRaster {
	return previewRaster{width, make([]previewPixel, width*width), 24<<20 + 10*width*width}
}

func scanEdge(a, b previewVertex, y float64) previewVertex {
	t := (y - a.pos.Y) / (b.pos.Y - a.pos.Y)
	return previewVertex{a.pos.Add(b.pos.Sub(a.pos).Scale(t)), a.rgb.Add(b.rgb.Sub(a.rgb).Scale(t))}
}

// Walk horizontal spans, so skinny diagonal triangles cost their covered area
// plus height rather than the area of their bounding boxes. Half-open spans
// agree on ownership of shared edges. Charge both overdraw and empty rows.
func (r *previewRaster) draw(ctx context.Context, t [3]previewVertex) error {
	a, b, c := t[0], t[1], t[2]
	if a.pos.Y > b.pos.Y {
		a, b = b, a
	}
	if b.pos.Y > c.pos.Y {
		b, c = c, b
	}
	if a.pos.Y > b.pos.Y {
		a, b = b, a
	}
	clip := func(x float64) int { return int(math.Ceil(min(float64(r.width), max(0, x-.5)))) }
	for y, end := clip(a.pos.Y), clip(c.pos.Y); y < end; y++ {
		if y%64 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		py := float64(y) + .5
		left := scanEdge(a, c, py)
		var right previewVertex
		if py < b.pos.Y {
			right = scanEdge(a, b, py)
		} else {
			right = scanEdge(b, c, py)
		}
		if left.pos.X > right.pos.X {
			left, right = right, left
		}
		x0, x1 := clip(left.pos.X), clip(right.pos.X)
		r.work -= x1 - x0 + 8
		if r.work < 0 {
			return errors.New("model3d: PNG overdraw limit exceeded")
		}
		if x0 >= x1 {
			continue
		}
		dx := 1 / (right.pos.X - left.pos.X)
		dz := (right.pos.Z - left.pos.Z) * dx
		dc := right.rgb.Sub(left.rgb).Scale(dx)
		start := float64(x0) + .5 - left.pos.X
		z := left.pos.Z + dz*start
		rgb := left.rgb.Add(dc.Scale(start))
		for i := y*r.width + x0; i < y*r.width+x1; i++ {
			p := &r.pixels[i]
			if p.color.A == 0 || float32(z) > p.depth {
				p.depth = float32(z)
				p.color = previewColor(rgb)
			}
			z += dz
			rgb = rgb.Add(dc)
		}
	}
	return nil
}

// Repeated sliding box filters approximate a Gaussian in linear time. Blend
// a small contact shadow with the wider shadow of the overhead light.
func (r previewRaster) softShadow() []float64 {
	w := r.width
	src, dst, out := make([]float64, w*w), make([]float64, w*w), make([]float64, w*w)
	for i, p := range r.pixels {
		src[i] = float64(p.color.R)
	}
	for pass := range 4 {
		radius := max(1, w/90)
		if pass > 1 {
			radius = w / 32
		}
		for range 2 {
			for y := range w {
				row := src[y*w : (y+1)*w]
				var sum float64
				for x := -radius; x < w; x++ {
					if x+radius < w {
						sum += row[x+radius]
					}
					if x-radius > 0 {
						sum -= row[x-radius-1]
					}
					if x >= 0 {
						dst[x*w+y] = sum / float64(radius*2+1)
					}
				}
			}
			src, dst = dst, src
		}
		if pass == 1 || pass == 3 {
			for i, s := range src {
				out[i] += .16 * s
			}
		}
	}
	return out
}
