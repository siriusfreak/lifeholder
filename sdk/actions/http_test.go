package actions_test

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

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeDecider struct {
	err      error
	filter   actions.ListFilter
	decided  uuid.UUID
	reverted uuid.UUID
	owner    uuid.UUID
}

func (f *fakeDecider) proposal(id uuid.UUID, st actions.Status) actions.Proposal {
	return actions.Proposal{ID: id, OwnerID: f.owner, Kind: "test.link", Params: json.RawMessage(`{"a":1}`),
		Origin: actions.OriginAgent, Status: st, Visibility: scope.Private, CreatedAt: time.Unix(0, 0)}
}

func (f *fakeDecider) List(_ context.Context, _ scope.Scope, fl actions.ListFilter) ([]actions.Proposal, error) {
	f.filter = fl
	return []actions.Proposal{f.proposal(uuid.New(), actions.StatusProposed)}, f.err
}
func (f *fakeDecider) Approve(_ context.Context, _ scope.Scope, id uuid.UUID) (actions.Proposal, error) {
	f.decided = id
	return f.proposal(id, actions.StatusApproved), f.err
}
func (f *fakeDecider) Reject(_ context.Context, _ scope.Scope, id uuid.UUID) (actions.Proposal, error) {
	f.decided = id
	return f.proposal(id, actions.StatusRejected), f.err
}
func (f *fakeDecider) RequestRevert(_ context.Context, _ scope.Scope, id uuid.UUID) error {
	f.reverted = id
	return f.err
}

const origin = "https://lh.example.test"

func actionsMux(d actions.Decider, s scope.Scope) *http.ServeMux {
	inject := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
	mux := http.NewServeMux()
	actions.Routes(mux, httpx.Chain{inject, httpx.CSRF(origin)}, d, discard)
	return mux
}

func post(path string) *http.Request {
	r := httptest.NewRequest("POST", path, nil)
	r.Header.Set("Origin", origin)
	r.Header.Set(httpx.CSRFHeader, "1")
	return r
}

func TestActionsHTTP(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	id := uuid.New()
	tests := []struct {
		name       string
		req        *http.Request
		err        error
		scope      scope.Scope
		status     int
		wantStatus string
	}{
		{"list", httptest.NewRequest("GET", "/api/actions?status=proposed&limit=5", nil), nil, me, 200, ""},
		{"list bad status", httptest.NewRequest("GET", "/api/actions?status=nope", nil), nil, me, 400, ""},
		{"list bad limit", httptest.NewRequest("GET", "/api/actions?limit=0", nil), nil, me, 400, ""},
		{"list unauthenticated", httptest.NewRequest("GET", "/api/actions", nil), nil, scope.Scope{}, 401, ""},
		{"approve", post("/api/actions/" + id.String() + "/approve"), nil, me, 200, "approved"},
		{"reject", post("/api/actions/" + id.String() + "/reject"), nil, me, 200, "rejected"},
		{"approve twice", post("/api/actions/" + id.String() + "/approve"), actions.ErrConflict, me, 409, ""},
		{"approve hidden", post("/api/actions/" + id.String() + "/approve"), actions.ErrNotFound, me, 404, ""},
		{"approve bad id", post("/api/actions/x/approve"), nil, me, 400, ""},
		{"approve without csrf", httptest.NewRequest("POST", "/api/actions/"+id.String()+"/approve", nil), nil, me, 403, ""},
		{"revert", post("/api/actions/" + id.String() + "/revert"), nil, me, 202, ""},
		{"internal", post("/api/actions/" + id.String() + "/approve"), errors.New("db secret"), me, 500, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := &fakeDecider{err: tc.err, owner: me.UserID}
			rec := httptest.NewRecorder()
			actionsMux(d, tc.scope).ServeHTTP(rec, tc.req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "secret") {
				t.Error("error text leaked")
			}
			if tc.wantStatus != "" {
				var p actions.ProposalJSON
				if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || string(p.Status) != tc.wantStatus || p.ID != id || !p.IsMine || d.decided != id {
					t.Errorf("body = %s", rec.Body)
				}
			}
			if tc.name == "list" && (d.filter.Status != actions.StatusProposed || d.filter.Limit != 5) {
				t.Errorf("filter = %+v", d.filter)
			}
			if tc.name == "revert" && d.reverted != id {
				t.Errorf("reverted = %s", d.reverted)
			}
		})
	}
}
