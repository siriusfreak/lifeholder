package track17

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

// The client against a fake of the 17TRACK API: synthetic fixtures, made-up numbers, no network.

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// track17Fake routes register and gettrackinfo to scripted answers.
type track17Fake struct {
	mu        sync.Mutex
	register  string
	info      string
	status    int
	retry     string
	bodies    []string
	registers int
	srv       *httptest.Server
}

func newTrack17Fake(t *testing.T, register, info string) *track17Fake {
	f := &track17Fake{register: register, info: info, status: 200}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.bodies = append(f.bodies, string(raw))
		if r.Header.Get("17token") != "test-token" {
			w.WriteHeader(401)
			return
		}
		if f.status != 200 {
			if f.retry != "" {
				w.Header().Set("Retry-After", f.retry)
			}
			w.WriteHeader(f.status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/register":
			f.registers++
			_, _ = io.WriteString(w, f.register)
		case "/gettrackinfo":
			_, _ = io.WriteString(w, f.info)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestTrack17(t *testing.T) {
	f := newTrack17Fake(t, readFixture(t, "track17_register.json"), readFixture(t, "track17_gettrackinfo.json"))
	now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	agg := New(Config{APIKey: "test-token", BaseURL: f.srv.URL, MinInterval: time.Millisecond,
		Now: func() time.Time { return now }})
	dpd := NewAggregatorCarrier(agg, shipments.DPD, Codes[shipments.DPD])
	ctx := context.Background()
	for range 2 {
		st, evs, err := dpd.Track(ctx, "09999999999999")
		if err != nil {
			t.Fatal(err)
		}
		if st.Code != shipments.StatusOutForDelivery || st.ETAFrom == nil || st.ETATo == nil || len(evs) != 4 {
			t.Fatalf("status = %+v events %+v", st, evs)
		}
	}
	if f.registers != 1 {
		t.Errorf("registered %d times", f.registers)
	}
	// Only the number and the carrier code leave the house.
	for _, b := range f.bodies {
		var items []map[string]any
		if err := json.Unmarshal([]byte(b), &items); err != nil || len(items) != 1 {
			t.Fatalf("body %s: %v", b, err)
		}
		for k := range items[0] {
			if k != "number" && k != "carrier" {
				t.Errorf("request body has %q: %s", k, b)
			}
		}
		if items[0]["number"] != "09999999999999" || items[0]["carrier"] != float64(100007) {
			t.Errorf("body = %s", b)
		}
	}
	if dpd.MinPollInterval() != aggregatorPollInterval || dpd.PollHorizon() != aggregatorHorizon {
		t.Error("cadence of aggregated carriers")
	}

	// 429 with Retry-After: snoozed at least that long, then the adapter backs off.
	f.mu.Lock()
	f.status, f.retry = 429, "3600"
	f.mu.Unlock()
	var rl *jobs.RateLimitError
	if _, _, err := dpd.Track(ctx, "09999999999999"); !errors.As(err, &rl) || rl.RetryAfter < time.Hour {
		t.Fatalf("429: %v", err)
	}
	calls := len(f.bodies)
	var off *shipments.UnavailableError
	if _, _, err := dpd.Track(ctx, "09999999999999"); !errors.As(err, &off) || len(f.bodies) != calls {
		t.Fatalf("during backoff: %v", err)
	}
	if st := dpd.State(); st.Service != "17track" || st.State != shipments.GateBackoff {
		t.Errorf("state = %+v", st)
	}
}

func TestTrack17Register(t *testing.T) {
	f := newTrack17Fake(t, readFixture(t, "track17_register_dup.json"), `{"code":0,"data":{"accepted":[],"rejected":[{"number":"09999999999999","error":{"code":-18019902,"message":"not registered"}}]}}`)
	agg := New(Config{APIKey: "test-token", BaseURL: f.srv.URL, MinInterval: time.Millisecond})
	ups := NewAggregatorCarrier(agg, shipments.UPS, 0)
	// «Already registered» is fine; «not registered» on read is an unknown number and registers again.
	if _, _, err := ups.Track(context.Background(), "09999999999999"); !errors.Is(err, shipments.ErrUnknownNumber) {
		t.Fatalf("track: %v", err)
	}
	if _, _, err := ups.Track(context.Background(), "09999999999999"); !errors.Is(err, shipments.ErrUnknownNumber) || f.registers != 2 {
		t.Fatalf("again: %v, %d registrations", err, f.registers)
	}
	// Carrier code 0 is left out (17TRACK detects the carrier).
	if strings.Contains(f.bodies[0], "carrier") {
		t.Errorf("body = %s", f.bodies[0])
	}
	bad := New(Config{APIKey: "wrong", BaseURL: f.srv.URL, MinInterval: time.Millisecond})
	if err := bad.Register(context.Background(), "09999999999999", 0); err == nil || !strings.Contains(err.Error(), "key rejected") {
		t.Fatalf("bad key: %v", err)
	}
	if bad.State().State != shipments.GateDisabled {
		t.Errorf("bad key state = %+v", bad.State())
	}
}
