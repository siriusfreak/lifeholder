package documents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/documents/girocode/qr"
	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestPagesJobRetriesKilledWorker: a parse worker that dies (here one that exits at once, as an
// OOM kill from the pod's pressure would look) is tried again; only the last attempt takes the
// file for too large and completes without facts.
func TestPagesJobRetriesKilledWorker(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	doc, _, err := p.svc.Upload(ctx, p.hh.A, UploadInput{Filename: "scan_0001.pdf", Data: threeLetterStack(t),
		Source: SourceDrive, Visibility: scope.Household})
	if err != nil {
		t.Fatal(err)
	}
	exe, err := exec.LookPath("false")
	if err != nil {
		t.Skip("no false(1)")
	}
	if _, err := parsebox.Enable(parsebox.Options{Executable: exe}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(parsebox.Disable)

	w := NewPagesWorker(p.db, p.blobs, nil, p.outbox, discard)
	sctx := scope.With(ctx, p.hh.A)
	job := func(attempt int) *river.Job[PagesArgs] {
		return &river.Job[PagesArgs]{JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: 3},
			Args: PagesArgs{ScopedArgs: jobs.Scoped(p.hh.A), DocumentID: doc.ID}}
	}
	if err := w.Work(sctx, job(1)); !errors.Is(err, parsebox.ErrStopped) {
		t.Fatalf("first attempt: %v", err)
	}
	if err := w.Work(sctx, job(3)); err != nil {
		t.Fatalf("last attempt: %v", err)
	}
	if got := p.get(t, p.hh.A, doc.ID); got.PagesState != nil || got.PagesProposal != nil {
		t.Fatalf("facts from a dead worker: %+v", got)
	}
}

// TestParseUnavailableIsNoAnswer: when no parse worker can be started, nothing about the file is
// stored for good. A PDF's e-invoice check fails the extraction for a retry (no paid LLM call in
// place of an invoice's exact XML); a scan's GiroCode search leaves it unchecked (not «no code»),
// the backfill stops with an error and leaves it so, and a later run with workers finds the code.
func TestParseUnavailableIsNoAnswer(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	pdfDoc := p.upload(t, p.hh.A, invoiceScan(t), scope.Private)
	code, err := qr.Encode([]byte(testEPC), qr.LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, code.Image(4, 4)); err != nil {
		t.Fatal(err)
	}
	pngDoc, _, err := p.svc.Upload(ctx, p.hh.A, UploadInput{Filename: "rechnung.png", Data: img.Bytes(), Visibility: scope.Private})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parsebox.Enable(parsebox.Options{Executable: t.TempDir() + "/missing"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(parsebox.Disable)

	ex := &fakeExtractor{res: &llm.Extraction{JSON: json.RawMessage(invoiceExtraction), Provider: "anthropic", Model: "m"}}
	w := p.extractWorker(ex)
	sctx := scope.With(ctx, p.hh.A)
	job := &river.Job[ExtractArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 3},
		Args: ExtractArgs{ScopedArgs: jobs.Scoped(p.hh.A), DocumentID: pdfDoc.ID}}
	if err := w.Work(sctx, job); err == nil || len(ex.reqs) != 0 {
		t.Fatalf("pdf without a worker: %v, %d LLM calls", err, len(ex.reqs))
	}
	if got := p.get(t, p.hh.A, pdfDoc.ID); got.Status == StatusExtracted {
		t.Fatal("pdf extracted without a worker")
	}

	p.extract(t, p.hh.A, pngDoc.ID, ex)
	checked := func() bool {
		var at *time.Time
		if err := p.db.InScope(ctx, p.hh.A, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT epc_checked_at FROM documents WHERE id = $1`, pngDoc.ID).Scan(&at)
		}); err != nil {
			t.Fatal(err)
		}
		return at != nil
	}
	if got := p.get(t, p.hh.A, pngDoc.ID); got.Status != StatusExtracted || len(got.EPC) != 0 || checked() {
		t.Fatalf("png without a worker: status %s, epc %d bytes, checked %v", got.Status, len(got.EPC), checked())
	}

	epc := NewEPCWorker(p.db, p.blobs, p.outbox, discard)
	if _, err := epc.scan(ctx, p.hh.A, 10); !errors.Is(err, parsebox.ErrUnavailable) || checked() {
		t.Fatalf("backfill without a worker: %v, checked %v", err, checked())
	}
	parsebox.Disable()
	if found, err := epc.scan(ctx, p.hh.A, 10); err != nil || found != 1 || !checked() {
		t.Fatalf("backfill: found %d, %v", found, err)
	}
}
