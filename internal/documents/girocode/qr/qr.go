// Package qr reads QR codes from images: binarisation, finder and alignment patterns, a
// projective transform, format/version information, Reed-Solomon correction and the numeric,
// alphanumeric and byte segments. Pure Go, written for the GiroCode (EPC069-12) on scanned and
// generated invoices; Encode exists for tests and fixtures. Everything works on untrusted input
// with bounded work: images are limited in size and only the best finder triples are tried.
package qr

import (
	"bytes"
	"image"
)

// MaxPixels bounds the images Decode looks at (a 300 dpi A4 scan has about 8.7 million).
const MaxPixels = 40_000_000

// maxTriples bounds the finder combinations tried per image.
const maxTriples = 24

// Decode returns the payloads of the QR codes found in img, in the order found, without
// duplicates. Inverted symbols (light on dark) are tried when nothing is found otherwise.
func Decode(img image.Image) [][]byte {
	r := img.Bounds()
	if r.Dx() < 21 || r.Dy() < 21 || r.Dx()*r.Dy() > MaxPixels {
		return nil
	}
	w, h, pix := luminance(img)
	out := decodeLuma(w, h, pix)
	if len(out) == 0 {
		for i := range pix {
			pix[i] = 255 - pix[i]
		}
		out = decodeLuma(w, h, pix)
	}
	return out
}

func decodeLuma(w, h int, pix []byte) [][]byte {
	m := binarize(w, h, pix)
	var out [][]byte
	tried := 0
	for _, t := range candidates(m.findFinders()) {
		if tried == maxTriples {
			break
		}
		tried++
		data, ok := m.decodeTriple(t)
		if !ok {
			continue
		}
		dup := false
		for _, o := range out {
			if bytes.Equal(o, data) {
				dup = true
			}
		}
		if !dup {
			out = append(out, data)
		}
	}
	return out
}
