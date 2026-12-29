package pdfops

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"fmt"
	"hash/adler32"
	"image"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// Regression tests for the second round of hostile inputs: images decoded per page, per image
// object and per call, and text tokens and fonts per document.

// zlibWith is a zlib stream of prefix followed by zeros up to n bytes in all, made without
// compressing the zeros (see zeros).
func zlibWith(prefix []byte, n int) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x78, 0xda})
	w, _ := flate.NewWriter(&buf, flate.BestSpeed)
	_, _ = w.Write(prefix)
	_ = w.Flush()
	z := zeros(n - len(prefix))
	body := z[2 : len(z)-4] // the zero blocks and the final empty block
	buf.Write(body)
	h := adler32.New()
	h.Write(prefix)
	chunk := make([]byte, 1<<20)
	for left := n - len(prefix); left > 0; left -= len(chunk) {
		h.Write(chunk[:min(left, len(chunk))])
	}
	return binary.BigEndian.AppendUint32(buf.Bytes(), h.Sum32())
}

// grayImage is an image XObject of w x h gray samples: prefix, then black.
func grayImage(w, h int, prefix []byte) string {
	return stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", w, h),
		zlibWith(prefix, w*h), true)
}

// imagePages is a PDF of pages that each draw the images named (by index into images, objects
// from 3 on).
func imagePages(images []string, pages [][]int) []byte {
	return imagePagesSized(images, pages, 595, 842)
}

// imagePagesSized is imagePages on pages of w x h points, each image drawn over the whole page.
func imagePagesSized(images []string, pages [][]int, w, h int) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
	objs = append(objs, images...)
	var kids []string
	for _, use := range pages {
		var xo, draw strings.Builder
		for _, i := range use {
			fmt.Fprintf(&xo, " /Im%d %d 0 R", i, 3+i)
			fmt.Fprintf(&draw, "q %d 0 0 %d 0 0 cm /Im%d Do Q ", w, h, i)
		}
		objs = append(objs, stream("", []byte(draw.String()), false))
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /XObject <<%s >> >> /Contents %d 0 R >>",
			w, h, xo.String(), len(objs)))
		kids = append(kids, fmt.Sprintf("%d 0 R", len(objs)))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages))
	return rawPDF(objs...)
}

func noise(seed uint64, n int) []byte {
	r := rand.New(rand.NewPCG(seed, 1))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// N1: a tall, thin image is averaged into a bounded number of cells.
func TestInkRatioTallImage(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 399, 65535))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	// A line of text every 400 rows.
	for y := 200; y < 65535; y += 400 {
		for x := 40; x < 360; x++ {
			for k := range 12 {
				img.Pix[(y+k)*img.Stride+x] = 0
			}
		}
	}
	var r float64
	peak, alloc, took := cost(func() { r = InkRatio(img) })
	within(t, "InkRatio 399x65535", peak, alloc, took, 4<<20, time.Second)
	if r < blankInk {
		t.Errorf("ink %v: the lines are lost", r)
	}
	// Through Pages, as an upload is read.
	data := imagePages([]string{grayImage(399, 65535, nil)}, [][]int{{0}})
	var pages []Page
	var err error
	peak, alloc, took = cost(func() { pages, err = Pages(context.Background(), data, PageOptions{Ink: true}) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "Pages 399x65535", peak, alloc, took, 96<<20, 2*time.Second)
	if len(pages) != 1 || len(pages[0].Inks) != 1 || pages[0].Inks[0] != 1 {
		t.Errorf("pages %+v", pages)
	}
	// An A4 page with one line is still not blank, an empty one is.
	a4 := image.NewGray(image.Rect(0, 0, 2480, 3508))
	for i := range a4.Pix {
		a4.Pix[i] = 250
	}
	if r := InkRatio(a4); r != 0 {
		t.Errorf("blank A4: %v", r)
	}
	for x := 300; x < 2000; x++ {
		for y := 1000; y < 1030; y++ {
			a4.Pix[y*a4.Stride+x] = 20
		}
	}
	if r := InkRatio(a4); r < blankInk {
		t.Errorf("A4 with a line: %v", r)
	}
}

