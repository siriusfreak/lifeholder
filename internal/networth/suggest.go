package networth

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
)

// Suggestion is a running instalment plan read from the bookings (Klarna Ratenkauf, a
// Finanzierung, a Ratenkredit) that no liability covers yet: the person confirms it as a liability.
type Suggestion struct {
	Creditor    string
	MatchText   string
	Installment decimal.Decimal
	FirstPaid   time.Time
	LastPaid    time.Time
	Paid        int
	AccountID   uuid.UUID
	Shared      bool
	// CoveredBy is an own BNPL account of that creditor (Klarna) that already carries the debt.
	CoveredBy *uuid.UUID
}

// instalmentWords mark a debit as an instalment of a plan.
var instalmentWords = regexp.MustCompile(`(?i)\b(ratenkauf|teilzahlung|finanzierung|ratenkredit|darlehen|tilgung|kreditrate|monatsrate|rate\s*\d+\s*(/|von)\s*\d+|\d+\.\s*rate)\b`)

// creditorKey is the counterparty a plan is grouped by: Klarna by name, else the creditor id or
// the booking's display name.
func creditorKey(b finport.Booking) (key, label, match string) {
	text := bookingText(b)
	if strings.Contains(text, "klarna") {
		return "klarna", "Klarna", "klarna"
	}
	if b.CreditorID != "" {
		return "cid:" + strings.ToLower(b.CreditorID), cmp.Or(b.MerchantName, b.Name, b.CreditorID), strings.ToLower(b.CreditorID)
	}
	name := strings.TrimSpace(cmp.Or(b.MerchantName, b.Name))
	return "name:" + strings.ToLower(name), name, strings.ToLower(name)
}

// SuggestPlans finds groups of at least two equal debits to one creditor that say they are
// instalments, 20–40 days apart, the last within 45 days of today, not yet paid by a liability.
func SuggestPlans(bookings []finport.Booking, ls []Liability, accounts []finport.AccountBalance, today time.Time) []Suggestion {
	type group struct {
		key   string
		label string
		match string
		amt   decimal.Decimal
		bs    []finport.Booking
	}
	groups := map[string]*group{}
	var keys []string
	for _, b := range bookings {
		if !b.Amount.IsNegative() || b.CategoryKey == duplicateCategory || !fxport.IsEUR(b.Currency) ||
			day(b.BookingDate).After(today) {
			continue
		}
		if !instalmentWords.MatchString(b.Name + " " + b.Purpose) {
			continue
		}
		k, label, match := creditorKey(b)
		if match == "" {
			continue
		}
		gk := k + "|" + b.Amount.Neg().StringFixed(2)
		g, ok := groups[gk]
		if !ok {
			g = &group{key: k, label: label, match: match, amt: b.Amount.Neg()}
			groups[gk] = g
			keys = append(keys, gk)
		}
		g.bs = append(g.bs, b)
	}
	slices.Sort(keys)
	var out []Suggestion
	for _, gk := range keys {
		g := groups[gk]
		slices.SortFunc(g.bs, func(a, b finport.Booking) int { return a.BookingDate.Compare(b.BookingDate) })
		// The longest run of instalments 20–40 days apart ending with the latest one.
		run := []finport.Booking{g.bs[len(g.bs)-1]}
		for i := len(g.bs) - 2; i >= 0; i-- {
			gap := int(day(run[0].BookingDate).Sub(day(g.bs[i].BookingDate)).Hours() / 24)
			if gap < 20 {
				continue
			}
			if gap > 40 {
				break
			}
			run = append([]finport.Booking{g.bs[i]}, run...)
		}
		last := day(run[len(run)-1].BookingDate)
		if len(run) < 2 || today.Sub(last).Hours()/24 > 45 {
			continue
		}
		if coveredByLiability(run, ls, g.amt) {
			continue
		}
		s := Suggestion{Creditor: g.label, MatchText: g.match, Installment: g.amt, FirstPaid: day(run[0].BookingDate),
			LastPaid: last, Paid: len(run), AccountID: run[0].AccountID, Shared: run[0].Shared}
		if g.key == "klarna" {
			for _, a := range accounts {
				if a.Kind == "bnpl" && strings.Contains(strings.ToLower(a.Name+" "+a.BankName), "klarna") {
					id := a.ID
					s.CoveredBy = &id
					break
				}
			}
		}
		out = append(out, s)
	}
	return out
}

// coveredByLiability: a liability names the same creditor (its match text occurs in the run's
// bookings) with the same instalment.
func coveredByLiability(run []finport.Booking, ls []Liability, amt decimal.Decimal) bool {
	for _, l := range ls {
		needle := strings.ToLower(strings.TrimSpace(l.MatchText))
		if needle == "" || !strings.Contains(bookingText(run[0]), needle) {
			continue
		}
		plan := BuildPlan(l)
		if len(plan.Rows) > 0 && (paymentFits(amt, plan.Installment) || paymentFits(amt, plan.Rows[len(plan.Rows)-1].Payment)) {
			return true
		}
	}
	return false
}
