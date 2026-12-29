package pdfops

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"io"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Regression tests for hostile inputs: each is small on disk and was built to make a reader
// allocate or spin far beyond its size. They assert what a request may cost (bytes allocated,
// which bounds the peak heap, and wall time) and that the call fails cleanly or degrades.

// cost runs fn and reports its peak heap above the heap before it (sampled), the bytes it
// allocated in all (a bound on the work), and how long it took.
func cost(fn func()) (peak, alloc uint64, took time.Duration) {
	runtime.GC()
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(sample)
	base, allocBefore := sample[0].Value.Uint64(), sample[1].Value.Uint64()
	var top atomic.Uint64
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		t := time.NewTicker(100 * time.Microsecond)
		defer t.Stop()
		for {
			metrics.Read(s)
			if v := s[0].Value.Uint64(); v > top.Load() {
				top.Store(v)
			}
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	}()
	start := time.Now()
	fn()
	took = time.Since(start)
	close(done)
	<-stopped
	metrics.Read(sample)
	if v := sample[0].Value.Uint64(); v > top.Load() {
		top.Store(v)
	}
	if t := top.Load(); t > base {
		peak = t - base
	}
	return peak, sample[1].Value.Uint64() - allocBefore, took
}

// within checks a cost: the peak heap against maxPeak, everything allocated against four times
// that (the work done), and the time against maxTime. The race detector changes all three, so
// under it they are only logged.
func within(t *testing.T, what string, peak, alloc uint64, took time.Duration, maxPeak uint64, maxTime time.Duration) {
	t.Helper()
	t.Logf("%s: peak %d MB, %d MB allocated, %v", what, peak>>20, alloc>>20, took)
	if raceEnabled {
		return
	}
	if peak > maxPeak {
		t.Errorf("%s: peak heap %d MB, want at most %d MB", what, peak>>20, maxPeak>>20)
	}
	if alloc > 4*maxPeak {
		t.Errorf("%s allocated %d MB, want at most %d MB", what, alloc>>20, 4*maxPeak>>20)
	}
	if took > maxTime {
		t.Errorf("%s took %v, want at most %v", what, took, maxTime)
	}
}

func deflate(data []byte) []byte {
	var buf bytes.Buffer
	w, _ := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	_, _ = w.Write(data)
	_ = w.Close()
	return buf.Bytes()
}

// zeros is a zlib stream of n zero bytes, made without compressing them: one deflate block of
// a MiB of zeros (it starts with literals, so it stands on its own) repeated, the rest, an empty
// final block and the checksum (the Adler-32 of zeros is 1 and n).
func zeros(n int) []byte {
	block := func(k int) []byte {
		var buf bytes.Buffer
		w, _ := flate.NewWriter(&buf, flate.BestCompression)
		_, _ = w.Write(make([]byte, k))
		_ = w.Flush()
		return buf.Bytes()
	}
	out := []byte{0x78, 0xda}
	if n >= 1<<20 {
		mib := block(1 << 20)
		for range n >> 20 {
			out = append(out, mib...)
		}
	}
	if r := n & (1<<20 - 1); r > 0 {
		out = append(out, block(r)...)
	}
	out = append(out, 0x01, 0x00, 0x00, 0xff, 0xff)
	return binary.BigEndian.AppendUint32(out, uint32(n%65521)<<16|1)
}

// stream renders a stream object with the given dictionary entries.
func stream(dict string, raw []byte, flate bool) string {
	if flate {
		dict += " /Filter /FlateDecode"
	}
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(raw), raw)
}

// rawPDF writes objects 1..n (1 must be the catalog) with a correct xref table.
func rawPDF(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

// onePage is a PDF of one page with the given content stream (object 4) and resources.
func onePage(content string, res string, more ...string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << %s >> /Contents 4 0 R >>", res),
		content,
	}
	return rawPDF(append(objs, more...)...)
}

// pngFile writes a PNG of the given IHDR with idat as its (already deflated) image data.
func pngFile(w, h int, depth, colorType byte, idat []byte) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(typ)
		b.Write(data)
		crc := crc32.NewIEEE()
		crc.Write([]byte(typ))
		crc.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc.Sum32())
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = depth, colorType
	chunk("IHDR", ihdr)
	chunk("IDAT", idat)
	chunk("IEND", nil)
	return b.Bytes()
}

