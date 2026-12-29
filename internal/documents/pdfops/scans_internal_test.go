package pdfops

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/imgtest"
)

// imagePage is a one-page PDF drawing one image XObject (object 5) of the given dictionary
// entries and stream.
func imagePage(dict string, raw []byte, flate bool) []byte {
	return onePage(stream("", []byte("q 595 0 0 842 0 0 cm /Im1 Do Q"), false), "/XObject << /Im1 5 0 R >>",
		stream("/Type /XObject /Subtype /Image "+dict, raw, flate))
}

// P1: a progressive JPEG of many scans that each skip every block makes the decoder walk the
// whole image per scan (17 ns a block): it is refused by its scans before it is decoded.
func TestJPEGScansBounded(t *testing.T) {
	many := imgtest.ProgressiveJPEG(4096, 4096, 1, 400) // 2 s to decode before
	if len(many) > 64<<10 {
		t.Fatalf("fixture of %d bytes", len(many))
	}
	// The walk stops at the first scan past the bounds.
	if j := jpegFrame(many); j.scans != maxJPEGScans+1 || j.blocks != int64(j.scans)*512*512 || j.cheap() {
		t.Errorf("many scans: %+v", j)
	}
	pages := PageOptions{MaxPixels: 40_000_000}
	for name, fn := range map[string]func() bool{
		"decodeImage": func() bool {
			return decodeImage(bytes.NewReader(many), "jpg", imageBudget{pixels: pages.MaxPixels, bytes: maxImageBytes}) == nil
		},
		"ShrinkImage": func() bool { _, ok := ShrinkImage(many, DefaultShrink); return !ok },
		"DecodeImage": func() bool { return DecodeImage(many, 50_000_000, 128<<20) == nil },
		"Pages": func() bool {
			data := imagePage("/Width 4096 /Height 4096 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode", many, false)
			p, err := Pages(context.Background(), data, PageOptions{Ink: true, Images: true})
			return err == nil && len(p) == 1 && len(p[0].Inks) == 0 && !Blank(p[0])
		},
	} {
		var refused bool
		peak, alloc, took := cost(func() { refused = fn() })
		if !refused {
			t.Errorf("%s: decoded", name)
		}
		within(t, name, peak, alloc, took, 16<<20, 300*time.Millisecond)
	}

	// Fewer scans of a larger image, within the byte budget: bounded by the blocks walked.
	wide := imgtest.ProgressiveJPEG(5000, 5000, 1, 60)
	if j := jpegFrame(wide); j.scans >= maxJPEGScans || j.work <= maxJPEGScanWork {
		t.Errorf("wide: %+v", j)
	}
	var img image.Image
	peak, alloc, took := cost(func() {
		img = decodeImage(bytes.NewReader(wide), "jpg", imageBudget{pixels: 40_000_000, bytes: maxImageBytes})
	})
	if img != nil {
		t.Error("wide: decoded")
	}
	within(t, "wide", peak, alloc, took, 16<<20, 300*time.Millisecond)

	// A progressive A4 scan at 300 dpi of 10 scans, and a baseline 4:2:0 photo, still decode.
	a4 := imgtest.ProgressiveJPEG(2480, 3508, 1, 9)
	if j := jpegFrame(a4); j.scans != 10 || !j.cheap() {
		t.Errorf("A4: %+v", j)
	}
	if decodeImage(bytes.NewReader(a4), "jpg", shrinkBudget) == nil {
		t.Error("A4 progressive scan refused")
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1000, 800)), nil); err != nil {
		t.Fatal(err)
	}
	// 4:2:0: MCUs of 16x16, each of 4 Y blocks and one of Cb and Cr.
	if j := jpegFrame(buf.Bytes()); j.scans != 1 || j.blocks != 63*50*6 || j.work != 10*j.blocks || j.planes != 6 ||
		j.progressive || !j.cheap() {
		t.Errorf("baseline: %+v", j)
	}
	if decodeImage(bytes.NewReader(buf.Bytes()), "jpg", shrinkBudget) == nil {
		t.Error("baseline photo refused")
	}
}

