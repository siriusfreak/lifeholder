package networth

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
)

// ScheduleRow is one instalment of a plan.
type ScheduleRow struct {
	N         int
	Due       time.Time
	Payment   decimal.Decimal
	Interest  decimal.Decimal
	Principal decimal.Decimal
	// Balance is what is still owed after this instalment.
	Balance decimal.Decimal
	// PaidOn is the matched payment's day (nil: not matched, or the plan has no match text).
	PaidOn *time.Time
}

// Plan is a liability's computed schedule.
type Plan struct {
	Installment decimal.Decimal
	// MonthlyRate is the rate the schedule runs on (given, or implied by the instalment).
	MonthlyRate float64
	// EffectiveRate is the effective yearly rate in percent ((1+r)^12 − 1).
	EffectiveRate decimal.Decimal
	Rows          []ScheduleRow
	DebtFreeOn    time.Time
	TotalInterest decimal.Decimal
}

var hundred = decimal.NewFromInt(100)

// annuity is the payment that pays p off in n monthly instalments at monthly rate r.
func annuity(p, r float64, n int) float64 {
	if r <= 0 {
		return p / float64(n)
	}
	return p * r / (1 - math.Pow(1+r, -float64(n)))
}

// impliedRate is the monthly rate at which n payments of a pay p off (0 when they do not exceed p).
func impliedRate(p, a float64, n int) float64 {
	if a*float64(n) <= p+0.005 {
		return 0
	}
	lo, hi := 0.0, 1.0
	for range 200 {
		mid := (lo + hi) / 2
		if annuity(p, mid, n) > a {
			hi = mid
		} else {
			lo = mid
		}
	}
	return (lo + hi) / 2
}

// BuildPlan computes the amortisation table of l to the cent: interest per month on the balance
// (rounded), the instalment, the last one taking what is left.
func BuildPlan(l Liability) Plan {
	n := max(l.Installments, 1)
	p, _ := l.Principal.Float64()
	var r float64
	var inst decimal.Decimal
	switch {
	case l.AnnualRate != nil:
		ar, _ := l.AnnualRate.Float64()
		r = ar / 100 / 12
		if l.InstallmentAmount != nil {
			inst = *l.InstallmentAmount
		} else {
			inst = decimal.NewFromFloat(annuity(p, r, n)).Round(2)
		}
	case l.InstallmentAmount != nil:
		inst = *l.InstallmentAmount
		a, _ := inst.Float64()
		r = impliedRate(p, a, n)
	default:
		inst = l.Principal.Div(decimal.NewFromInt(int64(n))).Round(2)
	}
	if r == 0 && l.InstallmentAmount == nil {
		inst = l.Principal.Div(decimal.NewFromInt(int64(n))).Round(2)
	}
	rd := decimal.NewFromFloat(r).Round(12)
	plan := Plan{Installment: inst, MonthlyRate: r}
	plan.EffectiveRate = decimal.NewFromFloat((math.Pow(1+r, 12) - 1) * 100).Round(2)
	bal := l.Principal
	first := day(l.FirstDue)
	for i := 1; i <= n && bal.IsPositive(); i++ {
		interest := bal.Mul(rd).Round(2)
		pay := inst
		if i == n || pay.GreaterThan(bal.Add(interest)) {
			pay = bal.Add(interest)
		}
		principal := pay.Sub(interest)
		bal = bal.Sub(principal)
		plan.TotalInterest = plan.TotalInterest.Add(interest)
		due := addMonths(first, i-1)
		plan.Rows = append(plan.Rows, ScheduleRow{N: i, Due: due, Payment: pay, Interest: interest, Principal: principal, Balance: bal})
		plan.DebtFreeOn = due
	}
	return plan
}

// openedOn is when the debt starts counting: the opening day, else a month before the first due.
func (l Liability) openedOn() time.Time {
	if l.OpenedOn != nil {
		return day(*l.OpenedOn)
	}
	return addMonths(day(l.FirstDue), -1)
}

// Payments is what of a liability's schedule counts as paid.
type Payments struct {
	// Dates are the matched payments, oldest first (each pays the next instalment).
	Dates []time.Time
	// Before is how many instalments fell due before the booking history begins: their payments
	// cannot be matched, so they count as paid on schedule (a loan older than the history).
	Before int
	// BySchedule: every instalment counts as paid on its due day — the plan names no payments, or a
	// household plan none of whose payments is on a household account (it is paid from a private
	// account, which the other member must not see, so neither view counts those payments).
	BySchedule bool
}

// paidBy is how many instalments count as paid at the end of d: the instalments due before the
// history plus the matched payments up to d, or by the schedule.
func (p Plan) paidBy(d time.Time, pay Payments) int {
	k := 0
	for i, r := range p.Rows {
		if (pay.BySchedule || i < pay.Before) && !r.Due.After(d) {
			k++
		}
	}
	if !pay.BySchedule {
		for _, t := range pay.Dates {
			if !day(t).After(d) {
				k++
			}
		}
	}
	return min(k, len(p.Rows))
}

