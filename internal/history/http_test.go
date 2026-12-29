package history

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUC struct {
	changes []Change
	err     error
	filter  RunFilter
}

func (f *fakeUC) RecordHistory(_ context.Context, _ scope.Scope, table string, _ uuid.UUID, _ int) ([]Change, error) {
	if !IsTable(table) {
		return nil, ErrInvalid
	}
	return f.changes, f.err
}

func (f *fakeUC) Runs(_ context.Context, _ scope.Scope, fl RunFilter) ([]Run, error) {
	f.filter = fl
	return []Run{{RunID: uuid.New(), ActorKind: "pipeline", Label: "pipelines.run_rule", Rows: 2, Updates: 2,
		Tables: []string{"transactions"}}}, f.err
}

func (f *fakeUC) Run(context.Context, scope.Scope, uuid.UUID) (RunDetail, error) {
	return RunDetail{}, ErrNotFound
}

func (f *fakeUC) Revert(context.Context, scope.Scope, uuid.UUID) (RevertResult, error) {
	return RevertResult{}, ErrTooLarge
}

func serve(t *testing.T, uc UseCases, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	withScope := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(scope.With(r.Context(), sc)))
		})
	}
	Mount(mux, httpx.Chain{withScope}, NewServer(uc), slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHTTPRecordHistoryKeepsExactValues(t *testing.T) {
	run := uuid.New()
	uc := &fakeUC{changes: []Change{{ID: 7, Table: "transactions", RowID: uuid.New(), Op: OpUpdate, ActorKind: "user",
		RunID: &run, At: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC),
		Fields: []Field{{Column: "amount", Old: []byte(`-10.50`), New: []byte(`-12.00`)}, {Column: "tax_tag", Old: []byte(`null`), New: []byte(`"spende"`)}}}}}
	rec := serve(t, uc, http.MethodGet, "/api/history/transactions/"+uuid.NewString())
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{`"old":-10.50`, `"new":-12.00`, `"old":null`, `"new":"spende"`, `"run_id":"` + run.String()} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %s: %s", want, body)
		}
	}
	if rec := serve(t, uc, http.MethodGet, "/api/history/users/"+uuid.NewString()); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown table: %d", rec.Code)
	}
}

func TestHTTPRunsAndErrors(t *testing.T) {
	uc := &fakeUC{}
	rec := serve(t, uc, http.MethodGet, "/api/history/runs?days=7&actor=pipeline&limit=5")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"label":"pipelines.run_rule"`) {
		t.Fatalf("runs: %d %s", rec.Code, rec.Body)
	}
	if uc.filter != (RunFilter{Days: 7, Actor: "pipeline", Limit: 5}) {
		t.Fatalf("filter = %+v", uc.filter)
	}
	if rec := serve(t, uc, http.MethodGet, "/api/history/runs/"+uuid.NewString()); rec.Code != http.StatusNotFound {
		t.Fatalf("missing run: %d", rec.Code)
	}
	if rec := serve(t, uc, http.MethodPost, "/api/history/runs/"+uuid.NewString()+"/revert"); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "run_too_large") {
		t.Fatalf("too large: %d %s", rec.Code, rec.Body)
	}
}
