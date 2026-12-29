package httpx

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeDemoMembers struct {
	list []DemoMember
	err  error
}

func (f *fakeDemoMembers) DemoMembers(context.Context) ([]DemoMember, error) { return f.list, f.err }

type demoHarness struct {
	t       *testing.T
	demo    *Demo
	mux     *http.ServeMux
	store   *memSessions
	members *fakeDemoMembers
	anna    DemoMember
	users   *fakeResolver
}

func newDemoHarness(t *testing.T, origin string) *demoHarness {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": key}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	h := &demoHarness{t: t, store: &memSessions{}}
	h.anna = DemoMember{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: testHousehold}, Email: "anna@example.com",
		Name: "Anna <Beispiel>"}
	h.members = &fakeDemoMembers{list: []DemoMember{h.anna,
		{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: testHousehold}, Email: "boris@example.com"}}}
	// A resolver that would let anyone in: the demo must never ask it.
	h.users = &fakeResolver{scope: h.anna.Scope}
	h.demo, err = NewDemo(DemoConfig{PublicOrigin: origin, SessionTTL: time.Hour, Members: h.members, Sessions: h.store,
		Sealer: sealer, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	h.mux = http.NewServeMux()
	h.demo.Mount(h.mux)
	h.mux.Handle("GET /api/me", h.demo.Middleware(h.users, quietLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s, ok := RequireScope(w, r); ok {
			_, _ = w.Write([]byte(s.UserID.String()))
		}
	})))
	return h
}

func (h *demoHarness) do(r *http.Request, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	h.mux.ServeHTTP(rr, r)
	return rr
}

