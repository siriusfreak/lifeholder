package documents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	pdfcpuapi "github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"github.com/siriusfreak/lifeholder/internal/documents/api"
	"github.com/siriusfreak/lifeholder/internal/documents/girocode/qr"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeTasks records the to-dos the paper work asks for.
type fakeTasks struct {
	mu      sync.Mutex
	created []tasksport.NewTask
	closed  []string
}

func (f *fakeTasks) CreateTask(_ context.Context, _ scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, t)
	return uuid.New(), true, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, key)
	return true, nil
}

type paperFixture struct {
	*fixture
	tasks *fakeTasks
	kit   *paperKit
}

func newPaperFixture(t *testing.T) *paperFixture {
	t.Helper()
	f := newFixture(t)
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	p := &paperFixture{fixture: f, tasks: &fakeTasks{}}
	p.kit = &paperKit{sealer: sealer, tasks: p.tasks}
	f.svc = NewService(f.db, f.blobs, f.outbox, f.jobs, ServiceConfig{MaxUploadBytes: 20 << 20, Derived: []Derived{f.derived},
		paper: p.kit}, discard)
	return p
}

func (p *paperFixture) extractWorker(ex Extractor) *ExtractWorker {
	w := NewExtractWorker(p.db, p.blobs, ex, p.outbox, false, discard)
	w.paper = p.kit
	return w
}

func (p *paperFixture) extract(t *testing.T, s scope.Scope, id uuid.UUID, ex Extractor) {
	t.Helper()
	if _, err := jobstest.Run(t, p.db, p.extractWorker(ex), ExtractArgs{ScopedArgs: jobs.Scoped(s), DocumentID: id}, nil); err != nil {
		t.Fatalf("extract: %v", err)
	}
}

