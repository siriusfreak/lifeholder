package shipments

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
)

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

// maxCarrierBody bounds what is read of one answer.
const maxCarrierBody = 2 << 20

// readJSON reads a JSON answer; ok is false when it is not JSON (a challenge or error page served
// instead), which adapters treat as a sign to back off.
func readJSON(resp *http.Response) (any, bool) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCarrierBody))
	if err != nil {
		return nil, false
	}
	return parseJSON(resp.Header.Get("Content-Type"), raw)
}

// parseJSON is readJSON over a body already read (ct: its Content-Type, "" when absent).
func parseJSON(ct string, raw []byte) (any, bool) {
	if ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || !(mt == "application/json" || strings.HasSuffix(mt, "+json")) {
			return nil, false
		}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return nil, false
	}
	return v, true
}

// statusFromEvents turns mapped events into the latest status (the newest event's).
func statusFromEvents(evs []Event) (Status, bool) {
	if len(evs) == 0 {
		return Status{}, false
	}
	last := slices.MaxFunc(evs, func(a, b Event) int { return cmp.Compare(a.At.UnixNano(), b.At.UnixNano()) })
	at := last.At
	st := Status{Code: last.Code, Text: last.Description, At: &at}
	if st.Code == StatusReadyForPickup {
		st.PickupPoint = last.Location
	}
	return st, true
}

// wordingCode maps German and English carrier wording to a status (GLS and other carriers' texts). Order
// matters: «nicht zugestellt» is a problem, not a delivery.
func wordingCode(text string) StatusCode {
	t := strings.ToLower(text)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(t, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("zurück an den absender", "an den absender zurück", "an den absender zurückgesandt", "an den absender zurückgeschickt",
		"rücksendung an", "returned to sender", "return to sender", "being returned"):
		return StatusReturned
	case has("nicht zugestellt", "konnte nicht", "not delivered", "could not be delivered", "beschädigt", "damaged", "verzögert", "delayed"):
		return StatusException
	case has("abgeholt", "picked up by", "collected by the recipient"):
		return StatusDelivered
	case has("zur abholung", "abholbereit", "liegt im paketshop", "liegt in der filiale", "im paketshop", "ready for pick", "available for pick", "can be picked up"):
		return StatusReadyForPickup
	case has("zugestellt", "delivered"):
		return StatusDelivered
	case has("in zustellung", "in der zustellung", "zustellfahrzeug", "auf dem weg zu ihnen", "zustellung heute", "out for delivery", "on its way to you"):
		return StatusOutForDelivery
	case has("angekündigt", "daten übermittelt", "elektronisch", "noch nicht übergeben", "announced", "information received", "label created"):
		return StatusPending
	}
	return StatusInTransit
}
