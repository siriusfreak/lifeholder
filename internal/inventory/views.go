package inventory

import "github.com/shopspring/decimal"

// suggestionValue is a suggestion's value as both APIs write it: the living area in m² with one
// decimal, the insured sum in euros with two.
func suggestionValue(g Suggestion) string {
	if g.Field == "living_area_m2" {
		return g.Value.StringFixed(1)
	}
	return money(g.Value)
}

// livingArea is the living area as both APIs write it (m², one decimal).
func livingArea(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(1)
	return &s
}

// ratio is the Unterversicherung ratio as both APIs write it (four decimals).
func ratio(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(4)
	return &s
}
