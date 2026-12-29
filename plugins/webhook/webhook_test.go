package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/notify"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

var sentAt = time.Unix(1_800_000_000, 0)

// TestPlugin builds the plugin alone and runs plugintest's checks: manifest against code (the
// vocabulary key), the contribution to notify's extension point, no egress of its own (every
// request goes through notify's client for the listed hosts), no agent tools. A signed POST
// reaches a listed host; a redirect is a failed send.
func TestPlugin(t *testing.T) {
	var body []byte
	var sig, ts, ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
			return
		}
		body, _ = io.ReadAll(r.Body)
		sig, ts, ua = r.Header.Get("X-Lifeholder-Signature"), r.Header.Get("X-Lifeholder-Timestamp"), r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	b := plugintest.Build(t, Def(), plugintest.Options{Now: func() time.Time { return sentAt }})
	var drivers []notify.ChannelDriver
	for _, c := range host.Contributions[notify.ChannelDriver](b.Graph) {
		drivers = append(drivers, c.Value)
	}
	if len(drivers) != 1 || drivers[0].Kind() != "webhook" || drivers[0] != b.Module.(*Module).Channel() {
		t.Fatalf("contributions %v", drivers)
	}
	if v := b.Module.(*Module).Vocabulary(); len(v) != 1 || v[0].Set != notify.SetChannelKind || v[0].Key != "webhook" {
		t.Fatalf("vocabulary %+v", v)
	}
	ch, hosts, ctx := drivers[0], notify.NewHosts(u.Host, srv.Client()), context.Background()
	tg := notify.Target{URL: " " + srv.URL + "/in ", Secret: "k", Topic: "dropped", Server: "dropped", Token: "dropped"}
	hint, err := ch.Validate(&tg, hosts)
	if err != nil || hint != u.Host || tg.URL != srv.URL+"/in" || tg.Topic != "" || tg.Server != "" || tg.Token != "" {
		t.Fatalf("validate: %q %+v %v", hint, tg, err)
	}
	due := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	m := notify.Message{Title: "New to-do: X", Link: "https://lh.test/deadlines", Reason: notify.ReasonEvent,
		EventKind: "task.created", Due: &due}
	if err := ch.Send(ctx, tg, m, hosts); err != nil {
		t.Fatal(err)
	}
	if ts != "1800000000" || sig != "sha256="+notify.Sign("k", ts, body) || ua != "lifeholder-notify" {
		t.Errorf("signature %q ts %q ua %q", sig, ts, ua)
	}
	var p Payload
	if err := json.Unmarshal(body, &p); err != nil || p.Title != m.Title || p.EventKind != "task.created" ||
		p.Reason != notify.ReasonEvent || p.Due == nil || *p.Due != "2026-12-02" || p.SentAt != "2027-01-15T08:00:00Z" {
		t.Errorf("body %s: %v", body, err)
	}
	// Without a secret nothing is signed.
	sig, ts = "", ""
	if err := ch.Send(ctx, notify.Target{URL: srv.URL}, m, hosts); err != nil || sig != "" || ts != "" {
		t.Errorf("unsigned: %v %q %q", err, sig, ts)
	}
	var se *notify.SendError
	if err := ch.Send(ctx, notify.Target{URL: srv.URL + "/redirect"}, m, hosts); !errors.As(err, &se) || se.Code != "http_302" || se.Retry {
		t.Errorf("redirect: %v", err)
	}
	// The allowlist is checked again when sending.
	if err := ch.Send(ctx, notify.Target{URL: srv.URL}, m, notify.NewHosts("", srv.Client())); !errors.As(err, &se) ||
		se.Code != "host_not_allowed" {
		t.Errorf("not allowed: %v", err)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")
}

func TestValidate(t *testing.T) {
	ch := &Channel{}
	hosts := notify.NewHosts(" Hooks.Example.test , ntfy.home.example:8080,", http.DefaultClient)
	for _, c := range []struct {
		url string
		err error
	}{
		{"https://hooks.example.test/notify?a=1", nil},
		{"http://ntfy.home.example:8080/hook", nil},
		{"https://ntfy.sh/x", notify.ErrHostNotAllowed},
		{"http://other.example/", notify.ErrHostNotAllowed},
		{"https://user:pw@hooks.example.test/", notify.ErrInvalid},
		{"ftp://hooks.example.test/", notify.ErrInvalid},
		{"hooks.example.test", notify.ErrInvalid},
		{"https://hooks.example.test/" + strings.Repeat("x", 500), notify.ErrInvalid},
	} {
		tg := notify.Target{URL: c.url}
		_, err := ch.Validate(&tg, hosts)
		if (c.err == nil) != (err == nil) || (c.err != nil && !errors.Is(err, c.err)) {
			t.Errorf("Validate(%q) = %v, want %v", c.url, err, c.err)
		}
	}
	tg := notify.Target{URL: "https://hooks.example.test/in", Secret: strings.Repeat("s", 201)}
	if _, err := ch.Validate(&tg, hosts); !errors.Is(err, notify.ErrInvalid) {
		t.Errorf("long secret: %v", err)
	}
}

func TestRetryCodes(t *testing.T) {
	status := http.StatusServiceUnavailable
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	ch, hosts := &Channel{now: time.Now}, notify.NewHosts(u.Host, srv.Client())
	var se *notify.SendError
	if err := ch.Send(context.Background(), notify.Target{URL: srv.URL}, notify.Message{}, hosts); !errors.As(err, &se) ||
		!se.Retry || se.Code != "http_503" {
		t.Errorf("503: %v", err)
	}
	status = http.StatusUnauthorized
	if err := ch.Send(context.Background(), notify.Target{URL: srv.URL}, notify.Message{}, hosts); !errors.As(err, &se) ||
		se.Retry || se.Code != "http_401" {
		t.Errorf("401: %v", err)
	}
}

func TestBodyCarriesTheMuteLink(t *testing.T) {
	m := notify.Message{Title: "x", Reason: notify.ReasonEvent, Topic: "task.a",
		MuteLink: "https://lh.test/settings?mute=task.a#notifications"}
	b, _ := json.Marshal(Body(m, sentAt))
	if !strings.Contains(string(b), `"mute_link":"https://lh.test/settings?mute=task.a#notifications"`) ||
		!strings.Contains(string(b), `"topic":"task.a"`) {
		t.Errorf("webhook %s", b)
	}
	m.MuteLink = ""
	if b, _ := json.Marshal(Body(m, sentAt)); strings.Contains(string(b), "topic") {
		t.Errorf("topic without link %s", b)
	}
}
