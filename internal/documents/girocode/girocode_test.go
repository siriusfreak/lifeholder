package girocode

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/gif"
	"image/png"
	"os"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents/girocode/qr"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/imgtest"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    string // fmt of the fields that matter
		err     error
	}{
		{"v1 with BIC", "BCD\n001\n1\nSCT\nBELADEBEXXX\nZahnarztpraxis Dr. Müller\nDE89370400440532013000\nEUR86.40\n\n\nRechnung 2026-117 Kunde 4711",
			"BELADEBEXXX|Zahnarztpraxis Dr. Müller|DE89370400440532013000|86.4||Rechnung 2026-117 Kunde 4711", nil},
		{"v2 structured, CRLF, no BIC", "BCD\r\n002\r\n1\r\nSCT\r\n\r\nStadtwerke Musterstadt GmbH\r\nDE02 1203 0000 0000 2020 51\r\nEUR123.45\r\nGDDS\r\nRF18539007547034\r\n\r\nDanke",
			"|Stadtwerke Musterstadt GmbH|DE02120300000000202051|123.45|RF18539007547034|", nil},
		{"v2 Latin-1", "BCD\n002\n2\nSCT\n\nHandwerk B\xe4cker & S\xf6hne\nDE02100100100006820101\nEUR1500\n\n\nAuftrag 88-231 K\xfcche",
			"|Handwerk Bäcker & Söhne|DE02100100100006820101|1500||Auftrag 88-231 Küche", nil},
		{"no amount, trailing lines omitted", "BCD\n002\n1\nSCT\n\nVerein e.V.\nDE89370400440532013000",
			"|Verein e.V.|DE89370400440532013000|||", nil},
		{"bad IBAN checksum", "BCD\n002\n1\nSCT\n\nFalsch GmbH\nDE89370400440532013001\nEUR10.00", "", ErrInvalid},
		{"German IBAN of wrong length", "BCD\n002\n1\nSCT\n\nX\nDE8937040044053201300\nEUR10.00", "", ErrInvalid},
		{"v1 without BIC", "BCD\n001\n1\nSCT\n\nX\nDE89370400440532013000\nEUR10.00", "", ErrInvalid},
		{"both references", "BCD\n002\n1\nSCT\n\nX\nDE89370400440532013000\nEUR10.00\n\nRF18539007547034\nText", "", ErrInvalid},
		{"amount with three decimals", "BCD\n002\n1\nSCT\n\nX\nDE89370400440532013000\nEUR10.001", "", ErrInvalid},
		{"amount in USD", "BCD\n002\n1\nSCT\n\nX\nDE89370400440532013000\nUSD10", "", ErrInvalid},
		{"unknown version", "BCD\n003\n1\nSCT\n\nX\nDE89370400440532013000", "", ErrInvalid},
		{"a URL", "https://example.org", "", ErrNotEPC},
		{"Swiss QR bill", "SPC\n0200\n1\nCH4431999123000889012", "", ErrNotEPC},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Parse([]byte(tc.payload))
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if err != nil {
				return
			}
			amount := ""
			if p.Amount != nil {
				amount = p.Amount.String()
			}
			got := strings.Join([]string{p.BIC, p.Name, p.IBAN, amount, p.Reference, p.Text}, "|")
			if got != tc.want {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestRefs(t *testing.T) {
	p := Payment{Text: "Rechnung 2026-117, Kunde: 4711; Danke"}
	if got := fmt.Sprint(p.Refs()); got != "[2026-117 4711]" {
		t.Fatalf("refs = %s", got)
	}
	p = Payment{Reference: "RF18539007547034", Text: ""}
	if got := fmt.Sprint(p.Refs()); got != "[RF18539007547034]" || !ValidCreditorReference(p.Reference) {
		t.Fatalf("refs = %s", got)
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFindInPhotos(t *testing.T) {
	ctx := context.Background()
	// Fixtures from an independent encoder (node-qrcode 1.5.4), EPC v1 and v2.
	f, err := Find(ctx, "image/png", readFixture(t, "epc_v1_utf8.png"))
	if err != nil || f == nil || f.IBAN != "DE89370400440532013000" || f.Amount.String() != "86.4" || f.Version != "001" {
		t.Fatalf("v1: %+v, %v", f, err)
	}
	f, err = Find(ctx, "image/png", readFixture(t, "epc_v2_structured.png"))
	if err != nil || f == nil || f.Reference != "RF18539007547034" || f.Name != "Stadtwerke Musterstadt GmbH" || f.Source != SourcePhoto {
		t.Fatalf("v2: %+v, %v", f, err)
	}
	f, err = Find(ctx, "image/png", readFixture(t, "epc_v2_latin1.png"))
	if err != nil || f == nil || f.Name != "Handwerk Bäcker & Söhne" {
		t.Fatalf("latin1: %+v, %v", f, err)
	}
	// An invalid IBAN checksum is refused, not half-trusted.
	if f, err = Find(ctx, "image/png", readFixture(t, "epc_bad_iban.png")); !errors.Is(err, ErrInvalid) || f != nil {
		t.Fatalf("bad iban: %+v, %v", f, err)
	}
	// Another QR code is no GiroCode.
	if f, err = Find(ctx, "image/png", readFixture(t, "url_level_h.png")); err != nil || f != nil {
		t.Fatalf("url: %+v, %v", f, err)
	}
}

const invoice = "BCD\n002\n1\nSCT\n\nElektro Schmidt GmbH\nDE89370400440532013000\nEUR412.37\n\n\nRE-2026-0815 Kd 30017"

func TestFindInScannedPDF(t *testing.T) {
	ctx := context.Background()
	code, err := qr.Encode([]byte(invoice), qr.LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	page1 := pdftest.WithImage(pdftest.Letter(1, 20), code.Image(3, 4), 300, 520)
	pdf := pdftest.Scan(t, page1, pdftest.Blank(2))
	f, err := Find(ctx, "application/pdf", pdf)
	if err != nil || f == nil {
		t.Fatalf("scan: %v", err)
	}
	if f.Amount.String() != "412.37" || f.Page != 1 || f.Source != SourceImage || fmt.Sprint(f.Refs()) != "[RE-2026-0815 30017]" {
		t.Fatalf("scan: %+v", f)
	}
	// Without a code.
	if f, err := Find(ctx, "application/pdf", pdftest.Scan(t, pdftest.Letter(3, 10))); err != nil || f != nil {
		t.Fatalf("letter: %+v, %v", f, err)
	}
}

func TestFindEmbeddedTinyPNG(t *testing.T) {
	// A generated invoice embeds the code at one pixel per module.
	png, err := PNG([]byte(invoice), 1)
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := pdfops.ImageToPDF(context.Background(), png)
	if err != nil {
		t.Fatal(err)
	}
	f, err := Find(context.Background(), "application/pdf", pdf)
	if err != nil || f == nil || f.Name != "Elektro Schmidt GmbH" {
		t.Fatalf("%+v, %v", f, err)
	}
}

func TestFindVectorQR(t *testing.T) {
	code, err := qr.Encode([]byte(invoice), qr.LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	var c strings.Builder
	c.WriteString("BT /F1 10 Tf 50 800 Td (Rechnung RE-2026-0815) Tj ET\n0.9 g 0 0 595 30 re f\n")
	c.WriteString("q 1 0 0 1 400 80 cm 0 0 0 rg\n")
	const mod = 2.2
	for y := range code.Size() {
		for x := range code.Size() {
			if code.Dark(x, y) {
				fmt.Fprintf(&c, "%.2f %.2f %.2f %.2f re f\n", float64(x)*mod, float64(code.Size()-1-y)*mod, mod, mod)
			}
		}
	}
	c.WriteString("Q\n")
	pdf := rawPDF(c.String())
	f, err := Find(context.Background(), "application/pdf", pdf)
	if err != nil || f == nil || f.Source != SourceVector || f.IBAN != "DE89370400440532013000" {
		t.Fatalf("%+v, %v", f, err)
	}
}

// rawPDF writes a one-page PDF around a content stream.
func rawPDF(content string) []byte {
	var b bytes.Buffer
	var offs []int
	obj := func(s string) {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(offs), s)
	}
	b.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content)+1, content))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, xref)
	return b.Bytes()
}

func TestPrepareKeepsLargeImages(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 400, 400))
	if prepare(img) != image.Image(img) {
		t.Fatal("large image was copied")
	}
}

