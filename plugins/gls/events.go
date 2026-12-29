package gls

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

// The answer's events: GLS' Track & Trace answer is read by the keys its event objects carry,
// wherever they sit, so a moved field does not lose the history.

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
		ev.at, ok = shipments.ParseCarrierTime(s, loc)
	}
	if !ok {
		if d := firstString(m, f.date); d != "" {
			if c := firstString(m, f.clock); c != "" {
				d += " " + c
			}
			ev.at, ok = shipments.ParseCarrierTime(d, loc)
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

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
