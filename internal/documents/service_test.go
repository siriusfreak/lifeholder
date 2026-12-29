package documents

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestUploadStoresRowBlobEventAndJob(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	doc, created, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: `C:\scans\Steuerbescheid 2025.pdf`, Data: pdf})
	if err != nil || !created {
		t.Fatalf("upload: %v created=%v", err, created)
	}
	if doc.Title != "Steuerbescheid 2025" || doc.Filename != "Steuerbescheid 2025.pdf" || doc.MIMEType != "application/pdf" ||
		doc.Visibility != scope.Private || doc.Status != StatusUploaded || doc.Source != SourceUpload || doc.SizeBytes != int64(len(pdf)) {
		t.Errorf("doc = %+v", doc)
	}
	if f.blobs.Len() != 1 {
		t.Errorf("blobs = %d, want 1", f.blobs.Len())
	}
	if ev := f.eventsFor(t, f.hh.A, doc.ID); len(ev) != 1 || ev[0].kind != KindCreated || ev[0].visibility != scope.Private {
		t.Errorf("events = %+v", ev)
	}
	jobs := f.jobs.extractJobs()
	if len(jobs) != 1 || jobs[0].DocumentID != doc.ID || jobs[0].Scope() != f.hh.A {
		t.Errorf("extract jobs = %+v", jobs)
	}

	// Same bytes again: the existing document, no new blob, event or job.
	again, created, err := f.svc.Upload(ctx, f.hh.A, UploadInput{Filename: "other.pdf", Data: pdf})
	if err != nil || created || again.ID != doc.ID {
		t.Fatalf("duplicate: %v created=%v id=%s", err, created, again.ID)
	}
	if f.blobs.Len() != 1 || len(f.jobs.extractJobs()) != 1 || len(f.eventsFor(t, f.hh.A, doc.ID)) != 1 {
		t.Error("duplicate upload stored or published something")
	}

	// The spouse may hold their own copy of the same bytes.
	theirs, created, err := f.svc.Upload(ctx, f.hh.B, UploadInput{Filename: "x.pdf", Data: pdf, Visibility: scope.Household})
	if err != nil || !created || theirs.ID == doc.ID {
		t.Fatalf("spouse copy: %v created=%v", err, created)
	}
}

func TestUploadRejects(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name string
		in   UploadInput
		want error
	}{
		{"empty", UploadInput{Filename: "a.pdf"}, ErrEmpty},
		{"too large", UploadInput{Filename: "a.pdf", Data: make([]byte, 1<<20+1)}, ErrTooLarge},
		{"zip", UploadInput{Filename: "a.pdf", Data: []byte("PK\x03\x04\x14\x00\x00\x00")}, ErrUnsupportedType},
		{"html", UploadInput{Filename: "a.png", Data: []byte("<!DOCTYPE html><script>alert(1)</script>")}, ErrUnsupportedType},
		{"bad visibility", UploadInput{Filename: "a.pdf", Data: pdf, Visibility: "public"}, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := f.svc.Upload(context.Background(), f.hh.A, tc.in); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	if f.blobs.Len() != 0 {
		t.Errorf("rejected uploads left %d blobs", f.blobs.Len())
	}
}

func TestUploadFailureDropsBlob(t *testing.T) {
	f := newFixture(t)
	f.jobs.err = errors.New("queue down")
	if _, _, err := f.svc.Upload(context.Background(), f.hh.A, UploadInput{Filename: "a.pdf", Data: pdf}); err == nil {
		t.Fatal("upload succeeded with a failing queue")
	}
	if f.blobs.Len() != 0 {
		t.Errorf("blob left behind after a rolled back upload")
	}
	page, err := f.svc.List(context.Background(), f.hh.A, ListFilter{})
	if err != nil || len(page.Items) != 0 {
		t.Errorf("row left behind: %v %d", err, len(page.Items))
	}
}

func TestDocumentsIsolation(t *testing.T) {
	f := newFixture(t)
	insert := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		sum := uuid.New()
		d, _, err := insertDocument(ctx, tx, newRow{scope: s, visibility: v, blobKey: uuid.New(), sha256: append(sum[:], sum[:]...),
			mimeType: "application/pdf", size: 1, filename: "a.pdf", title: "a", source: SourceUpload})
		return d.ID, err
	}
	read := func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		_, err := getDocument(ctx, tx, id, true, false)
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}
	dbtest.AssertIsolation(t, f.db, insert, read)
}

