package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

// oidcFake serves a JWKS and signs Keycloak-shaped access tokens, so the end-to-end test runs the
// production auth path (JWT verification + identity binding) without build tags.
type oidcFake struct {
	srv *httptest.Server
	key *rsa.PrivateKey
}

func newOIDCFake(t testing.TB) *oidcFake {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &oidcFake{key: key}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *oidcFake) token(t testing.TB, sub, email string) string {
	t.Helper()
	now := time.Now()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": f.srv.URL, "aud": "lifeholder", "azp": "lifeholder", "sub": sub, "email": email,
		"email_verified": true, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"realm_access": map[string]any{"roles": []string{"lifeholder"}},
	})
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(f.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const e2eOrigin = "http://lifeholder.test"

type client struct {
	t     *testing.T
	base  string
	token string
}

func (c client) do(method, path string, body io.Reader, contentType string) (*http.Response, []byte) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if method != http.MethodGet {
		req.Header.Set("Origin", e2eOrigin)
		req.Header.Set(httpx.CSRFHeader, "1")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func (c client) json(method, path string, body io.Reader, contentType string, wantStatus int, out any) {
	c.t.Helper()
	resp, b := c.do(method, path, body, contentType)
	if resp.StatusCode != wantStatus {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, wantStatus, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
}

type notice struct {
	Event       string
	Kind        string `json:"kind"`
	SubjectKind string `json:"subject_kind"`
	SubjectID   string `json:"subject_id"`
}

// stream opens the SSE endpoint and returns everything it delivers.
type stream struct {
	mu      sync.Mutex
	notices []notice
	opened  chan struct{}
}

func (c client) stream(ctx context.Context) *stream {
	c.t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/events/stream", nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		c.t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	s := &stream{opened: make(chan struct{})}
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		var event string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				var n notice
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &n)
				n.Event = event
				s.mu.Lock()
				s.notices = append(s.notices, n)
				s.mu.Unlock()
			}
		}
	}()
	return s
}