// E1: AC refinement scans cost the decoder about five times a first scan a block, and a
// sequential JPEG that codes the image again in more scans ten times: they are weighed by kind,
// the latter refused, and a ladder of compression steps decodes each image once.
func TestJPEGScanKindsBounded(t *testing.T) {
	// 62 refinement scans of a 4096x4096 gray image: 34 KB, 1.3 s to decode before.
	refine := imgtest.RefiningJPEG(4096, 4096, 62)
	if j := jpegFrame(refine); !j.progressive || j.cheap() || j.work <= 5*j.blocks/2 {
		t.Errorf("refinement scans: %+v", j)
	}
	// 20 baseline scans of a 4000x4000 gray image: 1.2 MB, 0.9 s to decode before.
	rescan := imgtest.BaselineJPEG(4000, 4000, 20)
	if j := jpegFrame(rescan); j.progressive || !j.rescanned || j.cheap() || j.scans != 2 {
		t.Errorf("baseline scans: %+v", j)
	}
	for name, data := range map[string][]byte{"refinement": refine, "baseline": rescan} {
		for fn, refused := range map[string]func() bool{
			"decodeImage": func() bool { return decodeImage(bytes.NewReader(data), "jpg", shrinkBudget) == nil },
			"ShrinkImageSteps": func() bool {
				_, ok := ShrinkImageSteps(data, Ladder, nil)
				return !ok
			},
			"ShrinkPDFSteps": func() bool {
				pdf := imagePage("/Width 4096 /Height 4096 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode", data, false)
				out, _, err := ShrinkPDFSteps(context.Background(), pdf, Ladder, nil)
				return err == nil && bytes.Equal(out, pdf)
			},
		} {
			var ok bool
			peak, alloc, took := cost(func() { ok = refused() })
			if !ok {
				t.Errorf("%s %s: decoded", name, fn)
			}
			within(t, name+" "+fn, peak, alloc, took, 32<<20, 300*time.Millisecond)
		}
	}

	// A progressive photo of a usual script (libjpeg's: refinements of every component) and a
	// single-scan baseline one are cheap.
	if j := jpegFrame(imgtest.RefiningJPEG(2480, 3508, 2)); !j.cheap() {
		t.Errorf("A4 with refinements: %+v", j)
	}
	if j := jpegFrame(imgtest.BaselineJPEG(4000, 4000, 1)); !j.cheap() || j.work != 10*500*500 {
		t.Errorf("one baseline scan: %+v", j)
	}

	// Within the bounds, a small image of many refinement scans is charged its work, not its
	// bytes: a budget of 64 MB decodes three of them, not ten.
	small := imgtest.RefiningJPEG(1024, 1024, 60)
	est, work := imageCost(small, "jpg", image.Config{Width: 1024, Height: 1024, ColorModel: color.GrayModel})
	if j := jpegFrame(small); !j.cheap() || jpegWorkBytes*work <= 3*est {
		t.Fatalf("small: %+v, %d bytes", j, est)
	}
	b := imageBudget{pixels: maxImagePixels, bytes: maxImageBytes, total: newDecodeBudget(64 << 20)}
	decoded := 0
	for range 10 {
		if decodeImage(bytes.NewReader(small), "jpg", b) != nil {
			decoded++
		}
	}
	if want := int(64<<20) / int(jpegWorkBytes*work); decoded != want {
		t.Errorf("decoded %d of the small images, want %d", decoded, want)
	}
}

