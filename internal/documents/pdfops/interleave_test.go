package pdfops_test

import (
	"context"
	"errors"
	"image"
	"math"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
)

// inks reads each page's ink ratio: a synthetic letter with k lines is told apart by it.
func inks(t *testing.T, pdf []byte) ([]float64, []pdfops.Page) {
	t.Helper()
	ps, err := pdfops.Pages(context.Background(), pdf, pdfops.PageOptions{Ink: true})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]float64, len(ps))
	for i, p := range ps {
		if len(p.Inks) > 0 {
			out[i] = p.Inks[0]
		}
	}
	return out, ps
}

func TestInterleave(t *testing.T) {
	ctx := context.Background()
	// Three sheets: fronts carry 4, 8, 12 lines; the backs 6, blank, 10 — scanned in reverse.
	frontImgs := []image.Image{pdftest.Letter(1, 4), pdftest.Letter(2, 8), pdftest.Letter(3, 12)}
	backImgs := []image.Image{pdftest.Letter(6, 6), pdftest.Blank(7), pdftest.Letter(8, 10)}
	fronts := pdftest.Scan(t, frontImgs...)
	reversed := pdftest.Scan(t, backImgs[2], backImgs[1], backImgs[0])
	want, _ := inks(t, pdftest.Scan(t, frontImgs[0], backImgs[0], frontImgs[1], frontImgs[2], backImgs[2]))

	seq := []pdfops.Ref{{Src: 0, Page: 1}, {Src: 1, Page: 3}, {Src: 0, Page: 2}, {Src: 0, Page: 3}, {Src: 1, Page: 1, Rotate: 180}}
	out, err := pdfops.Interleave(ctx, fronts, reversed, seq)
	if err != nil {
		t.Fatal(err)
	}
	got, ps := inks(t, out)
	if len(got) != 5 {
		t.Fatalf("%d pages, want 5", len(got))
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Errorf("page %d ink %.5f, want %.5f (wrong page)", i+1, got[i], want[i])
		}
	}
	for i, p := range ps {
		wantRot := 0
		if i == 4 {
			wantRot = 180
		}
		if p.Rot != wantRot {
			t.Errorf("page %d rotation %d, want %d", i+1, p.Rot, wantRot)
		}
		if p.W < 590 || p.W > 600 || p.H < 835 || p.H > 849 {
			t.Errorf("page %d size %.1fx%.1f, want A4", i+1, p.W, p.H)
		}
	}

	// Same-order backs: back i is backs page i.
	same := pdftest.Scan(t, backImgs...)
	out, err = pdfops.Interleave(ctx, fronts, same, []pdfops.Ref{{Src: 0, Page: 1}, {Src: 1, Page: 1}, {Src: 0, Page: 2},
		{Src: 0, Page: 3}, {Src: 1, Page: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := inks(t, out); math.Abs(got[1]-want[1]) > 1e-9 || math.Abs(got[4]-want[4]) > 1e-9 {
		t.Fatalf("same order: %v, want %v", got, want)
	}

	for name, seq := range map[string][]pdfops.Ref{
		"empty":      nil,
		"missing":    {{Src: 1, Page: 4}},
		"twice":      {{Src: 0, Page: 1}, {Src: 0, Page: 1}},
		"bad source": {{Src: 2, Page: 1}},
		"bad turn":   {{Src: 0, Page: 1, Rotate: 45}},
	} {
		if _, err := pdfops.Interleave(ctx, fronts, same, seq); !errors.Is(err, pdfops.ErrPages) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := pdfops.Interleave(ctx, []byte("junk"), same, seq); !errors.Is(err, pdfops.ErrUnreadable) {
		t.Errorf("junk: %v", err)
	}
}

func TestPageSizes(t *testing.T) {
	pdf := pdftest.ScanSized(t, [][2]float64{{}, pdftest.A5}, pdftest.Letter(1, 3), pdftest.Letter(2, 3))
	_, ps := inks(t, pdf)
	if len(ps) != 2 || ps[0].W < 590 || ps[1].W > 425 || ps[1].W < 415 || ps[1].H < 590 || ps[1].H > 600 {
		t.Fatalf("sizes: %+v", ps)
	}
}
