// Package contents is the contents-insurance regime of the inventory register (ADR 0004 §5,
// inventory.ContentsCheck): the check of the insured sum against what the household's items are
// worth, the reading of a policy's sum and a flat's living area from documents, which policies are
// contents insurances, and the household to-do's text. The German check (Hausratversicherung, §75
// VVG, the Unterversicherungsverzicht) is packs/de/regimes/inventory. Without a check the inventory
// still lists, values and attaches items and keeps the policy data; it reports no finding, reads no
// suggestion and opens no to-do.
package contents

import (
	"slices"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Check is the contents-insurance law of a country.
type Check interface {
	// Assess compares the policy data with the items' totals.
	Assess(s Settings, t Totals) Assessment
	// ReadInsuredSum reads the insured sum from a policy's text; nil when none is plausible.
	ReadInsuredSum(text string) *decimal.Decimal
	// ReadLivingArea reads the living area in m² from a policy's or a rent contract's text.
	ReadLivingArea(text string) *decimal.Decimal
	// IsPolicy says whether a policy's name or insurer names a contents insurance.
	IsPolicy(texts ...string) bool
	// TaskText is the household to-do's title and notes for an assessment with actionable
	// findings, in the owner's locale (the country's insurance terms stay in its language).
	TaskText(s Settings, t Totals, a Assessment, locale string) (title, notes string)
}

// Settings is the household's policy data (inventory_hausrat).
type Settings struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	Configured      bool // a row exists
	InsuredSum      *decimal.Decimal
	SumDocumentID   *uuid.UUID
	LivingArea      *decimal.Decimal
	AreaDocumentID  *uuid.UUID
	PerM2           decimal.Decimal
	Verzicht        bool
	ValuablesCapPct decimal.Decimal
	ContractID      *uuid.UUID
	InsuranceID     *uuid.UUID
	TaskKey         string
}

// Totals are the sums the check compares.
type Totals struct {
	// Household items (not gone), whoever owns them.
	ItemsCount         int
	HouseholdTotal     decimal.Decimal
	HouseholdValuables decimal.Decimal
	// Private items of the members who opted in, as amounts only.
	SharedPrivateTotal     decimal.Decimal
	SharedPrivateValuables decimal.Decimal
	SharedPrivateMembers   int
	// The caller's own private items (shown to the caller only).
	OwnPrivateTotal decimal.Decimal
	OwnPrivateCount int
	OwnSharePrivate bool
}

// Total is what the household check counts.
func (t Totals) Total() decimal.Decimal { return t.HouseholdTotal.Add(t.SharedPrivateTotal) }

// Valuables is the valuables part of Total.
func (t Totals) Valuables() decimal.Decimal {
	return t.HouseholdValuables.Add(t.SharedPrivateValuables)
}

// Finding codes and severities (the web explains each code; a second country's check adds its
// own).
const (
	FindNoSum      = "no_sum"
	FindNoArea     = "no_area"
	FindBelowItems = "below_items"
	// FindBelowItemsWaived: below the items' replacement value, but a valid waiver of the
	// under-insurance rule keeps partial claims paid in full; only a total loss above the sum goes
	// unpaid.
	FindBelowItemsWaived = "below_items_waived"
	FindBelowRule        = "below_rule"
	FindVerzichtVoid     = "verzicht_void"
	FindAskVerzicht      = "ask_verzicht"
	FindValuablesCap     = "valuables_cap"
	FindOK               = "ok"

	SevInfo     = "info"
	SevWarning  = "warning"
	SevCritical = "critical"
	SevOK       = "ok"
)

// Finding is one result of the check.
type Finding struct {
	Code     string
	Severity string
	Amount   *decimal.Decimal
	Limit    *decimal.Decimal
}

// Assessment is the check's result.
type Assessment struct {
	// Recommended is living area × per m² (the waiver's threshold); nil without area.
	Recommended *decimal.Decimal
	// Suggested is the larger of the items' total and Recommended, rounded up to 1 000.
	Suggested *decimal.Decimal
	// Ratio is insured / total when the sum is below the items' total (the insurer pays that share
	// of any claim).
	Ratio    *decimal.Decimal
	Findings []Finding
}

// TaskCodes are the findings that open the household to-do.
var TaskCodes = []string{FindBelowItems, FindBelowItemsWaived, FindBelowRule, FindVerzichtVoid, FindValuablesCap}

// Actionable lists the findings that open the to-do, most severe first.
func (a Assessment) Actionable() []Finding {
	var out []Finding
	for _, f := range a.Findings {
		if slices.Contains(TaskCodes, f.Code) {
			out = append(out, f)
		}
	}
	return out
}
