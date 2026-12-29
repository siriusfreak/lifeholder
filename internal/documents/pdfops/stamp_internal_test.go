package pdfops

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
)

// testStampDesc is the share module's stamp.
const testStampDesc = "fontname:Helvetica, points:28, scalefactor:0.85 rel, diagonal:1, opacity:0.3, fillcolor:#b00000, rendermode:0"

func TestStamp(t *testing.T) {
	ctx := context.Background()
	src := onePage(stream("", []byte("BT ET"), false), "")
	out, err := Stamp(ctx, src, "Nur für Hausverwaltung Müller, 21.11.2026", testStampDesc)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) <= len(src) {
		t.Fatalf("stamped pdf not bigger: %d <= %d", len(out), len(src))
	}
	n, err := api.PageCount(ctx, bytes.NewReader(out), conf())
	if err != nil || n != 1 {
		t.Fatalf("pages = %d, %v", n, err)
	}
	if _, err := Stamp(ctx, []byte("not a pdf"), "x", testStampDesc); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("garbage: %v", err)
	}
	// A broken description is the caller's error, and never quotes the stamp.
	if _, err := Stamp(ctx, src, "Nur für Müller", "fontname:Nope, points:-1, bogus:1"); err == nil ||
		strings.Contains(err.Error(), "Müller") {
		t.Fatalf("bad description: %v", err)
	}
}

// A shared document of 200 KB whose page's /Annots reach one packed object of 30 MB of tiny
// tokens took pdfcpu 1.2 GB of heap to stamp (the share module stamped it in the main process,
// with pdfcpu's own limits only). pdfcpu's validation parses what a page's /Annots reach, so the
// objects are checked before it: Stamp, Inspect and every page operation refuse it at once.
func TestStampRefusesPackedBomb(t *testing.T) {
	body := "[" + strings.Repeat("[]", (30<<20)/2) + "]"
	data := packedPDFKey("/Annots", " ", []string{body})
	if len(data) > 256<<10 {
		t.Fatalf("%d bytes", len(data))
	}
	var err error
	peak, alloc, took := cost(func() { _, err = Stamp(context.Background(), data, "Nur für X", testStampDesc) })
	within(t, "Stamp", peak, alloc, took, 64<<20, time.Second)
	if err != ErrTooLarge {
		t.Fatalf("Stamp: %v, want ErrTooLarge", err)
	}
	peak, alloc, took = cost(func() { _, err = Inspect(context.Background(), data) })
	within(t, "Inspect", peak, alloc, took, 64<<20, time.Second)
	if err != ErrTooLarge {
		t.Fatalf("Inspect: %v, want ErrTooLarge", err)
	}
	refusedEverywhere(t, data, 64<<20, time.Second)
}
