package documents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Synthetic duplex scans (§9.69): letters with distinct line counts (told apart by ink), blank
// backs, file names in the scanner's time pattern at made-up times.

// duplexExtractor answers the page schema per file: facts[sha] are the verdicts of each page.
type duplexExtractor struct {
	mu    sync.Mutex
	facts map[[32]byte][]map[string]any
	calls int
}

func (e *duplexExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls++
	if req.Task != PagesTask {
		return &llm.Extraction{JSON: json.RawMessage(sampleExtraction), Provider: "anthropic", Model: "m"}, nil
	}
	data := req.Attachments[0].Data
	vs, ok := e.facts[sha256.Sum256(data)]
	if !ok {
		info, err := pdfops.Inspect(context.Background(), data)
		if err != nil {
			return nil, err
		}
		for i := 1; i <= info.Pages; i++ {
			vs = append(vs, verdict(i, i == 1, nil, nil))
		}
	}
	js, _ := json.Marshal(map[string]any{"pages": vs})
	return &llm.Extraction{JSON: js, Provider: "anthropic", Model: "claude-haiku"}, nil
}

func verdict(n int, first bool, printed, total *int) map[string]any {
	return map[string]any{"page": n, "blank": false, "first_page": first, "sender": nil, "date": nil, "title": nil,
		"printed_page": printed, "printed_total": total, "starts_mid_sentence": false, "ends_mid_sentence": false,
		"upside_down": false}
}

// sheetStack is a synthetic stack: fronts and backs (sheet order) and the expected merged pages.
type sheetStack struct {
	fronts, backs []image.Image // backs[i] nil = blank back
	seed          uint64
}

func newStack(seed uint64, backs ...bool) sheetStack {
	s := sheetStack{seed: seed}
	for i, two := range backs {
		s.fronts = append(s.fronts, pdftest.Letter(seed*100+uint64(i), 3+4*i))
		if two {
			s.backs = append(s.backs, pdftest.Letter(seed*100+50+uint64(i), 5+4*i))
		} else {
			s.backs = append(s.backs, nil)
		}
	}
	return s
}

func (s sheetStack) frontsPDF(t *testing.T) []byte { return pdftest.Scan(t, s.fronts...) }

// backsPDF scans the backs, reversed (a flipped face-down stack) or in sheet order.
func (s sheetStack) backsPDF(t *testing.T, reversed bool) []byte {
	imgs := make([]image.Image, len(s.backs))
	for i, b := range s.backs {
		if b == nil {
			b = pdftest.Blank(s.seed*1000 + uint64(i))
		}
		imgs[i] = b
	}
	if reversed {
		slices.Reverse(imgs)
	}
	return pdftest.Scan(t, imgs...)
}

// merged is the expected merged document (fronts and non-blank backs in sheet order).
func (s sheetStack) merged(t *testing.T) []byte {
	var imgs []image.Image
	for i := range s.fronts {
		imgs = append(imgs, s.fronts[i])
		if s.backs[i] != nil {
			imgs = append(imgs, s.backs[i])
		}
	}
	return pdftest.Scan(t, imgs...)
}

func pageInks(t *testing.T, pdf []byte) []float64 {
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
	return out
}

func samePages(t *testing.T, got, want []byte) {
	t.Helper()
	g, w := pageInks(t, got), pageInks(t, want)
	if len(g) != len(w) {
		t.Fatalf("%d pages, want %d", len(g), len(w))
	}
	for i := range g {
		if math.Abs(g[i]-w[i]) > 1e-9 {
			t.Fatalf("page %d is not the expected page (ink %.5f vs %.5f)", i+1, g[i], w[i])
		}
	}
}

// scanName is a scanner file name at base+offset (made-up times).
func scanName(offset time.Duration) string {
	base := time.Date(2031, 3, 4, 9, 15, 0, 0, time.UTC)
	return base.Add(offset).Format("20060102150405") + "_001.pdf"
}

