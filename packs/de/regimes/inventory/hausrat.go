// Package inventory is the German contents-insurance check (ADR 0004 §5, contents.Check): the
// Hausratversicherung's Versicherungssumme against the items' Neuwert (Unterversicherung, §75 VVG),
// the usual Unterversicherungsverzicht threshold (living area × a sum per m²) and the Wertsachen
// cap, the reading of the sum and the Wohnfläche from German policies and rent contracts, and the
// to-do's text. The code moved here unchanged from internal/inventory (K9).
package inventory

import (
	"regexp"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
)

// Check is the German contents-insurance check.
type Check struct{}

var _ contents.Check = Check{}

// The types of the check (contents).
type (
	HausratSettings = contents.Settings
	Totals          = contents.Totals
	Finding         = contents.Finding
	Assessment      = contents.Assessment
)

// The finding codes and severities (contents).
const (
	FindNoSum            = contents.FindNoSum
	FindNoArea           = contents.FindNoArea
	FindBelowItems       = contents.FindBelowItems
	FindBelowItemsWaived = contents.FindBelowItemsWaived
	FindBelowRule        = contents.FindBelowRule
	FindVerzichtVoid     = contents.FindVerzichtVoid
	FindAskVerzicht      = contents.FindAskVerzicht
	FindValuablesCap     = contents.FindValuablesCap
	FindOK               = contents.FindOK

	SevInfo     = contents.SevInfo
	SevWarning  = contents.SevWarning
	SevCritical = contents.SevCritical
	SevOK       = contents.SevOK
)

// The Hausrat sum check (pure): the settings and the totals in, the findings out.

// Defaults of a household that never saved its policy data (the columns' defaults of
// inventory_hausrat): the usual Unterversicherungsverzicht threshold and Wertsachen cap.
var (
	DefaultPerM2        = decimal.NewFromInt(650)
	DefaultValuablesCap = decimal.NewFromInt(20)
)

var thousand = decimal.NewFromInt(1000)

func ptr(d decimal.Decimal) *decimal.Decimal { return &d }

// Assess runs the check.
func (Check) Assess(s HausratSettings, t Totals) Assessment {
	var a Assessment
	total, val := t.Total(), t.Valuables()
	perM2 := s.PerM2
	if perM2.IsZero() {
		perM2 = DefaultPerM2
	}
	capPct := s.ValuablesCapPct
	if capPct.IsZero() {
		capPct = DefaultValuablesCap
	}
	if s.LivingArea != nil && s.LivingArea.IsPositive() {
		a.Recommended = ptr(s.LivingArea.Mul(perM2).Round(2))
	}
	need := total
	if a.Recommended != nil && a.Recommended.GreaterThan(need) {
		need = *a.Recommended
	}
	if need.IsPositive() {
		a.Suggested = ptr(need.Div(thousand).Ceil().Mul(thousand))
	}
	if s.InsuredSum == nil || !s.InsuredSum.IsPositive() {
		a.Findings = append(a.Findings, Finding{Code: FindNoSum, Severity: SevInfo, Amount: a.Suggested})
		if a.Recommended == nil {
			a.Findings = append(a.Findings, Finding{Code: FindNoArea, Severity: SevInfo})
		}
		return a
	}
	ins := *s.InsuredSum
	// The waiver holds when the policy has it and the sum reaches area × per m².
	waived := s.Verzicht && a.Recommended != nil && !ins.LessThan(*a.Recommended)
	switch {
	case !total.GreaterThan(ins):
	case waived:
		a.Findings = append(a.Findings, Finding{Code: FindBelowItemsWaived, Severity: SevWarning, Amount: ptr(total), Limit: ptr(ins)})
	default:
		a.Ratio = ptr(ins.Div(total).RoundFloor(4))
		a.Findings = append(a.Findings, Finding{Code: FindBelowItems, Severity: SevCritical, Amount: ptr(total), Limit: ptr(ins)})
	}
	switch {
	case a.Recommended == nil:
	case ins.LessThan(*a.Recommended) && s.Verzicht:
		a.Findings = append(a.Findings, Finding{Code: FindVerzichtVoid, Severity: SevWarning, Amount: a.Recommended, Limit: ptr(ins)})
	case ins.LessThan(*a.Recommended):
		a.Findings = append(a.Findings, Finding{Code: FindBelowRule, Severity: SevWarning, Amount: a.Recommended, Limit: ptr(ins)})
	}
	if capAmt := ins.Mul(capPct).Div(decimal.NewFromInt(100)).Round(2); val.GreaterThan(capAmt) {
		a.Findings = append(a.Findings, Finding{Code: FindValuablesCap, Severity: SevWarning, Amount: ptr(val), Limit: ptr(capAmt)})
	}
	serious := len(a.Findings) > 0
	if a.Recommended == nil {
		a.Findings = append(a.Findings, Finding{Code: FindNoArea, Severity: SevInfo})
	} else if !s.Verzicht && !ins.LessThan(*a.Recommended) {
		a.Findings = append(a.Findings, Finding{Code: FindAskVerzicht, Severity: SevInfo, Amount: a.Recommended})
	}
	if !serious {
		a.Findings = append([]Finding{{Code: FindOK, Severity: SevOK}}, a.Findings...)
	}
	return a
}

// ---- reading the policy and the rent contract ----

var (
	sumRe = regexp.MustCompile(`(?is)versicherungssumme[^0-9]{0,80}?([0-9]{1,3}(?:[. \x{00a0}][0-9]{3})+|[0-9]{4,7})(?:,([0-9]{2}))?\s*(?:€|eur)?`)
	// The area: «Wohnfläche: 78,5 m²», «Wohnfläche ca. 80 qm».
	areaRe = regexp.MustCompile(`(?is)wohnfl(?:ä|ae|a)che[^0-9]{0,60}?([0-9]{1,4}(?:[,.][0-9]{1,2})?)\s*(?:m²|m2|qm|quadratmeter|m\^2)`)
)

var (
	minSum  = decimal.NewFromInt(3000)
	maxSum  = decimal.NewFromInt(5_000_000)
	minArea = decimal.NewFromInt(10)
	maxArea = decimal.NewFromInt(1000)
)

// ReadInsuredSum reads the Versicherungssumme from a policy's text (nil when none is plausible).
func (Check) ReadInsuredSum(text string) *decimal.Decimal {
	for _, m := range sumRe.FindAllStringSubmatch(text, 5) {
		whole := strings.NewReplacer(".", "", " ", "", "\u00a0", "").Replace(m[1])
		v, err := decimal.NewFromString(whole)
		if err != nil {
			continue
		}
		if m[2] != "" {
			c, _ := decimal.NewFromString("0." + m[2])
			v = v.Add(c)
		}
		if !v.LessThan(minSum) && !v.GreaterThan(maxSum) {
			return &v
		}
	}
	return nil
}

// ReadLivingArea reads the Wohnfläche in m² from a contract's or a policy's text.
func (Check) ReadLivingArea(text string) *decimal.Decimal {
	for _, m := range areaRe.FindAllStringSubmatch(text, 5) {
		v, err := decimal.NewFromString(strings.Replace(m[1], ",", ".", 1))
		if err != nil {
			continue
		}
		if !v.LessThan(minArea) && !v.GreaterThan(maxArea) {
			v = v.Round(1)
			return &v
		}
	}
	return nil
}

// IsPolicy says whether a policy's name or insurer names a Hausratversicherung.
func (Check) IsPolicy(texts ...string) bool {
	for _, t := range texts {
		if strings.Contains(strings.ToLower(t), "hausrat") {
			return true
		}
	}
	return false
}
