package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// The first-run setup's restart enables the chosen pack (ADR 0004 §4, H5's check, H5b's root
// requests): a fresh installation the operator configured no country for offers the setup to the
// owner of its first household; choosing no country pack for Germany (whose pack the binary
// compiles) answers restarting and asks the process to restart; the next start on the same database
// enables no pack and asks no more; an explicit LIFEHOLDER_PACKS wins over the choice.
func TestFirstRunSetupRestartEnablesTheChosenPack(t *testing.T) {
	d := dbtest.New(t)
	idp := newOIDCFake(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	env := map[string]string{
		"DATABASE_URL": d.AppDSN, "MIGRATE_DATABASE_URL": d.OwnerDSN, "SYSTEM_DATABASE_URL": d.SystemDSN,
		"PUBLIC_ORIGIN": e2eOrigin, "OIDC_ISSUER": idp.srv.URL, "OIDC_JWKS_URL": idp.srv.URL + "/certs",
		"HOUSEHOLD_MEMBERS": "anna@example.test,boris@example.test",
		"SEAL_KEYS":         "k1:" + base64.StdEncoding.EncodeToString(key), "SEAL_ACTIVE_KEY": "k1",
		"BLOB_BACKEND": "memory", "SHUTDOWN_DRAIN": "0s", "LOG_LEVEL": "info",
	}
	type started struct {
		a    *app
		anna client
		logs *bytes.Buffer
	}
	start := func(extra ...string) started {
		t.Helper()
		e := map[string]string{}
		for k, v := range env {
			e[k] = v
		}
		for i := 0; i+1 < len(extra); i += 2 {
			e[extra[i]] = extra[i+1]
		}
		ctx, cancel := context.WithCancel(context.Background())
		var logs bytes.Buffer
		a, err := newApp(ctx, func(k string) string { return e[k] }, &syncWriter{w: &logs},
			withBlobs(blob.NewMemory(nil)), withModelBuilder(fakeModelBuilder()))
		if err != nil {
			cancel()
			t.Fatalf("newApp: %v", err)
		}
		srv := httptest.NewServer(a.handler)
		t.Cleanup(func() {
			a.beginShutdown(context.Background())
			srv.Close()
			_ = a.stopJobs(context.Background(), 5*time.Second, 5*time.Second)
			a.close(context.Background())
			cancel()
			if t.Failed() {
				t.Logf("server logs:\n%s", logs.String())
			}
		})
		return started{a: a, logs: &logs,
			anna: client{t: t, base: srv.URL, token: idp.token(t, "sub-anna", "anna@example.test")}}
	}
	type setupAnswer struct {
		Setup struct {
			Pending     bool `json:"pending"`
			CanComplete bool `json:"can_complete"`
			Restarts    bool `json:"restarts"`
		} `json:"setup"`
		RestartNeeded bool `json:"restart_needed"`
		Restarting    bool `json:"restarting"`
	}
	const getSetup = "/lifeholder.identity.v1.IdentityService/GetSetup"
	const completeSetup = "/lifeholder.identity.v1.IdentityService/CompleteSetup"
	packsOf := func(s started) []string {
		var me struct {
			Packs []string `json:"packs"`
		}
		s.anna.json(http.MethodGet, "/api/identity/me", nil, "", http.StatusOK, &me)
		return me.Packs
	}

	first := start()
	if got := packsOf(first); !slices.Equal(got, []string{"de"}) {
		t.Fatalf("first start: packs %v, want [de]", got)
	}
	var got setupAnswer
	setupRPC(t, first.anna, getSetup, `{}`, &got)
	if !got.Setup.Pending || !got.Setup.CanComplete || !got.Setup.Restarts {
		t.Fatalf("first start: setup %+v, want pending, the owner choosing, restarting", got.Setup)
	}
	setupRPC(t, first.anna, completeSetup, `{"pack":"","country":"DE","timezone":"Europe/Berlin"}`, &got)
	if !got.RestartNeeded || !got.Restarting || got.Setup.Pending {
		t.Fatalf("complete: %+v, want restart_needed and restarting, no longer pending", got)
	}
	select {
	case <-first.a.restart:
	default:
		t.Fatal("the choice did not ask the process to restart")
	}

	second := start()
	if got := packsOf(second); len(got) != 0 {
		t.Fatalf("after the restart: packs %v, want none", got)
	}
	if !strings.Contains(second.logs.String(), "the first-run setup chose no country pack") {
		t.Error("the second start does not log the setup's choice")
	}
	setupRPC(t, second.anna, getSetup, `{}`, &got)
	if got.Setup.Pending {
		t.Fatal("after the restart the setup still waits")
	}

	third := start("LIFEHOLDER_PACKS", "de")
	if got := packsOf(third); !slices.Equal(got, []string{"de"}) {
		t.Fatalf("LIFEHOLDER_PACKS=de: packs %v, want [de]", got)
	}
}

// The operator's own choice, or the demo, means no setup: nothing is pending.
func TestFirstRunSetupOffer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		env   map[string]string
		offer bool
	}{
		{"fresh", map[string]string{}, true},
		{"packs", map[string]string{"LIFEHOLDER_PACKS": "de"}, false},
		{"country", map[string]string{"HOUSEHOLD_COUNTRY": "DE"}, false},
		{"region", map[string]string{"HOUSEHOLD_REGION": "DE-BE"}, false},
	} {
		getenv := func(k string) string { return tc.env[k] }
		c, err := firstRunSetup(config.Config{}, getenv, getenv, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.Offer != tc.offer {
			t.Errorf("%s: offer %v, want %v", tc.name, c.Offer, tc.offer)
		}
		if len(c.Packs) == 0 || c.Packs[0].ID != "de" || c.Packs[0].Timezone != "Europe/Berlin" {
			t.Errorf("%s: packs %+v", tc.name, c.Packs)
		}
	}
	demo := config.Config{}
	demo.Demo = true
	if c, _ := firstRunSetup(demo, func(string) string { return "" }, func(string) string { return "" }, nil, nil); c.Offer {
		t.Error("the demo offers the setup")
	}
}

// setupRPC calls an identity procedure over Connect's JSON protocol and decodes its answer.
func setupRPC(t *testing.T, c client, procedure, body string, out any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+procedure, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Origin", e2eOrigin)
	req.Header.Set(httpx.CSRFHeader, "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: status %d: %s", procedure, resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s: %v: %s", procedure, err, raw)
	}
}
