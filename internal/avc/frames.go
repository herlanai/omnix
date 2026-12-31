// Package avc produces silent H.264/MP4 clips for short, sparse animations
// such as charts. It encodes changed macroblocks as I_PCM and unchanged
// macroblocks as P_SKIP. It is deliberately not a general camera encoder.
package avc

import (
	"bytes"
	"context"
	"errors"
	"image"
	"math/bits"
)

type stream struct {
	bytes.Buffer
	occupied uint
	current  byte
}

func (w *stream) bit(b bool) {
	if b {
		w.current |= 1 << (7 - w.occupied)
	}
	w.occupied++
	if w.occupied == 8 {
		w.align()
	}
}
func (w *stream) align() {
	if w.occupied != 0 {
		w.WriteByte(w.current)
	}
	w.occupied, w.current = 0, 0
}
func (w *stream) uint(v, n int) {
	for i := n - 1; i >= 0; i-- {
		w.bit((v>>i)&1 != 0)
	}
}

// ue writes an unsigned Exp-Golomb code. Signed zero is also ue(0).
func (w *stream) ue(v int) {
	n := bits.Len(uint(v + 1))
	w.uint(v+1, n*2-1)
}

func (w *stream) nal(header byte) []byte {
	w.bit(true)
	w.align()
	out := make([]byte, 1, w.Len()+1)
	out[0] = header
	zeros := 0
	for _, v := range w.Bytes() {
		if zeros == 2 && v <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, v)
		if v == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

func parameters(width, height, fps int) ([]byte, []byte) {
	var s, p stream
	s.Write([]byte{66, 0xc0, 41}) // Constrained Baseline, level 4.1.
	s.ue(0)
	s.ue(4) // eight-bit frame_num
	s.ue(2) // decode order is presentation order
	s.ue(1)
	s.bit(false)
	cols, rows := (width+15)/16, (height+15)/16
	s.ue(cols - 1)
	s.ue(rows - 1)
	s.bit(true)
	s.bit(true) // progressive, direct 8x8
	crop := width%16 != 0 || height%16 != 0
	s.bit(crop)
	if crop {
		s.ue(0)
		s.ue((16*cols - width) / 2)
		s.ue(0)
		s.ue((16*rows - height) / 2)
	}
	s.bit(true) // VUI
	s.bit(false)
	s.bit(false)
	s.bit(true)
	s.uint(5, 3)
	s.bit(false)
	s.bit(true)
	s.uint(1, 8)
	s.uint(1, 8)
	s.uint(6, 8) // limited range, BT.601 matrix
	s.bit(false)
	s.bit(true)
	s.uint(1, 32)
	s.uint(fps*2, 32)
	s.bit(true)
	s.uint(0, 4) // no HRD, picture structure or bitstream restriction

	p.ue(0)
	p.ue(0)
	p.uint(0, 2)
	p.ue(0)
	p.ue(0)
	p.ue(0)
	p.uint(0, 3)
	p.ue(0)
	p.ue(0)
	p.ue(0)
	p.bit(true)
	p.uint(0, 2)
	return s.nal(0x67), p.nal(0x68)
}

// block converts a 16x16 opaque RGB tile to planar 4:2:0 samples. Cropped
// edges repeat the last valid pixel, so input dimensions need only be even.
func block(img *image.RGBA, x, y int, dst []byte) {
	maxX, maxY := img.Rect.Dx()-1, img.Rect.Dy()-1
	for j := 0; j < 16; j += 2 {
		for i := 0; i < 16; i += 2 {
			sr, sg, sb := 0, 0, 0
			for dy := range 2 {
				pos := min(maxY, y+j+dy) * img.Stride
				for dx := range 2 {
					k := pos + 4*min(maxX, x+i+dx)
					r, g, b := int(img.Pix[k]), int(img.Pix[k+1]), int(img.Pix[k+2])
					sr += r
					sg += g
					sb += b
					dst[(j+dy)*16+i+dx] = byte(16 + ((66*r + 129*g + 25*b + 128) >> 8))
				}
			}
			u := j/2*8 + i/2
			dst[256+u] = byte(128 + ((-38*sr - 74*sg + 112*sb + 512) >> 10))
			dst[320+u] = byte(128 + ((112*sr - 94*sg - 18*sb + 512) >> 10))
		}
	}
}

func slice(img *image.RGBA, previous []byte, idx int) []byte {
	key := idx == 0
	var s stream
	s.ue(0)
	if key {
		s.ue(2)
	} else {
		s.ue(0)
	}
	s.ue(0)
	s.uint(idx, 8)
	if key {
		s.ue(0)
		s.uint(0, 2)
	} else {
		s.uint(0, 3)
	}
	s.ue(0)
	s.ue(1) // no deblocking, P_SKIP preserves the previous decoded samples
	skipped := 0
	var tile [384]byte
	for y := 0; y < img.Rect.Dy(); y += 16 {
		for x := 0; x < img.Rect.Dx(); x += 16 {
			block(img, x, y, tile[:])
			prev := previous[:384]
			previous = previous[384:]
			if !key && bytes.Equal(prev, tile[:]) {
				skipped++
				continue
			}
			copy(prev, tile[:])
			if key {
				s.ue(25)
			} else {
				s.ue(skipped)
				skipped = 0
				s.ue(30)
			}
			s.align()
			s.Write(tile[:])
		}
	}
	if skipped > 0 {
		s.ue(skipped)
	}
	if key {
		return s.nal(0x65)
	}
	return s.nal(0x41)
}

// Encode copies each frame before requesting the next. Callers can reuse
// the same RGBA buffer. The first frame is the only random access point.
func Encode(ctx context.Context, w, h, fps, count int, render func(int) *image.RGBA) ([]byte, error) {
	if w < 2 || w > 1920 || h < 2 || h > 1080 || w%2 != 0 || h%2 != 0 || fps < 1 || fps > 30 || count < 1 || count > 255 || render == nil {
		return nil, errors.New("avc: invalid dimensions, frame rate or frame count")
	}
	previous := make([]byte, ((w+15)/16)*((h+15)/16)*384)
	samples := make([]uint32, 0, count)
	var mdat bytes.Buffer
	for i := range count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		img := render(i)
		if img == nil || img.Rect.Dx() != w || img.Rect.Dy() != h {
			return nil, errors.New("avc: unexpected frame size")
		}
		nal := slice(img, previous, i)
		if mdat.Len()+len(nal) > 64<<20 {
			return nil, errors.New("avc: encoded clip exceeds 64 MiB")
		}
		samples = append(samples, uint32(len(nal)+4))
		mdat.Write(u32(uint32(len(nal))))
		mdat.Write(nal)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return mp4(w, h, fps, samples, mdat.Bytes()), nil
}
