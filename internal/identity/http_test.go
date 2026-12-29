package identity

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

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeProfiles struct {
	me        Me
	err       error
	patched   Patch
	household HouseholdPatch
}

func (f *fakeProfiles) UpdateHousehold(_ context.Context, _ scope.Scope, p HouseholdPatch) (Me, error) {
	f.household = p
	if p.HistoryStart != nil {
		f.me.Household.HistoryStart = *p.HistoryStart
	}
	if p.Country != nil {
		f.me.Household.Settings.Country = *p.Country
	}
	if p.Address != nil {
		f.me.Household.Settings.Address = *p.Address
	}
	return f.me, f.err
}

func (f *fakeProfiles) Me(context.Context, scope.Scope) (Me, error) { return f.me, f.err }
func (f *fakeProfiles) Update(_ context.Context, _ scope.Scope, p Patch) (Me, error) {
	f.patched = p
	if p.Locale != nil {
		f.me.Locale = *p.Locale
	}
	return f.me, f.err
}

const origin = "https://lh.example.test"

// withScope stands in for the auth middleware.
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

func newMux(p Profiles, s scope.Scope) *http.ServeMux {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s), httpx.CSRF(origin)}, NewServer(p), discard)
	return mux
}

func TestHTTPGetMe(t *testing.T) {
	me := Me{ID: uuid.New(), Email: owner, DisplayName: "A", Locale: LocaleEN, Role: RoleOwner}
	me.Household = Household{ID: uuid.New(), Name: "H", Members: []Member{{ID: me.ID, Email: owner, Role: RoleOwner}, {ID: uuid.New(), Email: spouse, Role: RoleMember}}}
	sc := scope.Scope{UserID: me.ID, HouseholdID: me.Household.ID}

	tests := []struct {
		name   string
		scope  scope.Scope
		err    error
		status int
	}{
		{"ok", sc, nil, 200},
		{"no scope", scope.Scope{}, nil, 401},
		{"user gone", sc, ErrNotFound, 404},
		{"internal", sc, errors.New("db down"), 500},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newMux(&fakeProfiles{me: me, err: tc.err}, tc.scope).ServeHTTP(rec, httptest.NewRequest("GET", "/api/identity/me", nil))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.status != 200 {
				if ct := rec.Header().Get("Content-Type"); ct != httpx.ProblemContentType {
					t.Errorf("content type = %q", ct)
				}
				if strings.Contains(rec.Body.String(), "db down") {
					t.Error("internal error text leaked")
				}
				return
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			hh := got["household"].(map[string]any)
			members := hh["members"].([]any)
			if got["locale"] != "en" || len(members) != 2 || members[0].(map[string]any)["is_me"] != true || members[1].(map[string]any)["is_me"] != false {
				t.Errorf("body = %s", rec.Body)
			}
		})
	}
}

func TestHTTPUpdateMe(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	tests := []struct {
		name    string
		body    string
		headers map[string]string
		err     error
		status  int
	}{
		{"ok", `{"locale":"en"}`, map[string]string{"Origin": origin, httpx.CSRFHeader: "1"}, nil, 200},
		{"csrf header missing", `{"locale":"en"}`, map[string]string{"Origin": origin}, nil, 403},
		{"cross origin", `{"locale":"en"}`, map[string]string{"Origin": "https://evil.example", httpx.CSRFHeader: "1"}, nil, 403},
		{"bad json", `{"locale":`, map[string]string{"Origin": origin, httpx.CSRFHeader: "1"}, nil, 400},
		{"validation", `{"display_name":""}`, map[string]string{"Origin": origin, httpx.CSRFHeader: "1"}, &ValidationError{Fields: []FieldError{{Field: "display_name", Message: "x"}}}, 422},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fp := &fakeProfiles{me: Me{ID: sc.UserID, Locale: LocaleRU}, err: tc.err}
			req := httptest.NewRequest("PATCH", "/api/identity/me", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			newMux(fp, sc).ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			switch tc.status {
			case 200:
				if fp.patched.Locale == nil || *fp.patched.Locale != LocaleEN || !strings.Contains(rec.Body.String(), `"locale":"en"`) {
					t.Errorf("patched = %+v body = %s", fp.patched, rec.Body)
				}
			case 422:
				var p apicommon.Problem
				if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Errors == nil || (*p.Errors)[0].Field != "display_name" {
					t.Errorf("problem = %s", rec.Body)
				}
			}
		})
	}
}

