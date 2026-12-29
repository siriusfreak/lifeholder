package parsebox

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image/png"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/internal/documents/girocode/qr"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// TestGiroCodeKeepsExponent: a GiroCode's amount crosses as it was read (12.30, not 12.3).
func TestGiroCodeKeepsExponent(t *testing.T) {
	code, err := qr.Encode([]byte("BCD\n002\n1\nSCT\n\nElektro Schmidt GmbH\nDE89370400440532013000\nEUR12.30\n\n\nRE-1"), qr.LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, code.Image(4, 4)); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var local *Runner
	want, err := local.FindGiroCode(ctx, "image/png", img.Bytes())
	if err != nil || want == nil || want.Amount.Exponent() != -2 {
		t.Fatalf("in process: %+v %v", want, err)
	}
	got, err := testRunner(t, Options{}).FindGiroCode(ctx, "image/png", img.Bytes())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("worker %+v (%v), in process %+v", got, err, want)
	}
}

// TestResponseBounds: a worker cannot hand the parent back much more than it was given.
func TestResponseBounds(t *testing.T) {
	for _, c := range []struct {
		op     string
		input  int
		header int
		blobs  int64
	}{
		{"merge", 5 << 20, maxSmallHeader, 26 << 20},
		{"page-texts", 1 << 20, maxTextsHeader, 18 << 20},
		{"decrypt", pdfops.MaxBytes, maxSmallHeader, pdfops.MaxBytes},
	} {
		if h, b := responseBounds(c.op, [][]byte{make([]byte, c.input)}); h != c.header || b != c.blobs {
			t.Errorf("%s of %d: %d %d", c.op, c.input, h, b)
		}
	}
	// A smooth 6000x4000 PNG of 17,619,605 bytes made a PDF of 60,106,024 bytes in process: its
	// PDF is bounded by its pixels, a JPEG's by its size, another op's by its input.
	header := pngHeader(6000, 4000)
	big := append(header, make([]byte, 17_619_605-len(header))...)
	if _, b := responseBounds("image-to-pdf", [][]byte{big}); b < 60_106_024 || b > pdfops.MaxBytes {
		t.Errorf("24-MP png: %d", b)
	}
	if _, b := responseBounds("merge", [][]byte{big}); b != 2*int64(len(big))+responseSlack {
		t.Errorf("merge of a png: %d", b)
	}
	small := append(pngHeader(10, 10), make([]byte, 1000)...)
	if _, b := responseBounds("image-to-pdf", [][]byte{small}); b != 2*int64(len(small))+responseSlack {
		t.Errorf("small png: %d", b)
	}
	if _, b := responseBounds("image-to-pdf", [][]byte{[]byte("junk")}); b != 8+responseSlack {
		t.Errorf("junk: %d", b)
	}

	var mu sync.Mutex
	var reasons []string
	w := testRunner(t, Options{Stopped: func(op, reason string) {
		mu.Lock()
		reasons = append(reasons, op+":"+reason)
		mu.Unlock()
	}})
	in := [][]byte{make([]byte, 1000)}
	if _, out, err := w.call(context.Background(), &request{Op: "test.big", MIME: strconv.Itoa(responseSlack)}, in); err != nil || len(out[0]) != responseSlack {
		t.Fatalf("within the bound: %v", err)
	}
	_, _, err := w.call(context.Background(), &request{Op: "test.big", MIME: strconv.Itoa(responseSlack + 2001)}, in)
	if !errors.Is(err, ErrStopped) || !errors.Is(err, pdfops.ErrTooLarge) {
		t.Fatalf("past the bound: %v", err)
	}
	if _, _, err := w.call(context.Background(), &request{Op: "test.exit"}, nil); !errors.Is(err, ErrStopped) {
		t.Fatalf("exit: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(reasons, []string{"test.big:protocol", "test.exit:exit"}) {
		t.Fatalf("stops: %v", reasons)
	}
}

// TestWorkerUnavailable: a worker that cannot be started is ErrUnavailable, not a file too large,
// to the e-invoice reader too (no unreadable PDF: the caller tries again instead of using the LLM).
func TestWorkerUnavailable(t *testing.T) {
	var reason string
	w := testRunner(t, Options{Executable: t.TempDir() + "/missing", Stopped: func(_, r string) { reason = r }})
	_, err := w.Inspect(context.Background(), []byte("%PDF-"))
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, pdfops.ErrTooLarge) || reason != "start" {
		t.Fatalf("%v (%q)", err, reason)
	}
	_, err = w.ParseEInvoicePDF(context.Background(), minimalPDF("factur-x.xml", fixture(t, "../einvoice/testdata/zugferd_basic.xml")))
	var ee *einvoice.Error
	if !errors.Is(err, ErrUnavailable) || errors.As(err, &ee) {
		t.Fatalf("einvoice: %v", err)
	}
}

