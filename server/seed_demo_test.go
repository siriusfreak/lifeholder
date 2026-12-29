package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

const demoOrigin = "http://localhost:8088"

// demoEnv is a demo installation's environment on a fresh test database (files on disk: the
// demo's binary has no in-memory store).
func demoEnv(t *testing.T, d *dbtest.DB, extra ...string) map[string]string {
	t.Helper()
	env := map[string]string{
		"DATABASE_URL": d.AppDSN, "MIGRATE_DATABASE_URL": d.OwnerDSN, "SYSTEM_DATABASE_URL": d.SystemDSN,
		"PUBLIC_ORIGIN": demoOrigin, "AUTH_MODE": "demo", "LIFEHOLDER_DEMO": "1", "LLM_PRIMARY_PROVIDER": "fake",
		"SEAL_KEYS": "demo:" + strings.Repeat("A", 43) + "=", "SEAL_ACTIVE_KEY": "demo",
		"BLOB_BACKEND": "fs", "BLOB_FS_DIR": t.TempDir(), "LOG_LEVEL": "warn", "SHUTDOWN_DRAIN": "0s",
	}
	for i := 0; i+1 < len(extra); i += 2 {
		env[extra[i]] = extra[i+1]
	}
	return env
}

type demoCounts struct {
	Members, Accounts, Bookings, Documents, Subscriptions, Contracts, Tasks, TaxItems, BrokerEvents int
}

