package pdfops

import (
	"context"
	"sync/atomic"
)

// Bounds on the image bytes decoded, against a file of many images (or one drawn on every page)
// built to make the readers work: every decode is charged its decoded size (or, for a JPEG of
// many scans, its scan work; see jpegWorkBytes) before it runs, and
// past the budget images are left undecoded (Pages counts them, so a page is never taken for
// blank; ShrinkPDF keeps them as they are). An A4 page scanned at 300 dpi is 8.7 MB in gray and
// 26 MB in RGB, so one call reads about 30 gray or 10 colour scans, the first pages of a stack.
const (
	// MaxDecodedImages bounds the image bytes one Pages or ShrinkPDF call decodes (about 2 s of
	// work).
	MaxDecodedImages = 256 << 20
	// RequestDecodedImages bounds them for one request of several calls (several files), when
	// the caller sets it with WithDecodeBudget.
	RequestDecodedImages = 2 * MaxDecodedImages
	// maxKeptImages bounds the decoded image bytes Pages hands back with Images.
	maxKeptImages = 64 << 20
	// encodeWorkPerByte is the re-encoding work (see reencodeWork) a budget of decoded bytes
	// allows: units of about 4 ns, so a request's 512 MB of decoding (about 1 s) comes with as
	// many units of scaling and JPEG encoding (about 2 s), enough for the whole Ladder over four
	// 300-dpi A4 scans with paper grain (more of cleaner ones). A small budget still allows minEncodeWork (about 0.5 s).
	encodeWorkPerByte = 1
	minEncodeWork     = 128 << 20
)

// decodeBudget is the image bytes left to decode, and the re-encoding work left; safe for
// concurrent use.
type decodeBudget struct{ left, work atomic.Int64 }

func newDecodeBudget(n int64) *decodeBudget {
	b := &decodeBudget{}
	b.left.Store(n)
	b.work.Store(max(n*encodeWorkPerByte, minEncodeWork))
	return b
}

// takeWork charges n units of re-encoding work; false (and nothing charged) when fewer are left.
func (b *decodeBudget) takeWork(n int64) bool {
	if b == nil {
		return true
	}
	n = max(n, 1)
	for {
		left := b.work.Load()
		if left < n {
			return false
		}
		if b.work.CompareAndSwap(left, left-n) {
			return true
		}
	}
}

// hasWork tells whether n units of re-encoding work are left, charging nothing.
func (b *decodeBudget) hasWork(n int64) bool {
	return b == nil || b.work.Load() >= max(n, 1)
}

// spendWork charges n units of work done already (what an encoding wrote is known only after it),
// however little is left.
func (b *decodeBudget) spendWork(n int64) {
	if b != nil {
		b.work.Add(-n)
	}
}

// take charges n bytes; false (and nothing charged) when fewer are left.
func (b *decodeBudget) take(n int64) bool {
	if b == nil {
		return true
	}
	n = max(n, 1)
	for {
		left := b.left.Load()
		if left < n {
			return false
		}
		if b.left.CompareAndSwap(left, left-n) {
			return true
		}
	}
}

type budgetKey struct{}

// WithDecodeBudget makes the calls under ctx share one budget of n decoded image bytes, instead
// of MaxDecodedImages each. A ctx that has a budget already keeps it (the outermost caller sets
// what the whole request may cost).
func WithDecodeBudget(ctx context.Context, n int64) context.Context {
	if _, ok := ctx.Value(budgetKey{}).(*decodeBudget); ok {
		return ctx
	}
	return context.WithValue(ctx, budgetKey{}, newDecodeBudget(n))
}

// budgetOf is ctx's shared budget, or a new one of MaxDecodedImages for this call.
func budgetOf(ctx context.Context) *decodeBudget {
	if b, ok := ctx.Value(budgetKey{}).(*decodeBudget); ok {
		return b
	}
	return newDecodeBudget(MaxDecodedImages)
}

// Budget is what a shared decode budget has left: image bytes to decode and re-encoding work.
// A worker process (see package parsebox) runs a call on a copy of the caller's budget and hands
// back what it spent.
type Budget struct{ Bytes, Work int64 }

// BudgetLeft is what the budget WithDecodeBudget set on ctx has left; false when ctx has none.
func BudgetLeft(ctx context.Context) (Budget, bool) {
	b, ok := ctx.Value(budgetKey{}).(*decodeBudget)
	if !ok {
		return Budget{}, false
	}
	return Budget{Bytes: b.left.Load(), Work: b.work.Load()}, true
}

// WithBudgetLeft makes the calls under ctx share a budget of exactly b (no minimum of work, unlike
// WithDecodeBudget): the rest of a caller's budget, continued in another process.
func WithBudgetLeft(ctx context.Context, b Budget) context.Context {
	d := &decodeBudget{}
	d.left.Store(b.Bytes)
	d.work.Store(b.Work)
	return context.WithValue(ctx, budgetKey{}, d)
}

// SpendBudget charges spent to ctx's budget, if it has one, however little is left.
func SpendBudget(ctx context.Context, spent Budget) {
	if b, ok := ctx.Value(budgetKey{}).(*decodeBudget); ok {
		b.left.Add(-max(spent.Bytes, 0))
		b.work.Add(-max(spent.Work, 0))
	}
}
