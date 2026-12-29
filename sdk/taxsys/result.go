package taxsys

import (
	"encoding/json"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Result is the calculation of a unit's year: the variants a system offers (DE joint and separate
// assessment, NL allocations between fiscal partners).
type Result interface {
	Variants() []Variant
	// Chosen is the variant the year's settings select (the system's default when they select none).
	Chosen(settings json.RawMessage) Variant
}

// Variant is one way of filing the year.
type Variant struct {
	Key          string          // namespaced: "de:joint", "de:separate", "nl:optimal"
	Total        decimal.Decimal // tax due by the unit
	Withheld     decimal.Decimal // wage tax, withholding and prepayments credited
	Refund       decimal.Decimal // > 0 refund, < 0 back-payment
	MarginalRate decimal.Decimal
	PerPerson    []PersonOutcome
	Lines        []Line
	Allocation   []Share // NL: how allocable items are split; empty for DE
	// Choice is what adopting this variant merges into the year's settings (MergeSettings).
	Choice json.RawMessage
	// Explanation is a text key ("" = none).
	Explanation string
}

// PersonOutcome is one person's part of a variant.
type PersonOutcome struct {
	Person       uuid.UUID
	MarginalRate decimal.Decimal
	Lines        []Line
}

// Line is one named amount of a variant or a person.
type Line struct {
	Key      string // namespaced: "de:est", "nl:box3.tax"
	LabelKey string // text key ("" = until the catalogue declares the line, T4)
	Amount   decimal.Decimal
	Person   *uuid.UUID
	Ref      string // form reference, if the amount is a line of the return
}

// Share is the part of an allocable item a person declares.
type Share struct {
	Item   string // "nl:box3"
	Person uuid.UUID
	Share  decimal.Decimal // 0..1
}

// VariantByKey returns the variant with key.
func VariantByKey(r Result, key string) (Variant, bool) {
	for _, v := range r.Variants() {
		if v.Key == key {
			return v, true
		}
	}
	return Variant{}, false
}
