package gls

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

// Service is the adapter's fixed name in system_status (shipments.gls_api) and in its gate.
const Service = "gls"

// BaseURL is GLS' official Track & Trace V1 API (GLS Developer Portal, Basic auth, a free
// account allows 500 calls a day). Whether a private account gets production access is unconfirmed
// (research of 2026-11-22): without credentials GLS stays mail-only.
const BaseURL = "https://api.gls-group.eu/public/v1"

// Defaults of the GLS developer tier.
const (
	DefaultDailyLimit  = 500
	DefaultMinInterval = time.Second
)

// Config configures the adapter.
type Config struct {
	User, Password string
	BaseURL        string // BaseURL unless a test points elsewhere
	DailyLimit     int
	MinInterval    time.Duration
	HTTPClient     *http.Client
	Now            func() time.Time
	Location       *time.Location
	Logger         *slog.Logger
}

// Carrier tracks GLS numbers through Track & Trace V1.
type Carrier struct {
	cfg  Config
	gate *shipments.Gate
}

// New returns the adapter.
func New(cfg Config) *Carrier {
	if cfg.BaseURL == "" {
		cfg.BaseURL = BaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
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
	return &Carrier{cfg: cfg, gate: shipments.NewGate(shipments.GateConfig{Service: Service, DailyLimit: cfg.DailyLimit,
		MinInterval: cfg.MinInterval, Now: cfg.Now, Logger: cfg.Logger})}
}

var _ shipments.Carrier = (*Carrier)(nil)

// ID implements Carrier.
func (g *Carrier) ID() shipments.CarrierID { return shipments.GLS }

// Detect implements Carrier.
func (g *Carrier) Detect(number string) bool { return shipments.DetectsNumber(shipments.GLS, number) }

// State is the adapter's health (system_status).
func (g *Carrier) State() shipments.GateState { return g.gate.State() }

var glsFields = eventFields{
	time:     []string{"timestamp", "eventtimestamp", "datetime", "eventdatetime"},
	date:     []string{"date", "eventdate"},
	clock:    []string{"time", "eventtime"},
	text:     []string{"description", "eventdescription", "statustext", "text"},
	location: []string{"location", "city", "depot"},
	code:     []string{"code", "eventcode", "status", "statuscode"},
}

// glsCodes maps GLS' unit status codes (the parcel's coarse state) to ours. Codes the table does
// not know fall back to the wording of the event.
var glsCodes = map[string]shipments.StatusCode{
	"PREADVICE":    shipments.StatusPending,
	"INTRANSIT":    shipments.StatusInTransit,
	"INWAREHOUSE":  shipments.StatusInTransit,
	"INDELIVERY":   shipments.StatusOutForDelivery,
	"DELIVEREDPS":  shipments.StatusReadyForPickup,
	"DELIVERED":    shipments.StatusDelivered,
	"NOTDELIVERED": shipments.StatusException,
	"CANCELED":     shipments.StatusException,
	"RETURNED":     shipments.StatusReturned,
}

// Track implements Carrier.
func (g *Carrier) Track(ctx context.Context, number string) (shipments.Status, []shipments.Event, error) {
	if err := g.gate.Take(ctx); err != nil {
		return shipments.Status{}, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.cfg.BaseURL+"/tracking/references/"+url.PathEscape(number), nil)
	if err != nil {
		return shipments.Status{}, nil, err
	}
	req.SetBasicAuth(g.cfg.User, g.cfg.Password)
	req.Header.Set("Accept", "application/json")
	resp, err := g.cfg.HTTPClient.Do(req)
	if err != nil {
		return shipments.Status{}, nil, fmt.Errorf("gls: request: %w", stripURL(err))
	}
	defer resp.Body.Close()
	if rl := jobs.RateLimitFromResponse(Service, resp, g.cfg.Now()); rl != nil {
		r := rl.(*jobs.RateLimitError)
		r.RetryAfter = g.gate.Backoff(r.RetryAfter, "rate limited (HTTP 429)")
		return shipments.Status{}, nil, r
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		g.gate.OK()
		return shipments.Status{}, nil, shipments.ErrUnknownNumber
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		g.gate.Disable(shipments.UntilRestart, fmt.Sprintf("credentials rejected (HTTP %d)", resp.StatusCode))
		return shipments.Status{}, nil, fmt.Errorf("gls: credentials rejected (HTTP %d)", resp.StatusCode)
	case resp.StatusCode >= 500:
		g.gate.Backoff(0, fmt.Sprintf("server error (HTTP %d)", resp.StatusCode))
		return shipments.Status{}, nil, fmt.Errorf("gls: HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return shipments.Status{}, nil, fmt.Errorf("gls: HTTP %d", resp.StatusCode)
	}
	doc, ok := shipments.ReadJSON(resp)
	if !ok {
		g.gate.Backoff(0, "answer is not JSON")
		return shipments.Status{}, nil, fmt.Errorf("gls: answer is not JSON")
	}
	g.gate.OK()
	raw := findEvents(doc, glsFields, g.cfg.Location)
	evs := make([]shipments.Event, 0, len(raw))
	for _, r := range raw {
		code, known := glsCodes[strings.ToUpper(strings.TrimSpace(r.code))]
		if !known {
			code = shipments.WordingCode(r.text)
		}
		evs = append(evs, shipments.Event{At: r.at, Code: code, Description: r.text, Location: r.location})
	}
	st, ok := shipments.StatusFromEvents(evs)
	if !ok {
		return shipments.Status{}, nil, shipments.ErrUnknownNumber
	}
	// The parcel's own unit status, when the answer has one, is more reliable than the last event.
	if m, isMap := doc.(map[string]any); isMap {
		if code, known := glsCodes[strings.ToUpper(glsUnitStatus(m))]; known {
			st.Code = code
			if code != shipments.StatusReadyForPickup {
				st.PickupPoint = ""
			}
		}
	}
	return st, evs, nil
}

// glsUnitStatus reads parcels[0].status (or a top-level status) as a string.
func glsUnitStatus(m map[string]any) string {
	m = lowerKeys(m)
	for _, k := range []string{"parcels", "units", "unititems"} {
		if arr, ok := m[k].([]any); ok && len(arr) > 0 {
			if p, ok := arr[0].(map[string]any); ok {
				return firstString(lowerKeys(p), []string{"status", "unitstatus"})
			}
		}
	}
	return firstString(m, []string{"status", "unitstatus"})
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
