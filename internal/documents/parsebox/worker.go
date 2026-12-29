package parsebox

import (
	"bufio"
	"context"
	"io"
	"runtime/debug"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/internal/documents/girocode"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// WorkerCommand is the hidden first argument that makes the binary a parse worker: main checks
// it before anything else (no config, no secrets) and runs Serve.
const WorkerCommand = "__lifeholder-parse-worker"

// opFunc runs one op on the request's files.
type opFunc func(ctx context.Context, req *request, files [][]byte) (*response, [][]byte, error)

// ops are the operations a worker runs (tests add their own).
var ops = map[string]opFunc{
	// ping proves a worker starts and has room under its limits (see Runner.Check).
	"ping": func(context.Context, *request, [][]byte) (*response, [][]byte, error) {
		room := make([]byte, pingBytes)
		for i := 0; i < len(room); i += 4096 {
			room[i] = 1
		}
		return &response{OK: room[len(room)-4096] == 1}, nil, nil
	},
	"inspect": func(ctx context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		info, err := pdfops.Inspect(ctx, file(f, 0))
		return &response{Info: info}, nil, err
	},
	"decrypt": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, used, err := pdfops.Decrypt(ctx, file(f, 0), req.Passwords)
		return &response{Used: used}, [][]byte{out}, err
	},
	"rotate": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.Rotate(ctx, file(f, 0), req.Pages, req.Degrees)
		return &response{}, [][]byte{out}, err
	},
	"remove": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.Remove(ctx, file(f, 0), req.Pages)
		return &response{}, [][]byte{out}, err
	},
	"select": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.Select(ctx, file(f, 0), req.Pages)
		return &response{}, [][]byte{out}, err
	},
	"collect": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.Collect(ctx, file(f, 0), req.Pages)
		return &response{}, [][]byte{out}, err
	},
	"merge": func(ctx context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.Merge(ctx, f...)
		return &response{}, [][]byte{out}, err
	},
	"interleave": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.Interleave(ctx, file(f, 0), file(f, 1), req.Seq)
		return &response{}, [][]byte{out}, err
	},
	"image-to-pdf": func(ctx context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.ImageToPDF(ctx, file(f, 0))
		return &response{}, [][]byte{out}, err
	},
	"page-texts": func(ctx context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		texts, err := pdfops.PageTexts(ctx, file(f, 0))
		return &response{Texts: texts}, nil, err
	},
	"pages": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		ps, err := pdfops.Pages(ctx, file(f, 0), req.PageOpts.pdfops())
		return &response{Pages: toFacts(ps)}, nil, err
	},
	"shrink-pdf": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, eligible, err := pdfops.ShrinkPDFSteps(ctx, file(f, 0), req.Steps, fits(req.MaxBytes))
		return &response{Eligible: eligible}, [][]byte{out}, err
	},
	"shrink-image": func(_ context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, ok := pdfops.ShrinkImageSteps(file(f, 0), req.Steps, fits(req.MaxBytes))
		return &response{OK: ok}, [][]byte{out}, nil
	},
	"stamp": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		out, err := pdfops.Stamp(ctx, file(f, 0), req.Text, req.Desc)
		return &response{}, [][]byte{out}, err
	},
	"girocode": func(ctx context.Context, req *request, f [][]byte) (*response, [][]byte, error) {
		found, err := girocode.Find(ctx, req.MIME, file(f, 0))
		return &response{Found: found}, nil, err
	},
	"einvoice-xml": func(ctx context.Context, _ *request, f [][]byte) (*response, [][]byte, error) {
		name, xml, err := einvoice.EmbeddedXML(ctx, file(f, 0))
		return &response{Name: name}, [][]byte{xml}, err
	},
}

// pingBytes is the memory a ping touches: a worker that cannot hold this much cannot parse a scan.
const pingBytes = 64 << 20

// file is the i-th file of a request, nil when it has fewer.
func file(f [][]byte, i int) []byte {
	if i < len(f) {
		return f[i]
	}
	return nil
}

// fits is a shrink ladder's stop predicate for a size bound (nil for none).
func fits(maxBytes int64) func(int) bool {
	if maxBytes <= 0 {
		return nil
	}
	return func(n int) bool { return int64(n) <= maxBytes }
}

// Serve runs one call as a worker process: it reads the request from stdin, sets its limits,
// reads the files, runs the op and writes the response to stdout. It returns the exit code: 0
// when a response was written (an op's error is in the response), else non-zero. A worker that
// runs out of memory or CPU dies instead; the parent takes that for a file too large to read.
func Serve(stdin io.Reader, stdout io.Writer) int {
	in := bufio.NewReaderSize(stdin, 64<<10)
	var req request
	if err := readHeader(in, &req, maxHeader); err != nil {
		return 3
	}
	if err := applyLimits(req.Limits); err != nil {
		return 4
	}
	files, err := readBlobs(in, maxRequestBlobs)
	if err != nil {
		return 3
	}
	resp, out := serveOp(&req, files)
	resp.Peak = peakRSS()
	if err := writeMessage(stdout, resp, out); err != nil {
		return 5
	}
	return 0
}

// serveOp runs req's op; a panic past pdfops' own guards is an unreadable file.
func serveOp(req *request, files [][]byte) (resp *response, out [][]byte) {
	ctx := context.Background()
	if req.Budget != nil {
		ctx = pdfops.WithBudgetLeft(ctx, *req.Budget)
	}
	defer func() {
		if r := recover(); r != nil {
			resp, out = &response{Code: codeUnreadable}, nil
		}
		if req.Budget != nil {
			left, _ := pdfops.BudgetLeft(ctx)
			resp.Spent = pdfops.Budget{Bytes: req.Budget.Bytes - left.Bytes, Work: req.Budget.Work - left.Work}
		}
	}()
	op, ok := ops[req.Op]
	if !ok {
		return &response{Code: codeUnknownOp}, nil
	}
	resp, out, err := op(ctx, req, files)
	if resp == nil {
		resp = &response{}
	}
	if resp.Code, resp.Reason = errCode(err); resp.Code != codeOK {
		// Nothing of a failed call is handed back.
		*resp = response{Code: resp.Code, Reason: resp.Reason}
		out = nil
	}
	return resp, out
}

// setMemoryLimit sets the Go runtime's soft limit, so the collector works harder before the
// hard limit kills the worker.
func setMemoryLimit(l limits) {
	if l.SoftMemory > 0 {
		debug.SetMemoryLimit(l.SoftMemory)
	}
}
