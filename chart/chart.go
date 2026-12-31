// Package chart renders local PNG charts and short silent H.264 clips without
// a browser, external video encoder or model key. Supply a trusted OpenType
// font for writing systems outside the bundled Go font's coverage.
package chart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"strings"

	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/internal/avc"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	width  = 1280
	height = 720
)

type Options struct {
	Title string
	Note  string
	// Font holds TTF, OTF or TTC data selected by the application. A nil
	// slice uses the Go fonts. Do not parse fonts from untrusted sources.
	Font      []byte
	FontIndex int
}

type bar struct {
	x, end, y, h int
	color        color.RGBA
}

// Plot is immutable and can be shared across concurrent renderers.
type Plot struct {
	background *image.RGBA
	bars       []bar
}

func fill(im *image.RGBA, rect image.Rectangle, c color.RGBA) {
	draw.Draw(im, rect, image.NewUniform(c), image.Point{}, draw.Src)
}

func (o Options) face(size int, bold bool) (font.Face, error) {
	var f *opentype.Font
	var err error
	if o.Font != nil {
		c, e := opentype.ParseCollection(o.Font)
		if e != nil {
			return nil, e
		}
		f, err = c.Font(o.FontIndex)
	} else if bold {
		f, err = opentype.Parse(gobold.TTF)
	} else {
		f, err = opentype.Parse(goregular.TTF)
	}
	if err != nil {
		return nil, err
	}
	return opentype.NewFace(f, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingFull})
}

func putText(img *image.RGBA, f font.Face, x, baseline, limit int, right bool, c color.RGBA, s string) error {
	d := font.Drawer{Dst: img, Src: image.NewUniform(c), Face: f}
	for _, r := range s {
		if _, ok := f.GlyphAdvance(r); !ok {
			return fmt.Errorf("chart: missing glyph %q, configure a font covering this text", r)
		}
	}
	span := d.MeasureString(s).Ceil()
	if span > limit {
		return fmt.Errorf("chart: shorten label to fit %d pixels", limit)
	}
	if right {
		x -= span
	}
	d.Dot = fixed.P(x, baseline)
	d.DrawString(s)
	return nil
}

// New lays out one series around zero. The caller controls ordering, units
// and any top-N selection through the data query.
func New(report data.Report, o Options) (*Plot, error) {
	n := len(report.Groups)
	if n < 1 || n > 10 || strings.TrimSpace(o.Title) == "" {
		return nil, errors.New("chart: title and 1..10 groups required")
	}
	lo, hi := 0.0, 0.0
	for _, g := range report.Groups {
		if math.IsInf(g.Value, 0) || math.IsNaN(g.Value) || strings.TrimSpace(g.Label) == "" {
			return nil, errors.New("chart: invalid group")
		}
		lo = min(lo, g.Value)
		hi = max(hi, g.Value)
	}
	if lo == hi {
		hi = 1
	}
	if math.IsInf(hi-lo, 0) {
		return nil, errors.New("chart: unsupported value range")
	}
	title, err := o.face(48, true)
	if err != nil {
		return nil, err
	}
	defer title.Close()
	note, err := o.face(24, false)
	if err != nil {
		return nil, err
	}
	defer note.Close()
	size := min(34, 260/n)
	labels, err := o.face(size, false)
	if err != nil {
		return nil, err
	}
	defer labels.Close()
	values, err := o.face(size, true)
	if err != nil {
		return nil, err
	}
	defer values.Close()
	background := image.NewRGBA(image.Rect(0, 0, width, height))
	fill(background, background.Bounds(), color.RGBA{12, 43, 43, 255})
	white := color.RGBA{242, 248, 242, 255}
	muted := color.RGBA{172, 203, 197, 255}
	mint := color.RGBA{105, 223, 186, 255}
	accent := color.RGBA{251, 180, 115, 255}
	if err = putText(background, title, 68, 94, 1144, false, white, o.Title); err != nil {
		return nil, fmt.Errorf("title: %w", err)
	}
	if err = putText(background, note, 70, 145, 1140, false, muted, o.Note); err != nil {
		return nil, fmt.Errorf("note: %w", err)
	}
	p := &Plot{background: background}
	start := 68
	end := 1210
	var nums []string
	for _, g := range report.Groups {
		start = max(start, 68+font.MeasureString(labels, g.Label).Ceil()+45)
		num := strconv.FormatFloat(g.Value, 'g', 6, 64)
		end = min(end, 1210-font.MeasureString(values, num).Ceil()-45)
		nums = append(nums, num)
	}
	if end-start < 340 {
		return nil, errors.New("chart: labels too long, shorten group names")
	}
	xpos := func(x float64) int {
		return start + int(math.Round((x-lo)/(hi-lo)*float64(end-start)))
	}
	spacing := min(142, 476/n)
	middle := 416
	for i, g := range report.Groups {
		y := middle - (n-1)*spacing/2 + i*spacing
		h := min(46, spacing/2)
		if err = putText(background, labels, 68, y+size/3, start-88, false, white, g.Label); err != nil {
			return nil, err
		}
		if err = putText(background, values, 1210, y+size/3, 1190-end, true, white, nums[i]); err != nil {
			return nil, err
		}
		fill(background, image.Rect(start, y-h/2, end, y-h/2+h), color.RGBA{32, 73, 71, 255})
		tone := mint
		if g.Value < 0 {
			tone = accent
		}
		p.bars = append(p.bars, bar{x: xpos(0), end: xpos(g.Value), y: y - h/2, h: h, color: tone})
	}
	return p, nil
}

func (p *Plot) frame(im *image.RGBA, progress float64) {
	copy(im.Pix, p.background.Pix)
	for i, b := range p.bars {
		t := max(0.0, min(1.0, (progress-0.035*float64(i))/0.60))
		t = t * t * (3 - 2*t)
		x := b.x + int(math.Round(float64(b.end-b.x)*t))
		fill(im, image.Rect(min(b.x, x), b.y, max(b.x, x), b.y+b.h), b.color)
	}
}

func (p *Plot) PNG() ([]byte, error) {
	im := image.NewRGBA(p.background.Bounds())
	p.frame(im, 1)
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MP4 produces a 1280x720, 24 fps animation of the measured values.
func (p *Plot) MP4(ctx context.Context, seconds int) ([]byte, error) {
	if seconds < 1 || seconds > 10 {
		return nil, errors.New("chart: duration must be 1..10 seconds")
	}
	im := image.NewRGBA(p.background.Bounds())
	frames := seconds * 24
	return avc.Encode(ctx, width, height, 24, frames, func(i int) *image.RGBA {
		p.frame(im, float64(i)/float64(frames-1))
		return im
	})
}
