//go:build linux

package parsebox

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
)

// pngBomb is a gray PNG of side×side zero pixels: a few hundred kilobytes that decode to side²
// bytes.
func pngBomb(t *testing.T, side int) []byte {
	t.Helper()
	var idat bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&idat, zlib.BestSpeed)
	row := make([]byte, side+1) // filter byte + pixels
	for range side {
		if _, err := zw.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	_ = zw.Close()
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		start := b.Len()
		b.WriteString(typ)
		b.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()[start:]))
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(side))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(side))
	ihdr[8], ihdr[9] = 8, 0 // 8-bit gray
	chunk("IHDR", ihdr)
	chunk("IDAT", idat.Bytes())
	chunk("IEND", nil)
	return b.Bytes()
}

// TestWorkerFootprint measures a worker's memory at start and over real ops at the default limits:
// the Go runtime starts well under RLIMIT_DATA, and a legitimate 300-dpi colour scan fits.
// PARSEBOX_TEST_EXECUTABLE runs the real ops on another worker binary (the production build of
// server) instead of this test binary.
func TestWorkerFootprint(t *testing.T) {
	if raceBuild {
		t.Skip("a measurement; the race detector's runtime is another")
	}
	exe := os.Getenv("PARSEBOX_TEST_EXECUTABLE")
	w := testRunner(t, Options{Executable: exe})
	stats := statsOf(w)
	status := testRunner(t, Options{})
	resp, _, err := status.call(context.Background(), &request{Op: "test.status"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("test worker at start under the limits: %s", strings.Join(resp.Texts, ", "))
	for _, l := range resp.Texts {
		if f := strings.Fields(l); f[0] == "VmData:" {
			var kb int64
			for _, c := range f[1] {
				kb = kb*10 + int64(c-'0')
			}
			if kb<<10 > DefaultDataBytes/4 {
				t.Errorf("VmData %d kB at start", kb)
			}
		}
	}

	// Three A4 pages scanned at 300 dpi in colour: decoded, inked, shrunk through the ladder.
	var pages [][]byte
	for i := range 3 {
		pdf, err := pdfops.ImageToPDF(context.Background(), pdftest.JPEG(t, pdftest.Photo(uint64(i), 2480, 3508)))
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, pdf)
	}
	scan, err := w.Merge(context.Background(), pages...)
	if err != nil {
		t.Fatal(err)
	}
	ctx := pdfops.WithDecodeBudget(context.Background(), pdfops.RequestDecodedImages)
	if ps, err := w.Pages(ctx, scan, PageOptions{Ink: true}); err != nil || len(ps) != 3 || len(ps[0].Inks) != 1 {
		t.Fatalf("pages: %v %+v", err, ps)
	}
	if _, _, err := w.ShrinkPDFSteps(ctx, scan, pdfops.Ladder, 1); err != nil {
		t.Fatal(err)
	}
	var durs []time.Duration
	small := pdftest.Scan(t, pdftest.Letter(1, 4))
	for range 20 {
		if _, err := w.Inspect(context.Background(), small); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range *stats {
		if s.Op == "inspect" {
			durs = append(durs, s.Duration)
			continue
		}
		t.Logf("[%s] %s of %d bytes: %v, worker's peak RSS %d MiB", cmp.Or(exe, "test binary"), s.Op, s.Input, s.Duration.Round(time.Millisecond), s.MaxRSS>>20)
		// The worker's own VmHWM: not the parent's memory (a fork's rusage would include it).
		if s.MaxRSS <= 0 || s.MaxRSS > DefaultDataBytes {
			t.Errorf("%s: max RSS %d MiB", s.Op, s.MaxRSS>>20)
		}
	}
	slices.Sort(durs)
	t.Logf("inspect of a one-page scan in a worker: median %v (process start, exec and exit included)", durs[len(durs)/2])
}

// TestWorkerLimitsStopDecompressionBomb: with the decoder's own pre-checks switched off, a PNG of
// a few hundred kilobytes that decodes to 900 MB kills only its worker.
func TestWorkerLimitsStopDecompressionBomb(t *testing.T) {
	if raceBuild {
		t.Skip("no RLIMIT_DATA under the race detector")
	}
	bomb := pngBomb(t, 30_000)
	// The pre-check refuses it in production: the hook below is what turns it off.
	if pdfops.DecodeImage(bomb, 40_000_000, 160<<20) != nil {
		t.Fatal("the pre-check let the bomb through")
	}
	logger, logs := logBuffer()
	w := testRunner(t, Options{Logger: logger})
	stats := statsOf(w)
	_, _, err := w.call(context.Background(), &request{Op: "test.decode-unbounded"}, [][]byte{bomb})
	if !errors.Is(err, pdfops.ErrTooLarge) {
		t.Fatalf("bomb of %d bytes: %v", len(bomb), err)
	}
	s := (*stats)[0]
	t.Logf("bomb of %d bytes (900 MB decoded): %s after %v; log: %s", len(bomb), s.Exit,
		s.Duration.Round(time.Millisecond), strings.TrimSpace(logs.String()))
	if !strings.Contains(s.Exit, "exit status 2") || s.reason != "exit" || strings.Contains(logs.String(), "rss") {
		t.Fatalf("stats %+v", s)
	}
	// The same bomb under a limit that lets it through decodes (the hook works).
	if testing.Short() {
		return
	}
	big := testRunner(t, Options{DataBytes: 2 << 30, SoftMemory: 1900 << 20})
	resp, _, err := big.call(context.Background(), &request{Op: "test.decode-unbounded"}, [][]byte{bomb})
	if err != nil || !resp.OK {
		t.Fatalf("under 2 GiB: %v", err)
	}
}

// TestWorkerCPULimit: a worker spinning past RLIMIT_CPU is killed by the kernel.
func TestWorkerCPULimit(t *testing.T) {
	w := testRunner(t, Options{CPUSeconds: 1, Timeout: time.Minute})
	stats := statsOf(w)
	start := time.Now()
	_, _, err := w.call(context.Background(), &request{Op: "test.spin"}, nil)
	if !errors.Is(err, pdfops.ErrTooLarge) || time.Since(start) > 10*time.Second {
		t.Fatalf("spin: %v after %v", err, time.Since(start))
	}
	s := (*stats)[0]
	t.Logf("spinning worker: %s after %v", s.Exit, s.Duration.Round(time.Millisecond))
	if !strings.Contains(s.Exit, "signal: killed") || s.reason != "killed" {
		t.Fatalf("stats %+v", s)
	}
}

// TestWorkerPeakIsItsOwn: a worker's reported peak is its own memory, not the parent's at the fork
// (a child's ru_maxrss on Linux starts at the parent's resident memory).
func TestWorkerPeakIsItsOwn(t *testing.T) {
	ballast := make([]byte, 300<<20)
	for i := 0; i < len(ballast); i += 4096 {
		ballast[i] = 1
	}
	w := testRunner(t, Options{})
	stats := statsOf(w)
	if _, _, err := w.call(context.Background(), &request{Op: "test.sleep", MIME: "0s"}, nil); err != nil {
		t.Fatal(err)
	}
	s := (*stats)[0]
	t.Logf("idle worker beside a parent of 300 MiB: peak %d MiB", s.MaxRSS>>20)
	if s.MaxRSS <= 0 || s.MaxRSS > 100<<20 {
		t.Fatalf("peak %d MiB", s.MaxRSS>>20)
	}
	runtime.KeepAlive(ballast)
}

// packedBomb is a PDF of one page whose /Annots name one object packed in an object stream: an
// array of tokens "[]" (30 MB decoded from a file of about 200 KB). pdfcpu parses a packed
// object without a bound when validation reaches it: 1.2 GB of heap.
func packedBomb(t *testing.T, tokens int) []byte {
	t.Helper()
	body := "[" + strings.Repeat("[]", tokens) + "]"
	prolog := "7 0\n"
	var packed bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&packed, 5)
	_, _ = zw.Write([]byte(prolog + body))
	_ = zw.Close()
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offs := map[int]int{}
	obj := func(n int, s string) {
		offs[n] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", n, s)
	}
	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Annots 5 0 R >>")
	obj(4, "<< /Length 5 >>\nstream\nBT ET\nendstream")
	obj(5, "[7 0 R]")
	obj(6, fmt.Sprintf("<< /Type /ObjStm /N 1 /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream",
		len(prolog), packed.Len(), packed.Bytes()))
	offs[8] = out.Len()
	var rows []byte
	for n := range 9 {
		switch {
		case n == 0:
			rows = append(rows, 0, 0, 0, 0, 0, 0xff, 0xff)
		case n == 7:
			rows = append(rows, 2, 0, 0, 0, 6, 0, 0)
		default:
			rows = append(rows, 1)
			rows = binary.BigEndian.AppendUint32(rows, uint32(offs[n]))
			rows = append(rows, 0, 0)
		}
	}
	fmt.Fprintf(&out, "8 0 obj\n<< /Type /XRef /Size 9 /W [1 4 2] /Root 1 0 R /Length %d >>\nstream\n%s\nendstream\nendobj\n",
		len(rows), rows)
	fmt.Fprintf(&out, "startxref\n%d\n%%%%EOF\n", offs[8])
	return out.Bytes()
}

// TestWorkerLimitsStopPDFBomb: with pdfops' pre-checks switched off (pdfcpu as the share module
// called it), a PDF of 200 KB that takes pdfcpu 1.2 GB to stamp kills only its worker. pdfops
// refuses the same file at once.
func TestWorkerLimitsStopPDFBomb(t *testing.T) {
	if raceBuild {
		t.Skip("no RLIMIT_DATA under the race detector")
	}
	bomb := packedBomb(t, 15<<20)
	if len(bomb) > 256<<10 {
		t.Fatalf("bomb of %d bytes", len(bomb))
	}
	if _, err := pdfops.Stamp(context.Background(), bomb, "Nur für X", testStampDesc); !errors.Is(err, pdfops.ErrTooLarge) {
		t.Fatalf("the pre-checks let the bomb through: %v", err)
	}
	w := testRunner(t, Options{})
	stats := statsOf(w)
	_, _, err := w.call(context.Background(), &request{Op: "test.pdf-unbounded"}, [][]byte{bomb})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("bomb of %d bytes: %v", len(bomb), err)
	}
	s := (*stats)[0]
	t.Logf("pdf bomb of %d bytes: %s after %v", len(bomb), s.Exit, s.Duration.Round(time.Millisecond))
	if s.reason != "exit" && s.reason != "killed" {
		t.Fatalf("stats %+v", s)
	}
	// The same file under a limit that lets it through is read (the hook does run pdfcpu bare).
	// It takes about 1.3 GiB: skipped with -short (and in a container of 1.5 GiB it OOMs).
	if testing.Short() {
		return
	}
	big := testRunner(t, Options{DataBytes: 3 << 30, SoftMemory: 2800 << 20})
	bigStats := statsOf(big)
	if _, _, err := big.call(context.Background(), &request{Op: "test.pdf-unbounded"}, [][]byte{bomb}); err != nil {
		t.Fatalf("under 3 GiB: %v", err)
	}
	t.Logf("under 3 GiB the worker's peak was %d MiB", (*bigStats)[0].MaxRSS>>20)
	if (*bigStats)[0].MaxRSS < DefaultDataBytes {
		t.Fatalf("the bomb took only %d MiB", (*bigStats)[0].MaxRSS>>20)
	}
}