func TestListScopesFiltersAndPaging(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	aPrivate := f.upload(t, f.hh.A, uniquePDF(), scope.Private)
	aShared := f.upload(t, f.hh.A, uniquePDF(), scope.Household)
	bPrivate := f.upload(t, f.hh.B, uniquePDF(), scope.Private)
	bShared := f.upload(t, f.hh.B, uniquePDF(), scope.Household)

	ids := func(p Page) map[uuid.UUID]bool {
		m := map[uuid.UUID]bool{}
		for _, d := range p.Items {
			m[d.ID] = true
		}
		return m
	}
	tests := []struct {
		name string
		f    ListFilter
		want []uuid.UUID
	}{
		{"all", ListFilter{}, []uuid.UUID{aPrivate.ID, aShared.ID, bShared.ID}},
		{"mine", ListFilter{Scope: ListMine}, []uuid.UUID{aPrivate.ID, aShared.ID}},
		{"household", ListFilter{Scope: ListHousehold}, []uuid.UUID{aShared.ID, bShared.ID}},
		{"status", ListFilter{Status: StatusExtracted}, nil},
		{"source", ListFilter{Source: SourceUpload, Scope: ListMine}, []uuid.UUID{aPrivate.ID, aShared.ID}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			page, err := f.svc.List(ctx, f.hh.A, tc.f)
			if err != nil {
				t.Fatal(err)
			}
			got := ids(page)
			if len(got) != len(tc.want) || got[bPrivate.ID] {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for _, id := range tc.want {
				if !got[id] {
					t.Errorf("missing %s", id)
				}
			}
		})
	}

	// Paging: one at a time, newest first, no repeats, cursor ends.
	var seen []uuid.UUID
	cur := ""
	for range 5 {
		page, err := f.svc.List(ctx, f.hh.A, ListFilter{Limit: 1, Cursor: cur})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range page.Items {
			seen = append(seen, d.ID)
		}
		if page.NextCursor == "" {
			break
		}
		cur = page.NextCursor
	}
	if len(seen) != 3 || seen[0] != bShared.ID || seen[2] != aPrivate.ID {
		t.Errorf("paged order = %v", seen)
	}
	if _, err := f.svc.List(ctx, f.hh.A, ListFilter{Cursor: "%%%"}); !errors.Is(err, ErrBadCursor) {
		t.Errorf("bad cursor err = %v", err)
	}
	if _, err := f.svc.List(ctx, f.hh.A, ListFilter{Scope: "everyone"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad scope err = %v", err)
	}
}

func TestSetVisibilityAndUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	doc := f.upload(t, f.hh.A, pdf, scope.Private)

	// B cannot see, open or change A's private document.
	if _, err := f.svc.Get(ctx, f.hh.B, doc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B get private: %v", err)
	}
	if _, err := f.svc.Open(ctx, f.hh.B, doc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B open private: %v", err)
	}
	if _, err := f.svc.SetVisibility(ctx, f.hh.B, doc.ID, scope.Household); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B share A's private doc: %v", err)
	}

	shared, err := f.svc.SetVisibility(ctx, f.hh.A, doc.ID, scope.Household)
	if err != nil || shared.Visibility != scope.Household {
		t.Fatalf("share: %v %+v", err, shared)
	}
	if len(f.derived.visibility) != 1 || f.derived.visibility[0] != scope.Household {
		t.Errorf("derived hook = %+v", f.derived.visibility)
	}
	got, err := f.svc.Get(ctx, f.hh.B, doc.ID)
	if err != nil || got.ID != doc.ID {
		t.Fatalf("B get shared: %v", err)
	}
	c, err := f.svc.Open(ctx, f.hh.B, doc.ID)
	if err != nil {
		t.Fatalf("B open shared: %v", err)
	}
	body, _ := io.ReadAll(c.Body)
	_ = c.Body.Close()
	if string(body) != string(pdf) || c.MIMEType != "application/pdf" {
		t.Errorf("content = %q %s", body, c.MIMEType)
	}

	// B sees it but may not change it.
	title := "B's title"
	if _, err := f.svc.Update(ctx, f.hh.B, doc.ID, Patch{Title: &title}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("B rename: %v", err)
	}
	if err := f.svc.Delete(ctx, f.hh.B, doc.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("B delete: %v", err)
	}

	// Unsharing is announced to the household so B's UI drops the document.
	if _, err := f.svc.SetVisibility(ctx, f.hh.A, doc.ID, scope.Private); err != nil {
		t.Fatal(err)
	}
	evB := f.eventsFor(t, f.hh.B, doc.ID)
	if len(evB) != 2 || evB[0].kind != KindUpdated || evB[1].kind != KindUpdated {
		t.Errorf("B's events = %+v, want two household document.updated", evB)
	}

	// Rename; a no-op patch publishes nothing.
	title = "  Bescheid   2025 "
	renamed, err := f.svc.Update(ctx, f.hh.A, doc.ID, Patch{Title: &title})
	if err != nil || renamed.Title != "Bescheid 2025" {
		t.Fatalf("rename: %v %q", err, renamed.Title)
	}
	before := len(f.eventsFor(t, f.hh.A, doc.ID))
	if _, err := f.svc.Update(ctx, f.hh.A, doc.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if after := len(f.eventsFor(t, f.hh.A, doc.ID)); after != before {
		t.Errorf("no-op update published %d events", after-before)
	}
	empty := " "
	if _, err := f.svc.Update(ctx, f.hh.A, doc.ID, Patch{Title: &empty}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty title: %v", err)
	}
}

