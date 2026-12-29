package tax

import (
	"context"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deadlines and the region (ADR 0005 §3 R-3): the dates of German tax law are moved off weekends
// and holidays by the deadline law of the household's region, which the module asks its
// region.Resolver for (Deps.Regions). Without one, the installation default is used: the DE-BE
// calendar while Germany is the only country, so every date is what the deleted tasks/port/frist
// computed (ADR 0005 §3 R-5).

// appealEinspruch is the German region rules' appeal kind against a tax notice (§347 AO), the
// Einspruch (region/de.Einspruch; modules ask a resolver and do not import region/de).
const appealEinspruch region.AppealKind = "de:einspruch"

// WithRegions sets the resolver of the households' calendars and deadline rules (nil = the
// installation default).
func (s *Service) WithRegions(r region.Resolver) *Service {
	s.regions = r
	return s
}

// DeadlineRules is the deadline law of the caller's household (the resolver's, or the
// installation default's when none is wired).
func (s *Service) DeadlineRules(ctx context.Context, sc scope.Scope) region.DeadlineRules {
	_, rules := region.Resolve(ctx, s.regions, sc)
	return rulesOr(rules)
}

// rulesOr is rules, or the installation default's when nil (a snapshot built without them: tests,
// the case runner).
func rulesOr(rules region.DeadlineRules) region.DeadlineRules {
	if rules == nil {
		return region.Default().Rules
	}
	return rules
}

// rollTax is a statutory date of tax law, moved off weekends and holidays (§108 Abs. 3 AO).
func rollTax(rules region.DeadlineRules, d time.Time) time.Time {
	return rules.Roll(d, d, region.Term{Kind: region.Tax})
}

// afterMonths is the end of a term of n months of kind from start (§108 Abs. 1 AO, §188 Abs. 2, 3
// BGB), moved off weekends and holidays (§108 Abs. 3 AO).
func afterMonths(rules region.DeadlineRules, start time.Time, n int, kind region.TermKind) time.Time {
	return rules.Roll(start, rules.AddMonths(start, n), region.Term{Kind: kind, Length: region.Duration{Months: n}})
}

// deadlineRules are the snapshot's deadline rules (the household's, read with it).
func (s Snapshot) deadlineRules() region.DeadlineRules { return rulesOr(s.DeadlineRules) }