// N2: twelve 31-MP images on one page are decoded one at a time, within the call's budget, and
// only some are kept.
func TestPagesManyImagesOnePage(t *testing.T) {
	const side = 5600
	var images []string
	var use []int
	for i := range 12 {
		images = append(images, grayImage(side, side, []byte{byte(i)}))
		use = append(use, i)
	}
	data := imagePages(images, [][]int{use})
	for _, o := range []PageOptions{{Images: true, Content: true}, {Ink: true}} {
		var pages []Page
		var err error
		peak, alloc, took := cost(func() { pages, err = Pages(context.Background(), data, o) })
		if err != nil {
			t.Fatal(err)
		}
		within(t, fmt.Sprintf("Pages %+v", o), peak, alloc, took, 192<<20, 2*time.Second)
		p := pages[0]
		if p.ImageCount != 12 || len(p.Inks) >= 12 || Blank(p) {
			t.Errorf("%+v: %d images, %d inks, %d kept", o, p.ImageCount, len(p.Inks), len(p.Images))
		}
		var kept int64
		for _, img := range p.Images {
			kept += imageSize(img)
		}
		if kept > maxKeptImages {
			t.Errorf("kept %d MB of images", kept>>20)
		}
	}
}

// N3: an image drawn on every page is decoded once.
func TestPagesSharedImage(t *testing.T) {
	const pages = 120
	use := make([][]int, pages)
	for i := range use {
		use[i] = []int{0}
	}
	data := imagePages([]string{grayImage(5600, 5600, nil)}, use)
	var out []Page
	var err error
	peak, alloc, took := cost(func() {
		out, err = Pages(context.Background(), data, PageOptions{Ink: true, InkMaxPages: pages})
	})
	if err != nil {
		t.Fatal(err)
	}
	within(t, "shared image", peak, alloc, took, 96<<20, 2*time.Second)
	if len(out) != pages || len(out[pages-1].Inks) != 1 {
		t.Errorf("%d pages, last %+v", len(out), out[len(out)-1])
	}
}

