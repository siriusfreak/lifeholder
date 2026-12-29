package dhl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

// Service is the adapter's fixed name in system_status (shipments.dhl_api) and in its gate.
const Service = "dhl"

// BaseURL is the Shipment Tracking – Unified API (developer.dhl.com). One free developer key
// covers DHL Paket, Express, eCommerce and Deutsche Post letters.
const BaseURL = "https://api-eu.dhl.com"

// Config configures the adapter.
type Config struct {
	APIKey  string
	BaseURL string // BaseURL unless a test points elsewhere
	// Language of the carrier's status texts ("de" or "en"); DHL has no Russian.
	Language string
	// DailyLimit is the key's quota (the free tier allows 250 calls a day); the adapter stops
	// asking before DHL starts refusing. 0 means the default.
	DailyLimit int
	// MinInterval spaces calls (the free tier allows one call per 5 s). 0 means the default.
	MinInterval time.Duration
	HTTPClient  *http.Client
	Now         func() time.Time // household time zone; the quota day rolls over at its midnight
	Location    *time.Location   // zone of DHL's offset-less timestamps (Germany)
	// Postcode is the recipient's postcode of a call (the household's address, in the scope of
	// the parcel's job; nil or "" = none). Without it DHL cuts parcel-de answers down for data
	// protection; with it events carry places and the Packstation. Sent with every call (the
	// adapter only asks for single numbers, the only kind of query DHL accepts it on).
	Postcode func(ctx context.Context) string
	// RecipientPostalCode is the postcode sent when Postcode answers none (DHL_RECIPIENT_POSTCODE,
	// formerly SHIPMENTS_RECIPIENT_PLZ, optional). "" = not sent.
	RecipientPostalCode string
	Logger              *slog.Logger
}

// Defaults of the free developer tier.
const (
	DefaultDailyLimit  = 250
	DefaultMinInterval = 5 * time.Second
)

// Carrier tracks DHL and Deutsche Post numbers through the Unified API. It is one value shared
// by every worker, so its limiter and quota counter are process-wide.
type Carrier struct {
	id   shipments.CarrierID
	cfg  Config
	gate *shipments.Gate
}

