package dhl

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

// The adapter against a fake of the Unified API: synthetic answers, made-up numbers, no network.

var berlin = func() *time.Location {
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return l
}()

// dhlFake answers /track/shipments like the Unified API and records what it was asked.
type dhlFake struct {
	status  int
	body    string
	headers map[string]string
	calls   atomic.Int32
	lastReq *http.Request
	srv     *httptest.Server
}

func newDHLFake(t *testing.T, status int, body string) *dhlFake {
	f := &dhlFake{status: status, body: body}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.lastReq = r.Clone(context.Background())
		if r.URL.Path != "/track/shipments" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		for k, v := range f.headers {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *dhlFake) carrier(now time.Time, limit int) *Carrier {
	return New(Config{APIKey: "test-key", BaseURL: f.srv.URL, Language: "de", DailyLimit: limit,
		MinInterval: time.Millisecond, Now: func() time.Time { return now }, Location: berlin})
}

const dhlInTransit = `{"shipments":[{"id":"00340434161094000501","service":"parcel-de",
 "status":{"timestamp":"2026-11-19T18:05:00","statusCode":"transit","status":"In Zustellung",
   "description":"Die Sendung wurde in das Zustellfahrzeug geladen.","location":{"address":{"addressLocality":"Berlin"}}},
 "estimatedDeliveryTimeFrame":{"estimatedFrom":"2026-11-20T10:00:00+01:00","estimatedThrough":"2026-11-20T13:00:00+01:00"},
 "events":[
   {"timestamp":"2026-11-19T18:05:00","statusCode":"transit","status":"","description":"Die Sendung wurde in das Zustellfahrzeug geladen.","location":{"address":{"addressLocality":"Berlin"}}},
   {"timestamp":"2026-11-18T07:00:00","statusCode":"pre-transit","description":"Die Sendung wurde elektronisch angekündigt."},
   {"timestamp":"garbage","statusCode":"transit","description":"skipped"}
 ]}]}`

func TestDHLTrack(t *testing.T) {
	now := time.Date(2026, 11, 19, 20, 0, 0, 0, berlin)
	f := newDHLFake(t, 200, dhlInTransit)
	st, evs, err := f.carrier(now, 10).Track(context.Background(), "00340434161094000501")
	if err != nil {
		t.Fatal(err)
	}
	if st.Code != shipments.StatusOutForDelivery || !strings.Contains(st.Text, "Zustellfahrzeug") {
		t.Errorf("status = %+v", st)
	}
	if st.At == nil || !st.At.Equal(time.Date(2026, 11, 19, 18, 5, 0, 0, berlin)) {
		t.Errorf("offset-less timestamp not read as German time: %v", st.At)
	}
	if st.ETAFrom == nil || st.ETATo == nil || st.ETATo.Sub(*st.ETAFrom) != 3*time.Hour {
		t.Errorf("eta = %v %v", st.ETAFrom, st.ETATo)
	}
	if len(evs) != 2 || evs[0].Code != shipments.StatusOutForDelivery || evs[1].Code != shipments.StatusPending || evs[0].Location != "Berlin" {
		t.Errorf("events = %+v", evs)
	}
	r := f.lastReq
	if r.Header.Get("DHL-API-Key") != "test-key" || r.URL.Query().Get("trackingNumber") != "00340434161094000501" ||
		r.URL.Query().Get("language") != "de" {
		t.Errorf("request = %v %v", r.Header, r.URL)
	}
}

func TestDHLStatusMapping(t *testing.T) {
	d := New(Config{})
	tests := []struct {
		code, status, desc string
		want               shipments.StatusCode
	}{
		{"pre-transit", "", "Die Sendung wurde elektronisch angekündigt.", shipments.StatusPending},
		{"transit", "", "Die Sendung wurde im Start-Paketzentrum bearbeitet.", shipments.StatusInTransit},
		{"transit", "", "The shipment has been loaded onto the delivery vehicle", shipments.StatusOutForDelivery},
		{"transit", "", "Die Sendung liegt in der Packstation 123 zur Abholung bereit.", shipments.StatusReadyForPickup},
		{"transit", "", "Die Sendung wird an den Absender zurückgesendet.", shipments.StatusReturned},
		{"delivered", "", "Die Sendung wurde erfolgreich zugestellt.", shipments.StatusDelivered},
		{"delivered", "", "Die Rücksendung wurde dem Absender zugestellt.", shipments.StatusReturned},
		{"failure", "", "Zustellung nicht möglich, Adresse unbekannt.", shipments.StatusException},
		{"unknown", "", "", shipments.StatusPending},
	}
	for _, tc := range tests {
		if got := d.code(dhlEvent{StatusCode: tc.code, Status: tc.status, Description: tc.desc}); got != tc.want {
			t.Errorf("%s %q = %s, want %s", tc.code, tc.desc, got, tc.want)
		}
	}
}

func TestDHLPickupPoint(t *testing.T) {
	f := newDHLFake(t, 200, `{"shipments":[{"status":{"timestamp":"2026-11-19T10:00:00Z","statusCode":"transit",
		"description":"Die Sendung liegt in der Filiale zur Abholung bereit.",
		"location":{"address":{"streetAddress":"Packstation 123","postalCode":"10115","addressLocality":"Berlin"}}},"events":[]}]}`)
	st, _, err := f.carrier(time.Now(), 10).Track(context.Background(), "340434188193")
	if err != nil {
		t.Fatal(err)
	}
	if st.Code != shipments.StatusReadyForPickup || st.PickupPoint != "Packstation 123, 10115 Berlin" {
		t.Fatalf("status = %+v", st)
	}
}

func TestDHLErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		headers map[string]string
		check   func(error) bool
	}{
		{"not found", 404, `{"title":"No shipment with given tracking number found."}`, nil, func(err error) bool { return errors.Is(err, shipments.ErrUnknownNumber) }},
		{"empty list", 200, `{"shipments":[]}`, nil, func(err error) bool { return errors.Is(err, shipments.ErrUnknownNumber) }},
		{"rate limited", 429, `{}`, map[string]string{"Retry-After": "120"}, func(err error) bool {
			// The backoff (15 min ± 20 %) is longer than DHL's Retry-After here.
			var rl *jobs.RateLimitError
			return errors.As(err, &rl) && rl.RetryAfter >= 12*time.Minute && rl.RetryAfter <= 18*time.Minute
		}},
		{"rate limited long", 429, `{}`, map[string]string{"Retry-After": "7200"}, func(err error) bool {
			var rl *jobs.RateLimitError
			return errors.As(err, &rl) && rl.RetryAfter == 2*time.Hour
		}},
		{"bad key", 401, `{}`, nil, func(err error) bool { return err != nil && strings.Contains(err.Error(), "key rejected") }},
		{"server error", 503, `{}`, nil, func(err error) bool { return err != nil && !errors.Is(err, shipments.ErrUnknownNumber) }},
		{"not json", 200, `<html>`, nil, func(err error) bool { return err != nil }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDHLFake(t, tc.status, tc.body)
			f.headers = tc.headers
			_, _, err := f.carrier(time.Now(), 10).Track(context.Background(), "00340434161094000501")
			if !tc.check(err) {
				t.Fatalf("err = %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "00340434161094000501") {
				t.Errorf("error leaks the tracking number: %v", err)
			}
		})
	}
}

