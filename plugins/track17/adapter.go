package track17

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

// Service is the adapter's fixed name in system_status (shipments.17track_api) and in its gate.
const Service = "17track"

// Aggregator is a multi-carrier tracking service (§9.9). Register makes the service follow a
// number (17TRACK counts one unit of its prepaid quota per registration); Fetch reads what it
// knows. code is the service's carrier code (0 = let it detect the carrier). Only the number and
// the carrier code ever leave the house.
type Aggregator interface {
	Register(ctx context.Context, number string, code int) error
	Fetch(ctx context.Context, number string, code int) (shipments.Status, []shipments.Event, error)
	State() shipments.GateState
}

// AggregatorCarrier puts one carrier (DPD, UPS, ...) behind an aggregator.
type AggregatorCarrier struct {
	agg  Aggregator
	id   shipments.CarrierID
	code int
}

// NewAggregatorCarrier returns the carrier.
func NewAggregatorCarrier(agg Aggregator, id shipments.CarrierID, code int) AggregatorCarrier {
	return AggregatorCarrier{agg: agg, id: id, code: code}
}

var _ shipments.Carrier = AggregatorCarrier{}

// ID implements Carrier.
func (a AggregatorCarrier) ID() shipments.CarrierID { return a.id }

// Detect implements Carrier.
func (a AggregatorCarrier) Detect(number string) bool { return shipments.DetectsNumber(a.id, number) }

// MinPollInterval is how often the shipments module may ask about one parcel: registered numbers
// are read every 4 h.
func (a AggregatorCarrier) MinPollInterval() time.Duration { return aggregatorPollInterval }

// PollHorizon is the shipments module's polling horizon for these carriers: registration spends
// prepaid quota, so only parcels with news in the last week are registered and polled.
func (a AggregatorCarrier) PollHorizon() time.Duration { return aggregatorHorizon }

// State is the aggregator's health (system_status).
func (a AggregatorCarrier) State() shipments.GateState { return a.agg.State() }

// Track implements Carrier: register once, then read.
func (a AggregatorCarrier) Track(ctx context.Context, number string) (shipments.Status, []shipments.Event, error) {
	if err := a.agg.Register(ctx, number, a.code); err != nil {
		return shipments.Status{}, nil, err
	}
	return a.agg.Fetch(ctx, number, a.code)
}

const (
	aggregatorPollInterval = 4 * time.Hour
	aggregatorHorizon      = 7 * 24 * time.Hour
)

// BaseURL is the 17TRACK tracking API.
const BaseURL = "https://api.17track.net/track/v2.2"

// Defaults of the 17TRACK adapter: the API allows 3 requests a second; the daily limit guards the
// prepaid registration quota (200 numbers free once) against a runaway loop.
const (
	DefaultDailyLimit  = 100
	DefaultMinInterval = 350 * time.Millisecond
)

// Codes are 17TRACK's carrier codes for the carriers it may cover here (its carrier list;
// verify on the first live call). A carrier missing here is sent without a code (auto-detect).
var Codes = map[shipments.CarrierID]int{shipments.UPS: 100002, shipments.FedEx: 100003, shipments.GLS: 100005,
	shipments.DPD: 100007, shipments.Hermes: 100031}

// Config configures the adapter.
type Config struct {
	APIKey      string
	BaseURL     string
	DailyLimit  int
	MinInterval time.Duration
	HTTPClient  *http.Client
	Now         func() time.Time
	Logger      *slog.Logger
}

// Client is the 17TRACK client. Registered numbers are remembered per process; after a restart
// a number is registered again, which 17TRACK answers with «already registered» at no cost.
type Client struct {
	cfg  Config
	gate *shipments.Gate

	mu         sync.Mutex
	registered map[string]bool
}

// New returns the client.
func New(cfg Config) *Client {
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
	return &Client{cfg: cfg, registered: map[string]bool{},
		gate: shipments.NewGate(shipments.GateConfig{Service: Service, DailyLimit: cfg.DailyLimit, MinInterval: cfg.MinInterval,
			Now: cfg.Now, Logger: cfg.Logger})}
}

