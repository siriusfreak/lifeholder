// Package parsebox runs the documents module's parsers of untrusted files (pdfops over pdfcpu,
// the image decoders, the GiroCode and e-invoice readers) in a worker process with hard limits,
// so that a hostile PDF or image that gets past the parsers' own bounds costs at most a killed
// worker, never the pod.
//
// The worker is this binary run again with WorkerCommand (main checks for it before reading any
// configuration), with an empty environment, on Linux under RLIMIT_DATA and RLIMIT_CPU, and one
// call per process. A worker that dies or runs past its limits is ErrStopped, a
// pdfops.ErrTooLarge, to the caller (its ctx's error when the ctx ended, ErrUnavailable when
// none could be started); the ops' own errors come back as the sentinels
// callers check with errors.Is (pdfops, girocode, einvoice), never with the file's text.
//
// Until Enable is called (and in unit tests) every function runs in this process, exactly as
// pdfops does. The parsers keep their own pre-checks either way: the worker is the backstop.
package parsebox

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/siriusfreak/lifeholder/internal/documents/einvoice"
	"github.com/siriusfreak/lifeholder/internal/documents/girocode"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

var active atomic.Pointer[Runner]

// Enable makes the package functions run in workers of a Runner with o.
func Enable(o Options) (*Runner, error) {
	r, err := NewRunner(o)
	if err != nil {
		return nil, err
	}
	active.Store(r)
	return r, nil
}

// Disable makes the package functions run in this process again.
func Disable() { active.Store(nil) }

// Active is the Runner the package functions use, nil for in-process.
func Active() *Runner { return active.Load() }

// PageOptions are the pdfops.PageOptions a worker can hand back: page facts and ink ratios, not
// decoded images or content streams (they stay in the worker; GiroCode search runs there whole).
type PageOptions struct {
	Only        []int
	Ink         bool
	InkMaxPages int
	MaxPixels   int
}

func (o PageOptions) pdfops() pdfops.PageOptions {
	return pdfops.PageOptions{Only: o.Only, Ink: o.Ink, InkMaxPages: o.InkMaxPages, MaxPixels: o.MaxPixels}
}

// The package functions run on the active Runner.

func Inspect(ctx context.Context, data []byte) (pdfops.Info, error) {
	return Active().Inspect(ctx, data)
}
func Decrypt(ctx context.Context, data []byte, candidates []string) ([]byte, int, error) {
	return Active().Decrypt(ctx, data, candidates)
}
func Rotate(ctx context.Context, data []byte, pages []int, degrees int) ([]byte, error) {
	return Active().Rotate(ctx, data, pages, degrees)
}
func Remove(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	return Active().Remove(ctx, data, pages)
}
func Select(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	return Active().Select(ctx, data, pages)
}
func Collect(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	return Active().Collect(ctx, data, pages)
}
func Merge(ctx context.Context, parts ...[]byte) ([]byte, error) {
	return Active().Merge(ctx, parts...)
}
func Interleave(ctx context.Context, fronts, backs []byte, seq []pdfops.Ref) ([]byte, error) {
	return Active().Interleave(ctx, fronts, backs, seq)
}
func ImageToPDF(ctx context.Context, img []byte) ([]byte, error) {
	return Active().ImageToPDF(ctx, img)
}
func PageTexts(ctx context.Context, data []byte) ([]string, error) {
	return Active().PageTexts(ctx, data)
}
func Pages(ctx context.Context, data []byte, o PageOptions) ([]pdfops.Page, error) {
	return Active().Pages(ctx, data, o)
}
func ShrinkPDFSteps(ctx context.Context, data []byte, steps []pdfops.Shrink, maxBytes int64) ([]byte, int, error) {
	return Active().ShrinkPDFSteps(ctx, data, steps, maxBytes)
}
func ShrinkImageSteps(ctx context.Context, data []byte, steps []pdfops.Shrink, maxBytes int64) ([]byte, bool) {
	return Active().ShrinkImageSteps(ctx, data, steps, maxBytes)
}
func Stamp(ctx context.Context, data []byte, text, desc string) ([]byte, error) {
	return Active().Stamp(ctx, data, text, desc)
}
func FindGiroCode(ctx context.Context, mimeType string, data []byte) (*girocode.Found, error) {
	return Active().FindGiroCode(ctx, mimeType, data)
}
func ParseEInvoicePDF(ctx context.Context, data []byte) (*einvoice.Invoice, error) {
	return Active().ParseEInvoicePDF(ctx, data)
}