func TestDHLDailyQuota(t *testing.T) {
	now := time.Date(2026, 11, 19, 22, 0, 0, 0, berlin)
	clock := func() time.Time { return now }
	f := newDHLFake(t, 200, dhlInTransit)
	d := New(Config{APIKey: "k", BaseURL: f.srv.URL, DailyLimit: 2, MinInterval: time.Millisecond, Now: clock})
	post := d.ForDeutschePost() // shares the key's quota
	ctx := context.Background()
	for _, c := range []shipments.Carrier{d, post} {
		if _, _, err := c.Track(ctx, "00340434161094000501"); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := d.Track(ctx, "00340434161094000501")
	var rl *jobs.RateLimitError
	if !errors.As(err, &rl) || rl.RetryAfter != 2*time.Hour {
		t.Fatalf("over quota: %v", err)
	}
	if f.calls.Load() != 2 {
		t.Fatalf("calls = %d, the third must not reach DHL", f.calls.Load())
	}
	now = now.Add(3 * time.Hour) // next day in Berlin
	if _, _, err := d.Track(ctx, "00340434161094000501"); err != nil {
		t.Fatalf("new day: %v", err)
	}
	// Detection is the country pack's number formats (shipments.DetectsNumber), not the adapter's.
	if post.ID() != shipments.DeutschePost || d.ID() != shipments.DHL {
		t.Error("ids")
	}
}

func TestDHLRecipientPostalCode(t *testing.T) {
	f := newDHLFake(t, 200, dhlInTransit)
	plain := f.carrier(time.Now(), 10)
	if _, _, err := plain.Track(context.Background(), "00340434161094000501"); err != nil {
		t.Fatal(err)
	}
	if q := f.lastReq.URL.Query(); q.Has("recipientPostalCode") || q.Get("trackingNumber") != "00340434161094000501" {
		t.Errorf("without PLZ: %v", q)
	}
	withPLZ := New(Config{APIKey: "k", BaseURL: f.srv.URL, MinInterval: time.Millisecond, RecipientPostalCode: " 12345 "})
	if _, _, err := withPLZ.Track(context.Background(), "00340434161094000501"); err != nil {
		t.Fatal(err)
	}
	if q := f.lastReq.URL.Query(); q.Get("recipientPostalCode") != "12345" || len(q["trackingNumber"]) != 1 {
		t.Errorf("with PLZ: %v", q)
	}
}

func TestDHLRejectedKeySwitchesOff(t *testing.T) {
	f := newDHLFake(t, 401, `{}`)
	d := f.carrier(time.Now(), 10)
	if _, _, err := d.Track(context.Background(), "00340434161094000501"); err == nil || !strings.Contains(err.Error(), "key rejected") {
		t.Fatalf("first: %v", err)
	}
	var off *shipments.UnavailableError
	if _, _, err := d.ForDeutschePost().Track(context.Background(), "RR123456785DE"); !errors.As(err, &off) {
		t.Fatalf("second: %v", err)
	}
	if f.calls.Load() != 1 {
		t.Errorf("calls after switch-off = %d", f.calls.Load())
	}
	if st := d.State(); st.Service != "dhl" || st.State != shipments.GateDisabled || st.Until != nil {
		t.Errorf("state = %+v", st)
	}
}
