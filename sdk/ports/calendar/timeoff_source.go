package calendar

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// TimeOffSource is one contributed time-off integration. Every reader may be nil.
type TimeOffSource struct {
	// Name is the source's fixed id: the key a request names (ImportTimeOffFile) and a parsed
	// session's provider (TimeOffCredentials.Provider). The contributing unit's id.
	Name string
	// Source is what its rows store in workday_evidence.source; a key some unit registers in the
	// vocabulary (the calendar registers hibob, a plugin its own).
	Source Source
	// FeedHosts are the hosts a feed URL of this source may be on (a host or a subdomain of it);
	// the feed URLs the calendar accepts are the union of every source's.
	FeedHosts []string
	// ParseFeed reads a fetched calendar feed into leave rows (refs stable across fetches).
	ParseFeed func(data []byte) ([]Leave, error)
	// ParseFile reads an uploaded export; an error is a file it cannot read.
	ParseFile func(filename string, data []byte) (FileImport, error)
	// ReadAPI reads the person's time off through a session another unit parsed (TimeOffSession,
	// APISession) for this source. Failures are a *HiBobError with a fixed code, never anything of
	// the request or the response.
	ReadAPI func(ctx context.Context, cred TimeOffCredentials, now time.Time) (TimeOffSync, error)
}

// TimeOffCredentials is a parsed session for a source's API: where to read and with what. It
// holds the session's secrets and prints as a placeholder; it lives only for one sync.
type TimeOffCredentials struct {
	// Provider names the source that reads it (TimeOffSource.Name).
	Provider string
	// Base is the API's scheme://host.
	Base string
	// Account is the person's id in the HR system; Scope narrows the read (a policy type), "" for
	// none.
	Account, Scope string
	// Header are the request headers the session needs (cookies, a user agent, …).
	Header http.Header
}

// String implements fmt.Stringer without the secrets.
func (TimeOffCredentials) String() string { return "TimeOffCredentials{redacted}" }

// GoString implements fmt.GoStringer without the secrets.
func (TimeOffCredentials) GoString() string { return "TimeOffCredentials{redacted}" }

// LogValue implements slog.LogValuer without the secrets.
func (TimeOffCredentials) LogValue() slog.Value { return slog.StringValue("redacted") }

// APISession is the reader a session adapter returns (TimeOffSession.Parse) when a contributed
// source reads the session: the calendar hands cred to the source named cred.Provider.
func APISession(cred TimeOffCredentials) SessionReader { return apiSession{cred: cred} }

// apiSession is APISession's reader; Read only answers when nobody resolved it (a bug).
type apiSession struct{ cred TimeOffCredentials }

func (apiSession) String() string { return "TimeOffSession{redacted}" }

func (apiSession) GoString() string { return "TimeOffSession{redacted}" }

func (apiSession) LogValue() slog.Value { return slog.StringValue("redacted") }

// APISessionCredentials is what APISession was given, when r is an APISession: the calendar hands
// it to the source it names (ImportSession).
func APISessionCredentials(r SessionReader) (TimeOffCredentials, bool) {
	a, ok := r.(apiSession)
	return a.cred, ok
}

// Read implements SessionReader: the calendar resolves an APISession itself (ImportSession).
func (apiSession) Read(context.Context, time.Time) (TimeOffSync, error) {
	return TimeOffSync{}, ErrSourceOff
}

// ErrSourceOff: no contributed source reads this (an export, a feed host, a session's provider).
var ErrSourceOff = errors.New("calendar: no time-off source for this import in this build")
