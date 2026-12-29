package tax

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Bank side of the Bescheid check (roadmap #12, T29): the refund an assessment promises is matched
// to the Finanzamt's credit, a back-payment to the debit by its due day (§36 Abs. 4 EStG: one
// month after Bekanntgabe), and every quarterly prepayment (§37 Abs. 1 EStG: 10.3., 10.6., 10.9.,
// 10.12., moved off weekends and holidays, §108 Abs. 3 AO) to a debit around its day. Only the
// bookings the owner sees are read (their own and the shared accounts).

// Matching windows (practice, not law: a refund usually arrives within days of the Bekanntgabe;
// SEPA debits and transfers book a few days around the due day).
const (
	refundWindowDays   = 60 // a refund credit is looked for from the notice date on
	refundMissingAfter = 30 // days after the Bekanntgabe without a credit → missing
	paymentEarlyDays   = 10 // a payment booked up to 10 days before its due day counts
	paymentLateDays    = 20 // … and up to 20 days after (a late payment is still the payment)
	bankLagDays        = 5  // a booking may show up a few days after the day it is booked for
)

var (
	reFinanzamtName = regexp.MustCompile(`(?i)(finanzamt|finanzkasse|landeshauptkasse|steuerverwaltung|\bfa\s+[a-zäöü]|kasse\s+[a-zäöü-]*steuer|\blhk\b)`)
	reTaxPurpose    = regexp.MustCompile(`(?i)(st\.?-?\s?nr|steuernummer|einkommensteuer|\bekst\b|\best\b|\best[ -]?(vz|vorausz)|vorauszahlung|steuererstattung|erstattung\s+est)`)
	reDigits        = regexp.MustCompile(`[^0-9]`)
)

// isFinanzamtBooking reads a booking as one with the Finanzamt: the counterparty names a
// Finanzamt / Finanzkasse, or the purpose carries the notice's Steuernummer (digits only), or a
// tax purpose next to a public-sector payee.
func isFinanzamtBooking(b finport.Booking, steuernummer string) bool {
	if b.IsTransfer || (b.Currency != "" && b.Currency != "EUR") {
		return false
	}
	text := b.Name + " " + b.MerchantName + " " + b.Purpose
	if digits := reDigits.ReplaceAllString(steuernummer, ""); len(digits) >= 8 &&
		strings.Contains(reDigits.ReplaceAllString(b.Purpose, ""), digits) {
		return true
	}
	if reFinanzamtName.MatchString(b.Name) || reFinanzamtName.MatchString(b.MerchantName) {
		return true
	}
	return reFinanzamtName.MatchString(b.Purpose) && reTaxPurpose.MatchString(text)
}

// ExpectedPayments lists what a notice expects on its own: the settlement of an assessment (refund
// from the notice date, back-payment due one month after Bekanntgabe) and its prepayments
// (PrepaymentPlan: quarters already due at the Bekanntgabe as one Erhöhungsbetrag).
// The dates are moved off the weekends and holidays of the household's deadline rules (nil = the
// installation default).
func ExpectedPayments(n TaxNotice, rules region.DeadlineRules) []NoticePayment {
	rules = rulesOr(rules)
	var out []NoticePayment
	if n.Kind == NoticeAssessment && n.Refund != nil && !n.Refund.IsZero() && n.IssuedOn != nil && n.Bekanntgabe != nil {
		p := NoticePayment{Kind: PaySettlement, Expected: *n.Refund, Due: *n.IssuedOn}
		if n.Refund.IsNegative() {
			p.Due = afterMonths(rules, *n.Bekanntgabe, 1, region.Tax)
		}
		out = append(out, p)
	}
	return append(out, PrepaymentPlan([]TaxNotice{n}, rules)[n.DocumentID]...)
}

// latestPrepayments keeps, per due day, the prepayment of the newest notice (a later notice
// replaces the amounts of an earlier one): notices sorted by issue date, ties by update.
func latestPrepayments(notices []TaxNotice) map[uuid.UUID]map[time.Time]bool {
	sorted := slices.Clone(notices)
	slices.SortStableFunc(sorted, func(a, b TaxNotice) int {
		ai, bi := time.Time{}, time.Time{}
		if a.IssuedOn != nil {
			ai = *a.IssuedOn
		}
		if b.IssuedOn != nil {
			bi = *b.IssuedOn
		}
		if c := ai.Compare(bi); c != 0 {
			return c
		}
		return a.UpdatedAt.Compare(b.UpdatedAt)
	})
	owner := map[time.Time]uuid.UUID{}
	for _, n := range sorted {
		for _, p := range n.Prepayments {
			owner[p.Due] = n.DocumentID
		}
	}
	out := map[uuid.UUID]map[time.Time]bool{}
	for due, doc := range owner {
		if out[doc] == nil {
			out[doc] = map[time.Time]bool{}
		}
		out[doc][due] = true
	}
	return out
}

// MatchPayments sets each expected payment's verdict against the bookings: matched (the amount
// exactly, ±1 cent), differs (a Finanzamt booking in the window with another amount: an
// Aufrechnung with other taxes, §226 AO, or a partial payment), missing (nothing while the window
// is over and the bank data reaches past it) or pending. used keeps one booking per payment.
func MatchPayments(n TaxNotice, expected []NoticePayment, bookings []finport.Booking, today time.Time, used map[uuid.UUID]bool) []NoticePayment {
	var latest time.Time
	for _, b := range bookings {
		if b.BookingDate.After(latest) {
			latest = b.BookingDate
		}
	}
	day := func(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }
	cent := dec("0.01")
	out := make([]NoticePayment, 0, len(expected))
	for _, p := range expected {
		from, to := p.Due.Add(-day(paymentEarlyDays)), p.Due.Add(day(paymentLateDays))
		missingAfter := p.Due.Add(day(paymentLateDays + bankLagDays))
		if p.Expected.IsPositive() { // a refund
			from, to = p.Due, p.Due.Add(day(refundWindowDays))
			missingAfter = p.Due.Add(day(refundMissingAfter))
			if n.Bekanntgabe != nil {
				missingAfter = n.Bekanntgabe.Add(day(refundMissingAfter))
			}
		}
		var exact, other *finport.Booking
		for i := range bookings {
			b := &bookings[i]
			if used[b.ID] || b.BookingDate.Before(from) || b.BookingDate.After(to) ||
				b.Amount.IsPositive() != p.Expected.IsPositive() || !isFinanzamtBooking(*b, n.Steuernummer) {
				continue
			}
			if b.Amount.Sub(p.Expected).Abs().LessThanOrEqual(cent) {
				if exact == nil || closer(b.BookingDate, exact.BookingDate, p.Due) {
					exact = b
				}
			} else if other == nil || closer(b.BookingDate, other.BookingDate, p.Due) {
				other = b
			}
		}
		p.Status = PayPending
		switch {
		case exact != nil:
			p.Status = PayMatched
			setPaid(&p, *exact)
			used[exact.ID] = true
		case other != nil && !today.Before(p.Due):
			p.Status = PayDiffers
			setPaid(&p, *other)
			used[other.ID] = true
		case today.After(missingAfter) && !latest.Before(missingAfter.Add(-day(bankLagDays))):
			p.Status = PayMissing
		}
		out = append(out, p)
	}
	return out
}

func closer(a, b, due time.Time) bool {
	return a.Sub(due).Abs() < b.Sub(due).Abs()
}

func setPaid(p *NoticePayment, b finport.Booking) {
	id, amt, on := b.ID, b.Amount, b.BookingDate
	p.TransactionID, p.Paid, p.PaidOn = &id, &amt, &on
}

// Saeumniszuschlag estimates §240 AO for a payment overdue on today: 1 % of the amount rounded
// down to 50 € per started month after the due day (nothing within the three-day Schonfrist).
func Saeumniszuschlag(bp BescheidParams, amount decimal.Decimal, due, today time.Time) decimal.Decimal {
	late := today.Sub(due)
	if late <= time.Duration(bp.SchonfristDays.Value.IntPart())*24*time.Hour {
		return decimal.Zero
	}
	months := 0
	for d := due; d.Before(today); d = region.AddMonthsClamped(due, months) {
		months++
	}
	base := amount.Abs().Div(decimal.NewFromInt(50)).Floor().Mul(decimal.NewFromInt(50))
	return base.Mul(bp.SaeumnisRate.Value).Mul(decimal.NewFromInt(int64(months))).Round(2)
}