// hugePNG is a valid, small PNG (a few dozen KB) declaring a w×h one-bit canvas of zeros.
func hugePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(data)))
		out.Write(n[:])
		c := crc32.NewIEEE()
		c.Write([]byte(typ))
		c.Write(data)
		out.WriteString(typ)
		out.Write(data)
		binary.BigEndian.PutUint32(n[:], c.Sum32())
		out.Write(n[:])
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = 1, 0 // bit depth 1, greyscale
	chunk("IHDR", ihdr)
	var z bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
	row := make([]byte, 1+(w+7)/8)
	for range h {
		_, _ = zw.Write(row)
	}
	_ = zw.Close()
	chunk("IDAT", z.Bytes())
	chunk("IEND", nil)
	return out.Bytes()
}

// A photo whose header declares a huge canvas is left alone before it is decoded: a small upload or
// mail attachment must not make the worker allocate gigabytes.
func TestFindRefusesDecompressionBomb(t *testing.T) {
	data := hugePNG(t, 20000, 20000)
	if len(data) > 1<<20 {
		t.Fatalf("fixture is %d bytes", len(data))
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f, err := Find(context.Background(), "image/png", data)
	runtime.ReadMemStats(&after)
	if err != nil || f != nil {
		t.Fatalf("bomb: %+v, %v", f, err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 64<<20 {
		t.Fatalf("decoding the bomb allocated %d MB", grew>>20)
	}
}

// peakHeap runs fn and reports the peak of the live heap above the heap before it, sampled.
func peakHeap(fn func()) (peak uint64, took time.Duration) {
	runtime.GC()
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	base := s[0].Value.Uint64()
	var top atomic.Uint64
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		tick := time.NewTicker(100 * time.Microsecond)
		defer tick.Stop()
		for {
			metrics.Read(s)
			if v := s[0].Value.Uint64(); v > top.Load() {
				top.Store(v)
			}
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	}()
	start := time.Now()
	fn()
	took = time.Since(start)
	close(done)
	<-stopped
	if t := top.Load(); t > base {
		peak = t - base
	}
	return peak, took
}

// checkCost fails when a cost is above its bounds (only logged under the race detector, which
// changes both).
func checkCost(t *testing.T, what string, peak uint64, took time.Duration, maxPeak uint64, maxTime time.Duration) {
	t.Helper()
	t.Logf("%s: peak %d MB, %v", what, peak>>20, took)
	if raceEnabled {
		return
	}
	if peak > maxPeak || took > maxTime {
		t.Errorf("%s: peak %d MB in %v, want at most %d MB in %v", what, peak>>20, took, maxPeak>>20, maxTime)
	}
}

// P3a: a thin strip is not upscaled as if it were a QR code (its output grows with the long side
// squared); a small square one still is.
func TestPrepareStripBounded(t *testing.T) {
	strip := hugePNG(t, 21, 3000)
	var f *Found
	var err error
	peak, took := peakHeap(func() { f, err = Find(context.Background(), "image/png", strip) })
	if f != nil || err != nil {
		t.Fatalf("strip: %+v, %v", f, err)
	}
	checkCost(t, "strip", peak, took, 32<<20, 500*time.Millisecond)
	if img := image.NewGray(image.Rect(0, 0, 21, 3000)); prepare(img) != image.Image(img) {
		t.Error("strip upscaled")
	}
	if got := prepare(image.NewGray(image.Rect(0, 0, 25, 25))).Bounds(); got.Dx() < 300 {
		t.Errorf("small square: %v", got)
	}
	// Within the aspect bound, the output is bounded too.
	if got := prepare(image.NewGray(image.Rect(0, 0, 299, 1196))).Bounds(); got.Dx()*got.Dy() > maxPreparePixels {
		t.Errorf("4:1 image: %v", got)
	}
}

// P3b and P1: a photo is decoded within a byte budget and a bound on its JPEG scans: a
// progressive 4:4:4 JPEG of 49 MP (700 MB of coefficients) and one of many scans are refused
// before they are decoded.
func TestFindPhotoDecodeBounded(t *testing.T) {
	for name, data := range map[string][]byte{
		"progressive 4:4:4 7000x7000": imgtest.ProgressiveJPEG(7000, 7000, 3, 0),
		"400 scans of 4096x4096":      imgtest.ProgressiveJPEG(4096, 4096, 1, 400),
	} {
		if len(data) > 1<<20 {
			t.Fatalf("%s: fixture of %d bytes", name, len(data))
		}
		var f *Found
		var err error
		peak, took := peakHeap(func() { f, err = Find(context.Background(), "image/jpeg", data) })
		if f != nil || err != nil {
			t.Errorf("%s: %+v, %v", name, f, err)
		}
		checkCost(t, name, peak, took, 32<<20, 300*time.Millisecond)
	}

	// An ordinary code as JPEG and as GIF is still read.
	payload := []byte("BCD\n002\n1\nSCT\n\nVerein e.V.\nDE89370400440532013000\nEUR10.00")
	jp, err := JPEG(payload, 6)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := Find(context.Background(), "image/jpeg", jp); err != nil || f == nil {
		t.Errorf("jpeg: %+v, %v", f, err)
	}
	pn, err := PNG(payload, 6)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(pn))
	if err != nil {
		t.Fatal(err)
	}
	var g bytes.Buffer
	if err := gif.Encode(&g, img, nil); err != nil {
		t.Fatal(err)
	}
	if f, err := Find(context.Background(), "image/gif", g.Bytes()); err != nil || f == nil {
		t.Errorf("gif: %+v, %v", f, err)
	}
}
