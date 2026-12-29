package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The push channels' port (ADR 0001 §4, roadmap X1). notify plans, seals, schedules and records a
// member's pushes; how one reaches a push service is a channel kind, which a plugin contributes
// (host.Contribute[notify.ChannelDriver]: plugins/ntfy, plugins/webhook). A channel kind is the
// contributing plugin's unit id, a key of the open value set notify_channels.kind the plugin
// declares; a stored channel whose kind no enabled plugin contributes is kept and sends nothing
// (bad_kind). The core keeps the operator's allowlist (NOTIFY_ALLOWED_HOSTS) and the client that
// dials it.

// HostPolicy is the operator's allowlist of the hosts pushes may go to beyond a channel plugin's
// own egress (§9.3: webhook targets come from a config allowlist): NOTIFY_ALLOWED_HOSTS, "host"
// or "host:port". Listed hosts may also use plain http (a self-hosted ntfy on a private network).
// It also holds the contributed channels (UseChannels), shared by every copy of the policy.
type HostPolicy struct {
	list string
	ch   *channelSet
}

// NewHostPolicy reads a comma-separated host list.
func NewHostPolicy(list string) HostPolicy { return HostPolicy{list: list, ch: &channelSet{}} }

// Hosts lists the allowed hosts (for the UI hint), sorted by the caller.
func (p HostPolicy) Hosts() []string { return NewHosts(p.list, nil).Listed() }

// channel is the contributed channel of kind.
func (p HostPolicy) channel(kind ChannelKind) (ChannelDriver, bool) {
	if p.ch == nil {
		return nil, false
	}
	return p.ch.get(kind)
}

// validateTarget normalises and checks a target for kind; it returns the UI hint. A kind no
// enabled plugin contributes is ErrInvalid.
func (p HostPolicy) validateTarget(kind ChannelKind, t *Target) (string, error) {
	c, ok := p.channel(kind)
	if !ok {
		return "", fmt.Errorf("%w: kind", ErrInvalid)
	}
	return c.Validate(t, NewHosts(p.list, nil))
}

// channelSet are the contributed channels by kind.
type channelSet struct {
	mu sync.RWMutex
	by map[ChannelKind]ChannelDriver
}

func (s *channelSet) get(kind ChannelKind) (ChannelDriver, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.by[kind]
	return c, ok
}

var reChannelKind = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// UseChannels hands the module the contributed channels (host.All[notify.ChannelDriver], in the notify
// component's Bind). A nil channel, a kind that is not a unit id or a kind contributed twice is
// a wiring error.
func (m *Module) UseChannels(cs ...ChannelDriver) error {
	by := make(map[ChannelKind]ChannelDriver, len(cs))
	for _, c := range cs {
		if c == nil {
			return errors.New("notify: a nil channel")
		}
		k := c.Kind()
		if !reChannelKind.MatchString(string(k)) {
			return fmt.Errorf("notify: channel kind %q is not a unit id", k)
		}
		if _, dup := by[k]; dup {
			return fmt.Errorf("notify: channel kind %q contributed twice", k)
		}
		by[k] = c
	}
	set := m.svc.policy.ch
	set.mu.Lock()
	defer set.mu.Unlock()
	set.by = by
	return nil
}

// ChannelKinds are the kinds the module can send to, sorted.
func (m *Module) ChannelKinds() []ChannelKind {
	set := m.svc.policy.ch
	set.mu.RLock()
	defer set.mu.RUnlock()
	out := make([]ChannelKind, 0, len(set.by))
	for k := range set.by {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Sender delivers a message to a target.
type Sender interface {
	Send(ctx context.Context, kind ChannelKind, t Target, m Message) error
}

// HTTPSender sends through the contributed channel of the kind, handing it notify's client for
// the operator's hosts, which re-checks the allowlist at send time (it may have shrunk since the
// channel was added) and never follows redirects.
type HTTPSender struct {
	policy HostPolicy
	hosts  Hosts
}

// NewHTTPSender copies client for the operator's hosts and turns redirects off. The clock is the
// channels' own now (a plugin reads its host's).
func NewHTTPSender(client *http.Client, policy HostPolicy, _ func() time.Time) *HTTPSender {
	return &HTTPSender{policy: policy, hosts: policy.reach(client)}
}

// reach is p's hosts with a copy of client for them (15 s unless client has a timeout).
func (p HostPolicy) reach(client *http.Client) Hosts { return NewHosts(p.list, client) }

// Send implements Sender.
func (s *HTTPSender) Send(ctx context.Context, kind ChannelKind, t Target, m Message) error {
	c, ok := s.policy.channel(kind)
	if !ok {
		return &SendError{Code: "bad_kind"}
	}
	return c.Send(ctx, t, m, s.hosts)
}

// inLocale is m for a recipient of locale, with this module's mute label (Message.InLocale).
func inLocale(m Message, locale string) Message {
	return m.InLocale(locale, texts.Message("mute_this_kind").Pick(i18n.Locale(locale)))
}

// tail is the last n runes of s (the hints of feed tokens).
func tail(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}
