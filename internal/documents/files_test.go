package documents

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeRecords maps "payslip" keys to documents without reading the database, so the test shows
// that the document itself is still read under RLS: a record pointing at a hidden document gives
// nothing.
type fakeRecords map[uuid.UUID]uuid.UUID

func (fakeRecords) Kinds() []string { return []string{"payslip"} }

var septMonth = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

func (f fakeRecords) DocumentsOf(_ context.Context, _ pgx.Tx, keys []refs.Key) (map[refs.Key]RecordDocument, error) {
	out := map[refs.Key]RecordDocument{}
	for _, k := range keys {
		if d, ok := f[k.ID]; ok {
			out[k] = RecordDocument{ID: d, Month: &septMonth}
		}
	}
	return out, nil
}

// The owner gets their own documents and the household's shared ones, never the spouse's private
// one, whether asked by document id or through a payslip; repeats fold, unknown kinds are refused.
func TestFilesOfVisibility(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	mine := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	shared := f.upload(t, f.hh.B, uniquePDF(), scope.Household)
	hidden := f.upload(t, f.hh.B, uniquePDF(), scope.Private)
	slipMine, slipHidden := uuid.New(), uuid.New()
	f.svc.records = []RecordDocuments{fakeRecords{slipMine: mine.ID, slipHidden: hidden.ID}}

	doc := func(id uuid.UUID) refs.Key { return refs.Key{Kind: SubjectKind, ID: id} }
	slip := func(id uuid.UUID) refs.Key { return refs.Key{Kind: "payslip", ID: id} }
	found, missing, err := f.svc.FilesOf(ctx, f.hh.A, []refs.Key{slip(slipMine), doc(shared.ID), doc(hidden.ID), slip(slipHidden),
		doc(mine.ID), slip(uuid.New())})
	if err != nil {
		t.Fatal(err)
	}
	var got []uuid.UUID
	for _, fr := range found {
		got = append(got, fr.Document.ID)
	}
	if !slices.Equal(got, []uuid.UUID{mine.ID, shared.ID}) || found[0].Ref != slip(slipMine) || found[0].Month != &septMonth ||
		found[1].Month != nil {
		t.Fatalf("found %v (refs %+v), want mine then shared", got, found)
	}
	if len(missing) != 3 || missing[0] != doc(hidden.ID) || missing[1] != slip(slipHidden) {
		t.Fatalf("missing = %v", missing)
	}

	// The spouse sees their own private document; the owner's private one stays hidden from them.
	found, missing, err = f.svc.FilesOf(ctx, f.hh.B, []refs.Key{doc(mine.ID), doc(hidden.ID)})
	if err != nil || len(found) != 1 || found[0].Document.ID != hidden.ID || len(missing) != 1 {
		t.Fatalf("spouse: found %+v missing %v err %v", found, missing, err)
	}

	if _, _, err := f.svc.FilesOf(ctx, f.hh.A, []refs.Key{{Kind: "transaction", ID: uuid.New()}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown kind: err = %v", err)
	}
	if _, _, err := f.svc.FilesOf(ctx, f.hh.A, nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("no refs: err = %v", err)
	}
}

// Combine appends PDFs and turns scans into pages, in the asked order, and reads every part under
// RLS: the spouse's private document makes the whole request not found.
func TestCombine(t *testing.T) {
	f := newFixture(t)
	f.svc.maxSize = 20 << 20
	ctx := context.Background()
	two, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "slip.pdf",
		Data: pdftest.Scan(t, pdftest.Letter(1, 10), pdftest.Letter(2, 4))})
	if err != nil {
		t.Fatal(err)
	}
	photo, _, err := f.svc.Upload(ctx, f.hh.B, UploadInput{Filename: "pass.jpg", Data: pdftest.JPEG(t, pdftest.Letter(3, 4)),
		Visibility: scope.Household})
	if err != nil {
		t.Fatal(err)
	}
	if photo.MIMEType != "image/jpeg" {
		t.Fatalf("photo mime = %s", photo.MIMEType)
	}
	c, err := f.svc.Combine(ctx, f.hh.A, parts(two.ID, photo.ID, two.ID), "Gehalt 08-10", FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	info, err := pdfops.Inspect(ctx, c.Data)
	if err != nil || info.Pages != 5 || c.Filename != "Gehalt 08-10.pdf" { // the repeated document comes twice
		t.Fatalf("combined: pages %d err %v name %q", info.Pages, err, c.Filename)
	}
	// One document is served as a PDF too (a scan becomes a one-page PDF).
	if c, err = f.svc.Combine(ctx, f.hh.A, parts(photo.ID), "", FileOptions{}); err != nil || !pdfops.IsPDF(c.Data) || c.Filename != "documents.pdf" {
		t.Fatalf("single: err %v name %q", err, c.Filename)
	}

	hidden, _, err := f.svc.Upload(ctx, f.hh.B, UploadInput{Filename: "b.pdf", Data: uniquePDF()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Combine(ctx, f.hh.A, parts(two.ID, hidden.ID), "", FileOptions{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse's private document: err = %v", err)
	}
	text, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "n.txt", Data: []byte("note " + uuid.NewString())})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Combine(ctx, f.hh.A, parts(two.ID, text.ID), "", FileOptions{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("text file: err = %v", err)
	}
	locked, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "l.pdf",
		Data: pdftest.Encrypt(t, pdftest.Scan(t, pdftest.Letter(4, 3)), "secret")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Combine(ctx, f.hh.A, parts(two.ID, locked.ID), "", FileOptions{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("locked PDF: err = %v", err)
	}
	// The parts together may not exceed pdfops.MaxPages (each part alone may reach it).
	long, _, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "long.pdf",
		Data: pdftest.Text(t, false, make([]pdftest.TextPage, pdfops.MaxPages/2+1)...)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Combine(ctx, f.hh.A, parts(long.ID, long.ID), "", FileOptions{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("%d pages in all: err = %v", pdfops.MaxPages+2, err)
	}
}

func parts(ids ...uuid.UUID) []Part {
	out := make([]Part, len(ids))
	for i, id := range ids {
		out[i].ID = id
	}
	return out
}

// fakeFiler serves sizes instead of files: a document's selected pages weigh size/pages each, and
// compression quarters a scan (a text PDF, noted in text, keeps its size).
type fakeFiler struct {
	found   []FileRef
	missing []refs.Key
	asked   []refs.Key
	months  map[uuid.UUID]PageMap
	text    map[uuid.UUID]bool
	renders []FileOptions
	combine []Part
	combErr error
	// monthsErr and renderErr fail PageMonths and Render of a document.
	monthsErr, renderErr map[uuid.UUID]error
}

func (f *fakeFiler) FilesOf(_ context.Context, _ scope.Scope, keys []refs.Key) ([]FileRef, []refs.Key, error) {
	f.asked = keys
	return f.found, f.missing, nil
}

func (f *fakeFiler) PageMonths(_ context.Context, _ scope.Scope, id uuid.UUID) (PageMap, error) {
	if err := f.monthsErr[id]; err != nil {
		return PageMap{}, err
	}
	return f.months[id], nil
}

func (f *fakeFiler) size(id uuid.UUID, pages []int, compress bool) int64 {
	for _, fr := range f.found {
		d := fr.Document
		if d.ID != id {
			continue
		}
		n := d.SizeBytes
		if len(pages) > 0 && d.PageCount != nil {
			n = n * int64(len(pages)) / int64(*d.PageCount)
		}
		if compress && !f.text[id] {
			n /= 4
		}
		return n
	}
	return 0
}

func (f *fakeFiler) Render(_ context.Context, _ scope.Scope, id uuid.UUID, o FileOptions) (Rendered, error) {
	f.renders = append(f.renders, o)
	if err := f.renderErr[id]; err != nil {
		return Rendered{}, err
	}
	before := f.size(id, o.Pages, false)
	after := f.size(id, o.Pages, o.Compress)
	return Rendered{Data: make([]byte, after), Before: before, Compressed: after < before}, nil
}

func (f *fakeFiler) Combine(_ context.Context, _ scope.Scope, ps []Part, _ string, o FileOptions) (Combined, error) {
	f.combine = ps
	if f.combErr != nil {
		return Combined{}, f.combErr
	}
	var before, after int64
	for _, p := range ps {
		before += f.size(p.ID, p.Pages, false)
		after += f.size(p.ID, p.Pages, o.Compress)
	}
	return Combined{Data: make([]byte, after), Before: before, Compressed: after < before}, nil
}

// The tool hands out links into the app (no file content), flags files over the form's limit and
// links one combined PDF of the files that can go into one.
func TestGetFileTool(t *testing.T) {
	mineDoc := Document{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Title: "Brutto/Netto 09/2026",
		Filename: "slip.pdf", MIMEType: "application/pdf", SizeBytes: 300 << 10}
	scan := Document{ID: uuid.New(), OwnerID: uuid.New(), Visibility: scope.Household, Filename: "pass.png", MIMEType: "image/png",
		SizeBytes: 6 << 20}
	note := Document{ID: uuid.New(), OwnerID: me.UserID, Filename: "n.txt", MIMEType: "text/plain", SizeBytes: 10}
	slip := refs.Key{Kind: "payslip", ID: uuid.New()}
	gone := refs.Key{Kind: SubjectKind, ID: uuid.New()}
	ff := &fakeFiler{found: []FileRef{{Ref: slip, Document: mineDoc}, {Ref: refs.Key{Kind: SubjectKind, ID: scan.ID}, Document: scan},
		{Ref: refs.Key{Kind: SubjectKind, ID: note.ID}, Document: note}}, missing: []refs.Key{gone}, combErr: errors.New("no merge here")}
	run := getFileTool(ff, "https://lh.example/")
	out, err := run(context.Background(), me, GetFileInput{Refs: []string{slip.String(), "[[document:" + scan.ID.String() + "]]",
		note.ID.String(), gone.String()}, Combine: true, CombinedFilename: "Nachweise", MaxMB: 5})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ff.asked, []refs.Key{slip, {Kind: SubjectKind, ID: scan.ID}, {Kind: SubjectKind, ID: note.ID}, gone}) {
		t.Fatalf("asked %v", ff.asked)
	}
	if len(out.Files) != 3 || !slices.Equal(out.NotFound, []string{gone.String()}) {
		t.Fatalf("out = %+v", out)
	}
	f0, f1 := out.Files[0], out.Files[1]
	if f0.Ref != slip.String() || f0.DocumentRef != "document:"+mineDoc.ID.String() || !f0.Mine || f0.Shared || f0.OverLimit ||
		f0.DownloadURL != "https://lh.example/api/documents/"+mineDoc.ID.String()+"/content" || f0.Size != "300 KB" {
		t.Errorf("file 0 = %+v", f0)
	}
	// The 6 MB scan is above the form's 5 MB: its link compresses it (to 1.5 MB here).
	if f1.Mine || !f1.Shared || f1.OverLimit || f1.Size != "6.0 MB" || !f1.Compressed || f1.ResultSize != "1.5 MB" ||
		f1.DownloadURL != "https://lh.example/api/documents/"+scan.ID.String()+"/content?compress=true&max_mb=5" {
		t.Errorf("file 1 = %+v", f1)
	}
	// The combined PDF could not be built to measure it: the sum of the parts as served.
	c := out.Combined
	if c == nil || c.OverLimit || c.EstimatedBytes != mineDoc.SizeBytes+scan.SizeBytes/4 ||
		!slices.Equal(c.Skipped, []string{"document:" + note.ID.String()}) {
		t.Fatalf("combined = %+v", c)
	}
	u, err := url.Parse(c.DownloadURL)
	if err != nil || u.Path != "/api/documents/combined" || u.Query().Get("ids") != mineDoc.ID.String()+","+scan.ID.String() ||
		u.Query().Get("filename") != "Nachweise.pdf" {
		t.Errorf("combined url = %s", c.DownloadURL)
	}
	if !strings.Contains(out.Note, "signed in") {
		t.Errorf("note = %q", out.Note)
	}

	if _, err := run(context.Background(), me, GetFileInput{Refs: []string{"payslip:not-a-uuid"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad ref: err = %v", err)
	}
	if _, err := NewGetFileTool(ff, ""); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPCombine(t *testing.T) {
	uc := &fakeUseCases{content: "%PDF-combined"}
	a, b := uuid.New(), uuid.New()
	rec := httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/combined?ids="+a.String()+","+b.String()+
		"&filename=Gehalt.pdf", nil))
	if rec.Code != 200 || rec.Body.String() != "%PDF-combined" {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body)
	}
	if len(uc.combined) != 2 || uc.combined[0].ID != a || uc.combined[1].ID != b || uc.combined[0].Pages != nil ||
		uc.combName != "Gehalt.pdf" || uc.combOpts.Compress {
		t.Errorf("combined %v %q %+v", uc.combined, uc.combName, uc.combOpts)
	}
	h := rec.Header()
	for k, v := range map[string]string{"Content-Type": "application/pdf", "X-Content-Type-Options": "nosniff",
		"Cache-Control": "private, no-store", "Content-Disposition": "attachment; filename=Gehalt.pdf"} {
		if h.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, h.Get(k), v)
		}
	}
	if !strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("CSP = %q", h.Get("Content-Security-Policy"))
	}
	// Pages per part (";" between parts, empty = all) and compression to a size.
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/combined?ids="+a.String()+","+b.String()+
		"&pages="+url.QueryEscape("1-2|")+"&compress=true&max_mb=4.5", nil))
	if rec.Code != 200 || !slices.Equal(uc.combined[0].Pages, []int{1, 2}) || uc.combined[1].Pages != nil ||
		!uc.combOpts.Compress || uc.combOpts.MaxBytes != int64(4.5*(1<<20)) {
		t.Errorf("pages/compress: %d %+v %+v", rec.Code, uc.combined, uc.combOpts)
	}
	for _, q := range []string{"&pages=1", "&pages=x|", "&max_mb=0", "&max_mb=-1"} {
		rec = httptest.NewRecorder()
		newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/combined?ids="+a.String()+","+b.String()+q, nil))
		if rec.Code != 400 {
			t.Errorf("%s: status = %d", q, rec.Code)
		}
	}
	uc.err = ErrNotFound
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/combined?ids="+a.String(), nil))
	if rec.Code != 404 {
		t.Errorf("hidden document: status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/combined?ids=nope", nil))
	if rec.Code != 400 {
		t.Errorf("bad id: status = %d", rec.Code)
	}
}

