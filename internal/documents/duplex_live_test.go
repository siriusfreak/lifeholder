package documents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The shape of the pair that motivated §9.69 (synthetic pages, made-up times): two 8-page Drive
// scans a minute apart, both already extracted, imported before the pages job kept page facts (no
// page count, no facts), the backs scanned last back first with blank backs at file pages 1, 4
// and 5 and their own blank-pages proposal. The backfill after deploy queues the detector, which
// proposes the pair and merges nothing.
func TestDuplexBackfillLivePairShape(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	// Sheets 1–8; reversed backs file page k is sheet 9−k, so blank backs 1, 4, 5 are sheets 8, 5, 4.
	st := newStack(40, true, true, true, false, false, true, true, false)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	prop, _ := json.Marshal(PageProposal{Pages: 8, Parts: []PagePart{{Pages: []int{2, 3, 6, 7, 8}}}, Drop: []int{1, 4, 5},
		Blank: []int{1, 4, 5}, Source: "llm", CreatedAt: time.Now()})
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE documents SET status = 'extracted', extracted = $2 WHERE id = ANY($1)`,
			[]uuid.UUID{fronts.ID, backs.ID}, json.RawMessage(sampleExtraction)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE documents SET pages_state = 'proposed', pages_proposal = $2 WHERE id = $1`, backs.ID, prop)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, f.db, &DuplexBackfillWorker{svc: f.svc}, DuplexBackfillArgs{ScopedArgs: jobs.Scoped(s)}, nil); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	// Run every detector job the backfill queued, in queue order.
	f.jobs.mu.Lock()
	var queued []DuplexArgs
	for _, a := range f.jobs.args {
		if d, ok := a.(DuplexArgs); ok {
			queued = append(queued, d)
		}
	}
	f.jobs.mu.Unlock()
	if len(queued) != 2 {
		t.Fatalf("backfill queued %d detector runs, want 2", len(queued))
	}
	for _, d := range queued {
		f.detect(t, s, d.DocumentID)
	}
	ps := f.open(t, s)
	if len(ps) != 1 {
		t.Fatalf("%d proposals, want 1", len(ps))
	}
	p := ps[0]
	if p.FrontsID != fronts.ID || p.BacksID != backs.ID || p.Order != OrderReversed || p.Pages != 8 ||
		fmt.Sprint(p.DropBacks) != "[1 4 5]" || p.Origin != OriginAuto || p.PairScore < 3 {
		t.Fatalf("pair = %+v", p)
	}
	// Proposal only: both scans stay live and unchanged, no merged document, no merge job.
	for _, id := range []uuid.UUID{fronts.ID, backs.ID} {
		if d := f.get(t, s, id); d.Status != StatusExtracted {
			t.Fatalf("source %s after the backfill", d.Status)
		}
	}
	if d := f.get(t, s, backs.ID); d.PagesState == nil || *d.PagesState != PagesProposed {
		t.Fatal("the backfill touched the backs' blank-pages proposal")
	}
	var docs int
	_ = f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM documents WHERE owner_id = lh_user_id()`).Scan(&docs)
	})
	if docs != 2 {
		t.Fatalf("%d documents after the backfill", docs)
	}
	f.jobs.mu.Lock()
	for _, a := range f.jobs.args {
		if _, ok := a.(DuplexApplyArgs); ok {
			t.Error("the backfill queued a merge")
		}
	}
	f.jobs.mu.Unlock()
	if d, _, _ := f.svc.Detail(ctx, s, backs.ID); d.Duplex == nil || d.Duplex.Role != "backs" || d.Duplex.State != PairProposed {
		t.Fatalf("backs duplex = %+v", d.Duplex)
	}
	// The merge of this shape interleaves 8 fronts with the 5 backs that carry ink.
	merged, _, err := f.svc.MergeDuplex(ctx, s, p.ID, DuplexPlan{Order: p.Order, DropBacks: p.DropBacks})
	if err != nil {
		t.Fatal(err)
	}
	samePages(t, f.file(t, s, merged.ID), st.merged(t))
}

// The backs' blank-pages card is obsolete while the pair is open; if the owner cleans the backs
// up anyway (accepts that proposal), the pair no longer stands for the files and goes stale: the
// card disappears and merging answers stale.
func TestDuplexStaleWhenBacksCleanedUp(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	st := newStack(41, true, false, true)
	f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	f.detect(t, s, backs.ID)
	ps := f.open(t, s)
	if len(ps) != 1 {
		t.Fatalf("%d proposals", len(ps))
	}
	// Reversed backs of sheets 3, 2, 1: file page 2 (sheet 2) is the blank one.
	if _, err := f.svc.AcceptPages(ctx, s, backs.ID, PagePlan{Parts: []PagePart{{Pages: []int{1, 3}}}, Drop: []int{2}}); err != nil {
		t.Fatal(err)
	}
	if got := f.open(t, s); len(got) != 0 {
		t.Fatalf("a pair of changed scans is still open: %+v", got)
	}
	if p, _ := f.svc.DuplexPairOf(ctx, s, ps[0].ID); p.State != PairStale {
		t.Fatalf("pair state %s", p.State)
	}
	if d, _, _ := f.svc.Detail(ctx, s, backs.ID); d.Duplex != nil {
		t.Fatalf("backs still show the pair: %+v", d.Duplex)
	}
	if _, _, err := f.svc.MergeDuplex(ctx, s, ps[0].ID, DuplexPlan{Order: ps[0].Order}); err == nil {
		t.Fatal("a stale pair merged")
	}
}

// Deleting the merged document by hand is «Разъединить»: the scans come back with their links and
// the backs' blank-pages proposal, and the pair is undone.
func TestDuplexDeleteMergedRestores(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	st := newStack(42, true, false, true)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	f.pages(t, s, fronts.ID)
	f.pages(t, s, backs.ID)
	booking := uuid.New()
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
			to_id, role, manual) VALUES ($1, $2, 'household', 'document', $3, 'transaction', $4, 'evidence', true)`,
			s.UserID, s.HouseholdID, backs.ID, booking)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.detect(t, s, backs.ID)
	ps := f.open(t, s)
	if len(ps) != 1 {
		t.Fatalf("%d proposals", len(ps))
	}
	merged, _, err := f.svc.MergeDuplex(ctx, s, ps[0].ID, DuplexPlan{Order: ps[0].Order, DropBacks: ps[0].DropBacks})
	if err != nil {
		t.Fatal(err)
	}
	// A retired scan of the merge holds the undo record: it goes only after «Разъединить».
	if err := f.svc.Delete(ctx, s, backs.ID); !errors.Is(err, ErrDuplexSource) {
		t.Fatalf("delete a merged source: %v", err)
	}
	if c, body := f.duplexHTTP(t, s, "DELETE", "/api/documents/"+fronts.ID.String(), ""); c != 409 || code(body) != "duplex_source" {
		t.Fatalf("delete a merged source over HTTP = %d %v", c, body)
	}
	if err := f.svc.Delete(ctx, s, merged.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{fronts.ID, backs.ID} {
		if d := f.get(t, s, id); d.Status == StatusMerged || d.Status == StatusSplit {
			t.Fatalf("source %s after deleting the merged document", d.Status)
		}
	}
	if d := f.get(t, s, backs.ID); d.PagesState == nil || *d.PagesState != PagesProposed {
		t.Fatal("the backs' blank-pages proposal did not come back")
	}
	var from uuid.UUID
	_ = f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT from_id FROM evidence_links WHERE to_id = $1 AND role = 'evidence'`, booking).Scan(&from)
	})
	if from != backs.ID {
		t.Fatalf("the manual link is on %s, want the backs", from)
	}
	if p, _ := f.svc.DuplexPairOf(ctx, s, ps[0].ID); p.State != PairUndone {
		t.Fatalf("pair state %s", p.State)
	}
}

// A merge that reused a document the owner held already (insertDocument found the same bytes):
// the undo keeps that document, but deleting it by hand still deletes it, after the scans came back.
func TestDuplexDeleteReusedMerged(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	st := newStack(43, true, false, true)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	p, err := f.svc.CreateDuplex(ctx, s, fronts.ID, backs.ID, OriginManual)
	if err != nil {
		t.Fatal(err)
	}
	merged, _, err := f.svc.MergeDuplex(ctx, s, p.ID, DuplexPlan{Order: p.Order, DropBacks: p.DropBacks})
	if err != nil {
		t.Fatal(err)
	}
	// Byte-identical merges are not reproducible in a test (the writer stamps the file): mark the
	// merge as one that reused an existing document.
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE document_duplex_pairs SET prev = jsonb_set(prev, '{reused}', 'true') WHERE id = $1`, p.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, s, merged.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, s, merged.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the reused merged document survived its delete: %v", err)
	}
	for _, id := range []uuid.UUID{fronts.ID, backs.ID} {
		if d := f.get(t, s, id); d.Status == StatusMerged {
			t.Fatal("a scan stayed merged")
		}
	}
	if p, _ := f.svc.DuplexPairOf(ctx, s, p.ID); p.State != PairUndone {
		t.Fatalf("pair state %s", p.State)
	}
}

// run_job's documents.find_duplex queues the caller's own backfill (proposals only).
func TestDuplexFindTrigger(t *testing.T) {
	f := newDuplexFixture(t)
	m := &Module{svc: f.svc}
	ts := m.Triggers()
	if len(ts) != 1 || ts[0].Name != "documents.find_duplex" {
		t.Fatalf("triggers = %+v", ts)
	}
	if _, err := ts[0].Run(context.Background(), f.hh.A, jobctl.Args{}); err != nil {
		t.Fatal(err)
	}
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	n := 0
	for _, a := range f.jobs.args {
		if b, ok := a.(DuplexBackfillArgs); ok && b.Scope().UserID == f.hh.A.UserID {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d backfill runs queued", n)
	}
}
