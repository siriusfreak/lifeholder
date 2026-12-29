package parsebox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// The test binary is its own worker: run with WorkerCommand it serves one call, like the
// production binary does from main.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == WorkerCommand {
		os.Exit(Serve(os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

// Test-only ops: they exist in the test binary only, so no production worker can run them.
func init() {
	// test.sleep sleeps for the duration in MIME (a stuck parser).
	ops["test.sleep"] = func(_ context.Context, req *request, _ [][]byte) (*response, [][]byte, error) {
		d, _ := time.ParseDuration(req.MIME)
		time.Sleep(d)
		return &response{}, nil, nil
	}
	// test.exit exits with status 7, after writing what a crash report could quote.
	ops["test.exit"] = func(_ context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		fmt.Fprintf(os.Stderr, "panic: bad object near %q\n", file(f, 0))
		os.Exit(7)
		return nil, nil, nil
	}
	// test.garbage writes something that is no response and exits 0.
	ops["test.garbage"] = func(_ context.Context, _ *request, _ [][]byte) (*response, [][]byte, error) {
		_, _ = os.Stdout.WriteString("\xff\xff\xff\xffnot a response")
		os.Exit(0)
		return nil, nil, nil
	}
	// test.error returns an op error that quotes the file, wrapping ErrTooLarge.
	ops["test.error"] = func(_ context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		return &response{Texts: []string{"leak"}}, [][]byte{[]byte("leak")}, fmt.Errorf("%w: near %q", pdfops.ErrTooLarge, file(f, 0))
	}
	// test.big hands back a file of the size in MIME, whatever its input (a worker that inflates).
	ops["test.big"] = func(_ context.Context, req *request, _ [][]byte) (*response, [][]byte, error) {
		n, _ := strconv.Atoi(req.MIME)
		return &response{}, [][]byte{make([]byte, n)}, nil
	}
	// test.spend spends the budget it was given: 1000 bytes of decoding.
	ops["test.spend"] = func(ctx context.Context, _ *request, _ [][]byte) (*response, [][]byte, error) {
		pdfops.SpendBudget(ctx, pdfops.Budget{Bytes: 1000})
		return &response{}, nil, nil
	}
	// test.decode-unbounded decodes an image with the decoder's pre-checks switched off (no pixel
	// or memory bound): only the worker's limits stand between a decompression bomb and the pod.
	ops["test.decode-unbounded"] = func(_ context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		img := pdfops.DecodeImage(file(f, 0), 1<<40, 1<<62)
		return &response{OK: img != nil}, nil, nil
	}
	// test.pdf-unbounded stamps a PDF the way the share module did before it used Stamp: pdfcpu
	// with its own limits, none of pdfops' pre-checks (object streams, object counts, steps). Only
	// the worker's limits stand between a PDF bomb and the pod.
	ops["test.pdf-unbounded"] = func(ctx context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		conf := model.NewStatelessConfiguration()
		wm, err := api.TextWatermark(ctx, "Nur für X", testStampDesc, true, false, types.POINTS, conf)
		if err != nil {
			return nil, nil, err
		}
		var buf bytes.Buffer
		err = api.AddWatermarks(ctx, bytes.NewReader(file(f, 0)), &buf, nil, wm, conf)
		return &response{OK: err == nil}, nil, nil
	}
	// test.spin burns CPU forever.
	ops["test.spin"] = func(_ context.Context, _ *request, _ [][]byte) (*response, [][]byte, error) {
		x := 0
		for {
			x++
		}
	}
	// test.status hands back the worker's /proc/self/status lines about memory (Linux) and its
	// environment.
	ops["test.status"] = func(_ context.Context, _ *request, _ [][]byte) (*response, [][]byte, error) {
		var lines []string
		if b, err := os.ReadFile("/proc/self/status"); err == nil {
			for l := range strings.Lines(string(b)) {
				if strings.HasPrefix(l, "Vm") {
					lines = append(lines, strings.TrimSpace(l))
				}
			}
		}
		return &response{Texts: lines, Name: strings.Join(os.Environ(), " ")}, nil, nil
	}
}

// testRunner is a Runner of this test binary.
func testRunner(t *testing.T, o Options) *Runner {
	t.Helper()
	r, err := NewRunner(o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// statsOf records the stats of a runner's calls.
func statsOf(r *Runner) *[]callStats {
	var s []callStats
	r.done = func(c callStats) { s = append(s, c) }
	return &s
}