func TestHTTPUpdateHousehold(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ok := map[string]string{"Origin": origin, httpx.CSRFHeader: "1"}
	tests := []struct {
		name    string
		body    string
		headers map[string]string
		err     error
		status  int
	}{
		{"ok", `{"history_start":"2024-03-01"}`, ok, nil, 200},
		{"csrf header missing", `{"history_start":"2024-03-01"}`, map[string]string{"Origin": origin}, nil, 403},
		{"not a date", `{"history_start":"yesterday"}`, ok, nil, 400},
		{"validation", `{"history_start":"1999-12-31"}`, ok, &ValidationError{Fields: []FieldError{{Field: "history_start", Message: "x"}}}, 422},
		{"household gone", `{"history_start":"2024-03-01"}`, ok, ErrNotFound, 404},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fp := &fakeProfiles{me: Me{ID: sc.UserID, Locale: LocaleRU,
				Household: Household{ID: sc.HouseholdID, HistoryStart: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)}}, err: tc.err}
			req := httptest.NewRequest("PATCH", "/api/identity/household", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			newMux(fp, sc).ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.status == 200 {
				want := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
				if fp.household.HistoryStart == nil || !fp.household.HistoryStart.Equal(want) ||
					!strings.Contains(rec.Body.String(), `"history_start":"2024-03-01"`) {
					t.Errorf("patched = %+v body = %s", fp.household, rec.Body)
				}
			}
		})
	}
}

func TestHTTPUpdateHouseholdSettings(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ok := map[string]string{"Origin": origin, httpx.CSRFHeader: "1"}
	tests := []struct {
		name   string
		body   string
		err    error
		status int
	}{
		{"owner", `{"country":"NL","region":"NL","timezone":"Europe/Amsterdam","currency":"EUR","locale_default":"en","address":{"postal_code":"1234 AB"}}`, nil, 200},
		{"member", `{"country":"NL"}`, ErrOwnerOnly, 403},
		{"not a string", `{"country":7}`, nil, 400},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fp := &fakeProfiles{me: Me{ID: sc.UserID, Household: Household{ID: sc.HouseholdID,
				Settings: port.Household{Country: "DE", Region: "DE-BE", Timezone: "Europe/Berlin", Currency: "EUR", LocaleDefault: "en"}}},
				err: tc.err}
			req := httptest.NewRequest("PATCH", "/api/identity/household", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			for k, v := range ok {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			newMux(fp, sc).ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			switch tc.status {
			case 200:
				p := fp.household
				if p.Country == nil || *p.Country != "NL" || *p.Region != "NL" || *p.Timezone != "Europe/Amsterdam" ||
					*p.Currency != "EUR" || *p.LocaleDefault != "en" || p.Address == nil ||
					*p.Address != (port.Address{PostalCode: "1234 AB"}) || p.HistoryStart != nil {
					t.Errorf("patch = %+v", p)
				}
				var got struct {
					Household map[string]any `json:"household"`
					Modules   []string       `json:"enabled_modules"`
					Packs     []string       `json:"packs"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				addr := got.Household["address"].(map[string]any)
				if got.Household["country"] != "NL" || addr["postal_code"] != "1234 AB" || addr["street"] != "" ||
					got.Modules == nil || got.Packs == nil {
					t.Errorf("body = %s", rec.Body)
				}
			case 403:
				var p apicommon.Problem
				if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Code == nil || *p.Code != "forbidden" {
					t.Errorf("problem = %s", rec.Body)
				}
			}
		})
	}
}
