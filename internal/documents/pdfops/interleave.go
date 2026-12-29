package pdfops

import (
	"bytes"
	"context"
	"io"
	"strconv"

	"github.com/pdfcpu/pdfcpu/pkg/api"
)

// Ref is one page of an interleaved document (§9.69): page Page (1-based) of source Src (0 = the
// fronts, 1 = the backs), turned clockwise by Rotate degrees (0, 90, 180 or 270).
type Ref struct {
	Src    int
	Page   int
	Rotate int
}

// Interleave builds one PDF from two in the order of seq: the fronts and backs of a duplex scan
// fed through a simplex sheet feeder in two passes (front 1, back 1, front 2, …). Every page of
// seq must exist; a page may appear at most once; at least one page is needed. Pages left out of
// seq (blank backs) are dropped.
func Interleave(ctx context.Context, fronts, backs []byte, seq []Ref) (out []byte, err error) {
	defer guard(&err)
	if len(seq) == 0 || len(seq) > MaxPages {
		return nil, ErrPages
	}
	for _, d := range [][]byte{fronts, backs} {
		if err := check(d); err != nil {
			return nil, err
		}
	}
	if len(fronts)+len(backs) > MaxBytes || objectCount(fronts)+objectCount(backs) > maxObjects {
		return nil, ErrTooLarge
	}
	nf, wf, _, err := pageWork(ctx, fronts)
	if err != nil {
		return nil, err
	}
	nb, wb, _, err := pageWork(ctx, backs)
	if err != nil {
		return nil, err
	}
	c := conf()
	c.OptimizeResourceDicts = wf+wb <= maxPrunedContent
	if nf+nb > MaxPages {
		return nil, ErrTooLarge
	}
	// Combined page numbers: the fronts first, then the backs.
	sel := make([]string, len(seq))
	seen := map[int]bool{}
	rotate := map[int][]string{}
	for i, r := range seq {
		var n int
		switch {
		case r.Src == 0 && r.Page >= 1 && r.Page <= nf:
			n = r.Page
		case r.Src == 1 && r.Page >= 1 && r.Page <= nb:
			n = nf + r.Page
		default:
			return nil, ErrPages
		}
		if seen[n] {
			return nil, ErrPages
		}
		seen[n] = true
		sel[i] = strconv.Itoa(n)
		switch r.Rotate {
		case 0:
		case 90, 180, 270:
			rotate[r.Rotate] = append(rotate[r.Rotate], strconv.Itoa(i+1))
		default:
			return nil, ErrPages
		}
	}
	var merged bytes.Buffer
	if err := api.MergeRaw(bounded(ctx), []io.ReadSeeker{bytes.NewReader(fronts), bytes.NewReader(backs)}, &merged, false, c); err != nil {
		return nil, classify(err)
	}
	var buf bytes.Buffer
	if err := api.Collect(bounded(ctx), bytes.NewReader(merged.Bytes()), &buf, sel, c); err != nil {
		return nil, classify(err)
	}
	out = buf.Bytes()
	for _, deg := range []int{90, 180, 270} {
		pages := rotate[deg]
		if len(pages) == 0 {
			continue
		}
		var rb bytes.Buffer
		if err := api.Rotate(bounded(ctx), bytes.NewReader(out), &rb, deg, pages, c); err != nil {
			return nil, classify(err)
		}
		out = rb.Bytes()
	}
	return out, nil
}
