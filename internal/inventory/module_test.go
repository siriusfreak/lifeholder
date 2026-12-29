package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type nopDB struct{ calls int }

func (d *nopDB) InScope(_ context.Context, _ scope.Scope, fn func(pgx.Tx) error) error {
	d.calls++
	return fn(nil)
}

func (*nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

func TestModuleWiring(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	m, err := New(Deps{DB: &nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	if err := set.RegisterJobs(jobs.NewCollector()); err != nil {
		t.Fatal(err)
	}
	if m.Name() != "inventory" || m.EventHandler().Name() != "inventory" {
		t.Error("names")
	}
}

func TestEventHandler(t *testing.T) {
	db := &nopDB{}
	ins := &recordingInserter{}
	h := &EventHandler{db: db, ins: ins, now: time.Now}
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for _, kind := range []string{"shipment.purchase_updated", "document.created", "finance.transaction_imported"} {
		if err := h.HandleEvent(context.Background(), events.Event{Kind: kind, OwnerID: owner.UserID, HouseholdID: owner.HouseholdID}); err != nil {
			t.Fatal(err)
		}
	}
	if got := ins.checks(); len(got) != 1 || got[0].UserID != owner.UserID {
		t.Errorf("checks %+v", got)
	}
	if err := (DocumentDerived{}).DeleteSubject(context.Background(), nil, "document", uuid.New()); err != nil {
		t.Error(err)
	}
	if err := (DocumentDerived{}).SetSubjectVisibility(context.Background(), nil, "email", uuid.New(), scope.Private); err != nil {
		t.Error(err)
	}
}

func TestDailyAt(t *testing.T) {
	d := dailyAt{loc: time.UTC, hour: 8, mins: 5}
	if got := d.Next(time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 1, 2, 8, 5, 0, 0, time.UTC)) {
		t.Errorf("next %s", got)
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t)
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	do := func(s scope.Scope, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), s))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	a, b := f.hh.A, f.hh.B
	rec := do(a, http.MethodPost, "/api/inventory/items", `{"name":"Fernseher","room":"Wohnzimmer","category":"electronics",
		"purchase_price":"999.00","replacement_value":"1100","purchased_on":"2026-01-10","serial_no":"X1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	var it struct {
		ID    string `json:"id"`
		Value string `json:"value"`
		Mine  bool   `json:"mine"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	if it.Value != "1100.00" || !it.Mine {
		t.Errorf("item %s", rec.Body)
	}
	if rec = do(a, http.MethodPost, "/api/inventory/items", `{"name":"x","purchase_price":"abc"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad amount %d", rec.Code)
	}
	if rec = do(b, http.MethodDelete, "/api/inventory/items/"+it.ID, ""); rec.Code != http.StatusForbidden {
		t.Errorf("B delete %d", rec.Code)
	}
	if rec = do(b, http.MethodPut, "/api/inventory/items/"+it.ID, `{"name":"TV","quantity":1,"purchase_price":"999.00","serial_no":"X1"}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"mine":false`) {
		t.Errorf("B edit %d %s", rec.Code, rec.Body)
	}
	if rec = do(a, http.MethodGet, "/api/inventory/items", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"rooms":[]`) {
		t.Errorf("list %d %s", rec.Code, rec.Body)
	}
	rec = do(a, http.MethodPut, "/api/inventory/hausrat", `{"insured_sum":"500","living_area_m2":"70","verzicht":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"below_items"`) || !strings.Contains(rec.Body.String(), `"recommended_sum":"45500.00"`) {
		t.Errorf("hausrat %d %s", rec.Code, rec.Body)
	}
	if rec = do(b, http.MethodPut, "/api/inventory/private-share", `{"share":true}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"own_share_private":true`) {
		t.Errorf("share %d %s", rec.Code, rec.Body)
	}
	if rec = do(a, http.MethodGet, "/api/inventory/candidates?min=10", ""); rec.Code != http.StatusOK || rec.Body.String() != "{\"items\":[]}\n" {
		t.Errorf("candidates %d %q", rec.Code, rec.Body)
	}
	if rec = do(a, http.MethodPost, "/api/inventory/import", `{"items":[{"key":"order:`+uuid.NewString()+`"}]}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"skipped":1`) {
		t.Errorf("import %d %s", rec.Code, rec.Body)
	}
	if rec = do(a, http.MethodGet, "/api/inventory/claim-pack.html?ids="+it.ID, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "Schadenaufstellung") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("html %d %s", rec.Code, rec.Header())
	}
	rec = do(a, http.MethodGet, "/api/inventory/claim-pack.zip?room=Wohnzimmer", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" || !strings.HasPrefix(rec.Body.String(), "PK") {
		t.Errorf("zip %d %s", rec.Code, rec.Header())
	}
	if rec = do(a, http.MethodPut, "/api/inventory/items/"+it.ID+"/visibility", `{"visibility":"private"}`); rec.Code != http.StatusOK {
		t.Errorf("visibility %d %s", rec.Code, rec.Body)
	}
	if rec = do(b, http.MethodGet, "/api/inventory/claim-pack.html?ids="+it.ID, ""); strings.Contains(rec.Body.String(), "X1") {
		t.Error("B's pack shows A's private item")
	}
	if rec = do(a, http.MethodDelete, "/api/inventory/items/"+it.ID+"/attachments/"+uuid.NewString(), ""); rec.Code != http.StatusNotFound {
		t.Errorf("attachment %d", rec.Code)
	}
	if rec = do(a, http.MethodDelete, "/api/inventory/items/"+it.ID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete %d", rec.Code)
	}
}
