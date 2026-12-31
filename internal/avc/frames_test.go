package avc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"testing"
)

func TestContainerSamples(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 34, 18))
	movie, err := Encode(t.Context(), 34, 18, 24, 5, func(i int) *image.RGBA {
		if i == 2 {
			img.SetRGBA(29, 14, color.RGBA{255, 40, 10, 255})
		}
		return img
	})
	if err != nil {
		t.Fatal(err)
	}
	var mdat, moov []byte
	for b := movie; len(b) > 0; {
		if len(b) < 8 {
			t.Fatal("truncated box")
		}
		n := int(binary.BigEndian.Uint32(b))
		if n < 8 || n > len(b) {
			t.Fatal("invalid length")
		}
		switch string(b[4:8]) {
		case "moov":
			moov = b[8:n]
		case "mdat":
			mdat = b[8:n]
		}
		b = b[n:]
	}
	if len(mdat) == 0 || len(moov) == 0 {
		t.Fatal("missing boxes")
	}
	pos := bytes.Index(moov, []byte("stsz"))
	if pos < 0 || binary.BigEndian.Uint32(moov[pos+12:]) != 5 {
		t.Fatal("missing samples")
	}
	offset := bytes.Index(moov, []byte("stco"))
	if offset < 0 || int(binary.BigEndian.Uint32(moov[offset+12:])) != bytes.Index(movie, []byte("mdat"))+4 {
		t.Fatal("incorrect chunk offset")
	}
	for i := range 5 {
		size := int(binary.BigEndian.Uint32(moov[pos+16+4*i:]))
		if len(mdat) < size || size < 6 || int(binary.BigEndian.Uint32(mdat))+4 != size {
			t.Fatalf("bad sample %d", i)
		}
		nal := mdat[4:size]
		if i == 0 && nal[0]&31 != 5 || i != 0 && nal[0]&31 != 1 {
			t.Fatalf("unexpected type %d", nal[0])
		}
		if bytes.Contains(nal, []byte{0, 0, 1}) || bytes.Contains(nal, []byte{0, 0, 0}) {
			t.Fatal("missing emulation prevention")
		}
		if (i == 0 || i == 2) != (size > 300) {
			t.Errorf("didn't skip unchanged blocks: %d -> %d", i, size)
		}
		mdat = mdat[size:]
	}
	if len(mdat) != 0 {
		t.Fatal("unindexed media")
	}
}

func TestEncodingLimits(t *testing.T) {
	for _, n := range []int{0, 1, 5, 1922} {
		if _, err := Encode(t.Context(), n, 18, 24, 2, func(int) *image.RGBA { t.Fatal("unexpected frame"); return nil }); err == nil {
			t.Fatal(n)
		}
	}
	if _, err := Encode(t.Context(), 16, 18, 24, 1, func(int) *image.RGBA { return nil }); err == nil {
		t.Fatal("nil image")
	}
	ctx, cancel := context.WithCancel(t.Context())
	_, err := Encode(ctx, 16, 16, 24, 1, func(int) *image.RGBA { cancel(); return image.NewRGBA(image.Rect(0, 0, 16, 16)) })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