func TestDelete(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	doc := f.upload(t, f.hh.A, pdf, scope.Household)
	if err := f.svc.Delete(ctx, f.hh.A, doc.ID); err != nil {
		t.Fatal(err)
	}
	if f.blobs.Len() != 0 || len(f.derived.deleted) != 1 {
		t.Errorf("blobs=%d derived=%v", f.blobs.Len(), f.derived.deleted)
	}
	if _, err := f.svc.Get(ctx, f.hh.A, doc.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get after delete: %v", err)
	}
	if ev := f.eventsFor(t, f.hh.B, doc.ID); len(ev) != 2 || ev[1].kind != KindDeleted {
		t.Errorf("B's events = %+v", ev)
	}
	if err := f.svc.Delete(ctx, f.hh.A, doc.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestSniffMIME(t *testing.T) {
	tests := []struct {
		name, file string
		data       []byte
		want       string
		err        error
	}{
		{"pdf", "x.bin", pdf, "application/pdf", nil},
		{"png", "x.pdf", []byte("\x89PNG\r\n\x1a\n0000"), "image/png", nil},
		{"jpeg", "x", []byte("\xff\xd8\xff\xe0 JFIF"), "image/jpeg", nil},
		{"csv", "kontoauszug.CSV", []byte("Datum;Betrag\n01.01.2026;-12,34\n"), "text/csv", nil},
		{"text", "notes", []byte("hello"), "text/plain", nil},
		{"xml", "camt.xml", []byte("<?xml version=\"1.0\"?><Document/>"), "text/xml", nil},
		{"html is refused", "x.txt", []byte("<html><body>hi"), "", ErrUnsupportedType},
		{"binary", "x", []byte{0, 1, 2, 3, 0xfe}, "", ErrUnsupportedType},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SniffMIME(tc.data, tc.file)
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("got %q %v, want %q %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestCursorRoundTrip(t *testing.T) {
	c := cursor{Offset: 150}
	got, err := decodeCursor(c.encode())
	if err != nil || got.Offset != 150 {
		t.Fatalf("round trip: %v %+v", err, got)
	}
	if got, err := decodeCursor(""); err != nil || got.Offset != 0 {
		t.Errorf("empty cursor: %v %+v", err, got)
	}
	for _, bad := range []string{"!", "YWJj", "fHg", "bzotMQ", "bzp4"} {
		if _, err := decodeCursor(bad); !errors.Is(err, ErrBadCursor) {
			t.Errorf("decode %q: %v", bad, err)
		}
	}
}