func countDemo(t *testing.T, d *dbtest.DB) demoCounts {
	t.Helper()
	var c demoCounts
	err := d.AsSystem(context.Background(), "test: count the demo", func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT
			(SELECT count(*) FROM users WHERE display_name <> ''), (SELECT count(*) FROM accounts),
			(SELECT count(*) FROM transactions), (SELECT count(*) FROM documents), (SELECT count(*) FROM subscriptions),
			(SELECT count(*) FROM utility_contracts), (SELECT count(*) FROM tasks), (SELECT count(*) FROM tax_items),
			(SELECT count(*) FROM broker_events)`).
			Scan(&c.Members, &c.Accounts, &c.Bookings, &c.Documents, &c.Subscriptions, &c.Contracts, &c.Tasks, &c.TaxItems,
				&c.BrokerEvents)
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestSeedDemo seeds a demo household of one, two and three members on fresh databases, seeds it
// again (nothing changes) and with --reset (the same household again), then serves it: the sign-in
// page lists the members, a member signs in, the queued jobs read the documents and categorise the
// bookings with the scripted model.
func TestSeedDemo(t *testing.T) {
	for n := 1; n <= 3; n++ {
		t.Run(strconv.Itoa(n)+" members", func(t *testing.T) {
			t.Parallel()
			d := dbtest.New(t)
			env := demoEnv(t, d, "LIFEHOLDER_DEMO_MEMBERS", strconv.Itoa(n))
			getenv := func(k string) string { return env[k] }
			ctx := context.Background()
			var out bytes.Buffer
			if err := seedDemo(ctx, nil, getenv, &out); err != nil {
				t.Fatalf("seed: %v\n%s", err, out.String())
			}
			first := countDemo(t, d)
			t.Logf("%d members: %+v", n, first)
			accounts := map[int]int{1: 2, 2: 3, 3: 4}[n] // + Klarna; Boris's joint; Clara's
			if first.Members != n || first.Accounts != accounts || first.Bookings < 100*n || first.Documents < 6 ||
				first.Subscriptions < 4 || first.Contracts != 1 || first.Tasks < 4 || first.TaxItems < min(n, 2) || first.BrokerEvents < 12 {
				t.Fatalf("seeded %+v", first)
			}
			if err := seedDemo(ctx, nil, getenv, &out); err != nil || !strings.Contains(out.String(), "already there") {
				t.Fatalf("second seed: %v\n%s", err, out.String())
			}
			if again := countDemo(t, d); again != first {
				t.Fatalf("a second seed changed the data: %+v, was %+v", again, first)
			}
			if err := seedDemo(ctx, []string{"--reset", "--members", strconv.Itoa(n)}, getenv, &out); err != nil {
				t.Fatalf("reseed: %v\n%s", err, out.String())
			}
			if again := countDemo(t, d); again != first {
				t.Fatalf("--reset seeded %+v, the first seed %+v", again, first)
			}
			serveDemo(t, d, env, n)
		})
	}
}

// serveDemo starts the demo server over the seeded database and looks around as its first member.
func serveDemo(t *testing.T, d *dbtest.DB, env map[string]string, n int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var logs bytes.Buffer
	a, err := newApp(ctx, func(k string) string { return env[k] }, &syncWriter{w: &logs})
	if err != nil {
		t.Fatalf("newApp: %v", err)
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
	if !strings.Contains(logs.String(), "DEMO MODE") {
		t.Errorf("no loud warning at start:\n%s", logs.String())
	}
	if err := a.start(ctx); err != nil {
		t.Fatal(err)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	var cfg httpx.AuthInfo
	getJSON(t, noRedirect, srv.URL+httpx.AuthConfigPath, nil, &cfg)
	if cfg.Mode != "demo" || cfg.LoginURL != httpx.DemoPath || cfg.LogoutURL != httpx.LogoutPath {
		t.Fatalf("auth config = %+v", cfg)
	}
	resp, err := noRedirect.Get(srv.URL + httpx.DemoPath)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for i, name := range demoNames[:n] {
		if !strings.Contains(string(page), name) {
			t.Errorf("sign-in page lacks member %d %q:\n%s", i, name, page)
		}
	}
	if n < 3 && strings.Contains(string(page), demoNames[2]) {
		t.Errorf("sign-in page lists a member who is not there")
	}

	var anna string
	if err := d.AsSystem(ctx, "test: the owner", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'anna@example.com'`).Scan(&anna)
	}); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"member": {anna}, "return_to": {"/finance"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+httpx.DemoPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", demoOrigin)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/finance" {
		t.Fatalf("sign-in = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "lifeholder_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatal("no session cookie")
	}
	var me struct {
		Email     string `json:"email"`
		Household struct {
			Members []struct {
				Email string `json:"email"`
			} `json:"members"`
		} `json:"household"`
	}
	getJSON(t, noRedirect, srv.URL+"/api/identity/me", session, &me)
	if me.Email != "anna@example.com" || len(me.Household.Members) != n {
		t.Fatalf("me = %+v", me)
	}
	// No session, or a bearer token next to it: 401.
	if code := status(t, noRedirect, srv.URL+"/api/identity/me", nil, ""); code != 401 {
		t.Errorf("without a session = %d", code)
	}
	if code := status(t, noRedirect, srv.URL+"/api/identity/me", session, "Bearer x.y.z"); code != 401 {
		t.Errorf("bearer next to the session = %d", code)
	}

	// The server works through what the seed queued: documents read by the scripted model (their
	// deadlines become tasks), bookings categorised.
	admin := superConn(t, d)
	// The server works through what the seed queued (slowly: hundreds of bookings in batches, next to
	// the tax register, subscription detection and the documents): the documents read by the
	// scripted model, nearly every booking categorised by merchant, rule or the model's keywords.
	var extracted, docs, categorised, bookings int
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if err := admin.QueryRow(ctx, `SELECT (SELECT count(*) FILTER (WHERE status = 'extracted') FROM documents),
				(SELECT count(*) FROM documents), (SELECT count(*) FILTER (WHERE category_key IS NOT NULL) FROM transactions),
				(SELECT count(*) FROM transactions)`).Scan(&extracted, &docs, &categorised, &bookings); err != nil {
			t.Fatal(err)
		}
		if docs > 0 && extracted == docs && categorised*10 >= bookings*9 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("documents %d/%d extracted, bookings %d/%d categorised", extracted, docs, categorised, bookings)
		}
	}
	t.Logf("documents %d/%d extracted, bookings %d/%d categorised", extracted, docs, categorised, bookings)
	var issuer, total, deadline string
	if err := admin.QueryRow(ctx, `SELECT extracted->'issuer'->>'name', extracted->'amounts'->>'total',
			COALESCE(extracted->>'deadline', '') FROM documents WHERE filename = 'stadtwerke-abrechnung.pdf'`).
		Scan(&issuer, &total, &deadline); err != nil {
		t.Fatal(err)
	}
	if issuer != "Stadtwerke Beispielstadt GmbH" || total != "1118.40" || deadline == "" {
		t.Errorf("the scripted model read the bill as %q %q %q", issuer, total, deadline)
	}
}

