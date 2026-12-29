package shipments

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// Helpers for carrier answers whose JSON shape is not under contract (an optional adapter's
// keyless endpoint) or documented only loosely (GLS): events are found by their fields wherever they sit
// in the document, statuses by the carrier's wording. A changed shape then yields fewer events, not
// a crash; a document without any event is "number unknown".

// eventFields names the keys an event object is recognised by (lower case).
type eventFields struct {
	time     []string
	date     []string // a date-only key combined with clock ("date" + "time")
	clock    []string
	text     []string
	location []string
	code     []string // the carrier's status code, kept for mapping
}

// rawEvent is one found event before mapping.
type rawEvent struct {
	at       time.Time
	text     string
	location string
	code     string
}

// findEvents walks v and returns every object that has a parseable time and a text, oldest first,
// without duplicates.
func findEvents(v any, f eventFields, loc *time.Location) []rawEvent {
	var out []rawEvent
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			m := lowerKeys(t)
			if ev, ok := eventOf(m, f, loc); ok {
				out = append(out, ev)
			}
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	slices.SortStableFunc(out, func(a, b rawEvent) int { return a.at.Compare(b.at) })
	return slices.CompactFunc(out, func(a, b rawEvent) bool { return a.at.Equal(b.at) && a.text == b.text })
}

func eventOf(m map[string]any, f eventFields, loc *time.Location) (rawEvent, bool) {
	var ev rawEvent
	ok := false
	if s := firstString(m, f.time); s != "" {
		ev.at, ok = parseCarrierTime(s, loc)
	}
	if !ok {
		if d := firstString(m, f.date); d != "" {
			if c := firstString(m, f.clock); c != "" {
				d += " " + c
			}
			ev.at, ok = parseCarrierTime(d, loc)
		}
	}
	ev.text = strings.TrimSpace(firstString(m, f.text))
	if !ok || ev.text == "" {
		return rawEvent{}, false
	}
	ev.text = truncateRunes(ev.text, 500)
	ev.location = truncateRunes(strings.TrimSpace(firstString(m, f.location)), 300)
	ev.code = firstString(m, f.code)
	return ev, true
}

func lowerKeys(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[strings.ToLower(k)] = v
	}
	return out
}

// firstString is the first key of keys holding a non-empty string (or a number, as text).
func firstString(m map[string]any, keys []string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return v
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

// parseCarrierTime reads the timestamp forms carriers use: RFC 3339, an offset without colon,
// offset-less local time (in loc), German "02.01.2006 15:04", a bare date.
func parseCarrierTime(s string, loc *time.Location) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05-0700", "2006-01-02T15:04:05.000-0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05.000", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04",
		"2006-01-02 15:04", "02.01.2006 15:04:05", "02.01.2006 15:04", "02.01.2006, 15:04", "2006-01-02", "02.01.2006"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