// N4: many distinct A4 scans are decoded up to the call's budget; the rest stay as they are
// (ShrinkPDF) or count undecoded (Pages). A budget set on the context is shared by the calls.
func TestDecodeBudgetAcrossImages(t *testing.T) {
	const n, w, h = 34, 2480, 3508 // 8.7 MB decoded each, 296 MB in all
	var images []string
	var use [][]int
	for i := range n {
		images = append(images, grayImage(w, h, noise(uint64(i), 40<<10)))
		use = append(use, []int{i})
	}
	data := imagePages(images, use)
	ctx := context.Background()
	var out []byte
	var eligible int
	var err error
	peak, alloc, took := cost(func() { out, eligible, err = ShrinkPDF(ctx, data, DefaultShrink) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "ShrinkPDF many scans", peak, alloc, took, 192<<20, 3*time.Second)
	if want := MaxDecodedImages / (w * h); eligible < want-1 || eligible > want || len(out) >= len(data) {
		t.Errorf("eligible %d (want about %d), %d -> %d bytes", eligible, want, len(data), len(out))
	}

	var pages []Page
	peak, alloc, took = cost(func() { pages, err = Pages(ctx, data, PageOptions{Ink: true}) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "Pages many scans", peak, alloc, took, 96<<20, 3*time.Second)
	if len(pages) != n || len(pages[0].Inks) != 1 || len(pages[n-1].Inks) != 0 || Blank(pages[n-1]) {
		t.Errorf("first %+v, last %+v", pages[0].Inks, pages[n-1])
	}

	// A shared budget: the first call spends it, the second decodes nothing.
	shared := WithDecodeBudget(ctx, 3*w*h)
	if WithDecodeBudget(shared, 1<<40) != shared {
		t.Error("an inner budget replaced the request's")
	}
	if _, eligible, _ = ShrinkPDF(shared, data, DefaultShrink); eligible != 3 {
		t.Errorf("first call: %d re-encoded", eligible)
	}
	if out, eligible, _ = ShrinkPDF(shared, data, Ladder[3]); eligible != 0 || !bytes.Equal(out, data) {
		t.Errorf("second call: %d re-encoded", eligible)
	}
}

// N5: deeply nested arrays keep only what the top-level array may hold.
func TestLexNestedArraysBounded(t *testing.T) {
	var c strings.Builder
	c.WriteString("BT /F1 10 Tf [(ok)")
	for c.Len() < maxContent-64<<10 {
		c.WriteString("[" + strings.Repeat("[]", 16000) + "]")
	}
	c.WriteString("] TJ ET")
	content := c.String()

	data := onePage(stream("", deflate([]byte(content)), true), "")
	var texts []string
	var err error
	peak, alloc, took := cost(func() { texts, err = PageTexts(context.Background(), data) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "nested arrays", peak, alloc, took, 32<<20, 2*time.Second)
	if len(texts) != 1 || strings.TrimSpace(texts[0]) != "ok" {
		t.Errorf("texts %q", texts)
	}

	cm := "1 beginbfrange <00> <01> [<0041> <0042>] " + content[len("BT /F1 10 Tf "):] + " endbfrange"
	var m map[string]string
	peak, alloc, took = cost(func() { m, _ = parseCMap([]byte(cm)) })
	within(t, "nested arrays in a CMap", peak, alloc, took, 32<<20, 2*time.Second)
	if m["\x00"] != "A" || m["\x01"] != "B" {
		t.Errorf("cmap %q", m)
	}
}

// N6: inline fonts of resources shared by every page, with a long /Differences object, are read
// once.
func TestPageTextsSharedInlineFonts(t *testing.T) {
	const pages, fonts = 500, 128
	names := strings.Repeat("/a ", 60000)
	var fd, draw strings.Builder
	for i := range fonts {
		fmt.Fprintf(&fd, " /F%d << /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding << /Differences 3 0 R >> >>", i)
		fmt.Fprintf(&draw, "BT /F%d 10 Tf (x\\000) Tj ET\n", i)
	}
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "[0 /eacute 200 " + names + "]",
		"<< /Font <<" + fd.String() + " >> >>", stream("", deflate([]byte(draw.String())), true)}
	var kids []string
	for range pages {
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources 4 0 R /Contents 5 0 R >>")
		kids = append(kids, fmt.Sprintf("%d 0 R", len(objs)))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pages)
	data := rawPDF(objs...)
	var texts []string
	var err error
	peak, alloc, took := cost(func() { texts, err = PageTexts(context.Background(), data) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "shared inline fonts", peak, alloc, took, 160<<20, 2*time.Second) // pdfcpu reading the file is most of it
	// The Differences still apply: code 0 is é.
	if len(texts) != pages || !strings.HasPrefix(texts[pages-1], "xé") {
		t.Errorf("last page %q", texts[pages-1][:min(len(texts[pages-1]), 20)])
	}
}

// The samples of a plain Flate image are read row by row, PNG predictors included, as pdfcpu
// read them.
func TestPlainSamples(t *testing.T) {
	const w, h = 97, 61
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(7, 7))
	for y := range h {
		for x := range w {
			o := src.PixOffset(x, y)
			// Smooth areas and noise, so the encoder picks every filter type.
			v := byte(x*3 + y)
			if x > w/2 {
				v = byte(r.Uint32())
			}
			src.Pix[o], src.Pix[o+1], src.Pix[o+2], src.Pix[o+3] = v, byte(y*4), v^byte(x), 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	// The IDAT data of an RGB PNG is a Flate stream with PNG predictors.
	p := buf.Bytes()[8:]
	var idat []byte
	for len(p) >= 12 {
		n := int(binary.BigEndian.Uint32(p))
		if string(p[4:8]) == "IDAT" {
			idat = append(idat, p[8:8+n]...)
		}
		p = p[12+n:]
	}
	raw := make([]byte, 0, w*h)
	for y := range h {
		for x := range w {
			raw = append(raw, byte(x*y))
		}
	}
	images := []string{
		stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /DecodeParms << /Predictor 15 /Colors 3 /Columns %d >>", w, h, w),
			idat, true),
		stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", w, h),
			deflate(raw), true),
		stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", w, h),
			raw, false),
	}
	pages, err := Pages(context.Background(), imagePages(images, [][]int{{0}, {1}, {2}}), PageOptions{Images: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 || len(pages[0].Images) != 1 || len(pages[1].Images) != 1 || len(pages[2].Images) != 1 {
		t.Fatalf("pages %+v", pages)
	}
	if got, ok := pages[0].Images[0].(*image.RGBA); !ok || !bytes.Equal(got.Pix, src.Pix) {
		t.Error("RGB samples with predictors differ")
	}
	for _, p := range pages[1:] {
		if got, ok := p.Images[0].(*image.Gray); !ok || !bytes.Equal(got.Pix, raw) {
			t.Errorf("page %d: gray samples differ", p.N)
		}
	}
}
