package receivables

import (
	"context"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Legal periods (consumer view). A deadline that ends on a weekend or holiday moves to the next
// working day (§193 BGB), by the deadline rules of the household's region (ADR 0005). When a
// Kaution is due back is the household's rent law's (rentlaw.Law.DepositDue, ADR 0004 §5; the
// German review period of §548 BGB is packs/de/regimes/rent): without one a deposit has no
// expected day.
const (
	// railClaimMonths: Fahrgastrechte must be claimed within three months after the ticket's
	// validity ended (Regulation (EU) 2021/782, applied since 7 June 2023; DB: «bis zu drei Monate
	// nach Ablauf der Gültigkeit der Fahrkarte» — before that it was a year). The trip day stands in
	// for the end of validity, so the deadline shown is never later than the real one.
	railClaimMonths = 3
	// limitationYears: the regular Verjährung (§195 BGB), from the end of the year the claim arose
	// (§199 Abs. 1 BGB): EU 261 compensation, the Kaution repayment, loans, reimbursements.
	limitationYears = 3
)

var (
	limitationTerm = region.Term{Kind: region.Statutory, Length: region.Duration{Years: limitationYears}}
	railClaimTerm  = region.Term{Kind: region.Statutory, Length: region.Duration{Months: railClaimMonths}}
)

// legal is what the caller's household's deadlines are computed by: its region's deadline rules and
// its rent law (nil: none).
type legal struct {
	region.DeadlineRules
	rent rentlaw.Law
}

// rules are the deadline rules of the caller's household (Deps.Regions; nil: the installation
// default) with its rent law (Deps.RentLaw).
func (s *Service) rules(ctx context.Context, sc scope.Scope) legal {
	_, rules := region.Resolve(ctx, s.regions, sc)
	law, _ := regimes.Of(ctx, s.rent, sc)
	return legal{DeadlineRules: rules, rent: law}
}

// termEnd is the last day of a term t that starts on start: its nominal end, rolled by rules.
func termEnd(rules region.DeadlineRules, start time.Time, t region.Term) time.Time {
	return rules.Roll(start, region.AddDuration(start, t.Length, rules.AddMonths), t)
}

// limitation is the end of the regular three-year period for a claim that arose on day: from the
// end of that year.
func limitation(rules region.DeadlineRules, arose time.Time) time.Time {
	return termEnd(rules, time.Date(arose.Year(), 12, 31, 0, 0, 0, 0, time.UTC), limitationTerm)
}

// depositExpected is when a Kaution should be back after the move-out, by the rent law; false
// without one.
func depositExpected(rules legal, moveOut time.Time) (time.Time, bool) {
	if rules.rent == nil {
		return time.Time{}, false
	}
	return rules.rent.DepositDue(rules.DeadlineRules, moveOut), true
}

// claimDeadline is the default last day to claim a receivable of kind by rules: the trip day for
// rail and flight compensation, the move-out for a Kaution (the repayment claim arises when the
// review time is over; none without a rent law), the expected day otherwise; nil when nothing is
// known.
func claimDeadline(rules legal, kind string, originOn, eventOn, expectedBy *time.Time) *time.Time {
	var d time.Time
	switch kind {
	case port.KindRailComp:
		if originOn == nil {
			return nil
		}
		d = termEnd(rules, *originOn, railClaimTerm)
	case port.KindFlightComp:
		if originOn == nil {
			return nil
		}
		d = limitation(rules, *originOn)
	case port.KindDeposit:
		if eventOn == nil {
			return nil
		}
		back, ok := depositExpected(rules, *eventOn)
		if !ok {
			return nil
		}
		d = limitation(rules, back)
	default:
		if expectedBy == nil {
			return nil
		}
		d = limitation(rules, *expectedBy)
	}
	return &d
}