// BalanceOn is what is owed at the end of d (positive), and whether the debt exists then.
func (l Liability) BalanceOn(p Plan, pay Payments, d time.Time) (decimal.Decimal, bool) {
	d = day(d)
	if d.Before(l.openedOn()) || (l.ClosedOn != nil && !d.Before(day(*l.ClosedOn))) {
		return decimal.Zero, false
	}
	k := p.paidBy(d, pay)
	if k == 0 {
		return l.Principal, true
	}
	return p.Rows[k-1].Balance, true
}

// paymentTolerance: a payment matches the instalment within 1 % (at least a cent).
func paymentFits(amount, want decimal.Decimal) bool {
	tol := decimal.Max(want.Mul(decimal.RequireFromString("0.01")), decimal.RequireFromString("0.01"))
	return amount.Sub(want).Abs().LessThanOrEqual(tol)
}

// bookingText is everything a booking says about whom it paid, lower-cased.
func bookingText(b finport.Booking) string {
	return strings.ToLower(strings.Join([]string{b.Name, b.Purpose, b.CreditorID, b.MandateRef, b.MerchantName, b.MerchantKey}, " "))
}

// MatchPayments finds each liability's payments among the bookings: debits naming its match text
// with the instalment's amount (or the last one's), from 20 days before the first due day and from
// the history start (since) on, at most one per instalment; instalments due before since count as
// paid. A booking pays one liability only; duplicates (§9.15) never count.
//
// Household liabilities are matched first and only against bookings on household accounts, so both
// members compute the same payments (and the same household totals) and no private booking of one
// member shapes what the other sees; a household plan with no payment on a household account is
// counted by its schedule. Private liabilities then match the remaining bookings, oldest first.
func MatchPayments(ls []Liability, plans map[uuid.UUID]Plan, bookings []finport.Booking, since time.Time) map[uuid.UUID]Payments {
	order := slices.Clone(ls)
	slices.SortFunc(order, func(a, b Liability) int {
		if a.Shared != b.Shared {
			if a.Shared {
				return -1
			}
			return 1
		}
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	sorted := slices.Clone(bookings)
	slices.SortFunc(sorted, func(a, b finport.Booking) int {
		if c := a.BookingDate.Compare(b.BookingDate); c != 0 {
			return c
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	since = day(since)
	used := map[uuid.UUID]bool{}
	out := map[uuid.UUID]Payments{}
	for _, l := range order {
		needle := strings.ToLower(strings.TrimSpace(l.MatchText))
		plan, ok := plans[l.ID]
		if needle == "" || !ok || len(plan.Rows) == 0 {
			out[l.ID] = Payments{BySchedule: true}
			continue
		}
		var pay Payments
		if !since.IsZero() {
			for _, r := range plan.Rows {
				if r.Due.Before(since) {
					pay.Before++
				}
			}
		}
		last := plan.Rows[len(plan.Rows)-1].Payment
		from := day(l.FirstDue).AddDate(0, 0, -20)
		if since.After(from) {
			from = since
		}
		for _, b := range sorted {
			if pay.Before+len(pay.Dates) >= len(plan.Rows) {
				break
			}
			if used[b.ID] || !b.Amount.IsNegative() || b.CategoryKey == duplicateCategory || day(b.BookingDate).Before(from) ||
				!fxport.IsEUR(b.Currency) || (l.Shared && !b.Shared) {
				continue
			}
			amt := b.Amount.Neg()
			if !paymentFits(amt, plan.Installment) && !paymentFits(amt, last) {
				continue
			}
			if !strings.Contains(bookingText(b), needle) {
				continue
			}
			used[b.ID] = true
			pay.Dates = append(pay.Dates, day(b.BookingDate))
		}
		// A household plan none of whose payments shows on a household account: counted by schedule
		// (its instalments due before the history count either way).
		if l.Shared && len(pay.Dates) == 0 && pay.Before < len(plan.Rows) {
			pay = Payments{BySchedule: true}
		}
		out[l.ID] = pay
	}
	return out
}

// duplicateCategory is finance's category of a confirmed duplicate booking (§9.15).
const duplicateCategory = "transfers.duplicate"

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

func monthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func monthEnd(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC)
}

// addMonths moves d by n months keeping its day where the month has it (31 Jan + 1 = 28/29 Feb).
func addMonths(d time.Time, n int) time.Time {
	first := time.Date(d.Year(), d.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := monthEnd(first).Day()
	return time.Date(first.Year(), first.Month(), min(d.Day(), last), 0, 0, 0, 0, time.UTC)
}

// MonthDays are the snapshot days: the last day of every month from start's month on, and today
// for the running month.
func MonthDays(start, today time.Time) []time.Time {
	start, today = day(start), day(today)
	var out []time.Time
	for m := monthStart(start); !m.After(today); m = m.AddDate(0, 1, 0) {
		d := monthEnd(m)
		if d.After(today) {
			d = today
		}
		out = append(out, d)
	}
	return out
}