var _ Aggregator = (*Client)(nil)

// State implements Aggregator.
func (c *Client) State() shipments.GateState { return c.gate.State() }

// track17Item is the whole request body per number: nothing but the number and the carrier code.
type track17Item struct {
	Number  string `json:"number"`
	Carrier int    `json:"carrier,omitempty"`
}

type track17Response struct {
	Code int `json:"code"`
	Data struct {
		Accepted []struct {
			Number    string       `json:"number"`
			TrackInfo *track17Info `json:"track_info"`
		} `json:"accepted"`
		Rejected []struct {
			Number string `json:"number"`
			Error  struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"rejected"`
	} `json:"data"`
}

type track17Info struct {
	LatestStatus struct {
		Status    string `json:"status"`
		SubStatus string `json:"sub_status"`
	} `json:"latest_status"`
	TimeMetrics struct {
		EstimatedDeliveryDate struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"estimated_delivery_date"`
	} `json:"time_metrics"`
	Tracking struct {
		Providers []struct {
			Events []struct {
				TimeISO     string `json:"time_iso"`
				TimeUTC     string `json:"time_utc"`
				Description string `json:"description"`
				Location    string `json:"location"`
				Stage       string `json:"stage"`
			} `json:"events"`
		} `json:"providers"`
	} `json:"tracking"`
}

// 17TRACK error codes the adapter tells apart (API v2.2 documentation).
const (
	track17AlreadyRegistered = -18019901
	track17NotRegistered     = -18019902
	track17QuotaExhausted    = -18010014
)

// track17Stages maps 17TRACK's main statuses and stages to ours; anything else is in transit with
// the raw value in the event text.
var track17Stages = map[string]shipments.StatusCode{
	"NotFound":           shipments.StatusPending,
	"InfoReceived":       shipments.StatusPending,
	"InTransit":          shipments.StatusInTransit,
	"Expired":            shipments.StatusException,
	"AvailableForPickup": shipments.StatusReadyForPickup,
	"OutForDelivery":     shipments.StatusOutForDelivery,
	"DeliveryFailure":    shipments.StatusException,
	"Delivered":          shipments.StatusDelivered,
	"Exception":          shipments.StatusException,
	"Returning":          shipments.StatusReturned,
	"Returned":           shipments.StatusReturned,
	// Stages of single events.
	"PickedUp":         shipments.StatusInTransit,
	"Departure":        shipments.StatusInTransit,
	"Arrival":          shipments.StatusInTransit,
	"Exception_Return": shipments.StatusReturned,
}

func track17Code(s string) (shipments.StatusCode, bool) {
	c, ok := track17Stages[s]
	return c, ok
}

// Register implements Aggregator.
func (c *Client) Register(ctx context.Context, number string, code int) error {
	c.mu.Lock()
	done := c.registered[number]
	c.mu.Unlock()
	if done {
		return nil
	}
	body, err := c.post(ctx, "/register", number, code)
	if err != nil {
		return err
	}
	if len(body.Data.Rejected) > 0 {
		switch e := body.Data.Rejected[0].Error; e.Code {
		case track17AlreadyRegistered:
		case track17QuotaExhausted:
			c.gate.Disable(24*time.Hour, "registration quota used up")
			return &shipments.UnavailableError{Service: Service, Until: c.cfg.Now().Add(24 * time.Hour), Reason: "registration quota used up"}
		default:
			return fmt.Errorf("17track: registration rejected (code %d)", e.Code)
		}
	}
	c.mu.Lock()
	c.registered[number] = true
	c.mu.Unlock()
	return nil
}

// Fetch implements Aggregator.
func (c *Client) Fetch(ctx context.Context, number string, code int) (shipments.Status, []shipments.Event, error) {
	body, err := c.post(ctx, "/gettrackinfo", number, code)
	if err != nil {
		return shipments.Status{}, nil, err
	}
	if len(body.Data.Rejected) > 0 {
		if body.Data.Rejected[0].Error.Code == track17NotRegistered {
			c.mu.Lock()
			delete(c.registered, number)
			c.mu.Unlock()
		}
		return shipments.Status{}, nil, shipments.ErrUnknownNumber
	}
	if len(body.Data.Accepted) == 0 || body.Data.Accepted[0].TrackInfo == nil {
		return shipments.Status{}, nil, shipments.ErrUnknownNumber
	}
	info := body.Data.Accepted[0].TrackInfo
	var evs []shipments.Event
	for _, p := range info.Tracking.Providers {
		for _, e := range p.Events {
			at, ok := shipments.ParseCarrierTime(e.TimeISO, time.UTC)
			if !ok {
				if at, ok = shipments.ParseCarrierTime(e.TimeUTC, time.UTC); !ok {
					continue
				}
			}
			text := strings.TrimSpace(e.Description)
			code, known := track17Code(e.Stage)
			if !known {
				code = shipments.WordingCode(text)
			}
			evs = append(evs, shipments.Event{At: at, Code: code, Description: truncateRunes(text, 500), Location: truncateRunes(e.Location, 300)})
		}
	}
	latest := info.LatestStatus.Status
	if latest == "NotFound" && len(evs) == 0 {
		return shipments.Status{}, nil, shipments.ErrUnknownNumber
	}
	st, ok := shipments.StatusFromEvents(evs)
	if !ok {
		st = shipments.Status{}
	}
	if code, known := track17Code(latest); known {
		st.Code = code
	} else {
		st.Code = shipments.StatusInTransit
		st.Text = strings.TrimSpace(st.Text + " (" + latest + ")")
	}
	if st.Code != shipments.StatusReadyForPickup {
		st.PickupPoint = ""
	}
	if t, ok := shipments.ParseCarrierTime(info.TimeMetrics.EstimatedDeliveryDate.From, time.UTC); ok {
		st.ETAFrom = &t
	}
	if t, ok := shipments.ParseCarrierTime(info.TimeMetrics.EstimatedDeliveryDate.To, time.UTC); ok {
		st.ETATo = &t
	}
	return st, evs, nil
}

// post sends [{number, carrier}] to path and decodes the answer, mapping HTTP failures.
func (c *Client) post(ctx context.Context, path, number string, code int) (track17Response, error) {
	if err := c.gate.Take(ctx); err != nil {
		return track17Response{}, err
	}
	raw, err := json.Marshal([]track17Item{{Number: number, Carrier: code}})
	if err != nil {
		return track17Response{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return track17Response{}, err
	}
	req.Header.Set("17token", c.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		return track17Response{}, fmt.Errorf("17track: request: %w", stripURL(err))
	}
	defer resp.Body.Close()
	if rl := jobs.RateLimitFromResponse(Service, resp, c.cfg.Now()); rl != nil {
		var r *jobs.RateLimitError
		errors.As(rl, &r)
		r.RetryAfter = c.gate.Backoff(r.RetryAfter, "rate limited (HTTP 429)")
		return track17Response{}, r
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		c.gate.Disable(shipments.UntilRestart, fmt.Sprintf("API key rejected (HTTP %d)", resp.StatusCode))
		return track17Response{}, fmt.Errorf("17track: API key rejected (HTTP %d)", resp.StatusCode)
	case resp.StatusCode >= 500:
		c.gate.Backoff(0, fmt.Sprintf("server error (HTTP %d)", resp.StatusCode))
		return track17Response{}, fmt.Errorf("17track: HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return track17Response{}, fmt.Errorf("17track: HTTP %d", resp.StatusCode)
	}
	var body track17Response
	if err := json.NewDecoder(io.LimitReader(resp.Body, shipments.MaxCarrierBody)).Decode(&body); err != nil {
		c.gate.Backoff(0, "answer is not JSON")
		return track17Response{}, fmt.Errorf("17track: decode: %w", err)
	}
	if body.Code != 0 {
		return track17Response{}, fmt.Errorf("17track: API code %d", body.Code)
	}
	c.gate.OK()
	return body, nil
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
