package utilities

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The statutory periods of a supply are the household's country's law (utilitylaw.Law, ADR 0004 §5;
// the German EnWG table is packs/de/regimes/utilities). legal wraps it for the steps: without a
// law (the zero legal) the register plans switches and keeps contracts, and sets no statutory
// deadline.

// LegalParam is one dated parameter with its source.
type LegalParam = utilitylaw.Param

// legal is the household's energy-supply law; the zero value is none.
type legal struct{ law utilitylaw.Law }

// legalOf wraps law (nil: none).
func legalOf(law utilitylaw.Law) legal { return legal{law: law} }

// ok says whether the household has an energy-supply law.
func (l legal) ok() bool { return l.law != nil }

// Legal returns the parameter in force on day (the zero value when there is none).
func (l legal) Legal(name string, day time.Time) LegalParam {
	p, _ := utilitylaw.ParamOn(l.law, name, day)
	return p
}

// legalAdd returns a parameter in force on day as a date offset.
func (l legal) legalAdd(name string, from, day time.Time) time.Time {
	p := l.Legal(name, day)
	switch p.Unit {
	case "day":
		return from.AddDate(0, 0, p.Value)
	case "week":
		return from.AddDate(0, 0, 7*p.Value)
	case "month":
		return addMonths(from, p.Value)
	case "year":
		return from.AddDate(p.Value, 0, 0)
	}
	return from
}

// supplyTypes are the supply types a contract may be written with: normal and the law's own.
func (l legal) supplyTypes() []string {
	out := []string{SupplyNormal}
	if l.law != nil {
		out = append(out, l.law.SupplyTypes()...)
	}
	return out
}

// reMeterPoint is a meter-point id without a law: letters and digits (the column's shape).
var reMeterPoint = regexp.MustCompile(`^[0-9a-z]{1,40}$`)

// meterPointID normalises a meter-point id by the law, else to the column's shape.
func (l legal) meterPointID(raw string) (string, bool) {
	if l.law != nil {
		return l.law.MeterPointID(raw)
	}
	id := strings.ToLower(strings.Join(strings.Fields(raw), ""))
	return id, reMeterPoint.MatchString(id)
}

// isSupply says whether t is one of the law's supply types.
func (l legal) isSupply(t string) bool {
	return l.law != nil && slices.Contains(l.law.SupplyTypes(), t)
}

// legal is the energy-supply law of the caller's household (Deps.Law).
func (s *Service) legal(ctx context.Context, sc scope.Scope) legal {
	law, _ := regimes.Of(ctx, s.law, sc)
	return legalOf(law)
}

// addMonths adds n months by §188 Abs. 3 BGB: the same day number, the month's last day when the month has
// no such day.
func addMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return time.Date(first.Year(), first.Month(), min(t.Day(), last), 0, 0, 0, 0, time.UTC)
}

// FinalBillDue is the last day of the final bill after a supply that ended on supplyTo (inclusive).
func (l legal) FinalBillDue(supplyTo time.Time) time.Time {
	return l.legalAdd(utilitylaw.FinalBillWeeks, dayOf(supplyTo), supplyTo)
}

// RefundDue is the day a refund from a final bill dated billOn must have arrived.
func (l legal) RefundDue(billOn time.Time) time.Time {
	return l.legalAdd(utilitylaw.RefundDays, dayOf(billOn), billOn)
}

// SubstituteEnd is the last possible day of a substitute supply that began on from.
func (l legal) SubstituteEnd(from time.Time) time.Time {
	return l.legalAdd(utilitylaw.SubstituteMaxMonths, dayOf(from), from).AddDate(0, 0, -1)
}

// PriceNoticeLatest is the latest day a price change effective on effective must have been notified.
func (l legal) PriceNoticeLatest(effective time.Time, basic bool) time.Time {
	e := dayOf(effective)
	if basic {
		p := l.Legal(utilitylaw.PriceNoticeBasicWeeks, e)
		return e.AddDate(0, 0, -7*p.Value)
	}
	return addMonths(e, -l.Legal(utilitylaw.PriceNoticeSpecialMonths, e).Value)
}

// SepaRefundEnd is the last day a direct debit booked on day can be reclaimed from the bank.
func (l legal) SepaRefundEnd(day time.Time) time.Time {
	return l.legalAdd(utilitylaw.SepaRefundWeeks, dayOf(day), day)
}

// ClaimDeadline is the end of the limitation period of a claim that arose on day (31.12. three years on).
func (l legal) ClaimDeadline(day time.Time) time.Time {
	p := l.Legal(utilitylaw.ClaimYears, day)
	return time.Date(day.Year()+p.Value, 12, 31, 0, 0, 0, 0, time.UTC)
}

// BasicNoticeDays is the notice of the basic supply.
func (l legal) BasicNoticeDays(day time.Time) int {
	return l.Legal(utilitylaw.BasicNoticeDays, day).Value
}

// noticeBefore is the last day a notice of value×unit reaches the supplier for an end on end (month_end: to
// the end of a month).
func noticeBefore(end time.Time, value int, unit string) time.Time {
	end = dayOf(end)
	switch unit {
	case "day":
		return end.AddDate(0, 0, -value)
	case "week":
		return end.AddDate(0, 0, -7*value)
	case "month":
		return addMonths(end, -value)
	}
	return end
}