// TestRunTimeoutIsAStop: a worker killed at its call's run timeout is logged and counted as a
// stop; one whose caller went away is neither.
func TestRunTimeoutIsAStop(t *testing.T) {
	logger, logs := logBuffer()
	var mu sync.Mutex
	var reasons []string
	w := testRunner(t, Options{Logger: logger, Stopped: func(op, reason string) {
		mu.Lock()
		reasons = append(reasons, op+":"+reason)
		mu.Unlock()
	}})
	stats := statsOf(w)
	ctx := WithRunTimeout(context.Background(), 200*time.Millisecond)
	if _, _, err := w.call(ctx, &request{Op: "test.sleep", MIME: "1h"}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("run timeout: %v", err)
	}
	cctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := w.call(cctx, &request{Op: "test.sleep", MIME: "1h"}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("caller's deadline: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(reasons, []string{"test.sleep:timeout"}) {
		t.Fatalf("stops: %v", reasons)
	}
	if s := *stats; s[0].Exit != "run timeout" || s[1].Exit != "canceled" {
		t.Fatalf("stats: %+v", s)
	}
	if l := logs.String(); strings.Count(l, `"level":"WARN"`) != 1 || !strings.Contains(l, `"exit":"run timeout"`) {
		t.Fatalf("log: %s", l)
	}
}

// pngHeader is the start of a PNG of w×h: what image.DecodeConfig reads.
func pngHeader(w, h int) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = 8, 2 // 8-bit RGB
	b := []byte("\x89PNG\r\n\x1a\n")
	b = binary.BigEndian.AppendUint32(b, uint32(len(ihdr)))
	start := len(b)
	b = append(append(b, "IHDR"...), ihdr...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[start:]))
}

// TestRunTimeout: WithRunTimeout counts from when a worker is free, not while the call waits.
func TestRunTimeout(t *testing.T) {
	// A race-built worker takes a second or two to start: the run timeout must cover that, and
	// the wait for the slot must still be longer than it.
	hold, run := time.Second, 700*time.Millisecond
	if raceBuild {
		hold, run = 8*time.Second, 5*time.Second
	}
	w := testRunner(t, Options{Workers: 1})
	go func() { _, _, _ = w.call(context.Background(), &request{Op: "test.sleep", MIME: hold.String()}, nil) }()
	for w.running.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	ctx := WithRunTimeout(context.Background(), run)
	start := time.Now()
	if _, _, err := w.call(ctx, &request{Op: "test.sleep", MIME: "10ms"}, nil); err != nil {
		t.Fatalf("after waiting %v: %v", time.Since(start), err)
	}
	if d := time.Since(start); d < run {
		t.Fatalf("did not wait for the worker: %v", d)
	}
	// Running past it ends the call with the deadline.
	if _, _, err := w.call(ctx, &request{Op: "test.sleep", MIME: "1h"}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("past the run timeout: %v", err)
	}
}
