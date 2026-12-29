package ntfy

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

// publicServer answers the plugin's own client (behind the egress check) for ntfy.sh.
type publicServer struct {
	got  Message
	auth string
	n    int
}

func (p *publicServer) RoundTrip(r *http.Request) (*http.Response, error) {
	p.n++
	p.auth = r.Header.Get("Authorization")
	if err := json.NewDecoder(r.Body).Decode(&p.got); err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

// TestPlugin builds the plugin alone and runs plugintest's checks: manifest against code (the
// vocabulary key), the contribution to notify's extension point, egress (only ntfy.sh is dialled
// by the plugin itself), and no agent tools.
func TestPlugin(t *testing.T) {
	pub := &publicServer{}
	b := plugintest.Build(t, Def(), plugintest.Options{Transport: pub})
	var drivers []notify.ChannelDriver
	for _, c := range host.Contributions[notify.ChannelDriver](b.Graph) {
		if c.Unit != "ntfy" {
			t.Fatalf("contributed by %s", c.Unit)
		}
		drivers = append(drivers, c.Value)
	}
	if len(drivers) != 1 || drivers[0].Kind() != "ntfy" || drivers[0] != b.Module.(*Module).Channel() {
		t.Fatalf("contributions %v", drivers)
	}
	if v := b.Module.(*Module).Vocabulary(); len(v) != 1 || v[0].Set != notify.SetChannelKind || v[0].Key != "ntfy" {
		t.Fatalf("vocabulary %+v", v)
	}
	ch := drivers[0]
	hosts := notify.NewHosts("", http.DefaultClient)
	tg := notify.Target{Topic: "lh-reminders_42", Token: "tk_abc", URL: "https://dropped.example", Secret: "dropped"}
	if _, err := ch.Validate(&tg, hosts); err != nil {
		t.Fatal(err)
	}
	due := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	m := notify.Message{Title: "Сегодня: Kündigung", Body: "Срок: 26.11.2026", Due: &due, Link: "https://lh.test/deadlines",
		Reason: notify.ReasonDueToday}
	if err := ch.Send(context.Background(), tg, m, hosts); err != nil {
		t.Fatal(err)
	}
	if pub.n != 1 || pub.got.Topic != "lh-reminders_42" || pub.got.Title != m.Title || pub.got.Message != m.Body ||
		pub.got.Click != m.Link || pub.got.Priority != 4 || pub.got.Tags[0] != "date" || pub.auth != "Bearer tk_abc" {
		t.Errorf("ntfy got %+v auth %q", pub.got, pub.auth)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")
}

func TestValidate(t *testing.T) {
	ch := &Channel{}
	hosts := notify.NewHosts(" Hooks.Example.test , ntfy.home.example:8080,", http.DefaultClient)
	for _, c := range []struct {
		server string
		err    error
	}{
		{"https://ntfy.sh", nil},
		{"https://ntfy.sh/", nil},
		{"http://ntfy.sh", notify.ErrHostNotAllowed},
		{"https://ntfy.evil.test", notify.ErrHostNotAllowed},
		{"http://ntfy.home.example:8080", nil},
		{"https://hooks.example.test", nil},
		{"https://ntfy.sh/path", notify.ErrInvalid},
		{"https://ntfy.sh?x=1", notify.ErrInvalid},
		{"https://user:pw@ntfy.sh", notify.ErrInvalid},
		{"ftp://ntfy.sh", notify.ErrInvalid},
	} {
		tg := notify.Target{Server: c.server, Topic: "abc"}
		_, err := ch.Validate(&tg, hosts)
		if (c.err == nil) != (err == nil) || (c.err != nil && !errors.Is(err, c.err)) {
			t.Errorf("Validate(%q) = %v, want %v", c.server, err, c.err)
		}
	}
	tg := notify.Target{Topic: " lh-reminders_42 ", Token: "tk_abc"}
	hint, err := ch.Validate(&tg, hosts)
	if err != nil || tg.Server != notify.DefaultNtfyServer || tg.Topic != "lh-reminders_42" || hint != "ntfy.sh · …_42" {
		t.Errorf("default server: %q %+v %v", hint, tg, err)
	}
	if strings.Contains(hint, "tk_abc") || strings.Contains(hint, "lh-reminders") {
		t.Error("hint leaks the topic or token")
	}
	for _, bad := range []notify.Target{{Topic: "a b"}, {Topic: ""}, {Topic: strings.Repeat("x", 65)},
		{Topic: "x", Token: "a b"}, {Topic: "x", Token: strings.Repeat("t", 201)}} {
		if _, err := ch.Validate(&bad, hosts); !errors.Is(err, notify.ErrInvalid) {
			t.Errorf("Validate(%+v) = %v", bad, err)
		}
	}
}

// TestSelfHostedServer: a listed server is reached through notify's client for the operator's
// hosts, never the plugin's own; one that is no longer listed is refused before any dial.
func TestSelfHostedServer(t *testing.T) {
	status := http.StatusOK
	var got Message
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	pub := &publicServer{}
	b := plugintest.Build(t, Def(), plugintest.Options{Transport: pub})
	ch := b.Module.(*Module).Channel()
	hosts := notify.NewHosts(u.Host, srv.Client())
	tg := notify.Target{Server: srv.URL, Topic: "t1"}
	if _, err := ch.Validate(&tg, hosts); err != nil {
		t.Fatal(err)
	}
	m := notify.Message{Title: "New to-do", Reason: notify.ReasonEvent}
	if err := ch.Send(context.Background(), tg, m, hosts); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || pub.n != 0 || got.Topic != "t1" || got.Message != "New to-do" || got.Priority != 3 || got.Tags[0] != "bell" {
		t.Fatalf("self-hosted: %d calls, %d public, %+v", calls, pub.n, got)
	}
	var se *notify.SendError
	status = http.StatusUnauthorized
	if err := ch.Send(context.Background(), tg, m, hosts); !errors.As(err, &se) || se.Retry || se.Code != "http_401" {
		t.Errorf("401: %v", err)
	}
	status = http.StatusTooManyRequests
	if err := ch.Send(context.Background(), tg, m, hosts); !errors.As(err, &se) || !se.Retry || se.Code != "http_429" {
		t.Errorf("429: %v", err)
	}
	before := calls
	if err := ch.Send(context.Background(), tg, m, notify.NewHosts("", srv.Client())); !errors.As(err, &se) ||
		se.Code != "host_not_allowed" || calls != before {
		t.Errorf("no longer listed: %v", err)
	}
	plugintest.CheckEgress(t, b)
}

func TestBodyCarriesTheMuteLink(t *testing.T) {
	m := notify.Message{Title: "x", Reason: notify.ReasonEvent, Topic: "task.a",
		MuteLink: "https://lh.test/settings?mute=task.a#notifications"}
	n := Body("t", m)
	if len(n.Actions) != 1 || n.Actions[0].Action != "view" || n.Actions[0].URL != m.MuteLink || n.Actions[0].Label == "" ||
		!n.Actions[0].Clear || n.Message != "x" {
		t.Errorf("ntfy %+v", n)
	}
	m.MuteLink = ""
	if n := Body("t", m); len(n.Actions) != 0 {
		t.Errorf("no link, actions %+v", n.Actions)
	}
	for r, tag := range map[notify.Reason]string{notify.ReasonDue: "date", notify.ReasonDigest: "calendar",
		notify.ReasonTest: "white_check_mark", notify.ReasonEvent: "bell"} {
		if n := Body("t", notify.Message{Reason: r}); n.Tags[0] != tag || n.Priority != 3 {
			t.Errorf("%s: %+v", r, n)
		}
	}
}

// TestUndeclaredHostFailsPlugintest: the plugin's own client dials nothing but its egress.
func TestUndeclaredHostFailsPlugintest(t *testing.T) {
	pub := &publicServer{}
	b := plugintest.Build(t, Def(), plugintest.Options{Transport: pub})
	req, _ := http.NewRequest(http.MethodPost, "https://ntfy.example.net/", nil)
	if _, err := b.Module.(*Module).Channel().public.Do(req); err == nil || pub.n != 0 {
		t.Fatalf("the undeclared host was dialled: %v", err)
	}
	if err := plugintest.EgressProblem(b); err == nil || !strings.Contains(err.Error(), "ntfy.example.net") {
		t.Fatalf("plugintest: %v", err)
	}
}