type duplexFixture struct {
	*paperFixture
	ex *duplexExtractor
}

func newDuplexFixture(t *testing.T) *duplexFixture {
	return &duplexFixture{paperFixture: newPaperFixture(t), ex: &duplexExtractor{facts: map[[32]byte][]map[string]any{}}}
}

func (f *duplexFixture) scan(t *testing.T, s scope.Scope, name string, data []byte, v scope.Visibility) Document {
	t.Helper()
	d, created, err := f.svc.Upload(context.Background(), s, UploadInput{Filename: name, Data: data, Source: SourceDrive, Visibility: v})
	if err != nil || !created {
		t.Fatalf("upload %s: %v", name, err)
	}
	return d
}

// pages runs the pages job (which queues the detector for scanner output).
func (f *duplexFixture) pages(t *testing.T, s scope.Scope, id uuid.UUID) {
	t.Helper()
	w := NewPagesWorker(f.db, f.blobs, f.ex, f.outbox, discard)
	w.jobs = f.jobs
	if _, err := jobstest.Run(t, f.db, w, PagesArgs{ScopedArgs: jobs.Scoped(s), DocumentID: id}, nil); err != nil {
		t.Fatalf("pages: %v", err)
	}
}

func (f *duplexFixture) detect(t *testing.T, s scope.Scope, id uuid.UUID) {
	t.Helper()
	if _, err := jobstest.Run(t, f.db, NewDuplexWorker(f.svc), DuplexArgs{ScopedArgs: jobs.Scoped(s), DocumentID: id}, nil); err != nil {
		t.Fatalf("duplex: %v", err)
	}
}