// E1: a ladder decodes an image once, so trying every step costs about one decode: a 2600x1950
// photo through all six steps, and a PDF of four scans whose shared budget lets each be decoded
// only once.
func TestShrinkLadderDecodesOnce(t *testing.T) {
	photo := noiseJPEG(t, 2600, 1950, 90)
	var out []byte
	var ok bool
	peak, alloc, took := cost(func() { out, ok = ShrinkImageSteps(photo, Ladder, nil) })
	if !ok || len(out) >= len(photo) {
		t.Fatalf("photo not shrunk: %d -> %d", len(photo), len(out))
	}
	within(t, "photo ladder", peak, alloc, took, 128<<20, 2*time.Second)
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(out)); err != nil || max(cfg.Width, cfg.Height) > maxSideA4(Ladder[len(Ladder)-1]) {
		t.Errorf("smallest step: %+v %v", cfg, err)
	}
	// Stopped at the first step that fits.
	first, _ := ShrinkImage(photo, Ladder[0])
	if got, _ := ShrinkImageSteps(photo, Ladder, func(n int) bool { return n <= len(first) }); len(got) != len(first) {
		t.Errorf("stopped at %d bytes, want %d", len(got), len(first))
	}

	// A gray scan at 300 dpi, stored as Flate: each step re-encodes it, from one decode.
	scan := noiseGray(2480, 3508)
	pdf := imagePage("/Width 2480 /Height 3508 /ColorSpace /DeviceGray /BitsPerComponent 8", deflate(scan.Pix), true)
	// A budget of one decode of it: a ladder decoding it again would keep it as it is.
	ctx := WithDecodeBudget(context.Background(), int64(len(scan.Pix)))
	var shrunk []byte
	var eligible int
	var err error
	peak, alloc, took = cost(func() { shrunk, eligible, err = ShrinkPDFSteps(ctx, pdf, Ladder, nil) })
	if err != nil || eligible != 1 || len(shrunk) >= len(pdf) {
		t.Fatalf("scan: %v, %d eligible, %d -> %d", err, eligible, len(pdf), len(shrunk))
	}
	within(t, "scan ladder", peak, alloc, took, 128<<20, 2*time.Second)
	last, _, err := ShrinkPDF(context.Background(), pdf, Ladder[len(Ladder)-1])
	if err != nil || len(shrunk) != len(last) {
		t.Errorf("ladder gave %d bytes, the last step alone %d (%v)", len(shrunk), len(last), err)
	}

	// Past maxKeptDecoded a later step is made from the first re-encoding, without decoding the
	// image again; the last step keeps nothing.
	images := &shrinkStates{byObj: map[int]*shrinkState{}, kept: maxKeptDecoded}
	b := shrinkBudget
	b.total = newDecodeBudget(int64(len(scan.Pix)))
	for i, s := range []Shrink{Ladder[0], Ladder[len(Ladder)-1]} {
		pctx, _, err := open(context.Background(), pdf)
		if err != nil {
			t.Fatal(err)
		}
		images.keep = i == 0
		if eligible, changed, err := shrinkImages(context.Background(), pctx, images, maxSideA4(s), s.Quality, b); err != nil || eligible != 1 || changed != 1 {
			t.Fatalf("step %d: %d eligible, %d changed, %v", i, eligible, changed, err)
		}
		st := images.byObj[5]
		if st == nil || st.img != nil || (st.base == nil) == images.keep {
			t.Fatalf("step %d: %+v", i, st)
		}
	}
}

func noiseGray(w, h int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	x := uint32(1)
	for i := range img.Pix {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		img.Pix[i] = uint8(x>>24)&0x3f + 0x80 // paper with grain
	}
	return img
}

