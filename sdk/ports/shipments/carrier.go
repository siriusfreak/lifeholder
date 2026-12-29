package shipments

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// Errors a Carrier returns.
var (
	// ErrUnknownNumber: the carrier does not know the number (yet): a label printed but not
	// scanned, or a typo. Polling stops after UnknownNumberCutoff of such answers in a row.
	ErrUnknownNumber = errors.New("shipments: carrier does not know this number")
)

// CarrierID names a carrier; the values are the shipments.carrier column's.
type CarrierID string

// The carriers (§9.9), the values of the shipments.carrier column: the main German ones and the
// international ones that deliver there. Amazon Logistics is Amazon's own last-mile network (TBA…
// numbers); Amazon orders shipped by DHL, Hermes etc. carry those carriers' numbers. Their number
// formats, sender domains and tracking pages are the country pack's (detect.go).
const (
	DHL             CarrierID = "dhl"
	DeutschePost    CarrierID = "deutsche_post"
	Hermes          CarrierID = "hermes"
	DPD             CarrierID = "dpd"
	GLS             CarrierID = "gls"
	UPS             CarrierID = "ups"
	AmazonLogistics CarrierID = "amazon_logistics"
	FedEx           CarrierID = "fedex"
	OtherCarrier    CarrierID = "other"
)

// AllCarriers lists every carrier in the order the UI offers them.
var AllCarriers = []CarrierID{DHL, DeutschePost, Hermes, DPD, GLS, UPS, AmazonLogistics, FedEx, OtherCarrier}

// Valid reports whether c is a known carrier.
func (c CarrierID) Valid() bool {
	for _, k := range AllCarriers {
		if c == k {
			return true
		}
	}
	return false
}

// DisplayName is the carrier's brand name (the same in every UI language).
func (c CarrierID) DisplayName() string {
	switch c {
	case DHL:
		return "DHL"
	case DeutschePost:
		return "Deutsche Post"
	case Hermes:
		return "Hermes"
	case DPD:
		return "DPD"
	case GLS:
		return "GLS"
	case UPS:
		return "UPS"
	case AmazonLogistics:
		return "Amazon Logistics"
	case FedEx:
		return "FedEx"
	}
	return "Other"
}

// TrackingURL is the carrier's public tracking page for number, so the user can always open the
// carrier's own view (the only one for carriers without an API): the pack's shipments.links, which
// the shipments module reads (UseTrackingLinks). "" for a carrier without a link, without a pack
// and without the module.
func (c CarrierID) TrackingURL(number string) string {
	if f := trackingLinks.Load(); f != nil {
		return (*f)(c, number)
	}
	return ""
}

// trackingLinks is the shipments module's tracking pages (UseTrackingLinks).
var trackingLinks atomic.Pointer[func(c CarrierID, number string) string]

// UseTrackingLinks installs what TrackingURL answers. The shipments module installs its own (the
// installed pack's shipments.links) when it loads; nothing else does.
func UseTrackingLinks(url func(c CarrierID, number string) string) { trackingLinks.Store(&url) }

// StatusCode is a parcel's normalised state.
type StatusCode string

const (
	StatusPending        StatusCode = "pending"
	StatusInTransit      StatusCode = "in_transit"
	StatusOutForDelivery StatusCode = "out_for_delivery"
	StatusReadyForPickup StatusCode = "ready_for_pickup"
	StatusDelivered      StatusCode = "delivered"
	StatusException      StatusCode = "exception"
	StatusReturned       StatusCode = "returned"
	// StatusExpired closes a parcel nobody heard of for too long (the daily shipments.expire run,
	// or a mail older than MailStaleAfter): polling stops and it leaves the «on the way» lists, but
	// it does not count as delivered. Fresh news reopens it.
	StatusExpired StatusCode = "expired"
)

// Valid reports whether s is a known status.
func (s StatusCode) Valid() bool {
	switch s {
	case StatusPending, StatusInTransit, StatusOutForDelivery, StatusReadyForPickup, StatusDelivered, StatusException,
		StatusReturned, StatusExpired:
		return true
	}
	return false
}

// Terminal statuses end polling: nothing will change any more.
func (s StatusCode) Terminal() bool {
	return s == StatusDelivered || s == StatusReturned || s == StatusExpired
}

// Arrived statuses are what the user waits for (shipment.delivered): at the door or at a pickup point.
func (s StatusCode) Arrived() bool { return s == StatusDelivered || s == StatusReadyForPickup }

// Status is what a carrier reports for a parcel now.
type Status struct {
	Code StatusCode
	// Text is the carrier's own wording of the latest event (its language), shown as is.
	Text        string
	ETAFrom     *time.Time
	ETATo       *time.Time
	PickupPoint string
	At          *time.Time // when the latest event happened
}

// Event is one entry of a parcel's history.
type Event struct {
	At          time.Time
	Code        StatusCode
	Description string
	Location    string
}

// Carrier is the port to one carrier (§9.9). Detect says whether a number is plausibly this
// carrier's (several carriers can claim the same all-digit number; Detector ranks them). Track
// asks the carrier's API; carriers without a usable API return ErrMailOnly and are updated from
// the shop's and carrier's mails instead.
type Carrier interface {
	ID() CarrierID
	Detect(number string) bool
	Track(ctx context.Context, number string) (Status, []Event, error)
}

// UnavailableError: the adapter is switched off for a while (a rejected key, a challenge page
// instead of JSON, a backoff after errors). No call was made; the parcel is asked again at Until.
type UnavailableError struct {
	Service string // fixed adapter name ("dhl", "gls", ...)
	Until   time.Time
	Reason  string // fixed words, never response content
}

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("%s tracking unavailable until %s: %s", e.Service, e.Until.UTC().Format(time.RFC3339), e.Reason)
}

var numberPattern = regexp.MustCompile(`^[A-Z0-9]{6,40}$`)

// NormalizeNumber upper-cases a tracking number and drops the separators people and mails put in
// it ("00340 4341 6109", "1Z-999-AA1"). ok is false when what is left is not a plausible number.
func NormalizeNumber(s string) (string, bool) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '.', '/', '\t', ' ':
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(s)))
	return s, numberPattern.MatchString(s)
}
