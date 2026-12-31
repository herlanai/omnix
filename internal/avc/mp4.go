package avc

import (
	"bytes"
	"encoding/binary"
)

func u32(ns ...uint32) []byte {
	b := make([]byte, len(ns)*4)
	for i, n := range ns {
		binary.BigEndian.PutUint32(b[i*4:], n)
	}
	return b
}
func u16(ns ...int) []byte {
	b := make([]byte, len(ns)*2)
	for i, n := range ns {
		binary.BigEndian.PutUint16(b[i*2:], uint16(n))
	}
	return b
}
func box(kind string, parts ...[]byte) []byte {
	n := 8
	for _, b := range parts {
		n += len(b)
	}
	dst := make([]byte, 8, n)
	binary.BigEndian.PutUint32(dst, uint32(n))
	copy(dst[4:], kind)
	for _, b := range parts {
		dst = append(dst, b...)
	}
	return dst
}

func description(width, height, fps int) []byte {
	sps, pps := parameters(width, height, fps)
	avcc := box("avcC", []byte{1, sps[1], sps[2], sps[3], 0xff, 0xe1}, u16(len(sps)), sps, []byte{1}, u16(len(pps)), pps)
	compressor := make([]byte, 32)
	compressor[0] = byte(copy(compressor[1:], "OmniX"))
	avc := box("avc1", make([]byte, 6), u16(1), make([]byte, 16), u16(width, height),
		u32(72<<16, 72<<16, 0), u16(1), compressor, u16(24, 65535), avcc)
	return box("stsd", u32(0, 1), avc)
}

// Put moov before mdat so readers can start playback without a second seek.
// Video-only, one chunk, fixed sample duration and 32-bit offsets.
func mp4(width, height, fps int, sizes []uint32, payload []byte) []byte {
	count := uint32(len(sizes))
	header := box("ftyp", []byte("isom"), u32(512), []byte("isomiso2avc1mp41"))
	identity := u32(1<<16, 0, 0, 0, 1<<16, 0, 0, 0, 1<<30)
	movie := box("mvhd", u32(0, 0, 0, uint32(fps), count, 1<<16), u16(0x100, 0), u32(0, 0), identity, make([]byte, 24), u32(2))
	track := box("tkhd", u32(7, 0, 0, 1, 0, count, 0, 0), u16(0, 0, 0, 0), identity, u32(uint32(width)<<16, uint32(height)<<16))
	media := box("mdhd", u32(0, 0, 0, uint32(fps), count), u16(0x55c4, 0))
	handler := box("hdlr", u32(0, 0), []byte("vide"), u32(0, 0, 0), []byte("VideoHandler\x00"))
	vmhd := box("vmhd", u32(1, 0, 0))
	data := box("dinf", box("dref", u32(0, 1), box("url ", u32(1))))
	desc := description(width, height, fps)
	makeMovie := func(offset uint32) []byte {
		samples := box("stbl", desc,
			box("stts", u32(0, 1, count, 1)),
			box("stss", u32(0, 1, 1)),
			box("stsc", u32(0, 1, 1, count, 1)),
			box("stsz", u32(0, 0, count), u32(sizes...)),
			box("stco", u32(0, 1, offset)))
		minf := box("minf", vmhd, data, samples)
		return box("moov", movie, box("trak", track, box("mdia", media, handler, minf)))
	}
	moov := makeMovie(uint32(len(header) + len(makeMovie(0)) + 8))
	var buf bytes.Buffer
	buf.Grow(len(header) + len(moov) + len(payload) + 8)
	buf.Write(header)
	buf.Write(moov)
	buf.Write(u32(uint32(len(payload) + 8)))
	buf.WriteString("mdat")
	buf.Write(payload)
	return buf.Bytes()
}
