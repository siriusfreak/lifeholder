package girocode

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/siriusfreak/lifeholder/internal/documents/girocode/qr"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// Source says where on the document the code was found.
type Source string

const (
	SourceImage  Source = "image"  // an embedded image or the scan of a page
	SourceVector Source = "vector" // vector squares in the page content
	SourcePhoto  Source = "photo"  // the document is itself an image
)

// Found is a decoded GiroCode and where it was.
type Found struct {
	Payment
	Page   int    `json:"page,omitempty"`
	Source Source `json:"found_in"`
}

// maxPDFPages bounds the pages looked at: the code sits on the first page or on a transfer slip
// at the end.
const maxPDFPages = 3

// Find looks for an EPC QR code in a PDF or image document. It returns (nil, nil) when there is
// none, and ErrInvalid when the only EPC codes found are invalid (a wrong IBAN checksum): such a
// code must not be trusted, and the caller keeps what it had.
func Find(ctx context.Context, mimeType string, data []byte) (found *Found, err error) {
	// The QR decoder reads hostile pixels: a panic is a document without a code, never a failed
	// extraction.
	defer func() {
		if r := recover(); r != nil {
			found, err = nil, pdfops.ErrUnreadable
		}
	}()
	var invalid bool
	try := func(payloads [][]byte, page int, src Source) *Found {
		for _, p := range payloads {
			pay, err := Parse(p)
			if errors.Is(err, ErrInvalid) {
				invalid = true
			}
			if err == nil {
				return &Found{Payment: *pay, Page: page, Source: src}
			}
		}
		return nil
	}
	switch {
	case mimeType == "application/pdf":
		pages, err := pdfops.Pages(ctx, data, pdfops.PageOptions{Only: pagesToScan(ctx, data), Images: true, Content: true})
		if err != nil {
			return nil, err
		}
		for _, p := range pages {
			for _, img := range p.Images {
				if f := try(qr.Decode(prepare(img)), p.N, SourceImage); f != nil {
					return f, nil
				}
			}
			if p.Paint > 0 {
				if img := rasterSquares(p.Content); img != nil {
					if f := try(qr.Decode(img), p.N, SourceVector); f != nil {
						return f, nil
					}
				}
			}
		}
	case strings.HasPrefix(mimeType, "image/"):
		img := decodePhoto(data)
		if img == nil {
			return nil, nil
		}
		if f := try(qr.Decode(prepare(img)), 0, SourcePhoto); f != nil {
			return f, nil
		}
	}
	if invalid {
		return nil, ErrInvalid
	}
	return nil, nil
}

// A photo is decoded whole within maxPhotoPixels (a 50 MP camera) and maxPhotoBytes of decoder
// memory: a 48-MP baseline JPEG holds 72 MB, a 32-MP RGB PNG 128 MB; a progressive JPEG holds
// its coefficients besides (about 20 MP of 4:2:0).
const (
	maxPhotoPixels = 50_000_000
	maxPhotoBytes  = 128 << 20
)

// decodePhoto decodes a JPEG, PNG or GIF (photos of invoices may come as GIF) document within the photo bounds; nil when it is none,
// damaged or above them. The header comes first: a small file can declare a huge canvas (a PNG
// of one colour), and decoding it would allocate gigabytes.
func decodePhoto(data []byte) image.Image {
	if !bytes.HasPrefix(data, []byte("GIF8")) {
		return pdfops.DecodeImage(data, maxPhotoPixels, maxPhotoBytes)
	}
	// A GIF's first frame, a byte a pixel and no larger than its canvas.
	cfg, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > min(maxPhotoPixels, maxPhotoBytes) {
		return nil
	}
	img, err := gif.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return img
}

// pagesToScan are the first pages and the last one.
func pagesToScan(ctx context.Context, data []byte) []int {
	out := []int{}
	for i := 1; i <= maxPDFPages; i++ {
		out = append(out, i)
	}
	if info, err := pdfops.Inspect(ctx, data); err == nil && info.Pages > maxPDFPages {
		out = append(out, info.Pages)
	}
	return out
}

// A QR code is square, so prepare upscales only images of at most maxPrepareAspect to one, and
// to at most maxPreparePixels: the scale grows with the short side, the pixels with the long
// one squared.
const (
	maxPrepareAspect = 4
	maxPreparePixels = 16_000_000
)

// prepare gives small images (a QR code embedded at one pixel per module) room to be found: a
// white quiet zone around it and nearest-neighbour upscaling.
func prepare(img image.Image) image.Image {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	if w < 21 || h < 21 {
		return img
	}
	if min(w, h) >= 300 || max(w, h) > maxPrepareAspect*min(w, h) {
		return img // large enough, or a strip no QR code fills
	}
	f := max(1, (300+min(w, h)-1)/min(w, h))
	pad := max(w, h) * f / 8
	if (w*f+2*pad)*(h*f+2*pad) > maxPreparePixels {
		return img
	}
	out := image.NewGray(image.Rect(0, 0, w*f+2*pad, h*f+2*pad))
	draw.Draw(out, out.Rect, image.NewUniform(color.Gray{Y: 0xFF}), image.Point{}, draw.Src)
	for y := range h * f {
		for x := range w * f {
			c := img.At(r.Min.X+x/f, r.Min.Y+y/f)
			cr, cg, cb, ca := c.RGBA()
			l := (299*cr + 587*cg + 114*cb) / 1000
			l = l*ca/0xFFFF + (0xFFFF - ca)
			out.Pix[(y+pad)*out.Stride+x+pad] = uint8(l >> 8)
		}
	}
	return out
}

// Encode helpers for fixtures: a GiroCode as PNG or JPEG bytes.

// PNG renders payload as a QR code (level M) with scale pixels per module.
func PNG(payload []byte, scale int) ([]byte, error) {
	c, err := qr.Encode(payload, qr.LevelM, -1)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, c.Image(scale, 4)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// JPEG renders payload as a QR code (level M) with scale pixels per module.
func JPEG(payload []byte, scale int) ([]byte, error) {
	c, err := qr.Encode(payload, qr.LevelM, -1)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, c.Image(scale, 4), &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