// New returns the adapter for DHL; ForDeutschePost shares its key, limiter and quota.
func New(cfg Config) *Carrier {
	if cfg.BaseURL == "" {
		cfg.BaseURL = BaseURL
	}
	if cfg.Language != "en" {
		cfg.Language = "de"
	}
	if cfg.DailyLimit <= 0 {
		cfg.DailyLimit = DefaultDailyLimit
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = DefaultMinInterval
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	cfg.RecipientPostalCode = strings.TrimSpace(cfg.RecipientPostalCode)
	return &Carrier{id: shipments.DHL, cfg: cfg, gate: shipments.NewGate(shipments.GateConfig{Service: Service,
		DailyLimit: cfg.DailyLimit, MinInterval: cfg.MinInterval, Now: cfg.Now, Logger: cfg.Logger})}
}

// State is the API's health and today's quota use (system_status).
func (d *Carrier) State() shipments.GateState { return d.gate.State() }

// ForDeutschePost returns the same adapter answering as the Deutsche Post carrier.
func (d *Carrier) ForDeutschePost() *Carrier {
	c := *d
	c.id = shipments.DeutschePost
	return &c
}

var _ shipments.Carrier = (*Carrier)(nil)

// ID implements Carrier.
func (d *Carrier) ID() shipments.CarrierID { return d.id }

// Detect implements Carrier.
func (d *Carrier) Detect(number string) bool { return shipments.DetectsNumber(d.id, number) }

// dhlResponse is the part of the Unified API answer the adapter reads.
type dhlResponse struct {
	Shipments []struct {
		ID      string   `json:"id"`
		Status  dhlEvent `json:"status"`
		ETA     string   `json:"estimatedTimeOfDelivery"`
		ETARang struct {
			From    string `json:"estimatedFrom"`
			Through string `json:"estimatedThrough"`
		} `json:"estimatedDeliveryTimeFrame"`
		Events []dhlEvent `json:"events"`
	} `json:"shipments"`
}

type dhlEvent struct {
	Timestamp   string `json:"timestamp"`
	StatusCode  string `json:"statusCode"`
	Status      string `json:"status"`
	Description string `json:"description"`
	Location    struct {
		Address struct {
			Locality      string `json:"addressLocality"`
			PostalCode    string `json:"postalCode"`
			StreetAddress string `json:"streetAddress"`
			CountryCode   string `json:"countryCode"`
		} `json:"address"`
	} `json:"location"`
}

// Track implements Carrier.
func (d *Carrier) Track(ctx context.Context, number string) (shipments.Status, []shipments.Event, error) {
	if err := d.gate.Take(ctx); err != nil {
		return shipments.Status{}, nil, err
	}
	q := url.Values{"trackingNumber": {number}, "language": {d.cfg.Language}}
	if pc := d.postcode(ctx); pc != "" {
		q.Set("recipientPostalCode", pc)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.cfg.BaseURL+"/track/shipments?"+q.Encode(), nil)
	if err != nil {
		return shipments.Status{}, nil, err
	}
	req.Header.Set("DHL-API-Key", d.cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	resp, err := d.cfg.HTTPClient.Do(req)
	if err != nil {
		return shipments.Status{}, nil, fmt.Errorf("dhl: request: %w", stripURL(err))
	}
	defer resp.Body.Close()
	if rl := jobs.RateLimitFromResponse(Service, resp, d.cfg.Now()); rl != nil {
		var r *jobs.RateLimitError
		errors.As(rl, &r)
		r.RetryAfter = d.gate.Backoff(r.RetryAfter, "rate limited (HTTP 429)")
		return shipments.Status{}, nil, r
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		d.gate.OK()
		return shipments.Status{}, nil, shipments.ErrUnknownNumber
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		d.gate.Disable(shipments.UntilRestart, fmt.Sprintf("API key rejected (HTTP %d)", resp.StatusCode))
		return shipments.Status{}, nil, fmt.Errorf("dhl: API key rejected (HTTP %d)", resp.StatusCode)
	case resp.StatusCode >= 500:
		d.gate.Backoff(0, fmt.Sprintf("server error (HTTP %d)", resp.StatusCode))
		return shipments.Status{}, nil, fmt.Errorf("dhl: HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return shipments.Status{}, nil, fmt.Errorf("dhl: HTTP %d", resp.StatusCode)
	}
	d.gate.OK()
	var body dhlResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&body); err != nil {
		return shipments.Status{}, nil, fmt.Errorf("dhl: decode: %w", err)
	}
	if len(body.Shipments) == 0 {
		return shipments.Status{}, nil, shipments.ErrUnknownNumber
	}
	sh := body.Shipments[0]
	st := shipments.Status{Code: d.code(sh.Status), Text: eventText(sh.Status)}
	if t, ok := d.parseTime(sh.Status.Timestamp); ok {
		st.At = &t
	}
	if t, ok := d.parseTime(sh.ETARang.From); ok {
		st.ETAFrom = &t
	}
	if t, ok := d.parseTime(sh.ETARang.Through); ok {
		st.ETATo = &t
	}
	if st.ETAFrom == nil {
		if t, ok := d.parseTime(sh.ETA); ok {
			st.ETAFrom = &t
		}
	}
	if st.Code == shipments.StatusReadyForPickup {
		st.PickupPoint = place(sh.Status)
	}
	events := make([]shipments.Event, 0, len(sh.Events))
	for _, e := range sh.Events {
		t, ok := d.parseTime(e.Timestamp)
		if !ok {
			continue
		}
		events = append(events, shipments.Event{At: t, Code: d.code(e), Description: eventText(e), Location: place(e)})
	}
	return st, events, nil
}

// postcode is the recipient's postcode of the call: the household's, else the configured one.
func (d *Carrier) postcode(ctx context.Context) string {
	if d.cfg.Postcode != nil {
		if pc := strings.TrimSpace(d.cfg.Postcode(ctx)); pc != "" {
			return pc
		}
	}
	return d.cfg.RecipientPostalCode
}

// code maps DHL's coarse statusCode (pre-transit, transit, delivered, failure, unknown) to ours,
// refined by the status wording: DHL reports "out for delivery", "ready for pickup at a
// Packstation" and returns as plain transit or failure events.
func (d *Carrier) code(e dhlEvent) shipments.StatusCode {
	text := strings.ToLower(e.Status + " " + e.Description)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	returned := has("rücksendung", "zurück an den absender", "zurückgesendet", "returned to sender", "return to sender", "being returned")
	switch strings.ToLower(e.StatusCode) {
	case "delivered":
		if returned {
			return shipments.StatusReturned
		}
		return shipments.StatusDelivered
	case "failure":
		if returned {
			return shipments.StatusReturned
		}
		return shipments.StatusException
	case "pre-transit":
		return shipments.StatusPending
	case "transit":
		switch {
		case returned:
			return shipments.StatusReturned
		case has("zur abholung", "abholbereit", "liegt in der", "zur abholung bereit", "ready for pick", "available for pick", "can be picked up", "bereit zur abholung"):
			return shipments.StatusReadyForPickup
		case has("zustellfahrzeug", "in zustellung", "wird heute zugestellt", "out for delivery", "loaded onto the delivery vehicle"):
			return shipments.StatusOutForDelivery
		}
		return shipments.StatusInTransit
	}
	return shipments.StatusPending
}

func eventText(e dhlEvent) string {
	t := strings.TrimSpace(e.Description)
	if t == "" {
		t = strings.TrimSpace(e.Status)
	}
	return truncateRunes(t, 500)
}

func place(e dhlEvent) string {
	a := e.Location.Address
	var parts []string
	for _, p := range []string{a.StreetAddress, strings.TrimSpace(a.PostalCode + " " + a.Locality)} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return truncateRunes(strings.Join(parts, ", "), 300)
}

// parseTime reads DHL timestamps: RFC 3339 for most services, offset-less local German time for
// parcel-de, sometimes a bare date.
func (d *Carrier) parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, d.cfg.Location); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// stripURL drops the request URL from a transport error: it holds the tracking number, which must
// stay out of job errors and logs.
func stripURL(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return uerr.Err
	}
	return err
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
