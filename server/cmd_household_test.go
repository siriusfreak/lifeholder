package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/identity"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// call is a Connect JSON call of the browser's session, with its CSRF header and origin; it answers the
// status and the body.
func (b *browser) call(procedure, body string) (int, []byte) {
	b.t.Helper()
	req, err := http.NewRequest(http.MethodPost, b.base+procedure, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	for k, v := range map[string]string{"Content-Type": "application/json", "Connect-Protocol-Version": "1", "Origin": loginOrigin,
		httpx.CSRFHeader: "1"} {
		req.Header.Set(k, v)
	}
	for _, c := range b.cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (b *browser) me() (members int, household string) {
	b.t.Helper()
	code, body := b.call("/lifeholder.identity.v1.IdentityService/GetMe", `{}`)
	var r struct {
		Me struct {
			Role      string `json:"role"`
			Household struct {
				Name    string            `json:"name"`
				Members []json.RawMessage `json:"members"`
			} `json:"household"`
		} `json:"me"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &r) != nil {
		b.t.Fatalf("GetMe: %d %s", code, body)
	}
	return len(r.Me.Household.Members), r.Me.Household.Name
}

// TestEndToEndHouseholdAdministration runs invites in the composed binary with AUTH_MODE=login (ADR 0008 §8,
// owner decision 22): in the household of two seeded members an invite is a plan the other member approves,
// executed on the actions queue, and the invited address's sign-in joins the household; the operator's
// household create makes a second household in the same database, whose owner signs in through the invite
// link's address and sees nothing of the first.
func TestEndToEndHouseholdAdministration(t *testing.T) {
	idp := newLoginIdP(t)
	e := newE2E(t, "AUTH_MODE", "login", "OIDC_ISSUER", idp.srv.URL, "OIDC_JWKS_URL", "", "PUBLIC_ORIGIN", loginOrigin,
		"OIDC_CLIENT_SECRET", loginSecret)
	// What the composition root connects (H5's root request): identity's planner over the decision engine.
	host.Require[*identity.Module](e.app.graph).Service().UsePlanner(identityPlanner(func() (*actions.Proposals, bool) {
		return e.app.proposals, e.app.proposals != nil
	}))
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	newBrowser := func() *browser { return &browser{t: t, base: e.srv.URL, cookies: map[string]*http.Cookie{}} }
	anna, boris, dora := newBrowser(), newBrowser(), newBrowser()
	for _, s := range []struct {
		b          *browser
		sub, email string
	}{{anna, "sub-anna", "anna@example.test"}, {boris, "sub-boris", "boris@example.test"}} {
		if r := s.b.signIn(idp, s.sub, s.email, "/"); r.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %d", s.email, r.StatusCode)
		}
	}

	// Boris has no owner role; Anna's invite waits for Boris.
	if code, body := boris.call("/lifeholder.identity.v1.IdentityService/InviteMember", `{"email":"dora@example.test"}`); code != http.StatusForbidden {
		t.Fatalf("Boris invites: %d %s", code, body)
	}
	code, body := anna.call("/lifeholder.identity.v1.IdentityService/InviteMember", `{"email":"dora@example.test","displayName":"Dora"}`)
	var inv struct {
		PlanID          string `json:"plan_id"`
		ApprovalsNeeded int    `json:"approvals_needed"`
		Token           string `json:"token"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &inv) != nil || inv.PlanID == "" || inv.ApprovalsNeeded != 1 || inv.Token == "" {
		t.Fatalf("invite: %d %s", code, body)
	}
	if r := dora.signIn(idp, "sub-dora", "dora@example.test", "/"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("Dora before Boris approved: %d", r.StatusCode)
	}
	if r := dora.get("/invite/" + inv.Token); r.StatusCode != http.StatusNotFound {
		t.Fatalf("the link before the approval: %d", r.StatusCode)
	}
	if code, body := boris.call("/lifeholder.actions.v1.ActionsService/SecondApproveDecision", `{"id":"`+inv.PlanID+`"}`); code != http.StatusOK {
		t.Fatalf("Boris approves: %d %s", code, body)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, body := anna.call("/lifeholder.identity.v1.IdentityService/ListInvites", `{}`)
		if code == http.StatusOK && strings.Contains(string(body), `"status":"open"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the approved invite was not written: %d %s", code, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if r := dora.get("/invite/" + inv.Token); r.StatusCode != http.StatusOK {
		t.Fatalf("the link: %d", r.StatusCode)
	}
	// The invited address's sign-in joins the household.
	if r := dora.signIn(idp, "sub-dora", "dora@example.test", "/"); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("Dora signs in: %d", r.StatusCode)
	}
	if n, _ := dora.me(); n != 3 {
		t.Fatalf("Dora sees %d members", n)
	}

	// The operator's second household in the same database.
	env := map[string]string{"DATABASE_URL": e.db.AppDSN, "SYSTEM_DATABASE_URL": e.db.SystemDSN, "PUBLIC_ORIGIN": loginOrigin}
	var out, errOut bytes.Buffer
	// No pack of this build serves Austria: an Austrian household runs on the country-neutral defaults, said so.
	if code, ok := runHouseholdCommand(e.ctx, []string{"household", "create", "--country", "AT", "--owner", "nils@example.test"},
		func(k string) string { return env[k] }, &out, &errOut); !ok || code != 0 ||
		!strings.Contains(out.String(), "warning: no enabled country pack serves AT") {
		t.Fatalf("AT: %d %s %s", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	// The Dutch pack is compiled in: a Dutch household next to German ones would need two packs, which one
	// country per installation refuses (owner decision 2).
	if code, ok := runHouseholdCommand(e.ctx, []string{"household", "create", "--country", "NL", "--owner", "nils@example.test"},
		func(k string) string { return env[k] }, &out, &errOut); !ok || code == 0 || !strings.Contains(errOut.String()+out.String(), "one country per installation") {
		t.Fatalf("NL: %d %s %s", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code, ok := runHouseholdCommand(e.ctx, []string{"household", "create", "--country", "DE", "--owner", "Nina@example.test",
		"--name", "Second household"}, func(k string) string { return env[k] }, &out, &errOut); !ok || code != 0 {
		t.Fatalf("household create: %d %s %s", code, out.String(), errOut.String())
	}
	m := regexp.MustCompile(`invite: ` + regexp.QuoteMeta(loginOrigin) + `/invite/([A-Za-z0-9_-]{43}) `).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("output %q", out.String())
	}
	nina := newBrowser()
	if r := nina.get("/invite/" + m[1]); r.StatusCode != http.StatusOK {
		t.Fatalf("Nina's link: %d", r.StatusCode)
	}
	if r := nina.signIn(idp, "sub-nina", "nina@example.test", "/"); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("Nina signs in: %d", r.StatusCode)
	}
	if n, name := nina.me(); n != 1 || name != "Second household" {
		t.Fatalf("Nina sees %d members of %q", n, name)
	}
	if n, _ := anna.me(); n != 3 {
		t.Fatalf("Anna sees %d members", n)
	}
	if code, ok := runHouseholdCommand(e.ctx, []string{"household", "create", "--country", "DE", "--owner", "nina@example.test"},
		func(k string) string { return env[k] }, &out, &errOut); !ok || code != 1 {
		t.Fatalf("a second household for a login: %d", code)
	}
}

// The household command's arguments.
func TestHouseholdCommandUsage(t *testing.T) {
	for _, args := range [][]string{{"household"}, {"household", "delete"}, {"household", "create", "--owner", "a@example.test"},
		{"household", "create", "--country", "DE"}, {"household", "reinvite"}} {
		var out, errOut bytes.Buffer
		code, ok := runHouseholdCommand(t.Context(), args, func(string) string { return "" }, &out, &errOut)
		if !ok || code != 2 || !strings.Contains(errOut.String(), "usage: lifeholder household") {
			t.Errorf("%v: %d %v %q", args, code, ok, errOut.String())
		}
	}
	if _, ok := runHouseholdCommand(t.Context(), []string{"migrate"}, func(string) string { return "" }, io.Discard, io.Discard); ok {
		t.Error("another command was taken")
	}
	var errOut bytes.Buffer
	if code, _ := runHouseholdCommand(t.Context(), []string{"household", "create", "--country", "DE", "--owner", "a@example.test"},
		func(string) string { return "" }, io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), "DATABASE_URL") {
		t.Errorf("without a database: %d %q", code, errOut.String())
	}
}
