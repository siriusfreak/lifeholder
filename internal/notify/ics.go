package notify

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// Calendar is an RFC 5545 VCALENDAR of all-day deadlines.
type Calendar struct {
	Name   string
	Stamp  time.Time
	Events []CalEvent
}

// CalEvent is one all-day VEVENT.
type CalEvent struct {
	UID     string
	Day     time.Time // a calendar day
	Summary string
	URL     string
}

// Render writes the calendar with CRLF line ends and lines folded at 75 octets (RFC 5545 §3.1).
func (c Calendar) Render() []byte {
	var b strings.Builder
	line := func(s string) { b.WriteString(fold(s)) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//lifeholder//notify//EN")
	line("CALSCALE:GREGORIAN")
	line("METHOD:PUBLISH")
	line("X-WR-CALNAME:" + escapeText(c.Name))
	line("REFRESH-INTERVAL;VALUE=DURATION:PT1H")
	line("X-PUBLISHED-TTL:PT1H")
	stamp := c.Stamp.UTC().Format("20060102T150405Z")
	for _, e := range c.Events {
		start := day(e.Day)
		line("BEGIN:VEVENT")
		line("UID:" + e.UID)
		line("DTSTAMP:" + stamp)
		line("DTSTART;VALUE=DATE:" + start.Format("20060102"))
		line("DTEND;VALUE=DATE:" + start.AddDate(0, 0, 1).Format("20060102"))
		line("SUMMARY:" + escapeText(e.Summary))
		if e.URL != "" {
			line("URL:" + e.URL)
			line("DESCRIPTION:" + escapeText(e.URL))
		}
		line("TRANSP:TRANSPARENT")
		line("END:VEVENT")
	}
	line("END:VCALENDAR")
	return []byte(b.String())
}

// escapeText escapes a TEXT value (RFC 5545 §3.3.11); control characters are dropped.
func escapeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == ';':
			b.WriteString(`\;`)
		case r == ',':
			b.WriteString(`\,`)
		case r == '\n':
			b.WriteString(`\n`)
		case r < 0x20 || r == 0x7f:
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fold splits a content line into chunks of at most 75 octets without cutting a UTF-8 sequence;
// continuation lines start with a space. Every line ends with CRLF.
func fold(s string) string {
	const limit = 75
	var b strings.Builder
	first := true
	for len(s) > 0 {
		lim := limit
		if !first {
			lim = limit - 1 // the leading space counts
		}
		n := len(s)
		if n > lim {
			n = lim
			for n > 0 && !utf8.RuneStart(s[n]) {
				n--
			}
		}
		if !first {
			b.WriteByte(' ')
		}
		b.WriteString(s[:n])
		b.WriteString("\r\n")
		s = s[n:]
		first = false
	}
	if first {
		b.WriteString("\r\n")
	}
	return b.String()
}

// redactedPath replaces the feed path before observability sees the request: the token is the
// feed's only credential and must not land in the access log, metrics or trace attributes
// (otelhttp records url.path when the server span starts).
const redactedPath = "/ics/{token}.ics"

const feedPrefix = "/ics/"

type feedFileKey struct{}

// RedactFeedPath must wrap the whole HTTP stack outside observability.HTTP. It moves the feed
// file name (<token>.ics) into the request context and hands on a request whose path is the
// fixed redactedPath, so no tracing, metrics or logging layer ever sees the token.
func RedactFeedPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, ok := strings.CutPrefix(r.URL.Path, feedPrefix)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		r2 := r.WithContext(context.WithValue(r.Context(), feedFileKey{}, file))
		u := *r.URL
		u.Path, u.RawPath, u.RawQuery = redactedPath, "", ""
		r2.URL = &u
		r2.RequestURI = redactedPath
		next.ServeHTTP(w, r2)
	})
}

// ICSHandler serves GET /ics/{file} (file = <token>.ics) without a session. Unknown, malformed
// and revoked tokens are all 404 alike. Behind RedactFeedPath the file comes from the context.
func ICSHandler(svc *Service, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, fromCtx := r.Context().Value(feedFileKey{}).(string)
		if !fromCtx {
			file = r.PathValue("file")
		}
		// Defence in depth for a mount without the wrapper: the access log reads r.URL after
		// the handler, so the shared *url.URL is rewritten as well.
		r.URL.Path, r.URL.RawPath = redactedPath, ""
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		token, ok := strings.CutSuffix(file, ".ics")
		if !ok {
			http.NotFound(w, r)
			return
		}
		body, err := svc.Calendar(r.Context(), token)
		if errors.Is(err, ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			logger.ErrorContext(r.Context(), "notify: calendar feed failed", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", `inline; filename="lifeholder.ics"`)
		_, _ = w.Write(body)
	})
}
