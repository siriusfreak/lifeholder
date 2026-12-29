package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ChannelDriver is a push channel kind, the extension point a channel plugin contributes to.
type ChannelDriver interface {
	// Kind is the channel kind: the plugin's unit id, a key of notify_channels.kind.
	Kind() ChannelKind
	// Validate normalises a member's target before it is sealed (clearing the fields of other
	// kinds) and returns the hint the settings show, which never holds a secret. It answers
	// ErrInvalid or ErrHostNotAllowed.
	Validate(t *Target, hosts Hosts) (hint string, err error)
	// Send delivers m to t. A failure is a *SendError with a stable code. Hosts the plugin's
	// manifest does not declare are reached only through hosts.Client(), which dials the
	// operator's list and nothing else.
	Send(ctx context.Context, t Target, m Message, hosts Hosts) error
}

// DefaultNtfyServer is the public ntfy server, which the ntfy plugin allows without a listing;
// the settings show it as the default.
const DefaultNtfyServer = "https://ntfy.sh"

// Hosts is what a channel may reach beyond its plugin's own egress: the hosts the operator
// lists in NOTIFY_ALLOWED_HOSTS, through notify's client.
type Hosts struct {
	allowed allowlist
	client  *http.Client
}

// allowlist is the operator's hosts, lower-case "host" or "host:port".
type allowlist map[string]bool

func (a allowlist) listed(u *url.URL) bool {
	host := strings.ToLower(u.Host)
	return a[host] || a[strings.ToLower(u.Hostname())]
}

// Listed lists the allowed hosts, unsorted.
func (a Hosts) Listed() []string {
	out := make([]string, 0, len(a.allowed))
	for h := range a.allowed {
		out = append(out, h)
	}
	return out
}

// Parse checks a target URL: https, or plain http for a listed host; no user info, no fragment.
// listed says whether the host is on the operator's list. It answers ErrInvalid for a malformed
// URL or another scheme and ErrHostNotAllowed for plain http to a host that is not listed.
func (a Hosts) Parse(raw string) (u *url.URL, listed bool, err error) {
	u, err = url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, false, fmt.Errorf("%w: url", ErrInvalid)
	}
	listed = a.allowed.listed(u)
	switch u.Scheme {
	case "https":
	case "http":
		if !listed {
			return nil, false, fmt.Errorf("%w: plain http only for allowed hosts", ErrHostNotAllowed)
		}
	default:
		return nil, false, fmt.Errorf("%w: url scheme", ErrInvalid)
	}
	return u, listed, nil
}

// Client dials the listed hosts only (any other answers a *SendError host_not_allowed before it
// dials) and never follows a redirect. Nil outside a send (in Validate).
func (a Hosts) Client() *http.Client { return a.client }

// listedOnly refuses every host the operator does not list.
type listedOnly struct {
	allowed allowlist
	base    http.RoundTripper
}

func (l listedOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if !l.allowed.listed(r.URL) {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, &SendError{Code: "host_not_allowed", Err: ErrHostNotAllowed}
	}
	return l.base.RoundTrip(r)
}

// SendError is a failed send with a stable code; Retry says whether a later attempt may succeed.
type SendError struct {
	Code  string
	Retry bool
	Err   error
}

func (e *SendError) Error() string { return "notify: send failed: " + e.Code }

func (e *SendError) Unwrap() error { return e.Err }

// NewHosts is the allowlist of list (NOTIFY_ALLOWED_HOSTS) with a copy of client that dials only
// those hosts and follows no redirect: what notify hands its channels, and a channel plugin's
// tests. A nil client is the allowlist alone (Client nil), what a channel's Validate is handed.
func NewHosts(list string, client *http.Client) Hosts {
	allowed := allowlist{}
	for h := range strings.SplitSeq(list, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			allowed[h] = true
		}
	}
	if client == nil {
		return Hosts{allowed: allowed}
	}
	c := NoRedirects(client)
	if c.Timeout == 0 {
		c.Timeout = 15 * time.Second
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = listedOnly{allowed: allowed, base: base}
	return Hosts{allowed: allowed, client: c}
}

// NoRedirects is a copy of client that never follows a redirect (a push target answering one is
// a failed send, never a second request elsewhere).
func NoRedirects(client *http.Client) *http.Client {
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// Sign is the webhook signature: HMAC-SHA256 over "<timestamp>.<body>" with the channel's secret.
func Sign(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Deliver sends req with client and maps the outcome to the stable codes: nil for 2xx; timeout
// and unreachable, 429 and 5xx retry; any other status (a redirect included) does not.
func Deliver(client *http.Client, req *http.Request) error {
	resp, err := client.Do(req)
	if err != nil {
		var se *SendError
		if errors.As(err, &se) {
			return se
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return &SendError{Code: "timeout", Retry: true, Err: err}
		}
		return &SendError{Code: "unreachable", Retry: true, Err: err}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return &SendError{Code: "http_" + strconv.Itoa(resp.StatusCode), Retry: true}
	}
	return &SendError{Code: "http_" + strconv.Itoa(resp.StatusCode)}
}

// Locale is the recipient's locale tag the message was composed in.
func (m Message) Locale() string { return m.locale }

// MuteLabel is the label of a «mute this kind» button in the recipient's language: the one notify
// composed the message with (InLocale), else the English one.
func (m Message) MuteLabel() string {
	if m.muteLabel == "" {
		return "Mute this kind"
	}
	return m.muteLabel
}