// out1 is the single file of a response.
func out1(out [][]byte, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	return file(out, 0), nil
}

// Inspect is pdfops.Inspect.
func (r *Runner) Inspect(ctx context.Context, data []byte) (pdfops.Info, error) {
	if r == nil {
		return pdfops.Inspect(ctx, data)
	}
	resp, _, err := r.call(ctx, &request{Op: "inspect"}, [][]byte{data})
	if err != nil {
		return pdfops.Info{}, err
	}
	return resp.Info, nil
}

// Decrypt is pdfops.Decrypt.
func (r *Runner) Decrypt(ctx context.Context, data []byte, candidates []string) ([]byte, int, error) {
	if r == nil {
		return pdfops.Decrypt(ctx, data, candidates)
	}
	resp, out, err := r.call(ctx, &request{Op: "decrypt", Passwords: candidates}, [][]byte{data})
	if err != nil {
		return nil, -1, err
	}
	return file(out, 0), resp.Used, nil
}

// Rotate is pdfops.Rotate.
func (r *Runner) Rotate(ctx context.Context, data []byte, pages []int, degrees int) ([]byte, error) {
	if r == nil {
		return pdfops.Rotate(ctx, data, pages, degrees)
	}
	_, out, err := r.call(ctx, &request{Op: "rotate", Pages: pages, Degrees: degrees}, [][]byte{data})
	return out1(out, err)
}

// Remove is pdfops.Remove.
func (r *Runner) Remove(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	if r == nil {
		return pdfops.Remove(ctx, data, pages)
	}
	_, out, err := r.call(ctx, &request{Op: "remove", Pages: pages}, [][]byte{data})
	return out1(out, err)
}

// Select is pdfops.Select.
func (r *Runner) Select(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	if r == nil {
		return pdfops.Select(ctx, data, pages)
	}
	_, out, err := r.call(ctx, &request{Op: "select", Pages: pages}, [][]byte{data})
	return out1(out, err)
}

// Collect is pdfops.Collect.
func (r *Runner) Collect(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	if r == nil {
		return pdfops.Collect(ctx, data, pages)
	}
	_, out, err := r.call(ctx, &request{Op: "collect", Pages: pages}, [][]byte{data})
	return out1(out, err)
}

// Merge is pdfops.Merge.
func (r *Runner) Merge(ctx context.Context, parts ...[]byte) ([]byte, error) {
	if r == nil {
		return pdfops.Merge(ctx, parts...)
	}
	if len(parts) < 2 || len(parts) > maxBlobs {
		// pdfops' own answer for too few; more files than a message carries are too many.
		if len(parts) < 2 {
			return nil, pdfops.ErrPages
		}
		return nil, pdfops.ErrTooLarge
	}
	_, out, err := r.call(ctx, &request{Op: "merge"}, parts)
	return out1(out, err)
}

// Interleave is pdfops.Interleave.
func (r *Runner) Interleave(ctx context.Context, fronts, backs []byte, seq []pdfops.Ref) ([]byte, error) {
	if r == nil {
		return pdfops.Interleave(ctx, fronts, backs, seq)
	}
	_, out, err := r.call(ctx, &request{Op: "interleave", Seq: seq}, [][]byte{fronts, backs})
	return out1(out, err)
}

// ImageToPDF is pdfops.ImageToPDF.
func (r *Runner) ImageToPDF(ctx context.Context, img []byte) ([]byte, error) {
	if r == nil {
		return pdfops.ImageToPDF(ctx, img)
	}
	_, out, err := r.call(ctx, &request{Op: "image-to-pdf"}, [][]byte{img})
	return out1(out, err)
}

// PageTexts is pdfops.PageTexts.
func (r *Runner) PageTexts(ctx context.Context, data []byte) ([]string, error) {
	if r == nil {
		return pdfops.PageTexts(ctx, data)
	}
	resp, _, err := r.call(ctx, &request{Op: "page-texts"}, [][]byte{data})
	if err != nil {
		return nil, err
	}
	return resp.Texts, nil
}