func (f *duplexFixture) open(t *testing.T, s scope.Scope) []DuplexPair {
	t.Helper()
	ps, err := f.svc.DuplexPairs(context.Background(), s, PairProposed)
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func (f *duplexFixture) duplexQueued(id uuid.UUID) bool {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	for _, a := range f.jobs.args {
		if d, ok := a.(DuplexArgs); ok && d.DocumentID == id {
			return true
		}
	}
	return false
}

func (f *duplexFixture) jobsFor(id uuid.UUID) (extract, pages int) {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	for _, a := range f.jobs.args {
		switch x := a.(type) {
		case ExtractArgs:
			if x.DocumentID == id {
				extract++
			}
		case PagesArgs:
			if x.DocumentID == id {
				pages++
			}
		}
	}
	return extract, pages
}

func TestDuplexDetectMergeUndo(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	// Four sheets: a three-page letter on sheets 1–2 (its last back blank), another on 3–4.
	st := newStack(1, true, false, true, false)
	frontsPDF, backsPDF := st.frontsPDF(t), st.backsPDF(t, true)
	// The page model reads the printed numbers: fronts 1/3, 3/3, 1/3, 3/3; backs (reversed file
	// order: sheet 4, 3, 2, 1) blank, 2/3, blank, 2/3.
	f.ex.facts[sha256.Sum256(frontsPDF)] = []map[string]any{verdict(1, true, ip(1), ip(3)), verdict(2, false, ip(3), ip(3)),
		verdict(3, true, ip(1), ip(3)), verdict(4, false, ip(3), ip(3))}
	f.ex.facts[sha256.Sum256(backsPDF)] = []map[string]any{verdict(1, false, nil, nil), verdict(2, false, ip(2), ip(3)),
		verdict(3, false, nil, nil), verdict(4, false, ip(2), ip(3))}

	fronts := f.scan(t, s, scanName(0), frontsPDF, scope.Household)
	f.pages(t, s, fronts.ID)
	if !f.duplexQueued(fronts.ID) {
		t.Fatal("the pages job did not queue the detector for a scan")
	}
	f.detect(t, s, fronts.ID)
	if len(f.open(t, s)) != 0 {
		t.Fatal("a pair without its second half")
	}
	backs := f.scan(t, s, scanName(time.Minute), backsPDF, scope.Household)
	f.pages(t, s, backs.ID)
	if got := f.get(t, s, backs.ID); got.PagesState == nil || *got.PagesState != PagesProposed {
		t.Fatal("the backs got no blank-pages proposal")
	}
	// Extract both halves, as production does before the pair is accepted.
	f.extract(t, s, fronts.ID, okExtractor())
	f.extract(t, s, backs.ID, okExtractor())
	f.detect(t, s, backs.ID)
	ps := f.open(t, s)
	if len(ps) != 1 {
		t.Fatalf("%d proposals", len(ps))
	}
	p := ps[0]
	if p.FrontsID != fronts.ID || p.BacksID != backs.ID || p.Order != OrderReversed || p.Confidence != ConfidenceHigh ||
		fmt.Sprint(p.DropBacks) != "[1 3]" || p.Origin != OriginAuto || p.Pages != 4 {
		t.Fatalf("pair = %+v", p)
	}
	if d, _, _ := f.svc.Detail(ctx, s, backs.ID); d.Duplex == nil || d.Duplex.Role != "backs" || d.Duplex.PairID != p.ID {
		t.Fatalf("backs duplex = %+v", d.Duplex)
	}
	// Running the detector again (the other half) makes no second proposal.
	f.detect(t, s, fronts.ID)
	if len(f.open(t, s)) != 1 {
		t.Fatal("a second proposal")
	}

	// A changed file answers stale.
	if _, _, err := f.svc.MergeDuplex(ctx, s, p.ID, DuplexPlan{Order: OrderReversed, FrontsSHA: fmt.Sprintf("%064x", 1)}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale sha: %v", err)
	}

	frontsState := f.get(t, s, fronts.ID).PagesState
	merged, created, err := f.svc.MergeDuplex(ctx, s, p.ID, DuplexPlan{Order: p.Order, DropBacks: p.DropBacks,
		FrontsSHA: fmt.Sprintf("%x", fronts.SHA256), BacksSHA: fmt.Sprintf("%x", backs.SHA256)})
	if err != nil || !created {
		t.Fatalf("merge: %v %v", created, err)
	}
	samePages(t, f.file(t, s, merged.ID), st.merged(t))
	if merged.Visibility != scope.Household || merged.Source != SourceDrive || merged.PageCount == nil || *merged.PageCount != 6 {
		t.Fatalf("merged = %+v", merged)
	}
	for _, id := range []uuid.UUID{fronts.ID, backs.ID} {
		if d := f.get(t, s, id); d.Status != StatusMerged {
			t.Fatalf("source %s", d.Status)
		}
	}
	if d := f.get(t, s, backs.ID); *d.PagesState != PagesAccepted {
		t.Fatal("the backs' proposal was not consumed")
	}
	if e, pg := f.jobsFor(merged.ID); e != 1 || pg != 1 {
		t.Fatalf("merged document: %d extract and %d pages jobs, want 1 and 1", e, pg)
	}
	l, _ := f.svc.LineageOf(ctx, s, merged.ID)
	if len(l.From) != 2 {
		t.Fatalf("lineage = %+v", l)
	}
	var facts json.RawMessage
	_ = f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT page_facts FROM documents WHERE id = $1`, merged.ID).Scan(&facts)
	})
	if mf := factsOf(facts); mf == nil || len(mf.Pages) != 6 || len(mf.blanks()) != 0 {
		t.Fatalf("merged facts = %s", facts)
	}
	// Idempotent: accepting again answers the same document.
	again, created, err := f.svc.MergeDuplex(ctx, s, p.ID, DuplexPlan{Order: p.Order})
	if err != nil || created || again.ID != merged.ID {
		t.Fatalf("second accept: %v %v %v", again.ID, created, err)
	}
	if prof, _ := f.svc.ScanProfileOf(ctx, s); prof.Accepted != 1 || prof.Flipped != 0 {
		t.Fatalf("profile counters = %+v", prof)
	}

	srcs, err := f.svc.UndoDuplex(ctx, s, p.ID)
	if err != nil || len(srcs) != 2 {
		t.Fatalf("undo: %v", err)
	}
	if _, err := f.svc.Get(ctx, s, merged.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("the merged document survived the undo")
	}
	for _, d := range srcs {
		if d.Status != StatusExtracted {
			t.Fatalf("source after undo: %s", d.Status)
		}
	}
	if d := f.get(t, s, backs.ID); d.PagesState == nil || *d.PagesState != PagesProposed || proposalOf(d.PagesProposal) == nil {
		t.Fatal("the backs' blank-pages proposal did not come back")
	}
	if d := f.get(t, s, fronts.ID); fmt.Sprint(deref(d.PagesState)) != fmt.Sprint(deref(frontsState)) {
		t.Fatalf("fronts pages state = %v, was %v", deref(d.PagesState), deref(frontsState))
	}
	p2, _ := f.svc.DuplexPairOf(ctx, s, p.ID)
	if p2.State != PairUndone {
		t.Fatalf("pair state %s", p2.State)
	}
	// Undone sticks: never proposed again.
	f.detect(t, s, backs.ID)
	if len(f.open(t, s)) != 0 {
		t.Fatal("an undone pair was proposed again")
	}
}

func TestDuplexSameOrderBacksFirstAndVisibility(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	st := newStack(2, true, true, false)
	frontsPDF, backsPDF := st.frontsPDF(t), st.backsPDF(t, false)
	// Same-order backs: markers fit only that way (a letter of five pages on three sheets).
	f.ex.facts[sha256.Sum256(frontsPDF)] = []map[string]any{verdict(1, true, ip(1), ip(5)), verdict(2, false, ip(3), ip(5)),
		verdict(3, false, ip(5), ip(5))}
	f.ex.facts[sha256.Sum256(backsPDF)] = []map[string]any{verdict(1, false, ip(2), ip(5)), verdict(2, false, ip(4), ip(5)),
		verdict(3, false, nil, nil)}
	// The backs arrive first (another Drive poll); the fronts are private.
	backs := f.scan(t, s, scanName(90*time.Second), backsPDF, scope.Household)
	f.pages(t, s, backs.ID)
	f.detect(t, s, backs.ID)
	fronts := f.scan(t, s, scanName(0), frontsPDF, scope.Private)
	f.pages(t, s, fronts.ID)
	f.detect(t, s, fronts.ID)
	ps := f.open(t, s)
	if len(ps) != 1 || ps[0].FrontsID != fronts.ID || ps[0].Order != OrderSame || fmt.Sprint(ps[0].DropBacks) != "[3]" {
		t.Fatalf("pairs = %+v", ps)
	}
	// The spouse sees no pair, not even of the shared backs.
	if spouse := f.open(t, f.hh.B); len(spouse) != 0 {
		t.Fatal("the spouse sees a pair")
	}
	if _, err := f.svc.DuplexPairOf(ctx, f.hh.B, ps[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse reads the pair: %v", err)
	}
	if _, _, err := f.svc.MergeDuplex(ctx, f.hh.B, ps[0].ID, DuplexPlan{Order: OrderSame}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse merges: %v", err)
	}
	if d, _, _ := f.svc.Detail(ctx, f.hh.B, backs.ID); d.Duplex != nil {
		t.Fatal("the spouse sees the duplex ref")
	}
	// Flipping the proposed order counts as flipped; private + household gives a private result.
	merged, _, err := f.svc.MergeDuplex(ctx, s, ps[0].ID, DuplexPlan{Order: OrderSame, DropBacks: ps[0].DropBacks})
	if err != nil {
		t.Fatal(err)
	}
	samePages(t, f.file(t, s, merged.ID), st.merged(t))
	if merged.Visibility != scope.Private {
		t.Fatalf("merged visibility %s", merged.Visibility)
	}
}

func TestDuplexNonPairs(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mk := func(seed uint64, reversed bool, backs ...bool) ([]byte, []byte) {
		st := newStack(seed, backs...)
		return st.frontsPDF(t), st.backsPDF(t, reversed)
	}
	run := func(s scope.Scope, ids ...uuid.UUID) {
		for _, id := range ids {
			f.pages(t, s, id)
		}
		for _, id := range ids {
			f.detect(t, s, id)
		}
	}

	// Unequal counts.
	fr, _ := mk(10, true, true, false, true)
	_, bk := mk(11, true, true, false)
	d1 := f.scan(t, a, scanName(0), fr, scope.Household)
	d2 := f.scan(t, a, scanName(time.Minute), bk, scope.Household)
	run(a, d1.ID, d2.ID)
	// Too far apart (20 minutes, window 10).
	fr, bk = mk(12, true, true, false, true)
	d3 := f.scan(t, a, scanName(time.Hour), fr, scope.Household)
	d4 := f.scan(t, a, scanName(time.Hour+20*time.Minute), bk, scope.Household)
	run(a, d3.ID, d4.ID)
	// A scan in between: fronts, another scan, backs.
	fr, bk = mk(13, true, true, false, true)
	other, _ := mk(14, true, true, true)
	d5 := f.scan(t, a, scanName(2*time.Hour), fr, scope.Household)
	d6 := f.scan(t, a, scanName(2*time.Hour+time.Minute), other, scope.Household)
	d7 := f.scan(t, a, scanName(2*time.Hour+2*time.Minute), bk, scope.Household)
	run(a, d5.ID, d7.ID)
	// Unrelated documents with the same page count, no blank backs, four minutes apart.
	fr, _ = mk(15, true, true, true)
	fr2, _ := mk(16, true, true, true)
	d8 := f.scan(t, a, scanName(3*time.Hour), fr, scope.Household)
	d9 := f.scan(t, a, scanName(3*time.Hour+4*time.Minute), fr2, scope.Household)
	run(a, d8.ID, d9.ID)
	// Two Drive PDFs off the scanner's name pattern imported in the same poll (seconds apart), the
	// second with a blank page: not scanner output, so the import times never pair them.
	fr, bk = mk(20, true, true, false, true)
	n1 := f.scan(t, a, "Rechnung.pdf", fr, scope.Household)
	n2 := f.scan(t, a, "Vertrag.pdf", bk, scope.Household)
	run(a, n1.ID, n2.ID)
	if f.duplexQueued(n1.ID) || f.duplexQueued(n2.ID) {
		t.Fatal("the pages job queued the detector for a PDF off the name pattern")
	}
	if n, err := f.svc.queueDuplexBackfill(ctx, a, time.Now().Add(-time.Hour)); err != nil || f.duplexQueued(n1.ID) || f.duplexQueued(n2.ID) {
		t.Fatalf("backfill queued a PDF off the name pattern (%d, %v)", n, err)
	}
	if ps := f.open(t, a); len(ps) != 0 {
		t.Fatalf("non-pairs proposed: %+v", ps)
	}
	_ = d6

	// Another owner: the spouse's backs a minute after A's fronts are never paired with them.
	fr, bk = mk(17, true, true, false, true)
	a1 := f.scan(t, a, scanName(4*time.Hour), fr, scope.Household)
	b1 := f.scan(t, b, scanName(4*time.Hour+time.Minute), bk, scope.Household)
	run(a, a1.ID)
	run(b, b1.ID)
	if len(f.open(t, a)) != 0 || len(f.open(t, b)) != 0 {
		t.Fatal("scans of two owners were paired")
	}
	// The spouse cannot pair A's shared document by hand either.
	if _, err := f.svc.CreateDuplex(ctx, b, a1.ID, b1.ID, OriginManual); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-owner manual pair: %v", err)
	}

	// A retired source: merged into something else first.
	fr, bk = mk(18, true, true, false, true)
	r1 := f.scan(t, a, scanName(5*time.Hour), fr, scope.Household)
	r2 := f.scan(t, a, scanName(5*time.Hour+time.Minute), bk, scope.Household)
	f.pages(t, a, r1.ID)
	f.pages(t, a, r2.ID)
	if _, err := f.svc.Merge(ctx, a, r1.ID, d9.ID); err != nil {
		t.Fatal(err)
	}
	f.detect(t, a, r2.ID)
	if len(f.open(t, a)) != 0 {
		t.Fatal("a retired source was paired")
	}

	// A dismissed pair sticks.
	fr, bk = mk(19, true, true, false, true)
	x1 := f.scan(t, a, scanName(6*time.Hour), fr, scope.Household)
	x2 := f.scan(t, a, scanName(6*time.Hour+time.Minute), bk, scope.Household)
	run(a, x1.ID, x2.ID)
	ps := f.open(t, a)
	if len(ps) != 1 {
		t.Fatalf("%d proposals for a real pair", len(ps))
	}
	if _, err := f.svc.DismissDuplex(ctx, a, ps[0].ID); err != nil {
		t.Fatal(err)
	}
	f.detect(t, a, x1.ID)
	f.detect(t, a, x2.ID)
	if len(f.open(t, a)) != 0 {
		t.Fatal("a dismissed pair came back")
	}
	// By hand the owner can still pair them (the dismissal was the detector's).
	if p, err := f.svc.CreateDuplex(ctx, a, x1.ID, x2.ID, OriginManual); err != nil || p.State != PairProposed || p.Origin != OriginManual {
		t.Fatalf("manual pair: %+v %v", p, err)
	}
}

// fakeCarrier and fakeReopener stand in for cases and tasks.
type fakeCarrier struct{ carried, returned map[uuid.UUID]uuid.UUID }

func (*fakeCarrier) CarrierName() string { return "fake" }
func (c *fakeCarrier) CarrySubject(_ context.Context, _ pgx.Tx, _ string, from, to uuid.UUID, _ scope.Visibility) (map[uuid.UUID]scope.Visibility, error) {
	id := uuid.New()
	c.carried[id] = from
	return map[uuid.UUID]scope.Visibility{id: scope.Household}, nil
}
func (c *fakeCarrier) ReturnSubject(_ context.Context, _ pgx.Tx, _ string, items map[uuid.UUID]scope.Visibility, to uuid.UUID, _ scope.Visibility) error {
	for id := range items {
		c.returned[id] = to
	}
	return nil
}
func (*fakeCarrier) SetSubjectVisibility(context.Context, pgx.Tx, string, uuid.UUID, scope.Visibility) error {
	return nil
}
func (*fakeCarrier) DeleteSubject(context.Context, pgx.Tx, string, uuid.UUID) error { return nil }

type fakeReopener struct {
	fakeCarrier
	open     map[uuid.UUID][]uuid.UUID
	reopened []uuid.UUID
	at       time.Time
}

func (r *fakeReopener) OpenSubjectTasks(_ context.Context, _ pgx.Tx, _ string, id uuid.UUID) ([]uuid.UUID, error) {
	return r.open[id], nil
}
func (r *fakeReopener) ReopenDismissed(_ context.Context, _ pgx.Tx, ids []uuid.UUID, at time.Time) (int, error) {
	r.reopened, r.at = append(r.reopened, ids...), at
	return len(ids), nil
}

func TestDuplexCarriesLinksAndHasParts(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	carrier := &fakeCarrier{carried: map[uuid.UUID]uuid.UUID{}, returned: map[uuid.UUID]uuid.UUID{}}
	task := uuid.New()
	reopen := &fakeReopener{fakeCarrier: fakeCarrier{carried: map[uuid.UUID]uuid.UUID{}, returned: map[uuid.UUID]uuid.UUID{}},
		open: map[uuid.UUID][]uuid.UUID{}}
	f.svc.derived = append(f.svc.derived, carrier, reopen)

	st := newStack(3, true, false, true)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	reopen.open[fronts.ID] = []uuid.UUID{task}
	// A manual link from the fronts to a booking, one from a tax item to the backs, an automatic one
	// to something else; an older version the fronts replace.
	booking, item, auto := uuid.New(), uuid.New(), uuid.New()
	older := f.scan(t, s, "Police-alt.pdf", uniquePDF(), scope.Household)
	err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		for _, l := range []struct {
			fk     string
			fid    uuid.UUID
			tk     string
			tid    uuid.UUID
			manual bool
		}{{"document", fronts.ID, "transaction", booking, true}, {"tax_item", item, "document", backs.ID, true},
			{"document", fronts.ID, "transaction", auto, false}} {
			if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
				to_id, role, manual) VALUES ($1, $2, 'household', $3, $4, $5, $6, 'evidence', $7)`,
				s.UserID, s.HouseholdID, l.fk, l.fid, l.tk, l.tid, l.manual); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = $2, version_source = 'manual', versions_locked = true WHERE id = $1`,
			fronts.ID, older.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f.pages(t, s, fronts.ID)
	f.pages(t, s, backs.ID)
	f.detect(t, s, backs.ID)
	ps := f.open(t, s)
	if len(ps) != 1 {
		t.Fatalf("%d proposals", len(ps))
	}
	merged, _, err := f.svc.MergeDuplex(ctx, s, ps[0].ID, DuplexPlan{Order: ps[0].Order, DropBacks: ps[0].DropBacks})
	if err != nil {
		t.Fatal(err)
	}
	links := func() map[string]uuid.UUID {
		out := map[string]uuid.UUID{}
		_ = f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT to_id::text, from_id FROM evidence_links WHERE from_kind = 'document' AND role = 'evidence'
				UNION ALL SELECT from_id::text, to_id FROM evidence_links WHERE to_kind = 'document' AND role = 'evidence'`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var k string
				var v uuid.UUID
				_ = rows.Scan(&k, &v)
				out[k] = v
			}
			return rows.Err()
		})
		return out
	}
	l := links()
	if l[booking.String()] != merged.ID || l[item.String()] != merged.ID || l[auto.String()] != fronts.ID {
		t.Fatalf("links after merge = %v (merged %s)", l, merged.ID)
	}
	if got, _, _ := f.svc.Detail(ctx, s, merged.ID); got.SupersedesID == nil || *got.SupersedesID != older.ID {
		t.Fatal("the version link did not move to the merged document")
	}
	if len(carrier.carried) != 2 {
		t.Fatalf("carrier carried %d", len(carrier.carried))
	}

	// Split the merged document: the undo is refused until the split is undone.
	data := f.file(t, s, merged.ID)
	n := pageCount(t, data)
	res, err := f.svc.AcceptPages(ctx, s, merged.ID, PagePlan{Parts: []PagePart{{Pages: []int{1}}, {Pages: seq(2, n)}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UndoDuplex(ctx, s, ps[0].ID); !errors.Is(err, ErrHasParts) {
		t.Fatalf("undo with parts: %v", err)
	}
	for _, c := range res.Children {
		if err := f.svc.Delete(ctx, s, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.UndoDuplex(ctx, s, ps[0].ID); err != nil {
		t.Fatal(err)
	}
	l = links()
	if l[booking.String()] != fronts.ID || l[item.String()] != backs.ID {
		t.Fatalf("links after undo = %v", l)
	}
	if got := f.get(t, s, fronts.ID); got.SupersedesID == nil || *got.SupersedesID != older.ID {
		t.Fatal("the version link did not come back")
	}
	if len(carrier.returned) != 2 || !slices.Contains(reopen.reopened, task) || reopen.at.IsZero() {
		t.Fatalf("returned %v, reopened %v", carrier.returned, reopen.reopened)
	}
}

func seq(from, to int) []int {
	var out []int
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func TestDuplexCopiesLeaveOutRetired(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	// Two documents of the same purchase (dup key), one merged away into a third.
	a := f.scan(t, s, "a.pdf", uniquePDF(), scope.Household)
	b := f.scan(t, s, "b.pdf", uniquePDF(), scope.Household)
	err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET status = 'extracted', extracted = $2 WHERE id = ANY($1)`,
			[]uuid.UUID{a.ID, b.ID}, json.RawMessage(sampleExtraction))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE documents SET status = 'merged' WHERE id = $1`, b.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.svc.List(ctx, s, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range page.Items {
		if d.ID == a.ID && d.Copies != 1 {
			t.Fatalf("copies = %d, the retired copy counts", d.Copies)
		}
	}
	if _, copies, _ := f.svc.Detail(ctx, s, a.ID); len(copies) != 0 {
		t.Fatalf("retired copy listed: %d", len(copies))
	}
}

func TestDuplexStaleAndBackfill(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	st := newStack(8, true, false, true)
	fronts := f.scan(t, s, scanName(0), st.frontsPDF(t), scope.Household)
	backs := f.scan(t, s, scanName(time.Minute), st.backsPDF(t, true), scope.Household)
	// Old scans: no pages job ever ran (no page count, no facts). The backfill queues the detector,
	// which reads the deterministic facts itself.
	n, err := f.svc.queueDuplexBackfill(ctx, s, time.Now().Add(-time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("backfill queued %d: %v", n, err)
	}
	if !f.duplexQueued(fronts.ID) || !f.duplexQueued(backs.ID) {
		t.Fatal("backfill did not queue both scans")
	}
	f.detect(t, s, fronts.ID)
	ps := f.open(t, s)
	if len(ps) != 1 || ps[0].Confidence == "" {
		t.Fatalf("pairs = %+v", ps)
	}
	if d := f.get(t, s, backs.ID); d.PageCount == nil || *d.PageCount != 3 {
		t.Fatal("the detector did not keep the page count it read")
	}
	// A paired scan is left out of the next backfill.
	if n, _ := f.svc.queueDuplexBackfill(ctx, s, time.Now().Add(-time.Hour)); n != 0 {
		t.Fatalf("backfill queued %d paired scans", n)
	}
	// The backs changed after the proposal (turned by hand): accepting answers stale, the pair is stale.
	if _, err := f.svc.RotatePages(ctx, s, backs.ID, []int{1}, 180, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.MergeDuplex(ctx, s, ps[0].ID, DuplexPlan{Order: ps[0].Order}); !errors.Is(err, ErrStale) {
		t.Fatalf("merge after a change: %v", err)
	}
	if p, _ := f.svc.DuplexPairOf(ctx, s, ps[0].ID); p.State != PairStale {
		t.Fatalf("pair state %s", p.State)
	}
}

// A noisy blank back the file check misses but the backs' clean-up proposal marks blank (the
// model saw nothing on it) counts as blank: the pair is proposed and the back dropped.
func TestDuplexUsesProposalBlanks(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	s := f.hh.A
	f.scan(t, s, scanName(0), pdftest.Scan(t, pdftest.Letter(91, 6), pdftest.Letter(92, 9)), scope.Household)
	// The "blank" back carries a speck line: inked above the blank threshold.
	backs := f.scan(t, s, scanName(time.Minute), pdftest.Scan(t, pdftest.Letter(93, 1), pdftest.Letter(94, 7)), scope.Household)
	prop, _ := json.Marshal(PageProposal{Pages: 2, Parts: []PagePart{{Pages: []int{2}}}, Drop: []int{1}, Blank: []int{1},
		Source: "llm", CreatedAt: time.Now()})
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET pages_state = 'proposed', pages_proposal = $2 WHERE id = $1`, backs.ID, prop)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.detect(t, s, backs.ID)
	ps := f.open(t, s)
	if len(ps) != 1 || fmt.Sprint(ps[0].DropBacks) != "[1]" {
		t.Fatalf("pairs = %+v", ps)
	}
}
