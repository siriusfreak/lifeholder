package shipments

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectKind is how parcels appear in events, citations and evidence links.
const SubjectKind = "shipment"

// Source says where a shipment came from.
type Source string

const (
	SourceManual Source = "manual"
	SourceMail   Source = "mail"
)

// Order is the shop order a parcel belongs to.
type Order struct {
	ID       uuid.UUID
	Shop     string
	OrderRef string
}

// Shipment is one parcel: a tracking number at a carrier.
type Shipment struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	HouseholdID    uuid.UUID
	Visibility     scope.Visibility
	Carrier        CarrierID
	TrackingNumber string
	Label          string
	Order          *Order
	Status         StatusCode
	StatusText     string
	ETAFrom        *time.Time
	ETATo          *time.Time
	PickupPoint    string
	LastEventAt    *time.Time
	LastCheckedAt  *time.Time
	NextCheckAt    *time.Time
	DeliveredAt    *time.Time
	// MailAt is the date of the newest mail about the parcel.
	MailAt *time.Time
	// UnknownSince is the first of the carrier API's «number unknown» answers in a row.
	UnknownSince *time.Time
	// ClosedReason says why an expired (or pickup-expired exception) parcel was closed.
	ClosedReason ClosedReason
	Source       Source
	CreatedAt    time.Time
	UpdatedAt    time.Time
	Events       []Event // only filled by Get
}

// ListScope narrows a list like the documents list (Мои/Общие/Все).
type ListScope string

const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// ListFilter selects one page.
type ListFilter struct {
	Scope      ListScope
	ActiveOnly bool // not delivered, returned or expired
	// HideExpired leaves out parcels closed for lack of news (the agent's default).
	HideExpired bool
	Cursor      string
	Limit       int
}

// LastNews is when anything was last heard of the parcel: the newest carrier event or mail, else
// when it was added. Polling horizon, expire rules and «нет новостей N дней» count from it.
func (sh Shipment) LastNews() time.Time {
	t := sh.CreatedAt
	found := false
	for _, c := range []*time.Time{sh.LastEventAt, sh.MailAt} {
		if c != nil && (!found || c.After(t)) {
			t, found = *c, true
		}
	}
	return t
}

// DaysSinceNews is LastNews in whole days before now (never negative).
func (sh Shipment) DaysSinceNews(now time.Time) int {
	return max(0, int(now.Sub(sh.LastNews())/(24*time.Hour)))
}

// Page is one page of a list.
type Page struct {
	Items      []Shipment
	NextCursor string
	Total      int // parcels matching the filter's scope and ActiveOnly over all pages
}

// Limits of list pages.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// Errors returned by the service.
var (
	ErrNotFound       = errors.New("shipments: not found")
	ErrForbidden      = errors.New("shipments: only the owner may change this parcel")
	ErrInvalid        = errors.New("shipments: invalid input")
	ErrBadNumber      = errors.New("shipments: not a tracking number")
	ErrUnknownCarrier = errors.New("shipments: carrier could not be detected")
	ErrBadCursor      = errors.New("shipments: invalid cursor")
)

func (f ListFilter) normalize() (ListFilter, error) {
	if f.Scope == "" {
		f.Scope = ListAll
	}
	switch f.Scope {
	case ListMine, ListHousehold, ListAll:
	default:
		return f, fmt.Errorf("%w: scope", ErrInvalid)
	}
	if f.Limit <= 0 {
		f.Limit = DefaultLimit
	}
	f.Limit = min(f.Limit, MaxLimit)
	return f, nil
}

type cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

func (c cursor) encode() string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID.String()))
}

func decodeCursor(s string) (*cursor, error) {
	if s == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return nil, ErrBadCursor
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return nil, ErrBadCursor
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return nil, ErrBadCursor
	}
	return &cursor{CreatedAt: t, ID: u}, nil
}

// MaxLabel bounds the user's label in runes (matches the column check).
const MaxLabel = 120

func cleanLabel(s string) string {
	return truncateRunes(strings.Join(strings.Fields(s), " "), MaxLabel)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

var shopNames = map[string]string{"amazon": "Amazon", "zalando": "Zalando", "otto": "Otto", "ebay": "eBay"}

// normalizeShop turns a shop name into the orders.shop key ("Amazon.de" -> "amazon").
func normalizeShop(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "www.")
	if i := strings.IndexByte(s, '.'); i > 0 {
		s = s[:i]
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_':
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" || out[0] < 'a' || out[0] > 'z' {
		return ""
	}
	return truncateRunes(out, 32)
}

// ShopDisplayName is the brand name of a shop key; an unknown key (lowercase, words joined by
// "_", see normalizeShop) reads as words with capitals ("mein_laden" -> "Mein Laden") rather than
// as a slug.
func ShopDisplayName(key string) string {
	if n, ok := shopNames[key]; ok {
		return n
	}
	words := strings.FieldsFunc(key, func(r rune) bool { return r == '_' })
	for i, w := range words {
		r, size := utf8.DecodeRuneInString(w)
		words[i] = string(unicode.ToUpper(r)) + w[size:]
	}
	return strings.Join(words, " ")
}
