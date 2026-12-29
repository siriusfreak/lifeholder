// Package imgtest makes hostile images for tests: small files that ask a decoder for far more
// work or memory than their size. It depends on the standard library only, so the tests of
// pdfops itself can use it.
package imgtest

import "bytes"

// ProgressiveJPEG is a valid progressive JPEG of w x h and comps components (1 gray, 3 YCbCr
// 4:4:4), all zero, of one DC scan and acScans AC scans (over the components in turn), each of
// which skips every block with a few end-of-band runs: a file of a few dozen bytes a scan that
// makes the standard decoder walk every block of the component again.
func ProgressiveJPEG(w, h, comps, acScans int) []byte {
	j := newJPEG(w, h, comps, 0xc2, 0xe0)
	j.scan(append(j.allComps(), 0, 0, 0), j.blocks*comps, 0)
	for s := range acScans {
		j.scan([]byte{1, byte(s%comps + 1), 0x00, 1, 63, 0}, j.eobRuns(), 14)
	}
	return j.end()
}

// RefiningJPEG is a valid progressive gray JPEG of w x h, all zero, of one DC scan, one AC scan
// and refineScans AC refinement scans (successive approximation bit 1 to 0), each skipping every
// block with a few end-of-band runs. A refinement scan costs the standard decoder about five
// times what a first AC scan does a block.
func RefiningJPEG(w, h, refineScans int) []byte {
	j := newJPEG(w, h, 1, 0xc2, 0xe0)
	j.scan([]byte{1, 1, 0x00, 0, 0, 0}, j.blocks, 0)
	j.scan([]byte{1, 1, 0x00, 1, 63, 0x01}, j.eobRuns(), 14)
	for range refineScans {
		j.scan([]byte{1, 1, 0x00, 1, 63, 0x10}, j.eobRuns(), 14)
	}
	return j.end()
}

// BaselineJPEG is a valid baseline gray JPEG of w x h, all zero, that codes the whole image
// scans times over (the standard decoder reads every scan; encoders write one): two bits a
// block, each decoded in full.
func BaselineJPEG(w, h, scans int) []byte {
	j := newJPEG(w, h, 1, 0xc0, 0x00)
	for range scans {
		// A DC difference of 0 and an end of block, one bit each.
		j.scan([]byte{1, 1, 0x00, 0, 63, 0}, 2*j.blocks, 0)
	}
	return j.end()
}

// jpegWriter writes a JPEG of all-zero 8x8 blocks whose Huffman tables have one one-bit code
// each: DC difference 0, and acSym for AC.
type jpegWriter struct {
	b      bytes.Buffer
	comps  int
	blocks int // per component
}

func newJPEG(w, h, comps int, sof, acSym byte) *jpegWriter {
	j := &jpegWriter{comps: comps, blocks: ((w + 7) / 8) * ((h + 7) / 8)}
	j.b.Write([]byte{0xff, 0xd8})
	dqt := make([]byte, 65)
	for i := 1; i < 65; i++ {
		dqt[i] = 1
	}
	j.seg(0xdb, dqt)
	frame := []byte{8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), byte(comps)}
	for c := range comps {
		frame = append(frame, byte(c+1), 0x11, 0)
	}
	j.seg(sof, frame)
	dht := func(class byte, sym byte) []byte {
		t := []byte{class << 4, 1}
		t = append(t, make([]byte, 15)...)
		return append(t, sym)
	}
	j.seg(0xc4, dht(0, 0))
	// 0xe0: an end-of-band run of 2^14 plus 14 extra bits; 0x00: end of block.
	j.seg(0xc4, dht(1, acSym))
	return j
}

func (j *jpegWriter) seg(marker byte, data []byte) {
	j.b.Write([]byte{0xff, marker, byte((len(data) + 2) >> 8), byte(len(data) + 2)})
	j.b.Write(data)
}

// allComps is a scan header's component list of every component.
func (j *jpegWriter) allComps() []byte {
	out := []byte{byte(j.comps)}
	for c := range j.comps {
		out = append(out, byte(c+1), 0x00)
	}
	return out
}

// eobRuns is the number of longest end-of-band runs that skip every block of a component.
func (j *jpegWriter) eobRuns() int { return (j.blocks + 32766) / 32767 }

// scan writes a scan header and n symbols, each a 0 bit and extra bits ones, byte-stuffed.
func (j *jpegWriter) scan(hdr []byte, n, extra int) {
	j.seg(0xda, hdr)
	var acc uint32
	bits := 0
	put := func(v uint32, k int) {
		for i := k - 1; i >= 0; i-- {
			acc = acc<<1 | (v>>i)&1
			bits++
			if bits == 8 {
				j.b.WriteByte(byte(acc))
				if byte(acc) == 0xff {
					j.b.WriteByte(0)
				}
				acc, bits = 0, 0
			}
		}
	}
	for range n {
		put(0, 1)
		put(1<<extra-1, extra)
	}
	if bits > 0 {
		put(1<<(8-bits)-1, 8-bits)
	}
}

func (j *jpegWriter) end() []byte {
	j.b.Write([]byte{0xff, 0xd9})
	return j.b.Bytes()
}
