package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeSearcher struct {
	got    Query
	res    Result
	err    error
	cov    Coverage
	covErr error
	gotLS  ListScope
}

func (f *fakeSearcher) Coverage(_ context.Context, _ scope.Scope, ls ListScope) (Coverage, error) {
	f.gotLS = ls
	return f.cov, f.covErr
}

func (f *fakeSearcher) Search(_ context.Context, _ scope.Scope, q Query) (Result, error) {
	f.got = q
	return f.res, f.err
}

func withScope(s scope.Scope) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func TestSearchHTTP(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	when := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	hit := Hit{Ref: refs.Ref{Kind: "document", ID: uuid.New(), Title: "Rechnung RE 2026-311", URL: "/documents?doc=x",
		Visibility: scope.Household}, Snippet: "…Malerarbeiten…", Score: 0.03, OccurredAt: &when, Mine: true}

	tests := []struct {
		name   string
		scope  scope.Scope
		url    string
		res    Result
		err    error
		status int
		want   Query
	}{
		{"ok with filters", me, "/api/search?q=Rechnung&scope=household&kind=document&kind=email&limit=5",
			Result{Hits: []Hit{hit}, Mode: ModeHybrid}, nil, 200,
			Query{Text: "Rechnung", Scope: ScopeHousehold, Kinds: []string{"document", "email"}, Limit: 5}},
		{"missing q", me, "/api/search", Result{}, nil, 400, Query{}},
		{"limit out of range", me, "/api/search?q=x&limit=99", Result{}, nil, 400, Query{}},
		{"invalid query from the service", me, "/api/search?q=x", Result{}, ErrInvalid, 400, Query{Text: "x"}},
		{"unexpected error", me, "/api/search?q=x", Result{}, errors.New("db down"), 500, Query{Text: "x"}},
		{"no scope", scope.Scope{}, "/api/search?q=x", Result{}, nil, 401, Query{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := &fakeSearcher{res: tc.res, err: tc.err}
			mux := http.NewServeMux()
			Mount(mux, httpx.Chain{withScope(tc.scope)}, NewServer(fs), discard)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.url, nil))
			if rec.Code != tc.status {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if fs.got.Text != tc.want.Text || fs.got.Scope != tc.want.Scope || fs.got.Limit != tc.want.Limit ||
				!slices.Equal(fs.got.Kinds, tc.want.Kinds) {
				t.Fatalf("query %+v, want %+v", fs.got, tc.want)
			}
			if tc.status != 200 {
				return
			}
			var body struct {
				Mode  string `json:"mode"`
				Items []struct {
					Ref struct {
						Kind, Title, URL, Visibility string
						ID                           uuid.UUID
					} `json:"ref"`
					Snippet    string     `json:"snippet"`
					Mine       bool       `json:"mine"`
					OccurredAt *time.Time `json:"occurred_at"`
				} `json:"items"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			it := body.Items[0]
			if body.Mode != "hybrid" || it.Ref.ID != hit.Ref.ID || it.Ref.Kind != "document" || it.Ref.Visibility != "household" ||
				it.Snippet != hit.Snippet || !it.Mine || it.OccurredAt == nil || !it.OccurredAt.Equal(when) {
				t.Fatalf("body %s", rec.Body)
			}
		})
	}
}

func TestSearchHTTPDegradedAndExpansion(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	fs := &fakeSearcher{res: Result{Mode: ModeFullText, Degraded: []Degradation{DegradedSemantic, DegradedExpansion}}}
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(me)}, NewServer(fs), discard)
	get := func(url string) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", url, rec.Code, rec.Body)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	body := get("/api/search?q=" + "%D0%B4%D0%BE%D0%B3%D0%BE%D0%B2%D0%BE%D1%80")
	if !fs.got.Expand || body["degraded"] != true || body["expanded"] != false || body["expansion"] != nil {
		t.Fatalf("degraded body %v (expand %v)", body, fs.got.Expand)
	}
	if r, _ := body["degraded_reasons"].([]any); len(r) != 2 || r[0] != "semantic" || r[1] != "expansion" {
		t.Fatalf("reasons %v", body["degraded_reasons"])
	}
	fs.res = Result{Mode: ModeHybrid, Expansion: Expansion{"de": []string{"mietvertrag"}}}
	body = get("/api/search?q=x&expand=false")
	if fs.got.Expand || body["degraded"] != false || body["expanded"] != true {
		t.Fatalf("expanded body %v", body)
	}
	if x, _ := body["expansion"].(map[string]any); x == nil || fmt.Sprint(x["de"]) != "[mietvertrag]" || fmt.Sprint(x["en"]) != "[]" {
		t.Fatalf("expansion %v", body["expansion"])
	}
	if r, ok := body["degraded_reasons"].([]any); !ok || len(r) != 0 {
		t.Fatalf("reasons must be an empty list: %v", body["degraded_reasons"])
	}
}

func TestSearchCoverageHTTP(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	tests := []struct {
		name   string
		scope  scope.Scope
		url    string
		err    error
		status int
		ls     ListScope
	}{
		{"ok", me, "/api/search/coverage?scope=mine", nil, 200, ScopeMine},
		{"default scope", me, "/api/search/coverage", nil, 200, ""},
		{"bad scope", me, "/api/search/coverage?scope=everyone", nil, 400, ""},
		{"service error", me, "/api/search/coverage", errors.New("db down"), 500, ""},
		{"no scope", scope.Scope{}, "/api/search/coverage", nil, 401, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := &fakeSearcher{covErr: tc.err, cov: Coverage{Semantic: true, Total: 100, Embedded: 34,
				Kinds: []KindCoverage{{Kind: "email", Total: 80, Embedded: 14}, {Kind: "document", Total: 20, Embedded: 20}}}}
			mux := http.NewServeMux()
			Mount(mux, httpx.Chain{withScope(tc.scope)}, NewServer(fs), discard)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.url, nil))
			if rec.Code != tc.status {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if tc.status != 200 {
				return
			}
			if fs.gotLS != tc.ls {
				t.Fatalf("scope %q, want %q", fs.gotLS, tc.ls)
			}
			var body struct {
				Semantic        bool
				Total, Embedded int
				Kinds           []struct {
					Kind            string
					Total, Embedded int
				}
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if !body.Semantic || body.Total != 100 || body.Embedded != 34 || len(body.Kinds) != 2 || body.Kinds[0].Kind != "email" ||
				body.Kinds[0].Embedded != 14 {
				t.Fatalf("body %s", rec.Body)
			}
		})
	}
}
