package inventory

import (
	"context"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contents-insurance check is the household's country's law (contents.Check, ADR 0004 §5; the
// German Hausrat check is packs/de/regimes/inventory). Without one the inventory keeps the policy
// data and reports no finding, reads no suggestion and opens no to-do.

// The check's types (contents).
type (
	HausratSettings = contents.Settings
	Totals          = contents.Totals
	Finding         = contents.Finding
	Assessment      = contents.Assessment
)

// The check's finding codes and severities (contents).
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

// Defaults of a household that never saved its policy data: the columns' defaults of
// inventory_hausrat.
var (
	DefaultPerM2        = decimal.NewFromInt(650)
	DefaultValuablesCap = decimal.NewFromInt(20)
)

func defaultSettings() HausratSettings {
	return HausratSettings{PerM2: DefaultPerM2, ValuablesCapPct: DefaultValuablesCap}
}

func ptr(d decimal.Decimal) *decimal.Decimal { return &d }

// neutralCheck is the inventory without a contents-insurance law: no finding, nothing read, no
// to-do.
type neutralCheck struct{}

func (neutralCheck) Assess(HausratSettings, Totals) Assessment { return Assessment{} }
func (neutralCheck) ReadInsuredSum(string) *decimal.Decimal    { return nil }
func (neutralCheck) ReadLivingArea(string) *decimal.Decimal    { return nil }
func (neutralCheck) IsPolicy(...string) bool                   { return false }
func (neutralCheck) TaskText(HausratSettings, Totals, Assessment, string) (string, string) {
	return "", ""
}

// contentsLaw is the check of the caller's household; false: its country has none.
func (s *Service) contentsLaw(ctx context.Context, sc scope.Scope) (contents.Check, bool) {
	return regimes.Of(ctx, s.contents, sc)
}

// check is the household's check, the neutral one without.
func (s *Service) check(ctx context.Context, sc scope.Scope) contents.Check {
	return regimes.OrNeutral[contents.Check](ctx, s.contents, sc, neutralCheck{})
}

// IsContentsPolicy says whether a policy's name or insurer names a contents insurance under the
// caller's household's law (false without one): the policies the check reads.
func (s *Service) IsContentsPolicy(ctx context.Context, sc scope.Scope, texts ...string) bool {
	return s.check(ctx, sc).IsPolicy(texts...)
}

// IsHausrat says whether a policy's name or insurer names a Hausratversicherung.
//
// Deprecated: the German wording of the root's policy adapter (server/wire_inventory.go),
// until it asks Service.IsContentsPolicy, which reads the household's law.
func IsHausrat(texts ...string) bool {
	for _, t := range texts {
		if strings.Contains(strings.ToLower(t), "hausrat") {
			return true
		}
	}
	return false
}

// taskKey names the to-do of an assessment: the actionable codes and the amounts that matter, so a
// changed situation is a new to-do (the old one is closed). "" = nothing to do.
func taskKey(s HausratSettings, a Assessment) string {
	act := a.Actionable()
	if len(act) == 0 {
		return ""
	}
	codes := make([]string, len(act))
	for i, f := range act {
		codes[i] = f.Code
	}
	need := "0"
	if a.Suggested != nil {
		need = a.Suggested.StringFixed(0)
	}
	return fmt.Sprintf("inventory.hausrat:%s:%s:%s", strings.Join(codes, "+"), s.InsuredSum.StringFixed(0), need)
}
