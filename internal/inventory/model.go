package inventory

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors.
var (
	ErrNotFound  = errors.New("inventory: not found")
	ErrInvalid   = errors.New("inventory: invalid input")
	ErrForbidden = errors.New("inventory: only the owner may do this")
)

// Category is what kind of thing an item is.
type Category string

// Categories lists every known category.
var Categories = []Category{"electronics", "computer", "phone", "appliance", "kitchen", "furniture", "textiles",
	"clothing", "jewellery", "watch", "art", "bike", "sports", "tools", "media", "music", "baby", "other"}

// Valid reports whether c is known.
func (c Category) Valid() bool { return slices.Contains(Categories, c) }

// DefaultValuable says whether a category is a Wertsache by default (the valuables cap of a
// Hausrat policy: jewellery, watches, art; furs, collections and cash are entered as «other»).
func (c Category) DefaultValuable() bool { return c == "jewellery" || c == "watch" || c == "art" }

// Source kinds of an item.
const (
	SourceManual    = "manual"
	SourceTaxLine   = "tax_line"
	SourceKindOrder = "order"
	SourceDocument  = "document"
)

// Attachment roles.
var attachmentRoles = []string{"photo", "receipt", "manual", "other"}

// Warranty sources.
const (
	WarrantyFromOrder = "order"
	WarrantyManual    = "manual"
)

// Item is one thing (or a set of identical things) in the flat.
type Item struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	Visibility       scope.Visibility
	Name             string
	Room             string
	Category         Category
	Valuable         bool
	Quantity         int
	Merchant         string
	Brand            string
	Model            string
	SerialNo         string
	PurchasedOn      *time.Time
	PurchasePrice    *decimal.Decimal // per piece, EUR
	ReplacementValue *decimal.Decimal // Neuwert per piece, EUR; nil = the purchase price
	WarrantyUntil    *time.Time
	GarantieUntil    *time.Time
	WarrantySource   string // "" | order | manual
	Notes            string
	SourceKind       string
	SourceID         *uuid.UUID
	SourceKey        string
	OrderID          *uuid.UUID
	OrderMailID      *uuid.UUID // the order's mail extraction (set by the order's owner)
	OrderReturned    bool       // the order went back (in part) after the import
	DisposedOn       *time.Time
	CreatedAt        time.Time
	Attachments      []Attachment
}

// Value is the Neuwert per piece the sums use: the replacement value, else the purchase price.
func (i Item) Value() decimal.Decimal {
	switch {
	case i.ReplacementValue != nil:
		return *i.ReplacementValue
	case i.PurchasePrice != nil:
		return *i.PurchasePrice
	}
	return decimal.Zero
}

// Valued: the item has a price or a replacement value.
func (i Item) Valued() bool { return i.ReplacementValue != nil || i.PurchasePrice != nil }

// Total is Value × Quantity.
func (i Item) Total() decimal.Decimal { return i.Value().Mul(decimal.NewFromInt(int64(i.Quantity))) }

// Gone: sold, given away or broken (left out of the sums).
func (i Item) Gone() bool { return i.DisposedOn != nil }

// WarrantyActive: the Gewährleistung or the Garantie still runs on day today.
func (i Item) WarrantyActive(today time.Time) bool {
	return (i.WarrantyUntil != nil && !i.WarrantyUntil.Before(today)) || (i.GarantieUntil != nil && !i.GarantieUntil.Before(today))
}

// Attachment is a document linked to an item.
type Attachment struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	ItemID     uuid.UUID
	DocumentID uuid.UUID
	Role       string
	Auto       bool
	Title      string
	MIMEType   string
	Filename   string
}

// ItemInput is an item's editable fields (create and replace).
type ItemInput struct {
	Name             string
	Room             string
	Category         Category
	Valuable         *bool // nil = the category's default
	Quantity         int
	Merchant         string
	Brand            string
	Model            string
	SerialNo         string
	PurchasedOn      *time.Time
	PurchasePrice    *decimal.Decimal
	ReplacementValue *decimal.Decimal
	WarrantyUntil    *time.Time
	GarantieUntil    *time.Time
	Notes            string
	DisposedOn       *time.Time
	Visibility       scope.Visibility // create only; "" = household
}

