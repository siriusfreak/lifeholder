// Package ntfy is the ntfy push channel (roadmap X1): a member's reminders as ntfy messages on
// ntfy.sh or a self-hosted ntfy server. It imports only lifeholder/sdk/**.
//
// notify (the core) plans, seals, schedules and records the pushes and keeps the channel rows; the
// plugin contributes the channel kind "ntfy" (notify.ChannelDriver): it checks a member's target
// (server, topic, access token) and sends ntfy's JSON publish format, which is UTF-8 safe unlike
// its header form. The public server https://ntfy.sh is the plugin's own egress (its manifest);
// a self-hosted server must be on the operator's NOTIFY_ALLOWED_HOSTS (plain http allowed there),
// and is reached only through notify's client for those hosts. Neither client follows redirects.
//
// It registers nothing by itself: lifeholder/plugins/ntfy/register does, for the official build.
package ntfy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/notify"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Kind is the channel kind: the unit id.
const Kind notify.ChannelKind = "ntfy"

// publicHost is the public server, the manifest's one egress host.
const publicHost = "ntfy.sh"

// Def is the plugin's definition; lifeholder/plugins/ntfy/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

func build(h plugin.Host) (module.Module, error) {
	ch := &Channel{public: notify.NoRedirects(h.HTTPClient(15 * time.Second))}
	host.Contribute[notify.ChannelDriver](h, ch)
	return &Module{ch: ch}, nil
}

// Module is the plugin's module: it declares the channel kind (its vocabulary key) and serves
// nothing of its own.
type Module struct {
	module.Base
	ch *Channel
}

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}

// Vocabulary implements vocab.Provider: the channel kind.
func (m *Module) Vocabulary() []vocab.Entry { return vocab.Values(notify.SetChannelKind, string(Kind)) }

// Channel is the contributed notify.ChannelDriver.
func (m *Module) Channel() *Channel { return m.ch }

// Channel is the ntfy channel kind.
type Channel struct {
	// public dials the plugin's egress (ntfy.sh) only.
	public *http.Client
}

var _ notify.ChannelDriver = (*Channel)(nil)

// Kind implements notify.ChannelDriver.
func (*Channel) Kind() notify.ChannelKind { return Kind }

var topicPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Validate implements notify.ChannelDriver: the server is a bare origin (ntfy.sh by default, or a
// listed host), the topic ntfy's characters, the token one line. The hint is the server and the
// topic's last three characters.
func (*Channel) Validate(t *notify.Target, hosts notify.Hosts) (string, error) {
	t.URL, t.Secret = "", ""
	t.Server = strings.TrimRight(strings.TrimSpace(t.Server), "/")
	if t.Server == "" {
		t.Server = notify.DefaultNtfyServer
	}
	u, _, err := server(t.Server, hosts)
	if err != nil {
		return "", err
	}
	if u.RawQuery != "" || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("%w: ntfy server is a bare origin", notify.ErrInvalid)
	}
	t.Topic = strings.TrimSpace(t.Topic)
	if !topicPattern.MatchString(t.Topic) {
		return "", fmt.Errorf("%w: ntfy topic", notify.ErrInvalid)
	}
	t.Token = strings.TrimSpace(t.Token)
	if len(t.Token) > 200 || strings.ContainsAny(t.Token, "\r\n ") {
		return "", fmt.Errorf("%w: ntfy token", notify.ErrInvalid)
	}
	return u.Host + " · …" + tail(t.Topic, 3), nil
}

// server checks a server URL: the public server over https, or a host the operator lists.
// public says the plugin's own client reaches it.
func server(raw string, hosts notify.Hosts) (*url.URL, bool, error) {
	u, listed, err := hosts.Parse(raw)
	if err != nil {
		return nil, false, err
	}
	if u.Scheme == "https" && strings.EqualFold(u.Host, publicHost) {
		return u, true, nil
	}
	if !listed {
		return nil, false, notify.ErrHostNotAllowed
	}
	return u, false, nil
}

// Send implements notify.ChannelDriver. The server is checked again (the operator's list may have
// shrunk since the channel was added).
func (c *Channel) Send(ctx context.Context, t notify.Target, m notify.Message, hosts notify.Hosts) error {
	u, public, err := server(t.Server, hosts)
	if err != nil {
		return &notify.SendError{Code: "host_not_allowed", Err: err}
	}
	client := hosts.Client()
	if public {
		client = c.public
	}
	body, err := json.Marshal(Body(t.Topic, m))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return &notify.SendError{Code: "bad_target", Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	if t.Token != "" {
		req.Header.Set("Authorization", "Bearer "+t.Token)
	}
	return notify.Deliver(client, req)
}

// Message is ntfy's JSON publish format.
type Message struct {
	Topic    string   `json:"topic"`
	Title    string   `json:"title"`
	Message  string   `json:"message"`
	Click    string   `json:"click,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Priority int      `json:"priority,omitempty"`
	// Actions: a «mute this kind» button that opens the settings card (ntfy view action).
	Actions []Action `json:"actions,omitempty"`
}

// Action is an ntfy action button.
type Action struct {
	Action string `json:"action"`
	Label  string `json:"label"`
	URL    string `json:"url"`
	Clear  bool   `json:"clear,omitempty"`
}

// Body is the publish message of m to topic: a tag by reason, priority 4 for «due today».
func Body(topic string, m notify.Message) Message {
	msg := m.Body
	if msg == "" {
		msg = m.Title
	}
	tag := "bell"
	switch m.Reason {
	case notify.ReasonDue, notify.ReasonDueToday:
		tag = "date"
	case notify.ReasonDigest:
		tag = "calendar"
	case notify.ReasonTest:
		tag = "white_check_mark"
	}
	prio := 3
	if m.Reason == notify.ReasonDueToday {
		prio = 4
	}
	out := Message{Topic: topic, Title: m.Title, Message: msg, Click: m.Link, Tags: []string{tag}, Priority: prio}
	if m.MuteLink != "" {
		out.Actions = []Action{{Action: "view", Label: m.MuteLabel(), URL: m.MuteLink, Clear: true}}
	}
	return out
}

func tail(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}
