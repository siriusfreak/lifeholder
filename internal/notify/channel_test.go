package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The module's own tests run with two channel kinds of their own in place of the plugins (only
// the composition root links a plugin): testPush stands for ntfy (a server, a topic, a token;
// its public default needs no listing) and testHook for a webhook (a listed URL only). The
// plugins' formats and their own tests are in plugins/ntfy and plugins/webhook.

type testPush struct{ client *http.Client }

func (testPush) Kind() ChannelKind { return KindNtfy }

func (testPush) Validate(t *Target, hosts Hosts) (string, error) {
	t.URL, t.Secret = "", ""
	if t.Server == "" {
		t.Server = DefaultNtfyServer
	}
	u, listed, err := hosts.Parse(t.Server)
	if err != nil {
		return "", err
	}
	if !listed && u.Host != "ntfy.sh" {
		return "", ErrHostNotAllowed
	}
	if t.Topic == "" || strings.ContainsAny(t.Topic, " /") {
		return "", fmt.Errorf("%w: topic", ErrInvalid)
	}
	return u.Host + " · …" + tail(t.Topic, 3), nil
}

func (p testPush) Send(ctx context.Context, t Target, m Message, hosts Hosts) error {
	u, listed, err := hosts.Parse(t.Server)
	if err != nil {
		return &SendError{Code: "host_not_allowed", Err: err}
	}
	c := hosts.Client()
	if !listed && p.client != nil {
		c = p.client
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(t.Topic+": "+m.Title))
	if err != nil {
		return &SendError{Code: "bad_target", Err: err}
	}
	return Deliver(c, req)
}

type testHook struct{}

func (testHook) Kind() ChannelKind { return KindWebhook }

func (testHook) Validate(t *Target, hosts Hosts) (string, error) {
	t.Server, t.Topic, t.Token = "", "", ""
	u, listed, err := hosts.Parse(t.URL)
	if err != nil {
		return "", err
	}
	if !listed {
		return "", ErrHostNotAllowed
	}
	return u.Host, nil
}

func (testHook) Send(ctx context.Context, t Target, m Message, hosts Hosts) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader([]byte(m.Title)))
	if err != nil {
		return &SendError{Code: "bad_target", Err: err}
	}
	return Deliver(hosts.Client(), req)
}

// useTestChannels gives m the two test kinds, as the plugins' contributions and their vocabulary
// keys would.
func useTestChannels(t testing.TB, m *Module) {
	t.Helper()
	if err := m.UseChannels(testPush{}, testHook{}); err != nil {
		t.Fatal(err)
	}
	m.UseVocabulary(vocabtest.Registry(t, vocab.Declared{Unit: "notify", Sets: vocabularySets()},
		vocab.Declared{Unit: "ntfy", Entries: vocab.Values(SetChannelKind, "ntfy")},
		vocab.Declared{Unit: "webhook", Entries: vocab.Values(SetChannelKind, "webhook")}))
}

func TestUseChannelsRefusesWiringErrors(t *testing.T) {
	m := &Module{svc: &Service{policy: NewHostPolicy("")}}
	for _, cs := range [][]ChannelDriver{{nil}, {testHook{}, testHook{}}, {kindOnly("Push")}} {
		if err := m.UseChannels(cs...); err == nil {
			t.Errorf("UseChannels(%v) accepted", cs)
		}
	}
	if err := m.UseChannels(testHook{}, testPush{}); err != nil {
		t.Fatal(err)
	}
	if got := m.ChannelKinds(); len(got) != 2 || got[0] != KindNtfy || got[1] != KindWebhook {
		t.Fatalf("kinds %v", got)
	}
	if _, err := m.svc.policy.validateTarget("pushover", &Target{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a kind without a driver: %v", err)
	}
}

type kindOnly ChannelKind

func (k kindOnly) Kind() ChannelKind                                { return ChannelKind(k) }
func (kindOnly) Validate(*Target, Hosts) (string, error)            { return "", nil }
func (kindOnly) Send(context.Context, Target, Message, Hosts) error { return nil }

func TestHostsParse(t *testing.T) {
	h := NewHosts(" Hooks.Example.test , ntfy.home.example:8080,", nil)
	cases := []struct {
		url    string
		listed bool
		err    error
	}{
		{"https://ntfy.sh", false, nil},
		{"http://ntfy.sh", false, ErrHostNotAllowed},
		{"http://ntfy.home.example:8080", true, nil},
		{"https://ntfy.home.example", false, nil},
		{"https://hooks.example.test/notify?a=1", true, nil},
		{"https://user:pw@hooks.example.test/", false, ErrInvalid},
		{"https://hooks.example.test/#x", false, ErrInvalid},
		{"ftp://hooks.example.test/", false, ErrInvalid},
		{"hooks.example.test", false, ErrInvalid},
	}
	for _, c := range cases {
		_, listed, err := h.Parse(c.url)
		if (c.err == nil) != (err == nil) || (c.err != nil && !errors.Is(err, c.err)) || listed != c.listed {
			t.Errorf("Parse(%q) = %v, %v; want %v, %v", c.url, listed, err, c.listed, c.err)
		}
	}
}

// TestSenderReachesOnlyListedHosts: notify's client dials the operator's hosts only, checked again
// at send time, and never follows a redirect; the outcome maps to the stable codes.
func TestSenderReachesOnlyListedHosts(t *testing.T) {
	status := http.StatusNoContent
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	p := NewHostPolicy(u.Host)
	m := &Module{svc: &Service{policy: p}}
	if err := m.UseChannels(testHook{}); err != nil {
		t.Fatal(err)
	}
	s := NewHTTPSender(srv.Client(), p, time.Now)
	ctx := context.Background()
	if err := s.Send(ctx, KindWebhook, Target{URL: srv.URL + "/in"}, Message{Title: "x"}); err != nil {
		t.Fatal(err)
	}
	var se *SendError
	if err := s.Send(ctx, KindWebhook, Target{URL: srv.URL + "/redirect"}, Message{}); !errors.As(err, &se) || se.Code != "http_302" || se.Retry {
		t.Errorf("redirect: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := s.Send(ctx, KindWebhook, Target{URL: srv.URL}, Message{}); !errors.As(err, &se) || !se.Retry || se.Code != "http_503" {
		t.Errorf("503: %v", err)
	}
	status = http.StatusUnauthorized
	if err := s.Send(ctx, KindWebhook, Target{URL: srv.URL}, Message{}); !errors.As(err, &se) || se.Retry || se.Code != "http_401" {
		t.Errorf("401: %v", err)
	}
	if err := s.Send(ctx, "pushover", Target{URL: srv.URL}, Message{}); !errors.As(err, &se) || se.Code != "bad_kind" {
		t.Errorf("unknown kind: %v", err)
	}
	// A list that shrank: the channel is refused before anything is dialled.
	before := calls
	q := NewHostPolicy("")
	q.ch = p.ch
	err := NewHTTPSender(srv.Client(), q, time.Now).Send(ctx, KindWebhook, Target{URL: srv.URL}, Message{})
	if !errors.As(err, &se) || se.Code != "host_not_allowed" || calls != before {
		t.Errorf("not allowed: %v (%d calls)", err, calls-before)
	}
}

func TestMessageLocale(t *testing.T) {
	m := inLocale(Message{}, "ru")
	if m.Locale() != "ru" || m.MuteLabel() == "" || m.MuteLabel() == inLocale(Message{}, "en").MuteLabel() {
		t.Errorf("locale %q, label %q", m.Locale(), m.MuteLabel())
	}
}
