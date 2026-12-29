package shipments

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// The adapters' gate and the carriers' wording, which moved here from internal/shipments with the
// kit (roadmap F10b).

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func TestGateBackoffAndSwitchOff(t *testing.T) {
	now := t0
	g := newGate(gateConfig{service: "x", dailyLimit: 3, now: func() time.Time { return now }})
	ctx := context.Background()
	if err := g.take(ctx); err != nil {
		t.Fatal(err)
	}
	// Exponential with jitter, capped; a longer Retry-After wins.
	prev := time.Duration(0)
	for i := range 8 {
		d := g.backoff(0, "server error")
		if d < time.Duration(float64(prev)*1.2) && d < time.Duration(float64(backoffMax)*0.8) {
			t.Fatalf("step %d: %v after %v", i, d, prev)
		}
		if d > time.Duration(float64(backoffMax)*1.2) || d < time.Duration(float64(backoffMin)*0.8) {
			t.Fatalf("step %d out of range: %v", i, d)
		}
		prev = d
	}
	var off *UnavailableError
	if err := g.take(ctx); !errors.As(err, &off) || off.Service != "x" {
		t.Fatalf("during backoff: %v", err)
	}
	if st := g.state(); st.State != GateBackoff || st.Until == nil || st.QuotaUsed != 1 || st.QuotaLimit != 3 {
		t.Errorf("state = %+v", st)
	}
	if d := newGate(gateConfig{service: "y", now: func() time.Time { return now }}).backoff(9*time.Hour, "429"); d != 9*time.Hour {
		t.Errorf("Retry-After ignored: %v", d)
	}
	now = now.Add(backoffMax * 2)
	if err := g.take(ctx); err != nil {
		t.Fatalf("after backoff: %v", err)
	}
	g.ok()
	if g.state().State != GateEnabled {
		t.Error("not enabled after success")
	}
	// Switched off until restart: no expiry shown.
	g.disable(forever, "key rejected")
	if st := g.state(); st.State != GateDisabled || st.Until != nil || st.Reason != "key rejected" {
		t.Errorf("disabled state = %+v", st)
	}
	// Quota: the third take of the day is the last one.
	q := newGate(gateConfig{service: "q", dailyLimit: 1, now: func() time.Time { return now }})
	_ = q.take(ctx)
	var rl *jobs.RateLimitError
	if err := q.take(ctx); !errors.As(err, &rl) {
		t.Fatalf("over quota: %v", err)
	}
}

func TestWordingCode(t *testing.T) {
	cases := map[string]StatusCode{
		"Die Sendung wurde zugestellt.":                    StatusDelivered,
		"Die Sendung konnte nicht zugestellt werden.":      StatusException,
		"Die Sendung wurde an den Absender zurückgesandt.": StatusReturned,
		"Zurück an den Absender":                           StatusReturned,
		"Die Sendung wurde im PaketShop abgeholt.":         StatusDelivered,
		"Ihre Sendung ist auf dem Weg zu Ihnen.":           StatusOutForDelivery,
		"Sortierung im Verteilzentrum":                     StatusInTransit,
	}
	for text, want := range cases {
		if got := wordingCode(text); got != want {
			t.Errorf("%q = %s, want %s", text, got, want)
		}
	}
}

// Calls queued on the limiter behind one that switches the adapter off are not sent, and do not
// count against the daily quota (the kit's Gate, as an optional adapter uses it).
func TestGateQueuedCallsStopAfterSwitchOff(t *testing.T) {
	g := NewGate(GateConfig{Service: "example", DailyLimit: 10, MinInterval: 300 * time.Millisecond})
	var sent atomic.Int32
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if errs[i] = g.Take(context.Background()); errs[i] == nil {
				sent.Add(1)
				g.Disable(time.Hour, "challenge page") // the answer was a challenge
			}
		}()
	}
	wg.Wait()
	var off *UnavailableError
	refused := 0
	for _, err := range errs {
		if errors.As(err, &off) {
			refused++
		}
	}
	if sent.Load() != 1 || refused != 1 || g.State().QuotaUsed != 1 || g.State().State != GateDisabled {
		t.Errorf("%d calls sent, %d refused, state %+v", sent.Load(), refused, g.State())
	}
}