var maxAmount = decimal.NewFromInt(10_000_000)

func checkLen(field, v string, maxRunes int) error {
	if utf8.RuneCountInString(v) > maxRunes {
		return fmt.Errorf("%w: %s too long", ErrInvalid, field)
	}
	return nil
}

func checkAmount(field string, v *decimal.Decimal) (*decimal.Decimal, error) {
	if v == nil {
		return nil, nil
	}
	if v.IsNegative() || v.GreaterThan(maxAmount) {
		return nil, fmt.Errorf("%w: %s out of range", ErrInvalid, field)
	}
	r := v.Round(2)
	return &r, nil
}

// normalize trims and checks the input and fills the defaults.
func (in ItemInput) normalize() (ItemInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Room = strings.TrimSpace(in.Room)
	in.Merchant = strings.TrimSpace(in.Merchant)
	in.Brand = strings.TrimSpace(in.Brand)
	in.Model = strings.TrimSpace(in.Model)
	in.SerialNo = strings.TrimSpace(in.SerialNo)
	in.Notes = strings.TrimSpace(in.Notes)
	if in.Name == "" {
		return in, fmt.Errorf("%w: name", ErrInvalid)
	}
	for _, c := range []struct {
		f, v string
		n    int
	}{{"name", in.Name, 200}, {"room", in.Room, 60}, {"merchant", in.Merchant, 200}, {"brand", in.Brand, 100},
		{"model", in.Model, 100}, {"serial_no", in.SerialNo, 100}, {"notes", in.Notes, 2000}} {
		if err := checkLen(c.f, c.v, c.n); err != nil {
			return in, err
		}
	}
	if in.Category == "" {
		in.Category = "other"
	}
	if !in.Category.Valid() {
		return in, fmt.Errorf("%w: category", ErrInvalid)
	}
	if in.Valuable == nil {
		v := in.Category.DefaultValuable()
		in.Valuable = &v
	}
	if in.Quantity == 0 {
		in.Quantity = 1
	}
	if in.Quantity < 1 || in.Quantity > 999 {
		return in, fmt.Errorf("%w: quantity", ErrInvalid)
	}
	var err error
	if in.PurchasePrice, err = checkAmount("purchase_price", in.PurchasePrice); err != nil {
		return in, err
	}
	if in.ReplacementValue, err = checkAmount("replacement_value", in.ReplacementValue); err != nil {
		return in, err
	}
	switch in.Visibility {
	case "":
		in.Visibility = scope.Household
	case scope.Household, scope.Private:
	default:
		return in, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	for _, d := range []*time.Time{in.PurchasedOn, in.WarrantyUntil, in.GarantieUntil, in.DisposedOn} {
		if d != nil && (d.Year() < 1900 || d.Year() > 2200) {
			return in, fmt.Errorf("%w: date", ErrInvalid)
		}
	}
	return in, nil
}

// apply copies the editable fields onto it; dates the person changed (cleared ones too) make the
// warranty manual, so the order's dates never come back over them.
func (in ItemInput) apply(it *Item) {
	if !sameDay(it.WarrantyUntil, in.WarrantyUntil) || !sameDay(it.GarantieUntil, in.GarantieUntil) {
		it.WarrantySource = WarrantyManual
	}
	it.Name, it.Room, it.Category, it.Valuable, it.Quantity = in.Name, in.Room, in.Category, *in.Valuable, in.Quantity
	it.Merchant, it.Brand, it.Model, it.SerialNo, it.Notes = in.Merchant, in.Brand, in.Model, in.SerialNo, in.Notes
	it.PurchasedOn, it.PurchasePrice, it.ReplacementValue = in.PurchasedOn, in.PurchasePrice, in.ReplacementValue
	it.WarrantyUntil, it.GarantieUntil, it.DisposedOn = in.WarrantyUntil, in.GarantieUntil, in.DisposedOn
}

func sameDay(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Format(time.DateOnly) == b.Format(time.DateOnly)
}

// civil is the calendar day of t as a UTC date.
func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
