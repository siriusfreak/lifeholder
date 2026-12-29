package qr

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func TestTables(t *testing.T) {
	// Total codewords per version (ISO/IEC 18004 table 1) for a few versions.
	want := map[int]int{1: 26, 2: 44, 5: 134, 7: 196, 10: 346, 13: 532, 17: 815, 40: 3706}
	for v, n := range want {
		if got := rawModules(v) / 8; got != n {
			t.Errorf("version %d: %d codewords, want %d", v, got, n)
		}
	}
	// Data capacity of the levels EPC uses (byte mode, version 13 level M holds the 331 bytes).
	if got := dataCodewords(13, LevelM); got != 334 {
		t.Errorf("13-M data codewords = %d, want 334", got)
	}
	for v := minVersion; v <= maxVersion; v++ {
		for l := LevelL; l <= LevelH; l++ {
			if dataCodewords(v, l) <= 0 {
				t.Fatalf("version %d level %d: no data codewords", v, l)
			}
		}
	}
	if got := alignmentPositions(7); fmt.Sprint(got) != "[6 22 38]" {
		t.Errorf("alignment v7 = %v", got)
	}
	if got := alignmentPositions(32); fmt.Sprint(got) != "[6 34 60 86 112 138]" {
		t.Errorf("alignment v32 = %v", got)
	}
	// Known format and version codes.
	if got := formatCode(LevelM, 0); got != 0x5412 {
		t.Errorf("format M/0 = %#x", got)
	}
	if got := formatCode(LevelL, 0); got != 0x77C4 {
		t.Errorf("format L/0 = %#x", got)
	}
	if got := versionCode(7); got != 0x07C94 {
		t.Errorf("version 7 = %#x", got)
	}
}

func TestReedSolomon(t *testing.T) {
	data := []byte("lifeholder reed-solomon")
	div := rsDivisor(16)
	block := append(append([]byte(nil), data...), rsRemainder(data, div)...)
	r := rand.New(rand.NewPCG(1, 2))
	for errs := 0; errs <= 8; errs++ {
		b := append([]byte(nil), block...)
		for _, p := range r.Perm(len(b))[:errs] {
			b[p] ^= byte(1 + r.IntN(255))
		}
		if err := rsCorrect(b, 16); err != nil {
			t.Fatalf("%d errors: %v", errs, err)
		}
		if !bytes.Equal(b, block) {
			t.Fatalf("%d errors: not corrected", errs)
		}
	}
	b := append([]byte(nil), block...)
	for _, p := range r.Perm(len(b))[:12] {
		b[p] ^= 0x5A
	}
	if err := rsCorrect(b, 16); err == nil && bytes.Equal(b, block) {
		t.Fatal("12 errors corrected with 16 ecc codewords")
	}
}

func TestGridRoundTrip(t *testing.T) {
	for _, n := range []int{1, 17, 100, 331, 600} {
		for l := LevelL; l <= LevelH; l++ {
			for _, mask := range []int{-1, 3, 7} {
				data := []byte(strings.Repeat("BCD\n002\n1\nSCT\nÄ€", n)[:n])
				c, err := Encode(data, l, mask)
				if err != nil {
					t.Fatal(err)
				}
				got, err := decodeGrid(c.g)
				if err != nil {
					t.Fatalf("n=%d level=%d mask=%d version=%d: %v", n, l, mask, c.Version, err)
				}
				if !bytes.Equal(got, data) {
					t.Fatalf("n=%d level=%d: payload differs", n, l)
				}
			}
		}
	}
}

func TestGridCorrectsDamage(t *testing.T) {
	data := []byte("BCD\n002\n1\nSCT\n\nStadtwerke Musterstadt\nDE02120300000000202051\nEUR123.45\n\nRF18539007547034\n\n")
	c, err := Encode(data, LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	g := &grid{size: c.g.size, m: append([]bool(nil), c.g.m...)}
	fn := functionMask(c.Version)
	r := rand.New(rand.NewPCG(3, 4))
	flipped := 0
	for flipped < 10 {
		x, y := r.IntN(g.size), r.IntN(g.size)
		if !fn.get(x, y) {
			g.set(x, y, !g.get(x, y))
			flipped++
		}
	}
	got, err := decodeGrid(g)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("damaged symbol: %q, %v", got, err)
	}
}

