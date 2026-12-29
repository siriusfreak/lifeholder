package pdfops_test

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
)

func TestPageTexts(t *testing.T) {
	ctx := context.Background()
	for _, cid := range []bool{false, true} {
		pdf := pdftest.Text(t, cid,
			pdftest.TextPage{Lines: []string{"Abrechnung der Brutto/Netto-Bezüge für September 2026", "Gesamt-Brutto 9.550,00 (L)"}},
			pdftest.TextPage{Lines: []string{"Abrechnung der Brutto/Netto-Bezüge für April 2026", "Rückrechnung"}},
			pdftest.TextPage{Scan: pdftest.Letter(1, 4)})
		texts, err := pdfops.PageTexts(ctx, pdf)
		if err != nil {
			t.Fatalf("cid=%v: %v", cid, err)
		}
		if len(texts) != 3 {
			t.Fatalf("cid=%v: %d pages", cid, len(texts))
		}
		if !strings.Contains(texts[0], "Bezüge für September 2026") || !strings.Contains(texts[0], "9.550,00 (L)") {
			t.Errorf("cid=%v page 1 = %q", cid, texts[0])
		}
		if !strings.Contains(texts[1], "April 2026\nRückrechnung") {
			t.Errorf("cid=%v page 2 = %q", cid, texts[1])
		}
		if texts[2] != "" {
			t.Errorf("cid=%v page 3 (scan, no lines) = %q", cid, texts[2])
		}
	}
	if _, err := pdfops.PageTexts(ctx, []byte("not a pdf")); err == nil {
		t.Error("garbage read as a PDF")
	}
}

func TestShrinkPDF(t *testing.T) {
	ctx := context.Background()
	// A color scan at about 300 dpi of A4 (2480×3508) with an OCR line, then a text page.
	scan := pdftest.Text(t, false,
		pdftest.TextPage{Scan: pdftest.Photo(1, 2480, 3508), Lines: []string{"Versichertenkarte"}},
		pdftest.TextPage{Lines: []string{"Abrechnung der Brutto/Netto-Bezüge für Mai 2026"}})
	out, eligible, err := pdfops.ShrinkPDF(ctx, scan, pdfops.Shrink{DPI: 100, Quality: 50})
	if err != nil {
		t.Fatal(err)
	}
	if eligible != 1 || len(out) >= len(scan)/3 {
		t.Fatalf("eligible %d, %d -> %d bytes", eligible, len(scan), len(out))
	}
	info, err := pdfops.Inspect(ctx, out)
	if err != nil || info.Pages != 2 {
		t.Fatalf("shrunk PDF: %+v %v", info, err)
	}
	// The text layer and the text page are untouched.
	texts, err := pdfops.PageTexts(ctx, out)
	if err != nil || !strings.Contains(texts[0], "Versichertenkarte") || !strings.Contains(texts[1], "Mai 2026") {
		t.Fatalf("texts after shrink: %q %v", texts, err)
	}
	// The image is now about 100 dpi on A4 (≈1169 px long side) and still decodes.
	pages, err := pdfops.Pages(ctx, out, pdfops.PageOptions{Images: true, Only: []int{1}})
	if err != nil || len(pages) != 1 || len(pages[0].Images) != 1 {
		t.Fatalf("pages: %+v %v", pages, err)
	}
	if b := pages[0].Images[0].Bounds(); b.Dy() > 1200 || b.Dy() < 1100 {
		t.Errorf("shrunk image %v", b)
	}
	// A milder step gives a larger file.
	mild, _, err := pdfops.ShrinkPDF(ctx, scan, pdfops.Ladder[0])
	if err != nil || len(mild) <= len(out) {
		t.Errorf("ladder[0] %d bytes vs %d", len(mild), len(out))
	}

	// A text PDF has nothing to shrink and comes back as it was.
	text := pdftest.Text(t, true, pdftest.TextPage{Lines: []string{"Abrechnung der Brutto/Netto-Bezüge für Mai 2026"}})
	same, eligible, err := pdfops.ShrinkPDF(ctx, text, pdfops.DefaultShrink)
	if err != nil || eligible != 0 || !bytes.Equal(same, text) {
		t.Errorf("text PDF changed: eligible %d, %v", eligible, err)
	}
	// Small scans (60 dpi test letters) are left alone too.
	small := pdftest.Scan(t, pdftest.Letter(1, 5))
	if same, _, err := pdfops.ShrinkPDF(ctx, small, pdfops.DefaultShrink); err != nil || !bytes.Equal(same, small) {
		t.Errorf("small scan changed: %v", err)
	}
}

func TestShrinkImage(t *testing.T) {
	photo := pdftest.Photo(2, 2480, 3508)
	var src bytes.Buffer
	if err := jpeg.Encode(&src, photo, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	out, ok := pdfops.ShrinkImage(src.Bytes(), pdfops.Shrink{DPI: 150, Quality: 70})
	if !ok || len(out) >= src.Len()/2 {
		t.Fatalf("ok=%v %d -> %d", ok, src.Len(), len(out))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Height != 1753 {
		t.Fatalf("shrunk %+v %v", cfg, err)
	}
	if _, ok := pdfops.ShrinkImage([]byte("%PDF-1.7"), pdfops.DefaultShrink); ok {
		t.Error("a PDF taken for an image")
	}
}

// withOrientation inserts an EXIF block with the given Orientation after a JPEG's SOI marker.
func withOrientation(jpg []byte, o byte, bigEndian bool) []byte {
	tiff := []byte("II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")
	tiff[18] = o
	if bigEndian {
		tiff = []byte("MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
		tiff[19] = o
	}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	n := len(seg) + 2
	out := append([]byte{0xff, 0xd8, 0xff, 0xe1, byte(n >> 8), byte(n)}, seg...)
	return append(out, jpg[2:]...)
}

// A phone photo stored sideways with an EXIF Orientation comes out upright, as the browser shows
// the original: the re-encoded JPEG carries no EXIF.
func TestShrinkImageOrientation(t *testing.T) {
	// Stored landscape 3000×2000: the left half dark, the right half light.
	img := image.NewGray(image.Rect(0, 0, 3000, 2000))
	for y := range 2000 {
		for x := range 3000 {
			img.Pix[y*img.Stride+x] = map[bool]uint8{true: 20, false: 235}[x < 1500]
		}
	}
	var src bytes.Buffer
	if err := jpeg.Encode(&src, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	// 6: show turned 90° clockwise, so the stored left (dark) half becomes the top.
	// 8: turned counter-clockwise, the dark half at the bottom.
	for _, tc := range []struct {
		o        byte
		big      bool
		darkTop  bool
		portrait bool
	}{{6, false, true, true}, {6, true, true, true}, {8, false, false, true}, {1, false, false, false}} {
		out, ok := pdfops.ShrinkImage(withOrientation(src.Bytes(), tc.o, tc.big), pdfops.Shrink{DPI: 100, Quality: 70})
		if !ok {
			t.Fatalf("orientation %d: not shrunk", tc.o)
		}
		dec, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		b := dec.Bounds()
		if (b.Dy() > b.Dx()) != tc.portrait {
			t.Errorf("orientation %d: %dx%d", tc.o, b.Dx(), b.Dy())
			continue
		}
		if !tc.portrait {
			continue
		}
		top, _, _, _ := dec.At(b.Dx()/2, b.Dy()/8).RGBA()
		bottom, _, _, _ := dec.At(b.Dx()/2, b.Dy()*7/8).RGBA()
		if (top < bottom) != tc.darkTop {
			t.Errorf("orientation %d: top %d bottom %d", tc.o, top>>8, bottom>>8)
		}
	}
}
