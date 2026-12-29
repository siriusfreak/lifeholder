package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// TestSeedDemoNL is the Dutch demo household (NL-0, roadmap §11) as its own end-to-end run: seed-demo
// on a Dutch installation (HOUSEHOLD_COUNTRY=NL) writes the household's ING account and the second
// member's own ABN AMRO account, the assessment in a tax case, the gym contract, a to-do and two
// Dutch task templates, and no German record; then the profile core+nl boots
// over that database and a member sees the household: the Dutch pack, the objection step of the
// assessment, the contract cancellable any time (Wet van Dam), every tax register
// tax.not_applicable.
func TestSeedDemoNL(t *testing.T) {
	t.Cleanup(region.EnableAll)
	t.Cleanup(func() {
		set, err := pack.Enable([]string{"de"}, pack.Options{})
		if err == nil {
			err = errors.Join(installCatalogs(set), bindCatalogs(set))
		}
		if err != nil {
			t.Error(err)
		}
	})
	d := dbtest.New(t)
	env := demoEnv(t, d, "HOUSEHOLD_COUNTRY", "NL", "HOUSEHOLD_TZ", "Europe/Amsterdam", "LIFEHOLDER_PACKS", "nl",
		"LIFEHOLDER_DEMO_MEMBERS", "2")
	getenv := func(k string) string { return env[k] }
	ctx := context.Background()
	var out bytes.Buffer
	if err := seedDemo(ctx, nil, getenv, &out); err != nil {
		t.Fatalf("seed: %v\n%s", err, out.String())
	}
	c := countDemo(t, d)
	t.Logf("NL demo: %+v", c)
	if c.Members != 2 || c.Accounts != 2 || c.Bookings < 5 || c.Documents != 1 || c.Subscriptions != 1 || c.Contracts != 0 ||
		c.Tasks < 2 || c.TaxItems != 0 || c.BrokerEvents != 0 {
		t.Fatalf("seeded %+v\n%s", c, out.String())
	}
	if err := seedDemo(ctx, nil, getenv, &out); err != nil || !strings.Contains(out.String(), "already there") {
		t.Fatalf("second seed: %v\n%s", err, out.String())
	}
	if err := seedDemo(ctx, []string{"--reset"}, getenv, &out); err != nil {
		t.Fatalf("reseed: %v\n%s", err, out.String())
	}
	if again := countDemo(t, d); again != c {
		t.Fatalf("--reset seeded %+v, the first seed %+v", again, c)
	}

	sctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	var logs bytes.Buffer
	a, err := newApp(sctx, getenv, &syncWriter{w: &logs}, withProfile(profileNL))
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
	if err := a.start(sctx); err != nil {
		t.Fatal(err)
	}
	var anna string
	if err := d.AsSystem(ctx, "test: the owner", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'anna@example.com'`).Scan(&anna)
	}); err != nil {
		t.Fatal(err)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	form := url.Values{"member": {anna}, "return_to": {"/"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+httpx.DemoPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", demoOrigin)
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var session *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == "lifeholder_session" {
			session = ck
		}
	}
	if session == nil {
		t.Fatalf("sign-in = %d, no session cookie", resp.StatusCode)
	}

	var me struct {
		Packs     []string `json:"packs"`
		Household struct {
			Settings struct {
				Country string `json:"country"`
			} `json:"settings"`
			Country string `json:"country"`
		} `json:"household"`
	}
	getJSON(t, noRedirect, srv.URL+"/api/identity/me", session, &me)
	if !slices.Equal(me.Packs, []string{"nl"}) {
		t.Errorf("packs %v, want [nl]", me.Packs)
	}

	// The owner sees the household's ING account, not the second member's own ABN AMRO account.
	var accounts []struct {
		Name       string `json:"name"`
		Visibility string `json:"visibility"`
	}
	getJSON(t, noRedirect, srv.URL+"/api/finance/accounts", session, &accounts)
	if len(accounts) != 1 || !strings.HasPrefix(accounts[0].Name, "ING") || accounts[0].Visibility != "household" {
		t.Errorf("accounts %+v, want the household's ING account only", accounts)
	}
	// The Dutch task templates of the return and the insurance switch are on, each with its to-do.
	var templates struct {
		Items []struct {
			Key     string `json:"key"`
			Enabled bool   `json:"enabled"`
			Next    *struct {
				Title string `json:"title"`
			} `json:"next"`
		} `json:"items"`
	}
	getJSON(t, noRedirect, srv.URL+"/api/tasks/templates", session, &templates)
	on := map[string]bool{}
	for _, tpl := range templates.Items {
		if tpl.Enabled && tpl.Next != nil {
			on[tpl.Key] = true
		}
	}
	if !on["aangifte_ib"] || !on["zorgverzekering_switch"] {
		t.Errorf("templates %+v, want aangifte_ib and zorgverzekering_switch on with a to-do", templates.Items)
	}

	var cases struct {
		Items []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"items"`
	}
	getJSON(t, noRedirect, srv.URL+"/api/cases", session, &cases)
	if len(cases.Items) != 1 || cases.Items[0].Kind != "tax" {
		t.Fatalf("cases %+v", cases.Items)
	}
	var steps struct {
		Items []struct {
			Key string  `json:"key"`
			Due *string `json:"due_on"`
		} `json:"items"`
	}
	getJSON(t, noRedirect, srv.URL+"/api/cases/"+cases.Items[0].ID+"/steps", session, &steps)
	if len(steps.Items) != 1 || steps.Items[0].Key != "bezwaar" || steps.Items[0].Due == nil {
		t.Errorf("steps %+v, want the objection with its due date", steps.Items)
	}

	var subs struct {
		Items []struct {
			Name          string `json:"name"`
			CancelAnytime bool   `json:"cancel_anytime"`
		} `json:"items"`
	}
	getJSON(t, noRedirect, srv.URL+"/api/subscriptions", session, &subs)
	if len(subs.Items) != 1 || !subs.Items[0].CancelAnytime {
		t.Errorf("subscriptions %+v, want the gym cancellable any time", subs.Items)
	}

	for _, proc := range registerProcedures {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+proc, strings.NewReader(`{"year":2025}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(session)
		req.Header.Set("Origin", demoOrigin)
		req.Header.Set(httpx.CSRFHeader, "1")
		req.Header.Set("Connect-Protocol-Version", "1")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "tax.not_applicable") {
			t.Errorf("%s: %d %s, want 400 tax.not_applicable", proc, resp.StatusCode, raw)
		}
	}
}
