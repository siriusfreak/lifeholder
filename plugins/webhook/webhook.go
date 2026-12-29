// Package webhook is the generic webhook push channel (roadmap X1): a member's reminders as a JSON
// POST to a URL of their own, signed with the channel's secret. It imports only lifeholder/sdk/**.
//
// notify (the core) plans, seals, schedules and records the pushes and keeps the channel rows; the
// plugin contributes the channel kind "webhook" (notify.ChannelDriver): it checks a member's
// target (URL, optional secret) and writes the payload. A webhook's host must be on the
// operator's NOTIFY_ALLOWED_HOSTS (§9.3), checked again at every send, and is reached only through
// notify's client for those hosts, which follows no redirect; the plugin has no egress of its own.
//
// Signature: with a secret, X-Lifeholder-Timestamp is the Unix time and X-Lifeholder-Signature is
// "sha256=" + hex HMAC-SHA256 over "<timestamp>.<body>" (notify.Sign).
//
// It registers nothing by itself: lifeholder/plugins/webhook/register does, for the official build.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/notify"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Kind is the channel kind: the unit id.
const Kind notify.ChannelKind = "webhook"

// Limits of a target.
const (
	maxURL    = 500
	maxSecret = 200
)

// Def is the plugin's definition; lifeholder/plugins/webhook/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

func build(h plugin.Host) (module.Module, error) {
	ch := &Channel{now: h.Clock().Now}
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

// Channel is the webhook channel kind.
type Channel struct{ now func() time.Time }

var _ notify.ChannelDriver = (*Channel)(nil)

// Kind implements notify.ChannelDriver.
func (*Channel) Kind() notify.ChannelKind { return Kind }

// Validate implements notify.ChannelDriver: the URL is on a listed host (https, or plain http
// there), the secret at most 200 bytes. The hint is the URL's host.
func (*Channel) Validate(t *notify.Target, hosts notify.Hosts) (string, error) {
	t.Server, t.Topic, t.Token = "", "", ""
	t.URL = strings.TrimSpace(t.URL)
	if len(t.URL) > maxURL {
		return "", fmt.Errorf("%w: url", notify.ErrInvalid)
	}
	u, listed, err := hosts.Parse(t.URL)
	if err != nil {
		return "", err
	}
	if !listed {
		return "", notify.ErrHostNotAllowed
	}
	if len(t.Secret) > maxSecret {
		return "", fmt.Errorf("%w: secret", notify.ErrInvalid)
	}
	return u.Host, nil
}

// Send implements notify.ChannelDriver. The host is checked again (the operator's list may have
// shrunk since the channel was added).
func (c *Channel) Send(ctx context.Context, t notify.Target, m notify.Message, hosts notify.Hosts) error {
	u, listed, err := hosts.Parse(t.URL)
	if err == nil && !listed {
		err = notify.ErrHostNotAllowed
	}
	if err != nil {
		return &notify.SendError{Code: "host_not_allowed", Err: err}
	}
	now := c.now()
	body, err := json.Marshal(Body(m, now))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return &notify.SendError{Code: "bad_target", Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "lifeholder-notify")
	if t.Secret != "" {
		ts := strconv.FormatInt(now.Unix(), 10)
		req.Header.Set("X-Lifeholder-Timestamp", ts)
		req.Header.Set("X-Lifeholder-Signature", "sha256="+notify.Sign(t.Secret, ts, body))
	}
	return notify.Deliver(hosts.Client(), req)
}

// Payload is the webhook's JSON body.
type Payload struct {
	Reason    notify.Reason `json:"reason"`
	EventKind string        `json:"event_kind,omitempty"`
	Title     string        `json:"title"`
	Message   string        `json:"message,omitempty"`
	Due       *string       `json:"due,omitempty"`
	Link      string        `json:"link,omitempty"`
	SentAt    string        `json:"sent_at"`
	Topic     string        `json:"topic,omitempty"`
	MuteLink  string        `json:"mute_link,omitempty"`
}

// Body is the payload of m sent at now. The push's kind (topic) goes along only with its mute
// link, which a «minimal» channel never carries.
func Body(m notify.Message, now time.Time) Payload {
	out := Payload{Reason: m.Reason, EventKind: m.EventKind, Title: m.Title, Message: m.Body, Link: m.Link,
		SentAt: now.UTC().Format(time.RFC3339), MuteLink: m.MuteLink}
	if m.MuteLink != "" {
		out.Topic = m.Topic
	}
	if m.Due != nil {
		d := m.Due.Format(time.DateOnly)
		out.Due = &d
	}
	return out
}