// Pages is pdfops.Pages without decoded images or content streams.
func (r *Runner) Pages(ctx context.Context, data []byte, o PageOptions) ([]pdfops.Page, error) {
	if r == nil {
		return pdfops.Pages(ctx, data, o.pdfops())
	}
	if o.Only != nil && len(o.Only) == 0 {
		// No pages asked for: none read (the wire would turn an empty Only into nil, all pages),
		// and the file is not parsed in this process.
		return []pdfops.Page{}, nil
	}
	resp, _, err := r.call(ctx, &request{Op: "pages", PageOpts: o}, [][]byte{data})
	if err != nil {
		return nil, err
	}
	return fromFacts(resp.Pages), nil
}

// ShrinkPDFSteps is pdfops.ShrinkPDFSteps, stopping at the first result of at most maxBytes (0:
// every step is tried).
func (r *Runner) ShrinkPDFSteps(ctx context.Context, data []byte, steps []pdfops.Shrink, maxBytes int64) ([]byte, int, error) {
	if r == nil {
		return pdfops.ShrinkPDFSteps(ctx, data, steps, fits(maxBytes))
	}
	resp, out, err := r.call(ctx, &request{Op: "shrink-pdf", Steps: steps, MaxBytes: maxBytes}, [][]byte{data})
	if err != nil {
		return nil, 0, err
	}
	return file(out, 0), resp.Eligible, nil
}

// ShrinkImageSteps is pdfops.ShrinkImageSteps, stopping at the first result of at most maxBytes
// (0: every step is tried). A worker that fails is ok=false: the caller keeps the image.
func (r *Runner) ShrinkImageSteps(ctx context.Context, data []byte, steps []pdfops.Shrink, maxBytes int64) ([]byte, bool) {
	if r == nil {
		return pdfops.ShrinkImageSteps(data, steps, fits(maxBytes))
	}
	resp, out, err := r.call(ctx, &request{Op: "shrink-image", Steps: steps, MaxBytes: maxBytes}, [][]byte{data})
	if err != nil || !resp.OK {
		return nil, false
	}
	return file(out, 0), true
}

// Stamp is pdfops.Stamp (the share module's watermark on a shared document).
func (r *Runner) Stamp(ctx context.Context, data []byte, text, desc string) ([]byte, error) {
	if r == nil {
		return pdfops.Stamp(ctx, data, text, desc)
	}
	_, out, err := r.call(ctx, &request{Op: "stamp", Text: text, Desc: desc}, [][]byte{data})
	return out1(out, err)
}

// FindGiroCode is girocode.Find, run whole in the worker (it decodes the page images there).
func (r *Runner) FindGiroCode(ctx context.Context, mimeType string, data []byte) (*girocode.Found, error) {
	if r == nil {
		ctx, cancel := runContext(ctx)
		defer cancel()
		return girocode.Find(ctx, mimeType, data)
	}
	resp, _, err := r.call(ctx, &request{Op: "girocode", MIME: mimeType}, [][]byte{data})
	if err != nil {
		return nil, err
	}
	return resp.Found, nil
}

// ParseEInvoicePDF is einvoice.ParsePDF with the PDF read in the worker (the embedded XML is
// parsed here). A worker that dies is an unreadable PDF to the e-invoice reader; one that could
// not be started is ErrUnavailable as it is, so the caller retries rather than give up on the
// invoice's XML.
func (r *Runner) ParseEInvoicePDF(ctx context.Context, data []byte) (*einvoice.Invoice, error) {
	if r == nil {
		return einvoice.ParsePDF(ctx, data)
	}
	return einvoice.ParsePDFWith(ctx, data, func(ctx context.Context, data []byte) (string, []byte, error) {
		resp, out, err := r.call(ctx, &request{Op: "einvoice-xml"}, [][]byte{data})
		var ee *einvoice.Error
		switch {
		case err == nil:
			return resp.Name, file(out, 0), nil
		case ctx.Err() != nil, errors.Is(err, ErrUnavailable), errors.Is(err, einvoice.ErrNotEInvoice), errors.As(err, &ee):
			return "", nil, err
		case errors.Is(err, pdfops.ErrTooLarge):
			return "", nil, &einvoice.Error{Reason: "too_large"}
		}
		return "", nil, &einvoice.Error{Reason: "pdf_unreadable"}
	})
}