func (s *stream) has(kind, subject string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.notices {
		if n.Event == "notice" && n.Kind == kind && n.SubjectID == subject {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

type docJSON struct {
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	Visibility string  `json:"visibility"`
	IsMine     bool    `json:"is_mine"`
	Issuer     *string `json:"issuer"`
}

type listJSON struct {
	Items []docJSON `json:"items"`
}

func (l listJSON) find(id string) (docJSON, bool) {
	for _, d := range l.Items {
		if d.ID == id {
			return d, true
		}
	}
	return docJSON{}, false
}

// TestEndToEnd runs the composed binary (real migrations, RLS, River, LISTEN/NOTIFY hub, SSE,
// JWT auth and identity binding) with only the blob store and the LLM replaced by fakes:
// upload as A → document.created and document.extracted over SSE → B cannot see the private
// document → A shares it → B sees and downloads it.
func TestEndToEnd(t *testing.T) {
	e := newE2E(t)
	a, srv, idp, ctx := e.app, e.srv, e.idp, e.ctx

	anon := client{t: t, base: srv.URL}
	if resp, _ := anon.do("GET", "/readyz", nil, ""); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("readyz before start = %d", resp.StatusCode)
	}
	if err := a.start(ctx); err != nil {
		t.Fatal(err)
	}
	if resp, _ := anon.do("GET", "/readyz", nil, ""); resp.StatusCode != 200 {
		t.Errorf("readyz = %d", resp.StatusCode)
	}
	// Auth runs before any generated binder: a malformed id or an unknown path tells an outsider
	// nothing about the API.
	for _, p := range []string{"/api/documents", "/api/documents/not-a-uuid", "/api/shipments?limit=x", "/api/nope"} {
		if resp, _ := anon.do("GET", p, nil, ""); resp.StatusCode != 401 {
			t.Errorf("unauthenticated GET %s = %d, want 401", p, resp.StatusCode)
		}
	}
	resp, b := anon.do("GET", "/documents", nil, "")
	if resp.StatusCode != 200 || !strings.Contains(string(b), "<html") {
		t.Errorf("SPA = %d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Errorf("SPA may be framed: %v", resp.Header)
	}

	alice := client{t: t, base: srv.URL, token: idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: srv.URL, token: idp.token(t, "sub-boris", "boris@example.test")}
	stranger := client{t: t, base: srv.URL, token: idp.token(t, "sub-x", "x@example.test")}
	if resp, _ := stranger.do("GET", "/api/identity/me", nil, ""); resp.StatusCode != 403 {
		t.Errorf("stranger = %d", resp.StatusCode)
	}

	var me struct {
		Email     string `json:"email"`
		Locale    string `json:"locale"`
		Household struct {
			Members []struct{ Email string } `json:"members"`
		} `json:"household"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &me)
	if me.Email != "anna@example.test" || len(me.Household.Members) != 2 {
		t.Fatalf("me = %+v", me)
	}
	alice.json("PATCH", "/api/identity/me", strings.NewReader(`{"locale":"en"}`), "application/json", 200, &me)
	if me.Locale != "en" {
		t.Errorf("locale = %s", me.Locale)
	}
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)

	// A Connect path no service of this build serves: 401 for an outsider (like /api), a JSON 404
	// for a member, never the SPA's index.html.
	const nope = "/lifeholder.nope.v1.NopeService/List"
	if resp, _ := anon.do("POST", nope, strings.NewReader(`{}`), "application/json"); resp.StatusCode != 401 {
		t.Errorf("unauthenticated %s = %d, want 401", nope, resp.StatusCode)
	}
	if resp, b := alice.do("POST", nope, strings.NewReader(`{}`), "application/json"); resp.StatusCode != 404 || strings.Contains(string(b), "<html") {
		t.Errorf("%s = %d %s, want a 404 problem", nope, resp.StatusCode, b)
	}

	streamCtx, stopStreams := context.WithCancel(ctx)
	defer stopStreams()
	aliceEvents := alice.stream(streamCtx)
	bobEvents := bob.stream(streamCtx)

	// Either member changes the household's "load data since" date; both are told over SSE and
	// both read the new date.
	var hh struct {
		Household struct {
			ID           string `json:"id"`
			HistoryStart string `json:"history_start"`
		} `json:"household"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &hh)
	if hh.Household.HistoryStart != "2025-01-01" {
		t.Fatalf("default history_start = %q", hh.Household.HistoryStart)
	}
	bob.json("PATCH", "/api/identity/household", strings.NewReader(`{"history_start":"2024-06-01"}`), "application/json", 200, nil)
	waitFor(t, "identity.household_updated over SSE", func() bool {
		return aliceEvents.has("identity.household_updated", hh.Household.ID) && bobEvents.has("identity.household_updated", hh.Household.ID)
	})
	alice.json("GET", "/api/identity/me", nil, "", 200, &hh)
	if hh.Household.HistoryStart != "2024-06-01" {
		t.Fatalf("history_start after B's change = %q", hh.Household.HistoryStart)
	}

	// Upload a private PDF as A.
	pdf := []byte("%PDF-1.4\n% lifeholder e2e\n%%EOF\n")
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("visibility", "private")
	fw, _ := mw.CreateFormFile("file", "Kontoauszug.pdf")
	_, _ = fw.Write(pdf)
	_ = mw.Close()
	var doc docJSON
	alice.json("POST", "/api/documents", &body, mw.FormDataContentType(), 201, &doc)
	if doc.Visibility != "private" || !doc.IsMine {
		t.Fatalf("uploaded = %+v", doc)
	}

	waitFor(t, "document.created over SSE", func() bool { return aliceEvents.has("document.created", doc.ID) })
	waitFor(t, "document.extracted over SSE", func() bool { return aliceEvents.has("document.extracted", doc.ID) })

	var list listJSON
	alice.json("GET", "/api/documents?scope=mine", nil, "", 200, &list)
	got, ok := list.find(doc.ID)
	if !ok || got.Status != "extracted" || got.Issuer == nil || *got.Issuer != "Fake Issuer GmbH" {
		t.Fatalf("A's list = %+v", list)
	}

	// B sees nothing of it: not in the list, not by id, not the file, not over SSE.
	bob.json("GET", "/api/documents", nil, "", 200, &list)
	if _, ok := list.find(doc.ID); ok {
		t.Fatal("B lists A's private document")
	}
	for _, p := range []string{"/api/documents/" + doc.ID, "/api/documents/" + doc.ID + "/content"} {
		if resp, _ := bob.do("GET", p, nil, ""); resp.StatusCode != 404 {
			t.Errorf("B GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
	if bobEvents.has("document.created", doc.ID) || bobEvents.has("document.extracted", doc.ID) {
		t.Error("B received notices about A's private document")
	}

	// A shares it with the household.
	if resp, _ := alice.do("PATCH", "/api/documents/"+doc.ID, strings.NewReader(`{"visibility":"household"}`), ""); resp.StatusCode != 415 {
		t.Errorf("PATCH without JSON content type = %d, want 415", resp.StatusCode)
	}
	alice.json("PATCH", "/api/documents/"+doc.ID, strings.NewReader(`{"visibility":"household"}`), "application/json", 200, &doc)
	waitFor(t, "document.updated reaching B", func() bool { return bobEvents.has("document.updated", doc.ID) })

	bob.json("GET", "/api/documents?scope=household", nil, "", 200, &list)
	shared, ok := list.find(doc.ID)
	if !ok || shared.IsMine {
		t.Fatalf("B's household list = %+v", list)
	}
	resp, content := bob.do("GET", "/api/documents/"+doc.ID+"/content", nil, "")
	if resp.StatusCode != 200 || !bytes.Equal(content, pdf) || resp.Header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("B download: %d %q", resp.StatusCode, content)
	}
	if resp, _ := bob.do("PATCH", "/api/documents/"+doc.ID, strings.NewReader(`{"visibility":"private"}`), "application/json"); resp.StatusCode != 403 {
		t.Errorf("B unshares A's document = %d, want 403", resp.StatusCode)
	}

	// CSRF: an unsafe request without the header is refused even with a valid token.
	req, _ := http.NewRequest("DELETE", srv.URL+"/api/documents/"+doc.ID, nil)
	req.Header.Set("Authorization", "Bearer "+alice.token)
	req.Header.Set("Origin", e2eOrigin)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Errorf("DELETE without CSRF header: %v %v", err, resp)
	}

	var proposals struct {
		Items []any `json:"items"`
	}
	alice.json("GET", "/api/actions", nil, "", 200, &proposals)
	if resp, _ := alice.do("POST", "/api/actions/"+doc.ID+"/approve", nil, ""); resp.StatusCode != 404 {
		t.Errorf("approve unknown proposal = %d", resp.StatusCode)
	}
	if resp, _ := alice.do("GET", "/api/nope", nil, ""); resp.StatusCode != 404 || resp.Header.Get("Content-Type") != httpx.ProblemContentType {
		t.Errorf("unknown API path = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// A deletes it; B is told.
	if resp, _ := alice.do("DELETE", "/api/documents/"+doc.ID, nil, ""); resp.StatusCode != 204 {
		t.Fatalf("delete = %d", resp.StatusCode)
	}
	waitFor(t, "document.deleted reaching B", func() bool { return bobEvents.has("document.deleted", doc.ID) })

	// Parcels: A tracks a DHL number; the track job asks the (fake) DHL API at once, with the
	// postcode of the household's address (the dhl plugin reads it through identity's settings).
	if code, b := agentRPC(t, alice, "/lifeholder.identity.v1.IdentityService/UpdateHousehold",
		`{"address":{"street":"Teststraße 1","postalCode":"10115","locality":"Berlin"}}`); code != 200 {
		t.Fatalf("UpdateHousehold: %d %s", code, b)
	}
	type shipmentJSON struct {
		ID          string `json:"id"`
		Carrier     string `json:"carrier"`
		Status      string `json:"status"`
		TrackingURL string `json:"tracking_url"`
		Events      []any  `json:"events"`
	}
	var sh shipmentJSON
	alice.json("POST", "/api/shipments", strings.NewReader(`{"tracking_number":"00340 4341 6109 4000 501","label":"Schuhe"}`),
		"application/json", 201, &sh)
	if sh.Carrier != "dhl" || sh.Status != "pending" || !strings.Contains(sh.TrackingURL, "00340434161094000501") {
		t.Fatalf("added parcel = %+v", sh)
	}
	waitFor(t, "shipment.status_changed over SSE", func() bool { return aliceEvents.has("shipment.status_changed", sh.ID) })
	alice.json("GET", "/api/shipments/"+sh.ID, nil, "", 200, &sh)
	if sh.Status != "out_for_delivery" || len(sh.Events) != 1 {
		t.Fatalf("tracked parcel = %+v", sh)
	}
	if pc, ok := e.dhlPostcodes.last(); !ok || pc != "10115" {
		t.Errorf("DHL asked with recipientPostalCode %q (asked: %v), want the household's 10115", pc, ok)
	}
	if resp, _ := bob.do("GET", "/api/shipments/"+sh.ID, nil, ""); resp.StatusCode != 404 {
		t.Errorf("B reads A's private parcel = %d", resp.StatusCode)
	}
	alice.json("PATCH", "/api/shipments/"+sh.ID, strings.NewReader(`{"visibility":"household"}`), "application/json", 200, nil)
	bob.json("GET", "/api/shipments/"+sh.ID, nil, "", 200, &sh)
	if resp, _ := bob.do("POST", "/api/shipments/"+sh.ID+"/refresh", nil, ""); resp.StatusCode != 403 {
		t.Errorf("B refreshes A's parcel = %d, want 403", resp.StatusCode)
	}
}

// e2eEnv is a composed app on a fresh database behind an httptest server, not yet started.
type e2eEnv struct {
	db  *dbtest.DB
	idp *oidcFake
	app *app
	srv *httptest.Server
	ctx context.Context
	// dhlPostcodes are what the fake DHL API was asked with (the household's postcode).
	dhlPostcodes *dhlPostcodes
}

// newE2E builds the app the way main does, with only the blob store, the LLM and the DHL API
// replaced by fakes; extra env entries override the defaults.
func newE2E(t testing.TB, extra ...string) *e2eEnv {
	t.Helper()
	return newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())}, extra...)
}

// newE2EWith is newE2E with opts instead of the fake LLM (the blob store is always in memory).
func newE2EWith(t testing.TB, opts []Option, extra ...string) *e2eEnv {
	t.Helper()
	d := dbtest.New(t)
	idp := newOIDCFake(t)
	// The DHL Unified API behind the plugins' egress check: every number is out for delivery. It
	// remembers the recipient's postcode of each call.
	postcodes := &dhlPostcodes{}
	dhl := handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "api-eu.dhl.com" || r.Header.Get("DHL-API-Key") != "dhl-test" || r.URL.Path != "/track/shipments" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		postcodes.add(r.URL.Query().Get("recipientPostalCode"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"shipments":[{"status":{"timestamp":"2026-11-20T08:00:00","statusCode":"transit",
			"description":"Die Sendung wurde in das Zustellfahrzeug geladen."},"events":[{"timestamp":"2026-11-20T08:00:00",
			"statusCode":"transit","description":"Die Sendung wurde in das Zustellfahrzeug geladen."}]}]}`)
	})}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	env := map[string]string{
		"DATABASE_URL":          d.AppDSN,
		"MIGRATE_DATABASE_URL":  d.OwnerDSN,
		"SYSTEM_DATABASE_URL":   d.SystemDSN,
		"PUBLIC_ORIGIN":         e2eOrigin,
		"OIDC_ISSUER":           idp.srv.URL,
		"OIDC_JWKS_URL":         idp.srv.URL + "/certs",
		"HOUSEHOLD_MEMBERS":     "anna@example.test,boris@example.test",
		"SEAL_KEYS":             "k1:" + base64.StdEncoding.EncodeToString(key),
		"SEAL_ACTIVE_KEY":       "k1",
		"BLOB_BACKEND":          "memory",
		"SHUTDOWN_DRAIN":        "0s",
		"LOG_LEVEL":             "warn",
		"SHIPMENTS_DHL_API_KEY": "dhl-test",
	}
	for i := 0; i+1 < len(extra); i += 2 {
		env[extra[i]] = extra[i+1]
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var logs bytes.Buffer
	a, err := newApp(ctx, func(k string) string { return env[k] }, &syncWriter{w: &logs},
		append([]Option{withBlobs(blob.NewMemory(nil)), withPluginTransport(dhl)}, opts...)...)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	// The members newApp seeded start in the default language (en); these tests read the Russian
	// texts, so both store ru, as the members of an installation that ran in Russian do.
	if err := d.AsSystem(ctx, "e2e: the seeded members read Russian", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET locale = 'ru'`)
		return err
	}); err != nil {
		t.Fatalf("pin locale: %v", err)
	}
	srv := httptest.NewServer(a.handler)
	t.Cleanup(func() {
		a.beginShutdown(context.Background())
		srv.Close()
		_ = a.stopJobs(context.Background(), 5*time.Second, 5*time.Second)
		a.close(context.Background())
		if t.Failed() {
			t.Logf("server logs:\n%s", logs.String())
		}
	})
	return &e2eEnv{db: d, idp: idp, app: a, srv: srv, ctx: ctx, dhlPostcodes: postcodes}
}

// dhlPostcodes are the recipientPostalCode values the fake DHL API was called with, in order.
type dhlPostcodes struct {
	mu   sync.Mutex
	seen []string
}

func (p *dhlPostcodes) add(v string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, v)
}

func (p *dhlPostcodes) last() (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seen) == 0 {
		return "", false
	}
	return p.seen[len(p.seen)-1], true
}

// handlerTransport answers requests with a handler, in process: a fake API the plugins' clients
// reach behind their egress check, without a network.
type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	in := r.Clone(r.Context())
	in.Host = r.URL.Host
	t.h.ServeHTTP(rec, in)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

// syncWriter serialises log writes from the server goroutines.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