func TestDecodeImages(t *testing.T) {
	data := []byte("BCD\n001\n1\nSCT\nBELADEBEXXX\nZahnarztpraxis Dr. Müller\nDE89370400440532013000\nEUR86.40\n\n\nRechnung 2026-117 Kunde 4711")
	long := []byte(strings.Repeat("Verwendungszweck ", 18))
	tests := []struct {
		name string
		data []byte
		img  func(*Code) image.Image
	}{
		{"clean 4px", data, func(c *Code) image.Image { return c.Image(4, 4) }},
		{"1px per module, no quiet zone", data, func(c *Code) image.Image { return upscale(c.Image(1, 0), 1) }},
		{"large 9px", data, func(c *Code) image.Image { return c.Image(9, 4) }},
		{"version 13", long, func(c *Code) image.Image { return c.Image(5, 4) }},
		{"rotated 90", data, func(c *Code) image.Image { return rotate(c.Image(5, 4), math.Pi/2) }},
		{"rotated 180", data, func(c *Code) image.Image { return rotate(c.Image(5, 4), math.Pi) }},
		{"skewed 7 degrees", data, func(c *Code) image.Image { return rotate(c.Image(6, 4), 7*math.Pi/180) }},
		{"skewed -23 degrees", data, func(c *Code) image.Image { return rotate(c.Image(6, 4), -23*math.Pi/180) }},
		{"inverted", data, func(c *Code) image.Image { return invert(c.Image(4, 4)) }},
		{"on a page with noise", data, func(c *Code) image.Image { return onPage(c.Image(5, 4), 0.02) }},
		{"grey and shaded", data, func(c *Code) image.Image { return shaded(c.Image(5, 4)) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Encode(tc.data, LevelM, -1)
			if err != nil {
				t.Fatal(err)
			}
			got := Decode(tc.img(c))
			if len(got) != 1 || !bytes.Equal(got[0], tc.data) {
				t.Fatalf("version %d: got %q", c.Version, got)
			}
		})
	}
}

func TestDecodeNothing(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 300, 300))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	if got := Decode(img); len(got) != 0 {
		t.Fatalf("blank page: %q", got)
	}
	if got := Decode(image.NewGray(image.Rect(0, 0, 5, 5))); got != nil {
		t.Fatal("tiny image decoded")
	}
}

func TestTwoCodes(t *testing.T) {
	a, _ := Encode([]byte("https://example.org/invoice"), LevelM, -1)
	b, _ := Encode([]byte("BCD\n002\n1\nSCT\n\nX\nDE89370400440532013000\nEUR1"), LevelM, -1)
	ia, ib := a.Image(5, 4), b.Image(5, 4)
	page := image.NewGray(image.Rect(0, 0, ia.Rect.Dx()+ib.Rect.Dx()+40, max(ia.Rect.Dy(), ib.Rect.Dy())+40))
	for i := range page.Pix {
		page.Pix[i] = 0xFF
	}
	paste(page, ia, 10, 10)
	paste(page, ib, ia.Rect.Dx()+30, 20)
	got := Decode(page)
	if len(got) != 2 {
		t.Fatalf("found %d codes: %q", len(got), got)
	}
}

func paste(dst, src *image.Gray, ox, oy int) {
	for y := range src.Rect.Dy() {
		for x := range src.Rect.Dx() {
			dst.SetGray(ox+x, oy+y, src.GrayAt(x, y))
		}
	}
}

func upscale(img *image.Gray, f int) image.Image {
	if f == 1 {
		return img
	}
	r := img.Rect
	out := image.NewGray(image.Rect(0, 0, r.Dx()*f, r.Dy()*f))
	for y := range out.Rect.Dy() {
		for x := range out.Rect.Dx() {
			out.SetGray(x, y, img.GrayAt(x/f, y/f))
		}
	}
	return out
}

