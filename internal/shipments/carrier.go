package shipments

import (
	"errors"
	"net/url"
	"strings"
)

// trackingURL is TrackingURL from the installed pack's links (detect.go).
func trackingURL(c CarrierID, number string) string {
	l, ok := lex().links[c]
	if !ok {
		return ""
	}
	n := url.QueryEscape(number)
	if l.escape == "path" {
		n = url.PathEscape(number)
	}
	return strings.ReplaceAll(l.url, "{number}", n)
}

// ClosedReason says why a parcel was closed without delivery (shipments.closed_reason).
type ClosedReason string

const (
	ClosedNone ClosedReason = ""
	// ClosedStale: no news for longer than the expire rules allow.
	ClosedStale ClosedReason = "stale"
	// ClosedUnknownNumber: the carrier API never knew the number.
	ClosedUnknownNumber ClosedReason = "unknown_number"
	// ClosedPickupExpired: it waited at a pickup point past the hold period (set on the exception
	// the pickup turns into, kept when that exception expires).
	ClosedPickupExpired ClosedReason = "pickup_expired"
)

// terminalStatuses is Terminal as SQL values (re-arming and lists).
var terminalStatuses = []string{string(StatusDelivered), string(StatusReturned), string(StatusExpired)}

// Errors a Carrier returns.
var (
	// ErrMailOnly: no API for this carrier; statuses come from mail.
	ErrMailOnly = errors.New("shipments: carrier has no tracking API")
)