// pngZeros is a decodable PNG of zero rows (filter byte 0 and zero samples).
func pngZeros(w, h int, depth, colorType byte, bytesPerPixel int) []byte {
	return pngFile(w, h, depth, colorType, zeros(h*(1+w*bytesPerPixel)))
}

// D1: a content stream of operands without an operator.
func TestPageTextOperandsBounded(t *testing.T) {
	content := strings.Repeat("0 ", maxContent/2)
	data := onePage(stream("", deflate([]byte(content)), true), "")
	var err error
	peak, alloc, took := cost(func() { _, err = PageTexts(context.Background(), data) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "operand stream", peak, alloc, took, 64<<20, 2*time.Second)
}

// D2: a bfchar destination of a megabyte, shown by every code of a long string.
func TestPageTextCMapDestinationBounded(t *testing.T) {
	var cm strings.Builder
	cm.WriteString("1 begincodespacerange <00> <ff> endcodespacerange\n1 beginbfchar <01> <")
	cm.WriteString(strings.Repeat("0041", 1<<16))
	cm.WriteString("> endbfchar\n2 beginbfrange <02> <02> [<")
	cm.WriteString(strings.Repeat("0042", 1<<16))
	cm.WriteString(">] <03> <03> <0043> endbfrange\n")
	tu := stream("", deflate([]byte(cm.String())), true)
	codes := strings.Repeat("\x01\x02", 2000) + "\x03"
	content := stream("", deflate([]byte("BT /F1 10 Tf ("+codes+") Tj ET")), true)
	data := onePage(content, "/Font << /F1 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>", tu)
	var texts []string
	var err error
	peak, alloc, took := cost(func() { texts, err = PageTexts(context.Background(), data) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "cmap destination", peak, alloc, took, 32<<20, 2*time.Second)
	if len(texts) != 1 || len(texts[0]) > maxPageText+4 {
		t.Errorf("page text of %d bytes", len(texts[0]))
	}
	if !strings.Contains(texts[0], "C") {
		t.Errorf("the ordinary entry is lost: %q", texts[0][:min(len(texts[0]), 40)])
	}

	// The shown text of one string stops at maxPageText too.
	f := &font{width: 1, cmap: map[string]string{"\x01": strings.Repeat("x", 60)}}
	s := pageText([]byte("("+strings.Repeat("\x01", 1<<16)+") Tj"), map[string]*font{"F1": f})
	if len(s) > maxPageText {
		t.Errorf("page text of %d bytes", len(s))
	}
}

// D3: a ToUnicode stream that inflates past the content bound, used by inline fonts on many
// pages.
func TestPageTextFailingCMapCharged(t *testing.T) {
	const pages = 40
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
	var kids []string
	// Object 3: the ToUnicode bomb; 4: the shared content.
	objs = append(objs, stream("", zeros(maxContent+1<<20), true),
		stream("", deflate([]byte("BT /F1 10 Tf (a) Tj ET")), true))
	var fonts strings.Builder
	for i := range 16 {
		fmt.Fprintf(&fonts, " /F%d << /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 3 0 R >>", i+1)
	}
	for range pages {
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font <<%s >> >> /Contents 4 0 R >>", fonts.String()))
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
	within(t, "failing cmap", peak, alloc, took, 64<<20, 2*time.Second)
	if len(texts) != pages || strings.TrimSpace(texts[0]) != "a" || strings.TrimSpace(texts[pages-1]) != "a" {
		t.Errorf("texts %q", texts[:min(len(texts), 2)])
	}
}

// Many pages sharing one large content stream: it is decoded once.
func TestPageTextsSharedContent(t *testing.T) {
	const pages = MaxPages/2 + 1
	body := "BT /F1 10 Tf (Entgeltabrechnung) Tj ET\n" + strings.Repeat("0 0 m\n", (1<<20)/6)
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", stream("", deflate([]byte(body)), true)}
	var kids []string
	for range pages {
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << >> /Contents 3 0 R >>")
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
	within(t, "shared content", peak, alloc, took, 64<<20, 2*time.Second)
	if len(texts) != pages || !strings.HasPrefix(texts[pages-1], "Entgeltabrechnung") {
		t.Errorf("last page %q", texts[pages-1][:min(len(texts[pages-1]), 40)])
	}

	// Resource pruning, which parses each page's content, is skipped for such a document.
	peak, alloc, took = cost(func() { _, err = Select(context.Background(), data, []int{1, pages}) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "select shared content", peak, alloc, took, 64<<20, 2*time.Second)
	if _, err := Merge(context.Background(), data, data); !errors.Is(err, ErrTooLarge) {
		t.Errorf("merge of %d pages: %v", 2*pages, err)
	}

	// Distinct content streams are bounded by the document's decoded-content budget.
	objs = []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
	kids = nil
	big := stream("", zeros(maxContent-1), true)
	for range pages {
		objs = append(objs, big)
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << >> /Contents %d 0 R >>", len(objs)))
		kids = append(kids, fmt.Sprintf("%d 0 R", len(objs)))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pages)
	data = rawPDF(objs...)
	peak, alloc, took = cost(func() { _, err = PageTexts(context.Background(), data) })
	if err != nil && !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	within(t, "distinct content", peak, alloc, took, 160<<20, 3*time.Second)
}

// D4: a content stream that inflates to 100 MiB is refused by every reader, not decoded whole.
func TestContentBombBounded(t *testing.T) {
	data := onePage(stream("", zeros(100<<20), true), "")
	ctx := context.Background()
	for name, fn := range map[string]func() error{
		"Inspect":   func() error { _, err := Inspect(ctx, data); return err },
		"PageTexts": func() error { _, err := PageTexts(ctx, data); return err },
		"Pages":     func() error { _, err := Pages(ctx, data, PageOptions{Content: true}); return err },
		"Select":    func() error { _, err := Select(ctx, data, []int{1}); return err },
		"Collect":   func() error { _, err := Collect(ctx, data, []int{1, 1}); return err },
		"ShrinkPDF": func() error { _, _, err := ShrinkPDF(ctx, data, DefaultShrink); return err },
	} {
		var err error
		peak, alloc, took := cost(func() { err = fn() })
		t.Logf("%s: %v", name, err)
		within(t, name, peak, alloc, took, 192<<20, 2*time.Second)
	}
}

// D4: an image XObject above the pixel bound is not extracted for re-encoding.
func TestShrinkPDFImagePixelsBounded(t *testing.T) {
	const side = 7000 // 49 MP of gray
	img := stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", side, side),
		zeros(side*side), true)
	data := onePage(stream("", []byte("q 595 0 0 842 0 0 cm /Im1 Do Q"), false), "/XObject << /Im1 5 0 R >>", img)
	var err error
	var out []byte
	peak, alloc, took := cost(func() { out, _, err = ShrinkPDF(context.Background(), data, DefaultShrink) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "ShrinkPDF image", peak, alloc, took, 64<<20, 2*time.Second)
	if !bytes.Equal(out, data) {
		t.Error("the image was re-encoded")
	}
	// Still on the page, undecoded: the page is not blank.
	pages, err := Pages(context.Background(), data, PageOptions{Ink: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || pages[0].ImageCount == 0 || Blank(pages[0]) {
		t.Errorf("page %+v", pages)
	}

	// A 300-dpi A4 scan in RGB, Flate (26 MB decoded), is re-encoded as before.
	const w, h = 2480, 3508
	raw := make([]byte, w*h*3)
	for i := range 1 << 19 {
		raw[i] = byte(i*7919>>3) ^ byte(i>>11)
	}
	img = stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8", w, h),
		deflate(raw), true)
	raw = nil
	data = onePage(stream("", []byte("q 595 0 0 842 0 0 cm /Im1 Do Q"), false), "/XObject << /Im1 5 0 R >>", img)
	var eligible int
	peak, alloc, took = cost(func() { out, eligible, err = ShrinkPDF(context.Background(), data, DefaultShrink) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "ShrinkPDF A4 scan", peak, alloc, took, 192<<20, 2*time.Second)
	if eligible != 1 || len(out) >= len(data) {
		t.Errorf("A4 scan: eligible %d, %d -> %d bytes", eligible, len(data), len(out))
	}
}

// D4: a PNG whose decoded pixels exceed the budget is refused before pdfcpu decodes it; a JPEG
// photo is embedded as it is, whatever its size.
func TestImageToPDFBounded(t *testing.T) {
	big := pngZeros(6000, 6000, 8, 6, 4) // 36 MP RGBA, 144 MB decoded
	var err error
	peak, alloc, took := cost(func() { _, err = ImageToPDF(context.Background(), big) })
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("err %v", err)
	}
	within(t, "ImageToPDF png", peak, alloc, took, 16<<20, 2*time.Second)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 64, 64)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ImageToPDF(context.Background(), buf.Bytes()); err != nil {
		t.Errorf("small jpeg: %v", err)
	}
	// A 48-MP phone photo (here its header: a JPEG is embedded without decoding).
	jp := buf.Bytes()
	i := bytes.Index(jp, []byte{0xff, 0xc0})
	binary.BigEndian.PutUint16(jp[i+5:], 6048)
	binary.BigEndian.PutUint16(jp[i+7:], 8064)
	if _, err := ImageToPDF(context.Background(), jp); err != nil {
		t.Errorf("48-MP jpeg: %v", err)
	}
	small := pngZeros(2480, 3508, 8, 2, 3) // a 300-dpi A4 RGB scan
	if _, err := ImageToPDF(context.Background(), small); err != nil {
		t.Errorf("A4 png: %v", err)
	}
}

// D5: images are budgeted by the bytes their decoder holds, not by pixels alone.
func TestDecodeImageByteBudget(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		kind string
	}{
		{"16-bit RGBA PNG", pngZeros(2000, 2000, 16, 6, 8), "png"},
		{"8-bit RGBA PNG at the pixel bound", pngZeros(6500, 6500, 8, 6, 4), "png"},
		{"progressive 4:4:4 JPEG", progressiveJPEG(t, 2400, 2400), "jpg"},
	}
	for _, c := range cases {
		var img image.Image
		peak, alloc, took := cost(func() { img = decodeImage(bytes.NewReader(c.data), c.kind, shrinkBudget) })
		if img != nil {
			t.Errorf("%s decoded", c.name)
		}
		within(t, c.name, peak, alloc, took, 16<<20, 2*time.Second)
	}
	// An A4 scan at 300 dpi still decodes.
	if img := decodeImage(bytes.NewReader(pngZeros(2480, 3508, 8, 2, 3)), "png", shrinkBudget); img == nil {
		t.Error("A4 RGB scan refused")
	}
	// Budget estimate of a progressive JPEG.
	jp := progressiveJPEG(t, 64, 64)
	cfg, _ := jpeg.DecodeConfig(bytes.NewReader(jp))
	if est := imageBytes(jp, "jpg", cfg); est < 64*64*12 {
		t.Errorf("progressive estimate %d", est)
	}
}

// D6: a very wide image neither decodes nor makes downscale allocate by its width.
func TestDownscaleWideImage(t *testing.T) {
	if img := decodeImage(bytes.NewReader(pngZeros(100_000, 1, 8, 0, 1)), "png", shrinkBudget); img != nil {
		t.Error("a 100000 px wide image decoded")
	}
	src := image.NewGray(image.Rect(0, 0, 4_000_000, 1))
	peak, alloc, took := cost(func() { downscale(src, true, 1, 1) })
	within(t, "downscale", peak, alloc, took, 1<<20, 2*time.Second)
}

// progressiveJPEG is a baseline JPEG of w x h relabelled as progressive 4:4:4: its header asks
// the decoder for what a real one would (the scan data need not make sense).
func progressiveJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), &jpeg.Options{Quality: 50}); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	i := bytes.Index(b, []byte{0xff, 0xc0})
	if i < 0 {
		t.Fatal("no SOF0")
	}
	b[i+1] = 0xc2
	// Components start after length(2), precision(1), height(2), width(2), count(1).
	for c := range int(b[i+9]) {
		b[i+10+c*3+1] = 0x11
	}
	return b
}

func TestZeros(t *testing.T) {
	for _, n := range []int{0, 5, 1 << 20, 3<<20 + 17} {
		r, err := zlib.NewReader(bytes.NewReader(zeros(n)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || len(got) != n || bytes.ContainsFunc(got, func(r rune) bool { return r != 0 }) {
			t.Fatalf("zeros(%d): %d bytes, %v", n, len(got), err)
		}
	}
}