func noiseJPEG(t *testing.T, w, h, quality int) []byte {
	t.Helper()
	g := noiseGray(w, h)
	img := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	copy(img.Y, g.Pix)
	for i := range img.Cb {
		img.Cb[i], img.Cr[i] = 128, 128
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// P2: images pdfcpu renders (at about 9 bytes a pixel besides the decoded PNG) are bounded in
// pixels; bilevel, inverted and stencil images are built from their samples instead.
func TestRenderedImagesBounded(t *testing.T) {
	cases := []struct {
		name    string
		dict    string
		raw     []byte
		decoded bool
		maxPeak uint64
	}{
		{"inverted gray 5600x5600", "/Width 5600 /Height 5600 /ColorSpace /DeviceGray /BitsPerComponent 8 /Decode [1 0]",
			zeros(5600 * 5600), true, 64 << 20},
		{"1-bit 6000x6600", "/Width 6000 /Height 6600 /ColorSpace /DeviceGray /BitsPerComponent 1",
			zeros(750 * 6600), true, 64 << 20},
		{"stencil 4960x7016", "/Width 4960 /Height 7016 /ImageMask true /BitsPerComponent 1",
			zeros(620 * 7016), true, 64 << 20},
		{"indexed 5600x5600", "/Width 5600 /Height 5600 /ColorSpace [/Indexed /DeviceRGB 1 <000000ffffff>] /BitsPerComponent 8",
			zeros(5600 * 5600), false, 16 << 20},
		{"indexed 2000x2000", "/Width 2000 /Height 2000 /ColorSpace [/Indexed /DeviceRGB 1 <000000ffffff>] /BitsPerComponent 8",
			zeros(2000 * 2000), true, 128 << 20},
	}
	for _, c := range cases {
		data := imagePage(c.dict, c.raw, true)
		var pages []Page
		var err error
		peak, alloc, took := cost(func() { pages, err = Pages(context.Background(), data, PageOptions{Ink: true}) })
		if err != nil || len(pages) != 1 {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := len(pages[0].Inks) == 1; got != c.decoded {
			t.Errorf("%s: decoded %v, want %v", c.name, got, c.decoded)
		}
		if !c.decoded && Blank(pages[0]) {
			t.Errorf("%s: an undecoded image taken for blank", c.name)
		}
		within(t, c.name, peak, alloc, took, c.maxPeak, 2*time.Second)
	}
}

// Bilevel and inverted samples read as pdfcpu would render them.
func TestPlainSamplesBits(t *testing.T) {
	const w = 10
	for _, c := range []struct {
		bpc    int
		invert bool
		raw    []byte
		want   []byte
	}{
		{1, false, []byte{0b10110000, 0b01000000}, []byte{255, 0, 255, 255, 0, 0, 0, 0, 0, 255}},
		{1, true, []byte{0b10110000, 0b01000000}, []byte{0, 255, 0, 0, 255, 255, 255, 255, 255, 0}},
		{2, false, []byte{0b00011011, 0, 0b11000000}, []byte{0, 85, 170, 255, 0, 0, 0, 0, 255, 0}},
		{4, false, []byte{0x0f, 0x50, 0, 0, 0}, []byte{0, 255, 85, 0, 0, 0, 0, 0, 0, 0}},
		{8, true, []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 255}, []byte{255, 254, 253, 252, 251, 250, 249, 248, 247, 0}},
	} {
		sd := types.StreamDict{Raw: c.raw}
		img, ok := plainSamples(&sd, w, 1, 1, c.bpc, c.invert).(*image.Gray)
		if !ok || !bytes.Equal(img.Pix, c.want) {
			t.Errorf("%d bits, invert %v: got %v, want %v", c.bpc, c.invert, img, c.want)
		}
	}
	f := func(v ...float64) types.Array {
		var a types.Array
		for _, x := range v {
			a = append(a, types.Float(x))
		}
		return a
	}
	for _, c := range []struct {
		decode     types.Array
		comps      int
		invert, ok bool
	}{
		{nil, 1, false, true},
		{f(0, 1), 1, false, true},
		{f(1, 0), 1, true, true},
		{types.Array{types.Integer(1), types.Integer(0)}, 1, true, true},
		{f(1, 0, 1, 0, 1, 0), 3, true, true},
		{f(1, 0, 0, 1, 1, 0), 3, false, false},
		{f(0, 0.5), 1, false, false},
		{f(1, 0), 3, false, false},
	} {
		sd := types.StreamDict{Dict: types.Dict{}}
		if c.decode != nil {
			sd.Dict["Decode"] = c.decode
		}
		invert, ok := decodeArray(nil, &sd, c.comps)
		if invert != c.invert || ok != c.ok {
			t.Errorf("%v: invert %v ok %v", c.decode, invert, ok)
		}
	}
}
