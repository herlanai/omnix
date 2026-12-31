package chart

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"math"
	"strings"
	"testing"

	"github.com/herlanai/omnix/data"
)

func TestRenderMixedSigns(t *testing.T) {
	r := data.Report{Groups: []data.Group{{Label: "West", Value: -1}, {Label: "East", Value: 2}, {Label: "South"}}}
	p, err := New(r, Options{Title: "Group totals", Note: "Quarter 1"})
	if err != nil {
		t.Fatal(err)
	}
	if p.bars[0].end >= p.bars[0].x || p.bars[1].end <= p.bars[1].x || p.bars[2].x != p.bars[2].end {
		t.Fatal(p.bars)
	}
	if math.Abs(float64((p.bars[0].x-p.bars[0].end)*2-(p.bars[1].end-p.bars[1].x))) > 2 {
		t.Fatal("wrong scale")
	}
	raw, err := p.PNG()
	if err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(raw))
	if err != nil || im.Bounds() != image.Rect(0, 0, 1280, 720) {
		t.Fatal(err)
	}
	for _, b := range p.bars[:2] {
		if im.At((b.x+b.end)/2, b.y) != b.color {
			t.Error("bar missing on last frame")
		}
	}
	frame := image.NewRGBA(p.background.Bounds())
	p.frame(frame, 0)
	if !bytes.Equal(frame.Pix, p.background.Pix) {
		t.Fatal("bars already drawn in frame zero")
	}
	clip, err := p.MP4(t.Context(), 1)
	if err != nil || string(clip[4:8]) != "ftyp" || !bytes.Contains(clip, []byte("avcC")) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.MP4(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, d := range []int{0, -1, 11} {
		if _, err := p.MP4(t.Context(), d); err == nil {
			t.Errorf("accepted %d", d)
		}
	}
}

func TestChartRejectsUnreadableLabels(t *testing.T) {
	r := data.Report{Groups: []data.Group{{Label: "Delta"}}}
	for _, o := range []Options{{}, {Title: "中文"}, {Title: strings.Repeat("m", 512)}, {Title: "Test", Font: []byte("bad")}} {
		if _, err := New(r, o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
	for _, g := range [][]data.Group{nil, make([]data.Group, 11), {{Label: "bad", Value: math.Inf(1)}}, {{Label: strings.Repeat("M", 80)}}, {{Label: "too small", Value: -math.MaxFloat64}, {Label: "too big", Value: math.MaxFloat64}}} {
		if _, err := New(data.Report{Groups: g}, Options{Title: "Test"}); err == nil {
			t.Fatal("accepted invalid groups")
		}
	}
}
