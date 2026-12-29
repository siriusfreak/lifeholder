package documents

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Bulk edit (§9.57): the caller's own documents change in one go, the spouse's are counted and
// left alone; derived rows follow a visibility change.
func TestBulkUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	d1 := f.upload(t, A, uniquePDF(), scope.Private)
	d2 := f.upload(t, A, uniquePDF(), scope.Private)
	theirs := f.upload(t, B, uniquePDF(), scope.Household)
	hidden := f.upload(t, B, uniquePDF(), scope.Private)

	hh := scope.Household
	loc := "Ordner Steuer 2026"
	res, err := f.svc.BulkUpdate(ctx, A, []uuid.UUID{d1.ID, d2.ID, theirs.ID, hidden.ID, d1.ID},
		BulkPatch{Visibility: &hh, OriginalLocation: &loc})
	if err != nil {
		t.Fatal(err)
	}
	if res.Matched != 4 || res.Changed != 2 || res.Forbidden != 1 || res.Missing != 1 {
		t.Fatalf("result %+v", res)
	}
	for _, id := range []uuid.UUID{d1.ID, d2.ID} {
		d, err := f.svc.Get(ctx, B, id)
		if err != nil || d.Visibility != scope.Household || d.OriginalLocation == nil || *d.OriginalLocation != loc {
			t.Fatalf("spouse sees %+v %v", d, err)
		}
	}
	if th, _ := f.svc.Get(ctx, B, theirs.ID); th.OriginalLocation != nil {
		t.Fatal("the spouse's document changed")
	}
	if len(f.derived.visibility) == 0 {
		t.Fatal("derived rows did not follow")
	}
	// The same again: unchanged.
	if again, _ := f.svc.BulkUpdate(ctx, A, []uuid.UUID{d1.ID}, BulkPatch{Visibility: &hh}); again.Unchanged != 1 {
		t.Fatalf("again %+v", again)
	}
	for _, p := range []struct {
		ids []uuid.UUID
		p   BulkPatch
	}{{nil, BulkPatch{Visibility: &hh}}, {[]uuid.UUID{d1.ID}, BulkPatch{}}, {[]uuid.UUID{d1.ID}, BulkPatch{Visibility: ptrVis("x")}},
		{[]uuid.UUID{d1.ID}, BulkPatch{OriginalLocation: ptrStr(strings.Repeat("x", MaxOriginalLocation+1))}}} {
		if _, err := f.svc.BulkUpdate(ctx, A, p.ids, p.p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", p, err)
		}
	}

	states, err := f.svc.RecordStates(ctx, B, []uuid.UUID{d1.ID, hidden.ID, theirs.ID})
	if err != nil || len(states) != 3 {
		t.Fatalf("states %d %v", len(states), err)
	}
	if states, _ := f.svc.RecordStates(ctx, A, []uuid.UUID{hidden.ID}); len(states) != 0 {
		t.Fatal("a private document's state leaked")
	}
}

func TestBulkHandler(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	d := f.upload(t, A, uniquePDF(), scope.Private)
	h := BulkHandler(f.svc, discard)
	call := func(s scope.Scope, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/documents/bulk", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if s.Valid() {
			req = req.WithContext(scope.With(req.Context(), s))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := call(A, `{"ids":["`+d.ID.String()+`"],"visibility":"household"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"changed":1`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := call(A, `{"ids":[],"visibility":"household"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty %d", rec.Code)
	}
	if rec := call(A, `{"ids":["`+d.ID.String()+`"],"tags":["x"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field %d", rec.Code)
	}
	if rec := call(scope.Scope{}, `{}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no scope %d", rec.Code)
	}
}

func ptrVis(v scope.Visibility) *scope.Visibility { return &v }
func ptrStr(s string) *string                     { return &s }