func (p *paperFixture) get(t *testing.T, s scope.Scope, id uuid.UUID) Document {
	t.Helper()
	d, err := p.svc.Get(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (p *paperFixture) file(t *testing.T, s scope.Scope, id uuid.UUID) []byte {
	t.Helper()
	c, err := p.svc.Open(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Body.Close()
	b, err := io.ReadAll(c.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pageCount(t *testing.T, pdf []byte) int {
	t.Helper()
	info, err := pdfops.Inspect(context.Background(), pdf)
	if err != nil {
		t.Fatal(err)
	}
	return info.Pages
}

// ---- §9.49 PDF passwords ----

func TestLockedPDFEndToEnd(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	plain := pdftest.Scan(t, pdftest.Letter(1, 12), pdftest.Letter(2, 6))
	locked := pdftest.Encrypt(t, plain, "Muster2024")
	doc, _, err := p.svc.Upload(ctx, p.hh.A, UploadInput{Filename: "Entgeltabrechnung.pdf", Data: locked})
	if err != nil {
		t.Fatal(err)
	}

	// No password stored: needs_password, a private to-do, no LLM call.
	ex := okExtractor()
	p.extract(t, p.hh.A, doc.ID, ex)
	if got := p.get(t, p.hh.A, doc.ID); got.Status != StatusNeedsPassword {
		t.Fatalf("status = %s", got.Status)
	}
	if len(ex.reqs) != 0 {
		t.Fatal("the LLM saw a locked PDF")
	}
	if len(p.tasks.created) != 1 || p.tasks.created[0].DedupeKey != passwordTaskKey(doc.ID) ||
		p.tasks.created[0].Visibility != scope.Private || !strings.Contains(p.tasks.created[0].Title, "Entgeltabrechnung") {
		t.Fatalf("to-do = %+v", p.tasks.created)
	}

	// The spouse's password is never tried on A's document.
	if _, _, err := p.svc.AddPDFPassword(ctx, p.hh.B, NewPDFPassword{Label: "B", Password: "Muster2024"}); err != nil {
		t.Fatal(err)
	}
	p.extract(t, p.hh.A, doc.ID, ex)
	if got := p.get(t, p.hh.A, doc.ID); got.Status != StatusNeedsPassword || len(ex.reqs) != 0 {
		t.Fatalf("spouse's password used: %s", got.Status)
	}

	// A adds the password: the document is queued again and read.
	before := len(p.jobs.extractJobs())
	pw, retried, err := p.svc.AddPDFPassword(ctx, p.hh.A, NewPDFPassword{Label: "Payslips", SenderMatch: "abrechnung",
		Password: "Muster2024"})
	if err != nil || retried != 1 || len(p.jobs.extractJobs()) != before+1 {
		t.Fatalf("add: retried=%d err=%v", retried, err)
	}
	if got := p.get(t, p.hh.A, doc.ID); got.Status != StatusUploaded {
		t.Fatalf("status after adding = %s", got.Status)
	}
	p.extract(t, p.hh.A, doc.ID, ex)
	got := p.get(t, p.hh.A, doc.ID)
	if got.Status != StatusExtracted || !got.PDFUnlocked || got.originalBlob == nil {
		t.Fatalf("after unlock: %+v", got)
	}
	if len(ex.reqs) != 1 || pdfops.MaybeEncrypted(ex.reqs[0].Attachments[0].Data) {
		t.Fatal("the LLM did not get the decrypted PDF")
	}
	// Only the owner learns that a stored password opened it (§9.49), even once it is shared.
	if u := toAPI(got, p.hh.A, nil).PdfUnlocked; u == nil || !*u {
		t.Fatal("owner does not see pdf_unlocked")
	}
	if u := toAPI(got, p.hh.B, nil).PdfUnlocked; u == nil || *u {
		t.Fatal("spouse sees pdf_unlocked")
	}
	if !slices.Contains(p.tasks.closed, passwordTaskKey(doc.ID)) {
		t.Fatalf("to-do not closed: %v", p.tasks.closed)
	}
	// The working file is decrypted; the original is the locked file as received.
	if work := p.file(t, p.hh.A, doc.ID); pdfops.MaybeEncrypted(work) || pageCount(t, work) != 2 {
		t.Fatal("working file still locked")
	}
	orig, err := p.svc.OpenOriginal(ctx, p.hh.A, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	ob, _ := io.ReadAll(orig.Body)
	orig.Body.Close()
	if !bytes.Equal(ob, locked) {
		t.Fatal("original is not the locked file")
	}
	ps, _ := p.svc.PDFPasswords(ctx, p.hh.A)
	if len(ps) != 1 || ps[0].ID != pw.ID || ps[0].UsedCount != 1 || ps[0].LastUsedAt == nil {
		t.Fatalf("passwords = %+v", ps)
	}
	// The same locked file delivered again is the same document.
	again, created, err := p.svc.Upload(ctx, p.hh.A, UploadInput{Filename: "again.pdf", Data: locked})
	if err != nil || created || again.ID != doc.ID {
		t.Fatalf("re-delivery: created=%v id=%s err=%v", created, again.ID, err)
	}
}

func TestPDFPasswordsNeverLeaveTheServer(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	const secret = "Personalnummer-4711"
	if _, _, err := p.svc.AddPDFPassword(ctx, p.hh.A, NewPDFPassword{Label: "AOK", SenderMatch: "aok.de", Password: secret}); err != nil {
		t.Fatal(err)
	}
	ps, err := p.svc.PDFPasswords(ctx, p.hh.A)
	if err != nil || len(ps) != 1 {
		t.Fatalf("list: %v", err)
	}
	items := make([]api.PdfPassword, len(ps))
	for i, x := range ps {
		items[i] = toPassword(x)
	}
	js, _ := json.Marshal(api.PdfPasswordList{Items: items, Configured: true})
	if strings.Contains(string(js), secret) || strings.Contains(string(js), "v1:") {
		t.Fatalf("API body leaks the password: %s", js)
	}
	// Sealed at rest.
	var stored string
	if err := p.db.InScope(ctx, p.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT secret FROM document_pdf_passwords`).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, secret) || !strings.HasPrefix(stored, "v1:") {
		t.Fatalf("stored = %s", stored)
	}
	// The spouse sees nothing and cannot delete it.
	if ps, _ := p.svc.PDFPasswords(ctx, p.hh.B); len(ps) != 0 {
		t.Fatal("spouse sees A's passwords")
	}
	if err := p.svc.DeletePDFPassword(ctx, p.hh.B, ps[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse delete: %v", err)
	}
	// Invalid input.
	for _, in := range []NewPDFPassword{{Label: "x"}, {Password: "x"}, {Label: "x", Password: "y", SenderMatch: "a"},
		{Label: "x", Password: strings.Repeat("p", 129)}} {
		if _, _, err := p.svc.AddPDFPassword(ctx, p.hh.A, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	// Without a sealing key nothing is stored.
	plain := NewService(p.db, p.blobs, p.outbox, p.jobs, ServiceConfig{}, discard)
	if _, _, err := plain.AddPDFPassword(ctx, p.hh.A, NewPDFPassword{Label: "x", Password: "y"}); !errors.Is(err, ErrNoSealer) {
		t.Fatalf("no sealer: %v", err)
	}
	if err := p.svc.DeletePDFPassword(ctx, p.hh.A, ps[0].ID); err != nil {
		t.Fatal(err)
	}
}

func TestPDFPasswordIsolation(t *testing.T) {
	f := newFixture(t)
	insert := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO document_pdf_passwords (owner_id, household_id, visibility, label, secret)
			VALUES ($1, $2, $3, 'x', 'v1:k:n:c') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	read := func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM document_pdf_passwords WHERE id = $1`, id).Scan(&n)
		return n == 1, err
	}
	dbtest.AssertIsolation(t, f.db, insert, read, dbtest.PrivateOnly())
}

func TestPasswordCandidatesPreferSender(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	for _, in := range []NewPDFPassword{{Label: "any", Password: "one"}, {Label: "telekom", SenderMatch: "telekom.de", Password: "two"}} {
		if _, _, err := p.svc.AddPDFPassword(ctx, p.hh.A, in); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	if err := p.db.InScope(ctx, p.hh.A, func(tx pgx.Tx) error {
		cs, err := p.kit.passwordCandidates(ctx, tx, p.hh.A.UserID, "rechnung@telekom.de Rechnung.pdf")
		for _, c := range cs {
			got = append(got, c.password)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != "[two one]" {
		t.Fatalf("order = %v", got)
	}
}

// ---- §9.50 clean-up after scanning ----

// pagesExtractor answers the boundary schema: letters start on the given pages.
type pagesExtractor struct {
	starts map[int]string
	calls  int
}

func (e *pagesExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	e.calls++
	if req.Task != PagesTask {
		return &llm.Extraction{JSON: json.RawMessage(sampleExtraction), Provider: "anthropic", Model: "m"}, nil
	}
	info, err := pdfops.Inspect(context.Background(), req.Attachments[0].Data)
	if err != nil {
		return nil, err
	}
	n := info.Pages
	var pages []map[string]any
	for i := 1; i <= n; i++ {
		title, first := e.starts[i]
		var t any
		if first {
			t = title
		}
		pages = append(pages, map[string]any{"page": i, "blank": false, "first_page": first, "sender": nil, "date": nil, "title": t})
	}
	js, _ := json.Marshal(map[string]any{"pages": pages})
	return &llm.Extraction{JSON: js, Provider: "anthropic", Model: "claude-haiku"}, nil
}

func threeLetterStack(t *testing.T) []byte {
	return pdftest.Scan(t, pdftest.Letter(1, 20), pdftest.Blank(2), pdftest.Letter(3, 14), pdftest.Blank(4),
		pdftest.Letter(5, 8), pdftest.Blank(6))
}

func (p *paperFixture) runPages(t *testing.T, s scope.Scope, id uuid.UUID, ex Extractor, manual bool) {
	t.Helper()
	w := NewPagesWorker(p.db, p.blobs, ex, p.outbox, discard)
	if _, err := jobstest.Run(t, p.db, w, PagesArgs{ScopedArgs: jobs.Scoped(s), DocumentID: id, Manual: manual}, nil); err != nil {
		t.Fatalf("pages: %v", err)
	}
}

func TestSplitThreeLetterStack(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	stack := threeLetterStack(t)
	doc, _, err := p.svc.Upload(ctx, p.hh.A, UploadInput{Filename: "scan_0001.pdf", Data: stack, Source: SourceDrive,
		Visibility: scope.Household})
	if err != nil {
		t.Fatal(err)
	}
	queued := false
	for _, a := range p.jobs.args {
		if pa, ok := a.(PagesArgs); ok && pa.DocumentID == doc.ID && !pa.Manual {
			queued = true
		}
	}
	if !queued {
		t.Fatal("a Drive scan did not queue the page detection")
	}
	ex := &pagesExtractor{starts: map[int]string{1: "Steuerbescheid 2025", 3: "Mahnung", 5: "Nebenkostenabrechnung"}}
	p.runPages(t, p.hh.A, doc.ID, ex, false)
	got := p.get(t, p.hh.A, doc.ID)
	prop := proposalOf(got.PagesProposal)
	if got.PagesState == nil || *got.PagesState != PagesProposed || prop == nil {
		t.Fatalf("no proposal: %+v", got)
	}
	if fmt.Sprint(prop.Drop) != "[2 4 6]" || len(prop.Parts) != 3 || prop.Parts[1].Title != "Mahnung" || prop.Source != "llm" {
		t.Fatalf("proposal = %+v", prop)
	}
	// The proposal is the owner's only.
	var apiDoc api.Document
	apiDoc = toAPI(got, p.hh.B, nil)
	if apiDoc.PagesProposal != nil {
		t.Fatal("the spouse sees the proposal")
	}
	if toAPI(got, p.hh.A, nil).PagesProposal == nil {
		t.Fatal("the owner does not see the proposal")
	}

	plan := PagePlan{Drop: prop.Drop, SHA256: fmt.Sprintf("%x", got.SHA256)}
	for _, part := range prop.Parts {
		plan.Parts = append(plan.Parts, PagePart{Pages: part.Pages, Title: part.Title})
	}
	res, err := p.svc.AcceptPages(ctx, p.hh.A, doc.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Children) != 3 || res.Source.Status != StatusSplit {
		t.Fatalf("split: %d children, source %s", len(res.Children), res.Source.Status)
	}
	kept := 0
	for i, c := range res.Children {
		data := p.file(t, p.hh.A, c.ID)
		pages, err := pdfops.Pages(ctx, data, pdfops.PageOptions{Images: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, pg := range pages {
			if pdfops.Blank(pg) {
				t.Errorf("child %d keeps a blank page", i)
			}
			kept++
		}
		if c.Visibility != scope.Household || c.Source != SourceDrive || c.Title != plan.Parts[i].Title {
			t.Errorf("child %d = %+v", i, c)
		}
		// The original scan stays reachable from each child.
		l, err := p.svc.LineageOf(ctx, p.hh.A, c.ID)
		if err != nil || len(l.From) != 1 || l.From[0].ID != doc.ID || l.From[0].Role != RoleSplitFrom {
			t.Errorf("child %d lineage = %+v, %v", i, l, err)
		}
		if _, err := p.svc.Open(ctx, p.hh.A, l.From[0].ID); err != nil {
			t.Errorf("source not reachable: %v", err)
		}
	}
	if kept != 3 {
		t.Fatalf("%d pages kept, want 3", kept)
	}
	l, _ := p.svc.LineageOf(ctx, p.hh.A, doc.ID)
	if len(l.Made) != 3 {
		t.Fatalf("source lineage = %+v", l)
	}
	// The spouse sees the shared children and their source.
	if l, _ := p.svc.LineageOf(ctx, p.hh.B, res.Children[0].ID); len(l.From) != 1 {
		t.Fatalf("spouse lineage = %+v", l)
	}
	// The source left the default list, derived rows were dropped, the children are read.
	page, _ := p.svc.List(ctx, p.hh.A, ListFilter{})
	for _, it := range page.Items {
		if it.ID == doc.ID {
			t.Fatal("the split scan is still listed")
		}
	}
	if !slices.Contains(p.derived.deleted, doc.ID) {
		t.Fatal("derived rows of the split scan kept")
	}
	children := 0
	for _, a := range p.jobs.extractJobs() {
		for _, c := range res.Children {
			if a.DocumentID == c.ID {
				children++
			}
		}
	}
	if children != 3 {
		t.Fatalf("%d children queued for extraction", children)
	}
	// A split source refuses further page work; reactivating it brings it back.
	if _, err := p.svc.RotatePages(ctx, p.hh.A, doc.ID, []int{1}, 90, ""); !errors.Is(err, ErrRetired) {
		t.Fatalf("rotate split: %v", err)
	}
	if d, err := p.svc.Reactivate(ctx, p.hh.A, doc.ID); err != nil || d.Status != StatusUploaded {
		t.Fatalf("reactivate: %v %+v", err, d.Status)
	}
}

func TestBlankOnlyProposalAndDecisions(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	doc, _, err := p.svc.Upload(ctx, p.hh.A, UploadInput{Filename: "brief.pdf", Source: SourceDrive,
		Data: pdftest.Scan(t, pdftest.Letter(1, 10), pdftest.Blank(2))})
	if err != nil {
		t.Fatal(err)
	}
	ex := &pagesExtractor{}
	p.runPages(t, p.hh.A, doc.ID, ex, false)
	if ex.calls != 0 {
		t.Fatal("the model ran for a two-page scan")
	}
	got := p.get(t, p.hh.A, doc.ID)
	prop := proposalOf(got.PagesProposal)
	if prop == nil || fmt.Sprint(prop.Drop) != "[2]" || len(prop.Parts) != 1 || prop.Source != "blank" {
		t.Fatalf("proposal = %+v", prop)
	}
	// Dismissed: an automatic run leaves it alone.
	if _, err := p.svc.DismissPages(ctx, p.hh.A, doc.ID); err != nil {
		t.Fatal(err)
	}
	p.runPages(t, p.hh.A, doc.ID, ex, false)
	if got := p.get(t, p.hh.A, doc.ID); *got.PagesState != PagesDismissed {
		t.Fatalf("automatic run overrode the decision: %s", *got.PagesState)
	}
	// A person asks again: proposed again; accepting one part drops the blank page in place.
	p.runPages(t, p.hh.A, doc.ID, ex, true)
	got = p.get(t, p.hh.A, doc.ID)
	if *got.PagesState != PagesProposed {
		t.Fatalf("manual run: %s", *got.PagesState)
	}
	res, err := p.svc.AcceptPages(ctx, p.hh.A, doc.ID, PagePlan{Parts: []PagePart{{Pages: []int{1}}}, Drop: []int{2}})
	if err != nil || len(res.Children) != 0 || *res.Source.PagesState != PagesAccepted {
		t.Fatalf("accept: %v %+v", err, res)
	}
	if n := pageCount(t, p.file(t, p.hh.A, doc.ID)); n != 1 {
		t.Fatalf("%d pages after dropping the blank one", n)
	}
	// Plans that do not cover every page exactly once are refused.
	if _, err := p.svc.AcceptPages(ctx, p.hh.A, doc.ID, PagePlan{Parts: []PagePart{{Pages: []int{1, 1}}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad plan: %v", err)
	}
}

func TestRotateDeleteRestoreSurviveReload(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	stack := pdftest.Scan(t, pdftest.Letter(1, 10), pdftest.Letter(2, 3), pdftest.Letter(3, 5))
	doc := p.upload(t, p.hh.A, stack, scope.Private)

	rotated, err := p.svc.RotatePages(ctx, p.hh.A, doc.ID, []int{2}, 90, fmt.Sprintf("%x", doc.SHA256))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(rotated.SHA256, doc.SHA256) || rotated.originalBlob == nil {
		t.Fatal("rotation not stored")
	}
	// A new service (a reload) reads the rotated file.
	reload := NewService(p.db, p.blobs, p.outbox, p.jobs, ServiceConfig{}, discard)
	c, err := reload.Open(ctx, p.hh.A, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(c.Body)
	c.Body.Close()
	dims, err := pdfcpuapi.PageDims(ctx, bytes.NewReader(data), model.NewStatelessConfiguration())
	if err != nil || len(dims) != 3 || dims[1].Width <= dims[1].Height || dims[0].Width >= dims[0].Height {
		t.Fatalf("page 2 not rotated: %+v %v", dims, err)
	}
	// A stale hash is refused.
	if _, err := p.svc.RotatePages(ctx, p.hh.A, doc.ID, []int{1}, 90, fmt.Sprintf("%x", doc.SHA256)); !errors.Is(err, ErrStale) {
		t.Fatalf("stale: %v", err)
	}
	before := len(p.jobs.extractJobs())
	deleted, err := p.svc.DeletePages(ctx, p.hh.A, doc.ID, []int{3}, "")
	if err != nil {
		t.Fatal(err)
	}
	if *deleted.PageCount != 2 || deleted.Status != StatusUploaded || len(p.jobs.extractJobs()) != before+1 {
		t.Fatalf("delete: %+v", deleted)
	}
	if n := pageCount(t, p.file(t, p.hh.A, doc.ID)); n != 2 {
		t.Fatalf("%d pages after delete", n)
	}
	blobs := p.blobs.Len()
	if blobs != 2 {
		t.Fatalf("%d blobs (want working + original)", blobs)
	}
	// The spouse may not edit, even a shared document.
	if _, err := p.svc.SetVisibility(ctx, p.hh.A, doc.ID, scope.Household); err != nil {
		t.Fatal(err)
	}
	if _, err := p.svc.RotatePages(ctx, p.hh.B, doc.ID, []int{1}, 90, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse rotate: %v", err)
	}
	restored, err := p.svc.RestoreOriginal(ctx, p.hh.A, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(restored.SHA256, doc.SHA256) || restored.originalBlob != nil || p.blobs.Len() != 1 {
		t.Fatalf("restore: %+v blobs=%d", restored, p.blobs.Len())
	}
	if err := p.svc.Delete(ctx, p.hh.A, doc.ID); err != nil || p.blobs.Len() != 0 {
		t.Fatalf("delete: %v blobs=%d", err, p.blobs.Len())
	}
}

func TestMerge(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	a := p.upload(t, p.hh.A, pdftest.Scan(t, pdftest.Letter(1, 10)), scope.Household)
	b, _, err := p.svc.Upload(ctx, p.hh.A, UploadInput{Filename: "seite2.jpg", Data: pdftest.JPEG(t, pdftest.Letter(2, 4)),
		Visibility: scope.Private})
	if err != nil {
		t.Fatal(err)
	}
	theirs := p.upload(t, p.hh.B, pdftest.Scan(t, pdftest.Letter(3, 4)), scope.Household)
	if _, err := p.svc.Merge(ctx, p.hh.A, a.ID, theirs.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("merge across owners: %v", err)
	}
	merged, err := p.svc.Merge(ctx, p.hh.A, a.ID, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *merged.PageCount != 2 || merged.Visibility != scope.Private || pageCount(t, p.file(t, p.hh.A, merged.ID)) != 2 {
		t.Fatalf("merged = %+v", merged)
	}
	for _, id := range []uuid.UUID{a.ID, b.ID} {
		if got := p.get(t, p.hh.A, id); got.Status != StatusMerged {
			t.Fatalf("source status %s", got.Status)
		}
	}
	l, _ := p.svc.LineageOf(ctx, p.hh.A, merged.ID)
	if len(l.From) != 2 {
		t.Fatalf("lineage = %+v", l)
	}
	if _, err := p.svc.Merge(ctx, p.hh.A, a.ID, b.ID); !errors.Is(err, ErrRetired) {
		t.Fatalf("merge again: %v", err)
	}
	// Deleting the merged document brings its sources back: hidden from the list and with the
	// lineage link gone, they would be unreachable for good.
	if err := p.svc.Delete(ctx, p.hh.A, merged.ID); err != nil {
		t.Fatal(err)
	}
	page, err := p.svc.List(ctx, p.hh.A, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{a.ID, b.ID} {
		if got := p.get(t, p.hh.A, id); got.Status == StatusMerged {
			t.Fatalf("source %s still retired after its merged document was deleted", id)
		}
		if !slices.ContainsFunc(page.Items, func(d Document) bool { return d.ID == id }) {
			t.Fatalf("source %s not listed", id)
		}
	}
}

// TestDeleteLastSplitChildReactivatesSource: the scan stays split while one of its documents is
// left, and comes back when the last one is deleted.
func TestDeleteLastSplitChildReactivatesSource(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	doc := p.upload(t, p.hh.A, pdftest.Scan(t, pdftest.Letter(1, 10), pdftest.Letter(2, 8)), scope.Household)
	res, err := p.svc.AcceptPages(ctx, p.hh.A, doc.ID, PagePlan{Parts: []PagePart{{Pages: []int{1}}, {Pages: []int{2}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.svc.Delete(ctx, p.hh.A, res.Children[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := p.get(t, p.hh.A, doc.ID); got.Status != StatusSplit {
		t.Fatalf("status after deleting one child = %s", got.Status)
	}
	if err := p.svc.Delete(ctx, p.hh.A, res.Children[1].ID); err != nil {
		t.Fatal(err)
	}
	if got := p.get(t, p.hh.A, doc.ID); got.Status == StatusSplit {
		t.Fatal("scan still split after its last document was deleted")
	}
}

// ---- §9.51 GiroCode ----

const testEPC = "BCD\n002\n1\nSCT\n\nElektro Schmidt GmbH\nDE89370400440532013000\nEUR412.37\n\n\nRE-2026-0815 Kd 30017"

func invoiceScan(t *testing.T) []byte {
	code, err := qr.Encode([]byte(testEPC), qr.LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	return pdftest.Scan(t, pdftest.WithImage(pdftest.Letter(9, 18), code.Image(3, 4), 300, 520))
}

// invoiceExtraction is what the LLM read: a wrong amount and IBAN (a typo on the scan).
const invoiceExtraction = `{"doc_type":"invoice","language":"de","title":"Rechnung Elektro Schmidt",
 "issuer":{"name":"Elektro Schmidt","vat_id":null},"date":"2026-11-02",
 "amounts":{"total":"412.31","currency":"EUR","vat":[]},"line_items":[],
 "tax_relevance":{"category":"Handwerkerleistung_35a","person":"joint","year":2026},
 "deadline":"2026-11-16","action_required":null,"full_text":"Rechnung Nr. RE-2026-0815 IBAN DE12 3456 7890 1234 5678 90",
 "summary":"Rechnung."}`

func TestGiroCodeOverridesExtraction(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	doc := p.upload(t, p.hh.A, invoiceScan(t), scope.Private)
	ex := &fakeExtractor{res: &llm.Extraction{JSON: json.RawMessage(invoiceExtraction), Provider: "anthropic", Model: "m"}}
	p.extract(t, p.hh.A, doc.ID, ex)
	got := p.get(t, p.hh.A, doc.ID)
	if len(got.EPC) == 0 {
		t.Fatal("no GiroCode stored")
	}
	ad := toAPI(got, p.hh.A, nil)
	if ad.Epc == nil || ad.Epc.Iban != "DE89370400440532013000" || *ad.Epc.Amount != "412.37" || ad.Epc.FoundIn != "image" {
		t.Fatalf("api epc = %+v", ad.Epc)
	}
	pds, err := p.svc.PaymentDocuments(ctx, p.hh.A, PaymentFilter{OwnOnly: true, Facts: true})
	if err != nil || len(pds) != 1 {
		t.Fatalf("payment documents: %d %v", len(pds), err)
	}
	d := pds[0]
	if d.PaymentSource != "epc" || d.Confidence != 1 || d.Total.String() != "412.37" || d.IBANs[0] != "DE89370400440532013000" ||
		d.Refs[0] != "RE-2026-0815" || d.EPC == nil {
		t.Fatalf("payment document = %+v", d)
	}
}

func TestGiroCodeBackfill(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	withCode := p.upload(t, p.hh.A, invoiceScan(t), scope.Private)
	without := p.upload(t, p.hh.A, pdftest.Scan(t, pdftest.Letter(4, 6)), scope.Private)
	// Extracted before the decoder existed.
	if err := p.db.InScope(ctx, p.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET status = 'extracted', extracted = $1::jsonb, doc_type = 'invoice'`, invoiceExtraction)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w := NewEPCWorker(p.db, p.blobs, p.outbox, discard)
	found, err := w.scan(ctx, p.hh.A, 10)
	if err != nil || found != 1 {
		t.Fatalf("found %d, %v", found, err)
	}
	if len(p.get(t, p.hh.A, withCode.ID).EPC) == 0 || len(p.get(t, p.hh.A, without.ID).EPC) != 0 {
		t.Fatal("backfill stored the wrong codes")
	}
	// Looked at once: a second run reads nothing.
	if found, err := w.scan(ctx, p.hh.A, 10); err != nil || found != 0 {
		t.Fatalf("second run: %d %v", found, err)
	}
	var unchecked int
	if err := p.db.InScope(ctx, p.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM documents WHERE epc_checked_at IS NULL`).Scan(&unchecked)
	}); err != nil || unchecked != 0 {
		t.Fatalf("unchecked = %d, %v", unchecked, err)
	}
	// The periodic fan-out runs through River without error even without the system path bound.
	if _, err := jobstest.Run(t, p.db, &EPCPeriodicWorker{kit: &paperKit{}}, EPCPeriodicArgs{}, nil); err != nil {
		t.Fatal(err)
	}
}

// Integration (§9.50 × §9.52): the retention schedule reads the parts of a split scan and a merged
// document, never the retired source, and each part keeps the place where the paper is kept.
func TestRetentionFollowsSplitAndMerge(t *testing.T) {
	p := newPaperFixture(t)
	ctx := context.Background()
	stack := p.upload(t, p.hh.A, pdftest.Scan(t, pdftest.Letter(1, 10), pdftest.Letter(2, 8)), scope.Household)
	p.db.MustExec(t, p.hh.A, `UPDATE documents SET original_location = 'Ordner Steuer 2025' WHERE id = $1`, stack.ID)
	split, err := p.svc.AcceptPages(ctx, p.hh.A, stack.ID, PagePlan{Parts: []PagePart{{Pages: []int{1}}, {Pages: []int{2}}}})
	if err != nil {
		t.Fatal(err)
	}
	a := p.upload(t, p.hh.A, pdftest.Scan(t, pdftest.Letter(3, 4)), scope.Private)
	b := p.upload(t, p.hh.A, pdftest.Scan(t, pdftest.Letter(4, 4)), scope.Private)
	p.db.MustExec(t, p.hh.A, `UPDATE documents SET original_location = 'Schublade' WHERE id = $1`, b.ID)
	merged, err := p.svc.Merge(ctx, p.hh.A, a.ID, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := p.svc.RetentionDocuments(ctx, p.hh.A)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]string{}
	for _, d := range docs {
		got[d.ID] = d.OriginalLocation
	}
	for _, retired := range []uuid.UUID{stack.ID, a.ID, b.ID} {
		if _, ok := got[retired]; ok {
			t.Errorf("retired source %s is on the retention schedule", retired)
		}
	}
	for _, c := range split.Children {
		if loc, ok := got[c.ID]; !ok || loc != "Ordner Steuer 2025" {
			t.Errorf("split part %s: listed %v, paper %q", c.ID, ok, loc)
		}
	}
	if loc, ok := got[merged.ID]; !ok || loc != "Schublade" {
		t.Errorf("merged document: listed %v, paper %q", ok, loc)
	}
}