// superConn is the test server's superuser on the test database: it reads past RLS and the
// system role's column grants.
func superConn(t *testing.T, d *dbtest.DB) *pgx.Conn {
	t.Helper()
	u, _ := url.Parse(d.AppDSN)
	base, _ := url.Parse(os.Getenv(dbtest.EnvURL))
	u.User = base.User
	c, err := pgx.Connect(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func getJSON(t *testing.T, c *http.Client, u string, session *http.Cookie, out any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	if session != nil {
		req.AddCookie(session)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s = %d: %s", u, resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("GET %s: %v: %s", u, err, b)
	}
}

func status(t *testing.T, c *http.Client, u string, session *http.Cookie, authorization string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	if session != nil {
		req.AddCookie(session)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// TestSeedDemoRefusals: seed-demo writes only into a demo installation of invented people.
func TestSeedDemoRefusals(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	var out bytes.Buffer
	run := func(env map[string]string, args ...string) error {
		return seedDemo(ctx, args, func(k string) string { return env[k] }, &out)
	}
	// Not a demo: a login installation is refused before the database is touched.
	env := demoEnv(t, d, "AUTH_MODE", "login", "LIFEHOLDER_DEMO", "", "OIDC_ISSUER", "https://idp.example.test",
		"HOUSEHOLD_MEMBERS", "anna@example.com", "LLM_PRIMARY_PROVIDER", "")
	if err := run(env); err == nil || !strings.Contains(err.Error(), "demo installation") {
		t.Fatalf("on a login installation: %v", err)
	}
	env = demoEnv(t, d)
	for _, args := range [][]string{{"--members", "0"}, {"--members", "4"}, {"--members", "3"}, {"extra"}} {
		if err := run(env, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	// A real person in the database (an earlier, real configuration): refused, nothing written.
	if err := d.AsSystem(ctx, "test: a real member", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO households (name, country, timezone) VALUES ('Real', 'DE', 'Europe/Berlin');
			INSERT INTO users (household_id, email, role) SELECT id, 'someone@gmail.com', 'owner' FROM households`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := run(env); err == nil || !strings.Contains(err.Error(), "real-looking") {
		t.Fatalf("with a real member: %v", err)
	}
	if c := countDemo(t, d); c.Accounts != 0 || c.Bookings != 0 {
		t.Fatalf("wrote %+v", c)
	}
	// Nor does the demo server start there; and neither put the demo's people into the real
	// household (identity's seed would make Anna an owner of it, open to anyone at /auth/demo).
	if _, err := newApp(ctx, func(k string) string { return env[k] }, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "real-looking") {
		t.Fatalf("demo server with a real member: %v", err)
	}
	var emails string
	if err := d.AsSystem(ctx, "test: the members", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT string_agg(email, ',' ORDER BY email) FROM users`).Scan(&emails)
	}); err != nil {
		t.Fatal(err)
	}
	if emails != "someone@gmail.com" {
		t.Fatalf("members after the refusals: %s", emails)
	}
	// The scripted model is the demo's only.
	env = demoEnv(t, d, "AUTH_MODE", "login", "LIFEHOLDER_DEMO", "", "OIDC_ISSUER", "https://idp.example.test",
		"OIDC_JWKS_URL", "https://idp.example.test/jwks", "HOUSEHOLD_MEMBERS", "anna@example.com", "PUBLIC_ORIGIN", "https://lh.example.test")
	if _, err := newApp(ctx, func(k string) string { return env[k] }, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "LLM_PRIMARY_PROVIDER=fake") {
		t.Fatalf("fake model outside a demo: %v", err)
	}
}