// /documents/{id}/content with pages or compress serves a copy built in memory, with the same
// safety headers; without them the stored file is streamed as before.
func TestHTTPDownloadPages(t *testing.T) {
	uc := &fakeUseCases{content: "%PDF-pages"}
	id := uuid.New()
	rec := httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+id.String()+"/content?pages=1-2,5&compress=true", nil))
	if rec.Code != 200 || rec.Body.String() != "%PDF-pages" || !slices.Equal(uc.rendered.Pages, []int{1, 2, 5}) ||
		!uc.rendered.Compress || uc.rendered.MaxBytes != 0 {
		t.Fatalf("status %d body %q opts %+v", rec.Code, rec.Body, uc.rendered)
	}
	h := rec.Header()
	for k, v := range map[string]string{"Content-Type": "application/pdf", "X-Content-Type-Options": "nosniff",
		"Cache-Control": "private, no-store", "Content-Disposition": `attachment; filename="slip_S1-2,5.pdf"`} {
		if h.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, h.Get(k), v)
		}
	}
	if !strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("CSP = %q", h.Get("Content-Security-Policy"))
	}
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+id.String()+"/content?pages=0", nil))
	if rec.Code != 400 {
		t.Errorf("page 0: status = %d", rec.Code)
	}
	uc.err = ErrNotFound
	rec = httptest.NewRecorder()
	newHTTP(uc, me, 1024).ServeHTTP(rec, httptest.NewRequest("GET", "/api/documents/"+id.String()+"/content?compress=true", nil))
	if rec.Code != 404 {
		t.Errorf("hidden: status = %d", rec.Code)
	}
}

func TestHumanSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 900: "900 B", 1536: "2 KB", 5 << 20: "5.0 MB", 5<<20 + 1: "5.0 MB"} {
		if got := humanSize(n); got != want {
			t.Errorf("humanSize(%d) = %q, want %q", n, got, want)
		}
	}
}
