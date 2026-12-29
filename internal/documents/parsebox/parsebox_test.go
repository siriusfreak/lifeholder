package parsebox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/internal/documents/girocode"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
)

func TestMessageRoundTrip(t *testing.T) {
	req := request{Op: "pages", Pages: []int{3, 1}, Passwords: []string{"a"}, Steps: pdfops.Ladder, MaxBytes: 9,
		Budget: &pdfops.Budget{Bytes: 5, Work: 6}, PageOpts: PageOptions{Only: []int{2}, Ink: true}, Seq: []pdfops.Ref{{Src: 1, Page: 2, Rotate: 90}}}
	files := [][]byte{[]byte("%PDF-one"), {}, []byte("two")}
	var buf bytes.Buffer
	if err := writeMessage(&buf, req, files); err != nil {
		t.Fatal(err)
	}
	var got request
	if err := readHeader(&buf, &got, maxHeader); err != nil {
		t.Fatal(err)
	}
	blobs, err := readBlobs(&buf, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, req) || len(blobs) != 3 || string(blobs[0]) != "%PDF-one" || len(blobs[1]) != 0 || string(blobs[2]) != "two" {
		t.Fatalf("got %+v %q", got, blobs)
	}

	// A response beyond its bounds, cut short or garbled is a protocol error.
	var big bytes.Buffer
	_ = writeMessage(&big, response{}, [][]byte{make([]byte, 100)})
	msg := big.Bytes()
	var r response
	if err := readHeader(bytes.NewReader(msg), &r, maxHeader); err != nil {
		t.Fatal(err)
	}
	rd := bytes.NewReader(msg)
	_ = readHeader(rd, &r, maxHeader)
	if _, err := readBlobs(rd, 99); !errors.Is(err, errProtocol) {
		t.Errorf("blobs over the bound: %v", err)
	}
	for _, bad := range [][]byte{nil, msg[:3], msg[:len(msg)-1], []byte("\x7f\xff\xff\xffxx"), []byte("\x00\x00\x00\x02xx")} {
		rd := bytes.NewReader(bad)
		err := readHeader(rd, &r, maxHeader)
		if err == nil {
			_, err = readBlobs(rd, 1<<20)
		}
		if !errors.Is(err, errProtocol) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	var many bytes.Buffer
	_ = writeMessage(&many, response{}, nil)
	b := many.Bytes()
	copy(b[len(b)-4:], "\x00\x01\x00\x00") // 65536 blobs
	rd = bytes.NewReader(b)
	_ = readHeader(rd, &r, maxHeader)
	if _, err := readBlobs(rd, 1<<20); !errors.Is(err, errProtocol) {
		t.Errorf("too many blobs: %v", err)
	}
}

func TestErrorCodes(t *testing.T) {
	quoted := "Kontoauszug Max Mustermann"
	for _, want := range []error{pdfops.ErrTooLarge, pdfops.ErrUnreadable, pdfops.ErrNeedsPassword, pdfops.ErrPages,
		girocode.ErrInvalid, einvoice.ErrNotEInvoice} {
		c, reason := errCode(fmt.Errorf("%w: near %q", want, quoted))
		got := codeErr(c, reason)
		if !errors.Is(got, want) || strings.Contains(got.Error(), quoted) {
			t.Errorf("%v -> %v", want, got)
		}
	}
	c, reason := errCode(&einvoice.Error{Reason: "xml_malformed", Err: errors.New(quoted)})
	var ee *einvoice.Error
	if got := codeErr(c, reason); !errors.As(got, &ee) || einvoice.Reason(got) != "xml_malformed" || strings.Contains(got.Error(), quoted) {
		t.Errorf("einvoice: %v", got)
	}
	if c, reason := errCode(&einvoice.Error{Reason: quoted}); einvoice.Reason(codeErr(c, reason)) != "pdf_unreadable" {
		t.Error("a reason that is no machine word crossed")
	}
	if got := codeErr(errCode(errors.New(quoted))); !errors.Is(got, pdfops.ErrUnreadable) {
		t.Errorf("other error: %v", got)
	}
	if codeErr(errCode(nil)) != nil {
		t.Error("nil")
	}
}

// fixture reads a file of a sibling package's testdata.
func fixture(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// minimalPDF is a one-page PDF with xml embedded as name (the PDF/A-3 way).
func minimalPDF(name string, xml []byte) []byte {
	objs := []string{
		fmt.Sprintf("<< /Type /Catalog /Pages 2 0 R /Names << /EmbeddedFiles << /Names [(%s) 5 0 R] >> >> /AF [5 0 R] >>", name),
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << >> >>",
		"<< /Length 5 >>\nstream\nBT ET\nendstream",
		fmt.Sprintf("<< /Type /Filespec /F (%s) /UF (%s) /AFRelationship /Alternative /EF << /F 6 0 R /UF 6 0 R >> >>", name, name),
		fmt.Sprintf("<< /Type /EmbeddedFile /Subtype /text#2Fxml /Length %d >>\nstream\n%s\nendstream", len(xml), xml),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// TestWorkerMatchesInProcess runs every op in a worker and in this process: the same results and
// the same sentinel errors.
func TestWorkerMatchesInProcess(t *testing.T) {
	ctx := context.Background()
	w := testRunner(t, Options{})
	var local *Runner
	stack := pdftest.Scan(t, pdftest.Letter(1, 8), pdftest.Blank(2), pdftest.Letter(3, 4))
	text := pdftest.Text(t, false, pdftest.DATEVPage("April 2026", 1, false), pdftest.DATEVPage("Mai 2026", 1, false))
	photo := pdftest.JPEG(t, pdftest.Photo(4, 1200, 1600))
	locked := pdftest.Encrypt(t, stack, "19850314")
	single := pdftest.Scan(t, pdftest.Letter(5, 2))

	same := func(name string, a, b any, ea, eb error) {
		t.Helper()
		if !reflect.DeepEqual(a, b) || (ea == nil) != (eb == nil) || (ea != nil && ea.Error() != eb.Error()) {
			t.Errorf("%s: worker %v (%v), in process %v (%v)", name, summary(a), ea, summary(b), eb)
		}
	}
	for _, r := range []*Runner{w} {
		i1, e1 := r.Inspect(ctx, stack)
		i2, e2 := local.Inspect(ctx, stack)
		same("inspect", i1, i2, e1, e2)
		_, e1 = r.Inspect(ctx, []byte("not a pdf"))
		_, e2 = local.Inspect(ctx, []byte("not a pdf"))
		same("inspect junk", nil, nil, e1, e2)
		if !errors.Is(e1, pdfops.ErrUnreadable) {
			t.Errorf("junk: %v", e1)
		}
		_, e1 = r.Inspect(ctx, locked)
		if !errors.Is(e1, pdfops.ErrNeedsPassword) {
			t.Errorf("locked: %v", e1)
		}

		p1, e1 := r.Pages(ctx, stack, PageOptions{Ink: true})
		p2, e2 := local.Pages(ctx, stack, PageOptions{Ink: true})
		same("pages", p1, p2, e1, e2)
		if len(p1) != 3 || pdfops.Blank(p1[0]) || !pdfops.Blank(p1[1]) {
			t.Errorf("blank via worker: %+v", p1)
		}

		t1, e1 := r.PageTexts(ctx, text)
		t2, e2 := local.PageTexts(ctx, text)
		same("texts", t1, t2, e1, e2)
		if len(t1) != 2 || !strings.Contains(t1[0], "April") {
			t.Errorf("texts: %q", t1)
		}

		for _, op := range []struct {
			name string
			f    func(*Runner) ([]byte, error)
		}{
			{"select", func(r *Runner) ([]byte, error) { return r.Select(ctx, stack, []int{1, 3}) }},
			{"collect", func(r *Runner) ([]byte, error) { return r.Collect(ctx, stack, []int{3, 1}) }},
			{"rotate", func(r *Runner) ([]byte, error) { return r.Rotate(ctx, stack, []int{2}, 90) }},
			{"remove", func(r *Runner) ([]byte, error) { return r.Remove(ctx, stack, []int{2}) }},
			{"remove all", func(r *Runner) ([]byte, error) { return r.Remove(ctx, stack, []int{1, 2, 3}) }},
			{"merge", func(r *Runner) ([]byte, error) { return r.Merge(ctx, stack, single) }},
			{"interleave", func(r *Runner) ([]byte, error) {
				return r.Interleave(ctx, stack, single, []pdfops.Ref{{Src: 0, Page: 1}, {Src: 1, Page: 1, Rotate: 180}})
			}},
			{"interleave missing page", func(r *Runner) ([]byte, error) {
				return r.Interleave(ctx, stack, single, []pdfops.Ref{{Src: 1, Page: 2}})
			}},
			{"image", func(r *Runner) ([]byte, error) { return r.ImageToPDF(ctx, photo) }},
			{"stamp", func(r *Runner) ([]byte, error) {
				return r.Stamp(ctx, stack, "Nur für Kanzlei Schmidt, 01.02.2026", testStampDesc)
			}},
			{"stamp junk", func(r *Runner) ([]byte, error) { return r.Stamp(ctx, []byte("not a pdf"), "x", testStampDesc) }},
			{"shrink", func(r *Runner) ([]byte, error) {
				out, _, err := r.ShrinkPDFSteps(ctx, stack, pdfops.Ladder, 1)
				return out, err
			}},
		} {
			o1, e1 := op.f(r)
			o2, e2 := op.f(local)
			if op.name == "remove all" || op.name == "interleave missing page" {
				if !errors.Is(e1, pdfops.ErrPages) {
					t.Errorf("%s: %v", op.name, e1)
				}
			}
			// pdfcpu stamps the time into what it writes: compare what the files are.
			same(op.name+" error", nil, nil, e1, e2)
			if e1 == nil {
				p1, _ := local.Pages(ctx, o1, PageOptions{Ink: true})
				p2, _ := local.Pages(ctx, o2, PageOptions{Ink: true})
				same(op.name, p1, p2, nil, nil)
				if len(p1) == 0 {
					t.Errorf("%s: no pages", op.name)
				}
			}
		}

		d1, u1, e1 := r.Decrypt(ctx, locked, []string{"wrong", "19850314"})
		_, u2, e2 := local.Decrypt(ctx, locked, []string{"wrong", "19850314"})
		same("decrypt", u1, u2, e1, e2)
		if pdfops.MaybeEncrypted(d1) || u1 != 1 {
			t.Errorf("decrypt: used %d", u1)
		}
		if _, _, err := r.Decrypt(ctx, locked, []string{"wrong"}); !errors.Is(err, pdfops.ErrNeedsPassword) {
			t.Errorf("wrong password: %v", err)
		}

		s1, ok1 := r.ShrinkImageSteps(ctx, photo, pdfops.Ladder, 1)
		s2, ok2 := local.ShrinkImageSteps(ctx, photo, pdfops.Ladder, 1)
		same("shrink image", s1, s2, nil, nil)
		if !ok1 || !ok2 || len(s1) >= len(photo) {
			t.Errorf("shrink image: %v %v", ok1, ok2)
		}
		if _, ok := r.ShrinkImageSteps(ctx, []byte("junk"), pdfops.Ladder, 0); ok {
			t.Error("shrink junk")
		}

		epc := fixture(t, "../girocode/testdata/epc_v2_structured.png")
		f1, e1 := r.FindGiroCode(ctx, "image/png", epc)
		f2, e2 := local.FindGiroCode(ctx, "image/png", epc)
		same("girocode", f1, f2, e1, e2)
		if f1 == nil || f1.IBAN == "" {
			t.Errorf("girocode: %+v", f1)
		}
		_, e1 = r.FindGiroCode(ctx, "image/png", fixture(t, "../girocode/testdata/epc_bad_iban.png"))
		if !errors.Is(e1, girocode.ErrInvalid) {
			t.Errorf("bad iban: %v", e1)
		}
		if f, err := r.FindGiroCode(ctx, "application/pdf", stack); f != nil || err != nil {
			t.Errorf("no code: %v %v", f, err)
		}

		inv := minimalPDF("factur-x.xml", fixture(t, "../einvoice/testdata/zugferd_basic.xml"))
		v1, e1 := r.ParseEInvoicePDF(ctx, inv)
		v2, e2 := local.ParseEInvoicePDF(ctx, inv)
		same("einvoice", v1, v2, e1, e2)
		_, e1 = r.ParseEInvoicePDF(ctx, minimalPDF("factur-x.xml", []byte("garbage")))
		if einvoice.Reason(e1) != "xml_malformed" {
			t.Errorf("einvoice malformed: %v", e1)
		}
		_, e1 = r.ParseEInvoicePDF(ctx, []byte("%PDF-1.7\n/EmbeddedFile (factur-x.xml) garbage"))
		if einvoice.Reason(e1) != "pdf_unreadable" {
			t.Errorf("einvoice broken: %v", e1)
		}
	}
}

// testStampDesc is the share module's stamp.
const testStampDesc = "fontname:Helvetica, points:28, scalefactor:0.85 rel, diagonal:1, opacity:0.3, fillcolor:#b00000, rendermode:0"

func summary(v any) string {
	if b, ok := v.([]byte); ok {
		return fmt.Sprintf("%d bytes", len(b))
	}
	s := fmt.Sprintf("%+v", v)
	return s[:min(len(s), 200)]
}

// TestWorkerBudget: the ctx's decode budget goes to the worker and comes back charged.
func TestWorkerBudget(t *testing.T) {
	w := testRunner(t, Options{})
	ctx := pdfops.WithDecodeBudget(context.Background(), pdfops.RequestDecodedImages)
	before, _ := pdfops.BudgetLeft(ctx)
	if _, _, err := w.call(ctx, &request{Op: "test.spend"}, nil); err != nil {
		t.Fatal(err)
	}
	if after, _ := pdfops.BudgetLeft(ctx); before.Bytes-after.Bytes != 1000 || after.Work != before.Work {
		t.Fatalf("spent %+v", pdfops.Budget{Bytes: before.Bytes - after.Bytes, Work: before.Work - after.Work})
	}

	// A real op charges what the same call charges in this process.
	stack := pdftest.Scan(t, pdftest.Letter(1, 8), pdftest.Letter(3, 4))
	local := pdfops.WithDecodeBudget(context.Background(), pdfops.RequestDecodedImages)
	before, _ = pdfops.BudgetLeft(ctx)
	if _, err := w.Pages(ctx, stack, PageOptions{Ink: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := (*Runner)(nil).Pages(local, stack, PageOptions{Ink: true}); err != nil {
		t.Fatal(err)
	}
	after, _ := pdfops.BudgetLeft(ctx)
	want, _ := pdfops.BudgetLeft(local)
	full, _ := pdfops.BudgetLeft(pdfops.WithDecodeBudget(context.Background(), pdfops.RequestDecodedImages))
	if spent := before.Bytes - after.Bytes; spent == 0 || spent != full.Bytes-want.Bytes {
		t.Fatalf("worker spent %d, in process %d", spent, full.Bytes-want.Bytes)
	}

	// A worker that dies is charged all it was given.
	if _, _, err := w.call(ctx, &request{Op: "test.exit"}, nil); err == nil {
		t.Fatal("exit")
	}
	if left, _ := pdfops.BudgetLeft(ctx); left.Bytes > 0 || left.Work > 0 {
		t.Fatalf("left after a crash: %+v", left)
	}

	// Without a budget on ctx the worker has its own per call.
	if _, _, err := w.call(context.Background(), &request{Op: "test.spend"}, nil); err != nil {
		t.Fatal(err)
	}
}

// logBuffer is a logger whose output a test reads.
func logBuffer() (*slog.Logger, *syncBuffer) {
	var b syncBuffer
	return slog.New(slog.NewJSONHandler(&b, nil)), &b
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestWorkerFailures: a crash, garbage, a stuck worker and a cancelled caller.
func TestWorkerFailures(t *testing.T) {
	logger, logs := logBuffer()
	var stats []callStats
	var mu sync.Mutex
	w := testRunner(t, Options{Logger: logger, Timeout: 2 * time.Second})
	w.done = func(s callStats) { mu.Lock(); stats = append(stats, s); mu.Unlock() }
	ctx := context.Background()
	secret := []byte("Kontoauszug Max Mustermann")

	// A crash quoting the file on stderr: ErrTooLarge, and nothing of the file in the error or log.
	_, _, err := w.call(ctx, &request{Op: "test.exit"}, [][]byte{secret})
	if !errors.Is(err, pdfops.ErrTooLarge) || strings.Contains(err.Error(), "Muster") {
		t.Fatalf("crash: %v", err)
	}
	if l := logs.String(); !strings.Contains(l, `"op":"test.exit"`) || !strings.Contains(l, "exit status 7") ||
		!strings.Contains(l, `"level":"WARN"`) || !strings.Contains(l, `"input_bytes":26`) || strings.Contains(l, "Muster") {
		t.Fatalf("log: %s", l)
	}

	// An op error quoting the file: only its sentinel crosses, and none of its results.
	resp, out, err := w.call(ctx, &request{Op: "test.error"}, [][]byte{secret})
	if !errors.Is(err, pdfops.ErrTooLarge) || strings.Contains(err.Error(), "Muster") || resp != nil || out != nil {
		t.Fatalf("op error: %v %v %v", err, resp, out)
	}

	// A response that is none.
	if _, _, err := w.call(ctx, &request{Op: "test.garbage"}, nil); !errors.Is(err, pdfops.ErrTooLarge) {
		t.Fatalf("garbage: %v", err)
	}
	if _, _, err := w.call(ctx, &request{Op: "no.such.op"}, nil); !errors.Is(err, errUnknownOp) {
		t.Fatalf("unknown op: %v", err)
	}

	// Stuck past the runner's own timeout: killed, ErrTooLarge.
	start := time.Now()
	_, _, err = w.call(ctx, &request{Op: "test.sleep", MIME: "1h"}, nil)
	if !errors.Is(err, pdfops.ErrTooLarge) || time.Since(start) > 10*time.Second {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}

	// The caller's ctx ends: the worker is killed and reaped, the error is the ctx's.
	cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, _, err = w.call(cctx, &request{Op: "test.sleep", MIME: "1h"}, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}
	mu.Lock()
	defer mu.Unlock()
	last := stats[len(stats)-1]
	if last.Exit != "canceled" || !errors.Is(last.Err, context.DeadlineExceeded) {
		t.Fatalf("stats: %+v", last)
	}
	if w.running.Load() != 0 {
		t.Fatalf("%d workers still running", w.running.Load())
	}
	// A ctx that ended before the call starts no worker.
	done, cancel2 := context.WithCancel(ctx)
	cancel2()
	n := len(stats)
	if _, err := w.Inspect(done, []byte("%PDF-")); !errors.Is(err, context.Canceled) || len(stats) != n {
		t.Fatalf("ended ctx: %v", err)
	}
}

// TestWorkerConcurrency: no more than Workers run at once; the others wait their turn.
func TestWorkerConcurrency(t *testing.T) {
	w := testRunner(t, Options{Workers: 2})
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	start := time.Now()
	for range 6 {
		wg.Go(func() {
			_, _, err := w.call(context.Background(), &request{Op: "test.sleep", MIME: "300ms"}, nil)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if p := w.peak.Load(); p != 2 {
		t.Fatalf("peak %d workers", p)
	}
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Fatalf("6 calls of 300ms on 2 workers took %v", d)
	}

	// A waiting call gives up with its ctx.
	w1 := testRunner(t, Options{Workers: 1})
	go func() { _, _, _ = w1.call(context.Background(), &request{Op: "test.sleep", MIME: "1s"}, nil) }()
	for w1.running.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := w1.call(ctx, &request{Op: "test.sleep", MIME: "0s"}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting: %v", err)
	}
}

// TestWorkerEnvironment: the worker sees none of the parent's environment.
func TestWorkerEnvironment(t *testing.T) {
	t.Setenv("LIFEHOLDER_TEST_SECRET", "s3cret")
	w := testRunner(t, Options{})
	resp, _, err := w.call(context.Background(), &request{Op: "test.status"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(resp.Name, "s3cret") || !strings.Contains(resp.Name, "GOMAXPROCS=2") {
		t.Fatalf("env: %q", resp.Name)
	}
}

// TestEnable: the package functions use the enabled Runner, in-process after Disable.
func TestEnable(t *testing.T) {
	if Active() != nil {
		t.Fatal("enabled by default")
	}
	r, err := Enable(Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(Disable)
	if err := r.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	var calls int
	r.done = func(callStats) { calls++ }
	if _, err := Inspect(context.Background(), pdftest.Scan(t, pdftest.Letter(1, 2))); err != nil || calls != 1 {
		t.Fatalf("inspect: %v, %d worker calls", err, calls)
	}
	Disable()
	if _, err := Inspect(context.Background(), pdftest.Scan(t, pdftest.Letter(1, 2))); err != nil || calls != 1 {
		t.Fatalf("after disable: %v, %d worker calls", err, calls)
	}
}