func rotate(img *image.Gray, angle float64) image.Image {
	r := img.Rect
	w, h := float64(r.Dx()), float64(r.Dy())
	n := int(math.Ceil(math.Hypot(w, h))) + 20
	out := image.NewGray(image.Rect(0, 0, n, n))
	cx, cy := float64(n)/2, float64(n)/2
	sin, cos := math.Sin(angle), math.Cos(angle)
	for y := range n {
		for x := range n {
			dx, dy := float64(x)-cx, float64(y)-cy
			sx := cos*dx + sin*dy + w/2
			sy := -sin*dx + cos*dy + h/2
			v := uint8(0xFF)
			if sx >= 0 && sy >= 0 && sx < w && sy < h {
				v = img.GrayAt(int(sx), int(sy)).Y
			}
			out.SetGray(x, y, color.Gray{Y: v})
		}
	}
	return out
}

func invert(img *image.Gray) image.Image {
	for i := range img.Pix {
		img.Pix[i] = 255 - img.Pix[i]
	}
	return img
}

func onPage(qr *image.Gray, noise float64) image.Image {
	page := image.NewGray(image.Rect(0, 0, 1200, 1600))
	r := rand.New(rand.NewPCG(5, 6))
	for i := range page.Pix {
		page.Pix[i] = 0xF0
		if r.Float64() < noise {
			page.Pix[i] = 0x20
		}
	}
	// Some text-like bars above the code.
	for y := 100; y < 400; y += 30 {
		for x := 100; x < 1000; x++ {
			if (x/7)%3 != 0 {
				for dy := range 12 {
					page.SetGray(x, y+dy, color.Gray{Y: 0x30})
				}
			}
		}
	}
	paste(page, qr, 700, 1100)
	return page
}

func shaded(img *image.Gray) image.Image {
	r := img.Rect
	out := image.NewRGBA(r)
	for y := range r.Dy() {
		for x := range r.Dx() {
			v := float64(img.GrayAt(x, y).Y)
			shade := 0.55 + 0.45*float64(x)/float64(r.Dx())
			g := uint8(40 + v*0.75*shade)
			out.Set(x, y, color.RGBA{R: g, G: g, B: uint8(float64(g) * 0.9), A: 0xFF})
		}
	}
	return out
}

// finderTiles is a w x h image tiled with finder patterns of module px, period apart, the rest
// paper.
func finderTiles(w, h, module, period int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	for y := range h {
		for x := range w {
			fx, fy := (x%period)/module, (y%period)/module
			if fx >= 7 || fy >= 7 {
				continue
			}
			ring := min(fx, fy, 6-fx, 6-fy)
			if ring != 1 {
				img.Pix[y*img.Stride+x] = 0
			}
		}
	}
	return img
}

// E2: every row hit of a finder pattern was merged with all the candidates so far, so an image
// tiled with finder patterns took seconds (3000x3000: 19 s). The candidates and the hits are
// bounded.
func TestFindersBounded(t *testing.T) {
	tiled := finderTiles(3000, 3000, 1, 8)
	start := time.Now()
	if got := Decode(tiled); len(got) != 0 {
		t.Errorf("tiled: %q", got)
	}
	if took := time.Since(start); took > time.Second && !raceEnabled {
		t.Errorf("tiled took %v", took)
	}
	if fs := binarize(3000, 3000, tiled.Pix).findFinders(); fs != nil {
		t.Errorf("tiled: %d finders past %d hits", len(fs), maxFinderHits)
	}

	// Fewer hits than the bound, of more patterns than maxFinders: the candidates stop there.
	sparse := finderTiles(1200, 1200, 2, 40)
	start = time.Now()
	fs := binarize(1200, 1200, sparse.Pix).findFinders()
	if len(fs) != maxFinders {
		t.Errorf("sparse: %d finders", len(fs))
	}
	if took := time.Since(start); took > 500*time.Millisecond && !raceEnabled {
		t.Errorf("sparse took %v", took)
	}

	// A code on a page of decoys still reads when its finders come first.
	c, err := Encode([]byte("BCD\n002\n1\nSCT\n\nX\nDE89370400440532013000\nEUR1"), LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	page := finderTiles(1200, 1600, 2, 40)
	for y := range 400 {
		for x := range 1200 {
			page.Pix[y*page.Stride+x] = 0xFF
		}
	}
	paste(page, c.Image(5, 4), 100, 20)
	if got := Decode(page); len(got) != 1 {
		t.Errorf("code above decoys: %q", got)
	}
}