func (h *demoHarness) signIn(member, origin, returnTo string) *httptest.ResponseRecorder {
	form := url.Values{"member": {member}, "return_to": {returnTo}}
	r := httptest.NewRequest(http.MethodPost, DemoPath, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return h.do(r)
}

func sessionOf(t *testing.T, rr *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range rr.Result().Cookies() {
		if c.Name == name && c.Value != "" {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", name, rr.Result().Cookies())
	return nil
}

func TestDemoSignIn(t *testing.T) {
	h := newDemoHarness(t, "http://localhost:8088")

	// The page lists every member, names escaped, with the page to come back to.
	rr := h.do(httptest.NewRequest(http.MethodGet, DemoPath+"?return_to=/finance", nil))
	body := rr.Body.String()
	if rr.Code != 200 || !strings.Contains(body, "Anna &lt;Beispiel&gt;") || strings.Contains(body, "<Beispiel>") ||
		!strings.Contains(body, "boris@example.com") || !strings.Contains(body, h.anna.Scope.UserID.String()) ||
		!strings.Contains(body, `name="return_to" value="/finance"`) || !strings.Contains(body, "synthetic data") {
		t.Fatalf("page %d: %s", rr.Code, body)
	}
	if rr.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("page cacheable")
	}
	// Signed out, the API is 401 (the web app then opens this page).
	if rr := h.do(httptest.NewRequest(http.MethodGet, "/api/me", nil)); rr.Code != 401 {
		t.Fatalf("no session = %d", rr.Code)
	}

	rr = h.signIn(h.anna.Scope.UserID.String(), "http://localhost:8088", "/finance")
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/finance" {
		t.Fatalf("sign-in = %d %s", rr.Code, rr.Header().Get("Location"))
	}
	c := sessionOf(t, rr, "lifeholder_session")
	if !c.HttpOnly || c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != 3600 {
		t.Errorf("cookie = %+v", c)
	}
	if rr := h.do(httptest.NewRequest(http.MethodGet, "/api/me", nil), c); rr.Code != 200 || rr.Body.String() != h.anna.Scope.UserID.String() {
		t.Fatalf("with the session = %d %s", rr.Code, rr.Body.String())
	}

	// A bearer token never counts, not even next to a valid session; nor do identity headers.
	for name, hdr := range map[string][2]string{
		"bearer":         {"Authorization", "Bearer eyJhbGciOiJSUzI1NiJ9.e30.sig"},
		"proxy header":   {"X-Auth-Request-Email", "anna@example.com"},
		"forwarded user": {"X-Forwarded-User", "anna@example.com"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		r.Header.Set(hdr[0], hdr[1])
		if rr := h.do(r); rr.Code != 401 {
			t.Errorf("%s without a session = %d", name, rr.Code)
		}
		if name == "bearer" {
			r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
			r.Header.Set(hdr[0], hdr[1])
			if rr := h.do(r, c); rr.Code != 401 {
				t.Errorf("bearer next to a session = %d, want 401", rr.Code)
			}
		}
	}
	if h.users.got.Subject != "" {
		t.Errorf("the demo asked the token resolver: %+v", h.users.got)
	}
	// A cookie this app did not seal is refused before the store is asked.
	if rr := h.do(httptest.NewRequest(http.MethodGet, "/api/me", nil), &http.Cookie{Name: "lifeholder_session", Value: "forged"}); rr.Code != 401 {
		t.Errorf("forged cookie = %d", rr.Code)
	}

	// Signing in again replaces the session; the old cookie is dead.
	rr = h.signIn(h.members.list[1].Scope.UserID.String(), "http://localhost:8088", "")
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("second sign-in = %d %s", rr.Code, rr.Header().Get("Location"))
	}
	r := httptest.NewRequest(http.MethodPost, DemoPath, strings.NewReader(url.Values{"member": {h.members.list[1].Scope.UserID.String()}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin") // a browser that sends no Origin
	rr = h.do(r, c)
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("same-origin sign-in = %d", rr.Code)
	}
	boris := sessionOf(t, rr, "lifeholder_session")
	if rr := h.do(httptest.NewRequest(http.MethodGet, "/api/me", nil), c); rr.Code != 401 {
		t.Errorf("the replaced session still works: %d", rr.Code)
	}

	// Sign-out ends the session and goes back to the members.
	rr = h.do(httptest.NewRequest(http.MethodGet, LogoutPath, nil), boris)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != DemoPath {
		t.Fatalf("logout = %d %s", rr.Code, rr.Header().Get("Location"))
	}
	if rr := h.do(httptest.NewRequest(http.MethodGet, "/api/me", nil), boris); rr.Code != 401 {
		t.Errorf("after the sign-out = %d", rr.Code)
	}
	if h.store.count() != 1 { // the second sign-in's, never signed out
		t.Errorf("sessions left = %d", h.store.count())
	}
}

func TestDemoSignInRefusals(t *testing.T) {
	h := newDemoHarness(t, "https://demo.example.test")
	id := h.anna.Scope.UserID.String()
	for name, tc := range map[string]struct {
		member, origin string
		want           int
	}{
		"another site":      {id, "https://evil.example.test", 403},
		"no origin":         {id, "", 403},
		"null origin":       {id, "null", 403},
		"not a member":      {uuid.NewString(), "https://demo.example.test", 403},
		"no member":         {"", "https://demo.example.test", 400},
		"not an id":         {"anna@example.com", "https://demo.example.test", 400},
		"member, own site":  {id, "https://demo.example.test", http.StatusSeeOther},
		"own site, own way": {id, "https://DEMO.example.test:443", http.StatusSeeOther},
	} {
		rr := h.signIn(tc.member, tc.origin, "//evil.example.test/x")
		if rr.Code != tc.want {
			t.Errorf("%s = %d, want %d", name, rr.Code, tc.want)
		}
		if tc.want == http.StatusSeeOther {
			if loc := rr.Header().Get("Location"); loc != "/" {
				t.Errorf("%s: return_to to another host = %q", name, loc)
			}
			// https: the cookie is __Host- and Secure.
			if c := sessionOf(t, rr, "__Host-lifeholder_session"); !c.Secure {
				t.Errorf("cookie not Secure: %+v", c)
			}
		} else if len(rr.Result().Cookies()) != 0 {
			t.Errorf("%s set a cookie", name)
		}
	}
	// A cross-site navigation does not sign anyone out.
	r := httptest.NewRequest(http.MethodGet, LogoutPath, nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if rr := h.do(r); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" || len(rr.Result().Cookies()) != 0 {
		t.Errorf("cross-site logout = %d %s %v", rr.Code, rr.Header().Get("Location"), rr.Result().Cookies())
	}
	// The member list failing is a 500 page, not an empty list.
	h.members.err = errors.New("db down")
	if rr := h.do(httptest.NewRequest(http.MethodGet, DemoPath, nil)); rr.Code != 500 {
		t.Errorf("list failure = %d", rr.Code)
	}
	if rr := h.signIn(id, "https://demo.example.test", "/"); rr.Code != 500 {
		t.Errorf("sign-in with the list failing = %d", rr.Code)
	}
	h.members.err, h.members.list = nil, nil
	if rr := h.do(httptest.NewRequest(http.MethodGet, DemoPath, nil)); rr.Code != 200 || !strings.Contains(rr.Body.String(), "seed-demo") {
		t.Errorf("no members = %d %s", rr.Code, rr.Body.String())
	}
}

func TestNewDemoChecks(t *testing.T) {
	key := make([]byte, 32)
	sealer, _ := crypto.NewSealer(map[string][]byte{"k1": key}, "k1")
	ok := DemoConfig{PublicOrigin: "http://localhost:8088", SessionTTL: time.Hour, Members: &fakeDemoMembers{},
		Sessions: &memSessions{}, Sealer: sealer}
	if _, err := NewDemo(ok); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*DemoConfig){
		"no origin":   func(c *DemoConfig) { c.PublicOrigin = "" },
		"bad origin":  func(c *DemoConfig) { c.PublicOrigin = "localhost:8088" },
		"no members":  func(c *DemoConfig) { c.Members = nil },
		"no sessions": func(c *DemoConfig) { c.Sessions = nil },
		"no sealer":   func(c *DemoConfig) { c.Sealer = nil },
		"no ttl":      func(c *DemoConfig) { c.SessionTTL = 0 },
	} {
		c := ok
		mut(&c)
		if _, err := NewDemo(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := (noBearer{}).Verify(context.Background(), "x"); !errors.Is(err, ErrNoBearer) {
		t.Errorf("noBearer = %v", err)
	}
}

// A demo and a login on the same database and keys (an installation that tried the demo, then
// switched to AUTH_MODE=login) share the cookie name and the session store, but neither opens the
// other's sessions: anyone could start a demo session, and it must not outlive the demo.
func TestDemoAndLoginSessionsDoNotCross(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": key}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	store := &memSessions{}
	anna := DemoMember{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: testHousehold}, Email: "anna@example.com"}
	demo, err := NewDemo(DemoConfig{PublicOrigin: testOrigin, SessionTTL: time.Hour,
		Members: &fakeDemoMembers{list: []DemoMember{anna}}, Sessions: store, Sealer: sealer, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	demoMux := http.NewServeMux()
	demo.Mount(demoMux)
	demoMux.Handle("GET /api/me", demo.Middleware(&fakeResolver{scope: anna.Scope}, quietLogger())(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s, ok := RequireScope(w, r); ok {
				_, _ = w.Write([]byte(s.UserID.String()))
			}
		})))
	serveDemo := func(r *http.Request, c *http.Cookie) *httptest.ResponseRecorder {
		if c != nil {
			r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
		rr := httptest.NewRecorder()
		demoMux.ServeHTTP(rr, r)
		return rr
	}
	form := strings.NewReader(url.Values{"member": {anna.Scope.UserID.String()}}.Encode())
	r := httptest.NewRequest(http.MethodPost, DemoPath, form)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", testOrigin)
	demoCookie := sessionOf(t, serveDemo(r, nil), "__Host-lifeholder_session")
	if rr := serveDemo(httptest.NewRequest(http.MethodGet, "/api/me", nil), demoCookie); rr.Code != 200 {
		t.Fatalf("demo session in the demo = %d", rr.Code)
	}

	login := newLoginHarness(t, func(c *LoginConfig) { c.Sealer, c.Sessions = sealer, store })
	lookups := store.lookups
	if rr := login.serve(http.MethodGet, "/api/me", nil, demoCookie); rr.Code != http.StatusUnauthorized {
		t.Fatalf("demo session in login mode = %d, want 401", rr.Code)
	}
	if store.lookups != lookups {
		t.Error("the demo's cookie reached the store in login mode")
	}
	loginCookie := login.signIn()
	if loginCookie.Name != demoCookie.Name {
		t.Fatalf("cookie names %q and %q: the test no longer covers one cookie for both", loginCookie.Name, demoCookie.Name)
	}
	if rr := login.serve(http.MethodGet, "/api/me", nil, loginCookie); rr.Code != 200 {
		t.Fatalf("login session in login mode = %d", rr.Code)
	}
	lookups = store.lookups
	if rr := serveDemo(httptest.NewRequest(http.MethodGet, "/api/me", nil), loginCookie); rr.Code != http.StatusUnauthorized {
		t.Fatalf("login session in demo mode = %d, want 401", rr.Code)
	}
	if store.lookups != lookups {
		t.Error("the login's cookie reached the store in demo mode")
	}
}
