package shipments

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"
	"time"
)

// AdapterService names an adapter system_status lists even while it is off, and where.
type AdapterService struct {
	// Name is the fixed adapter name its gate reports ("dhl", "gls", ...); never a URL.
	Name string
	// Carrier orders the list (the carriers' display order, AllCarriers); "" = after every carrier.
	Carrier CarrierID
	// AlternativeTo names the service this one stands in for (another way to the same carrier):
	// listed only while configured, and then that other service is not listed as not_configured.
	AlternativeTo string
}

// AdapterEnv is what an optional adapter is built from.
type AdapterEnv struct {
	// Getenv reads the adapter's own settings.
	Getenv func(string) string
	// RecipientPLZ is the household's postal code (SHIPMENTS_RECIPIENT_PLZ, "" = none): for calls
	// about the carrier's own parcels only.
	RecipientPLZ string
	// HTTPClient returns a traced client with the timeout that dials public addresses only.
	HTTPClient func(timeout time.Duration) *http.Client
	Now        func() time.Time
	// Location is the household's zone (offset-less carrier times are German local time).
	Location *time.Location
	Logger   *slog.Logger
}

// AdapterFactory is an optional carrier adapter: its service and its constructor, which reads its
// own settings and returns nil while switched off. A built-in adapter of the same carrier wins.
type AdapterFactory struct {
	Service AdapterService
	New     func(AdapterEnv) (Carrier, error)
}

// GateConfig sizes a Gate. Zero values: no daily limit, no interval.
type GateConfig struct {
	// Service is the fixed adapter name (AdapterService.Name).
	Service     string
	DailyLimit  int
	MinInterval time.Duration
	Now         func() time.Time
	Logger      *slog.Logger
}

// Gate is one adapter's call budget, the same as the built-in adapters': a minimum interval between
// calls, a daily quota per household day, a backoff after rate limits and server errors and a
// switch-off after a refusal or a challenge page. Take before every request, then report the
// outcome; State feeds system_status.
type Gate struct{ g *gate }

// NewGate returns a gate.
func NewGate(c GateConfig) *Gate {
	return &Gate{g: newGate(gateConfig{service: c.Service, dailyLimit: c.DailyLimit, minInterval: c.MinInterval,
		now: c.Now, logger: c.Logger})}
}

// Take reserves one call: an UnavailableError while switched off or backing off, a rate limit
// once the day's quota is used up, else it waits out the interval.
func (g *Gate) Take(ctx context.Context) error { return g.g.take(ctx) }

// OK records a successful call (a «number unknown» answer counts: the endpoint works).
func (g *Gate) OK() { g.g.ok() }

// Backoff records a rate limit or server error and returns how long calls now wait (at least
// retryAfter).
func (g *Gate) Backoff(retryAfter time.Duration, reason string) time.Duration {
	return g.g.backoff(retryAfter, reason)
}

// Disable switches the adapter off for d and logs it once. reason is fixed words, never response
// content.
func (g *Gate) Disable(d time.Duration, reason string) { g.g.disable(d, reason) }

// State is the adapter's health for system_status.
func (g *Gate) State() GateState { return g.g.state() }

// MaxCarrierBody bounds what an adapter reads of one answer.
const MaxCarrierBody = maxCarrierBody

// ReadJSON reads a JSON answer (at most MaxCarrierBody); ok is false when it is not JSON (a
// challenge or error page served instead), a sign to back off.
func ReadJSON(resp *http.Response) (any, bool) { return readJSON(resp) }

// ParseJSON is ReadJSON over a body already read (ct: its Content-Type, "" when absent).
func ParseJSON(ct string, raw []byte) (any, bool) { return parseJSON(ct, raw) }

// ParseCarrierTime reads the timestamp forms carriers use: RFC 3339, an offset without colon,
// offset-less local time (in loc), German "02.01.2006 15:04", a bare date.
func ParseCarrierTime(s string, loc *time.Location) (time.Time, bool) {
	return parseCarrierTime(s, loc)
}

// StatusFromEvents turns mapped events into the latest status (the newest event's).
func StatusFromEvents(evs []Event) (Status, bool) { return statusFromEvents(evs) }

// WordingCode maps German and English carrier wording to a status ("" when it says nothing known).
func WordingCode(text string) StatusCode { return wordingCode(text) }

// DetectsNumber reports whether number is plausibly carrier c's (Carrier.Detect for an adapter):
// one of c's number formats of the installed pack's catalogues, which the shipments module reads
// (UseNumberDetector). Without the module, as without a pack, no number is recognised.
func DetectsNumber(c CarrierID, number string) bool {
	if d := numberDetector.Load(); d != nil {
		return slices.Contains((*d)(number, ""), c)
	}
	return false
}

// numberDetector is the shipments module's Detect (UseNumberDetector).
var numberDetector atomic.Pointer[func(number string, hint CarrierID) []CarrierID]

// UseNumberDetector installs what DetectsNumber asks: the carriers a number may belong to, best
// guess first. The shipments module installs its own (the installed pack's number formats) when it
// loads; nothing else does.
func UseNumberDetector(detect func(number string, hint CarrierID) []CarrierID) {
	numberDetector.Store(&detect)
}
