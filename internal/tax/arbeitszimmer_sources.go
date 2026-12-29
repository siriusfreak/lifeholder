package tax

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Where the Arbeitszimmer's cost lines come from (§9.74), all in the person's scope: the bank
// bookings they see (finance: own accounts and the household's), the rent module's tenancies and
// Betriebskosten statements (HousingSource, adapted in server) and the insurance register's
// Hausrat policies. Costs count in the year they were paid (Abflussprinzip, §11 Abs. 2 EStG); rent
// is a regularly recurring payment and counts in the year of the month it pays when paid within
// ten days of the turn of the year (§11 Abs. 2 S. 2 EStG).

// HousingSource reads the tenancies and statements the caller sees (rent module).
type HousingSource interface {
	Housing(ctx context.Context, s scope.Scope) (Housing, error)
}

// Housing is the rent module's view for the Arbeitszimmer.
type Housing struct {
	Leases     []HousingLease
	Statements []HousingStatement
}

// HousingLease is one tenancy: its area, dates and the landlord's IBAN (only matched against
// bookings, never stored), with the monthly rent of its confirmed rent history.
type HousingLease struct {
	ID             uuid.UUID
	Title          string
	AreaM2         *decimal.Decimal
	StartOn, EndOn *time.Time
	LandlordIBAN   string
	Rents          []HousingRent
}

// HousingRent is the monthly rent (Kaltmiete + Vorauszahlungen) from a day on.
type HousingRent struct {
	From    time.Time
	Monthly decimal.Decimal
}

// HousingStatement is a Betriebs-/Heizkostenabrechnung: Balance positive = Nachzahlung, negative =
// Guthaben (nil = not read).
type HousingStatement struct {
	ID         uuid.UUID
	LeaseID    *uuid.UUID
	Title      string
	ReceivedOn *time.Time
	Balance    *decimal.Decimal
}

// monthlyAt is the lease's rent on day (zero when unknown).
func (l HousingLease) monthlyAt(day time.Time) decimal.Decimal {
	var out decimal.Decimal
	for _, r := range l.Rents {
		if !r.From.After(day) {
			out = r.Monthly
		}
	}
	if out.IsZero() && len(l.Rents) > 0 {
		out = l.Rents[0].Monthly
	}
	return out
}

func normIBANAZ(s string) string { return strings.ToUpper(strings.ReplaceAll(s, " ", "")) }

// azDepositWords mark a Mietkaution (paid or returned): never a cost.
var azDepositWords = []string{"kaution", "mietsicherheit", "sicherheitsleistung", "deposit", "залог", "депозит"}

func azIsDeposit(o Outflow) bool {
	s := strings.ToLower(o.Purpose + " " + o.Name)
	return slices.ContainsFunc(azDepositWords, func(w string) bool { return strings.Contains(s, w) })
}

// azCategoryKinds maps finance categories to cost kinds; the second value is the default
// exclusion reason ("" = counted).
var azCategoryKinds = map[string][2]string{
	"housing.rent":      {AZKindRent, ""},
	"housing.utilities": {AZKindNebenkosten, ""},
	"housing.energy":    {AZKindEnergy, ""},
	"housing.services":  {AZKindCleaning, AZReasonAlso35a},
	"housing.repairs":   {AZKindRenovation, AZReasonAlso35a},
}

// rentMonthAZ is the month a rent payment is for: rent is due by the third working day, so a
// payment in the last week of a month pays the next one (rent module's rule).
func rentMonthAZ(day time.Time) time.Time {
	d := day.AddDate(0, 0, 7)
	return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// azWindow is the booking range to read for a year: rent for January may be paid in late December,
// and a statement's payment may come before its receipt is filed or months after it (also in the
// next year, where it counts then: the line of this year must know it was paid later).
func azWindow(year int) (time.Time, time.Time) {
	return time.Date(year-1, time.November, 1, 0, 0, 0, 0, time.UTC), time.Date(year+1, time.June, 30, 0, 0, 0, 0, time.UTC)
}

// Statement matching: a booking of the balance (± 1 €) paid from azPaidBefore days before the
// receipt to azPaidAfter months after it is the payment; a rent booking within azSetOffBefore days
// before to azSetOffAfter days after it that differs from the lease's monthly rent by the balance
// is the set-off (Guthaben netted, Nachzahlung debited with the rent).
const (
	azPaidBefore   = 45
	azPaidAfter    = 6
	azSetOffBefore = 15
	azSetOffAfter  = 75
)

// azCollect builds the found cost lines of a year (before the person's overrides): bookings by
// category or to a tenancy's landlord, the statements no booking explains, and Hausrat premiums.
// outflows may reach outside the year (azWindow): only lines dated in the year are returned.
// linked are the tenancies the setup's periods name: when there are any, the other tenancies'
// bookings and statements (a garage, another flat) are left out by default.
func azCollect(year int, outflows []Outflow, housing Housing, insurances []InsuranceView, linked map[uuid.UUID]bool) []AZLine {
	leases := map[uuid.UUID]HousingLease{}
	landlords := map[string]HousingLease{}
	for _, l := range housing.Leases {
		leases[l.ID] = l
		iban := normIBANAZ(l.LandlordIBAN)
		if prev, ok := landlords[iban]; iban == "" || (ok && linked[prev.ID]) {
			continue // one landlord of several tenancies: the period's tenancy wins
		}
		landlords[iban] = l
	}
	otherLease := func(id *uuid.UUID) bool { return len(linked) > 0 && id != nil && !linked[*id] }
	byID := map[uuid.UUID]Outflow{}
	for _, o := range outflows {
		byID[o.ID] = o
	}
	var out []AZLine
	used := map[uuid.UUID]bool{}
	// Hausrat premiums first: their bookings are the policy's, whatever the category.
	for _, v := range insurances {
		if v.Type != InsHausrat || v.Status == InsuranceDismissed {
			continue
		}
		booked := false
		for _, b := range v.Bookings {
			o, ok := byID[b.SubjectID]
			if b.SubjectKind != "transaction" || b.EvidenceOnly || !ok || used[o.ID] || o.BookingDate.Year() != year {
				continue
			}
			used[o.ID], booked = true, true
			d := civilDay(o.BookingDate)
			out = append(out, AZLine{Key: AZSourceTransaction + ":" + o.ID.String(), Source: AZSourceTransaction,
				SourceID: o.ID, Kind: AZKindHausrat, Date: &d, Description: azDesc(v.Insurer, v.Name),
				Amount: o.Amount.Neg(), Shared: o.Shared, Default: true,
				Evidence: []EvidenceKey{{Kind: "transaction", ID: o.ID}}})
		}
		if !booked && v.Year != nil && v.Year.AmountEUR.IsPositive() {
			out = append(out, AZLine{Key: AZSourceInsurance + ":" + v.ID.String(), Source: AZSourceInsurance, SourceID: v.ID,
				Kind: AZKindHausrat, Description: azDesc(v.Insurer, v.Name), Amount: v.Year.AmountEUR,
				Shared: v.Visibility == scope.Household, Default: true})
		}
	}
	// Bookings: by category, or to a landlord of a tenancy (of any date in the window: statements
	// match them below, and the year is filtered at the end).
	typical := map[string][]decimal.Decimal{} // counterparty → rent payments, for the one-off check
	var rentIdx []int
	for _, o := range outflows {
		if used[o.ID] || o.IsTransfer || o.StoryNone || (o.Currency != "" && o.Currency != "EUR") {
			continue
		}
		kind, reason, amount := "", "", decimal.Zero
		parts := o.Parts
		if len(parts) == 0 {
			parts = []OutflowPart{{CategoryKey: o.CategoryKey, Amount: o.Amount}}
		}
		for _, part := range parts {
			if k, ok := azCategoryKinds[part.CategoryKey]; ok {
				if kind == "" {
					kind, reason = k[0], k[1]
				}
				amount = amount.Add(part.Amount)
			}
		}
		lease, toLandlord := landlords[normIBANAZ(o.CounterpartyIBAN)]
		if kind == "" && toLandlord {
			kind, amount = AZKindRent, o.Amount
		}
		if kind == "" || amount.IsZero() {
			continue
		}
		if toLandlord && kind == AZKindNebenkosten && o.Amount.IsNegative() {
			kind = AZKindRent // a landlord's monthly debit filed as Nebenkosten is still the rent
		}
		day := civilDay(o.BookingDate)
		date := day
		if kind == AZKindRent && amount.IsNegative() {
			date = rentMonthAZ(day) // §11 Abs. 2 S. 2 EStG
		}
		if azIsDeposit(o) {
			reason = AZReasonDeposit
		}
		l := AZLine{Key: AZSourceTransaction + ":" + o.ID.String(), Source: AZSourceTransaction, SourceID: o.ID, Kind: kind,
			Date: &date, Description: azDesc(o.Name, o.Purpose), Amount: amount.Neg(), Shared: o.Shared,
			Evidence: []EvidenceKey{{Kind: "transaction", ID: o.ID}}}
		if toLandlord {
			l.LeaseID = &lease.ID
			if reason == "" && otherLease(l.LeaseID) {
				reason = AZReasonOtherLease
			}
		}
		l.Default, l.Reason = reason == "", reason
		if kind == AZKindRent && reason == "" {
			cp := azCounterparty(o)
			if toLandlord {
				if m := lease.monthlyAt(day); m.IsPositive() {
					typical[cp] = append(typical[cp], m)
				}
			}
			if l.Amount.IsPositive() {
				typical[cp] = append(typical[cp], l.Amount)
			}
			rentIdx = append(rentIdx, len(out))
		}
		out = append(out, l)
	}
	// A rent payment (or a landlord's inflow) far above the usual monthly amount is a one-off
	// (Kaution without a word, a back payment, a returned deposit): left out unless a statement
	// explains it.
	for _, i := range rentIdx {
		cp := azCounterparty(byID[out[i].SourceID])
		if med := medianAZ(typical[cp]); med.IsPositive() && out[i].Amount.Abs().GreaterThan(med.Mul(dec("1.5"))) {
			out[i].Default, out[i].Reason = false, AZReasonOneOff
		}
	}
	out = azStatements(year, out, byID, housing.Statements, leases, otherLease)
	kept := out[:0]
	for _, l := range out {
		if l.Date == nil || l.Date.Year() == year {
			kept = append(kept, l)
		}
	}
	return kept
}

// azStatements applies the Betriebs-/Heizkostenabrechnungen to the booking lines. A statement
// counts only through its payment (Abflussprinzip): the booking of the balance becomes the
// Nebenkosten line counted by its booking date, in whatever year that is; a rent booking that
// nets the balance already holds it (set_off); a statement without a found payment is shown, left
// out by default (unpaid_statement: paid in cash or from an account the app does not see — the
// person includes it). Each booking explains one statement at most.
func azStatements(year int, out []AZLine, byID map[uuid.UUID]Outflow, statements []HousingStatement,
	leases map[uuid.UUID]HousingLease, otherLease func(*uuid.UUID) bool) []AZLine {
	sts := slices.Clone(statements)
	slices.SortStableFunc(sts, func(a, b HousingStatement) int {
		if a.ReceivedOn == nil || b.ReceivedOn == nil {
			return 0
		}
		return a.ReceivedOn.Compare(*b.ReceivedOn)
	})
	matched := map[int]bool{}
	sameLease := func(l AZLine, st HousingStatement) bool {
		return st.LeaseID == nil || l.LeaseID == nil || *st.LeaseID == *l.LeaseID
	}
	// shared: the person's share of the tenancy's rent applies to its statements too.
	shared := func(st HousingStatement) bool {
		var yes, all, yesAny, allAny int
		for _, l := range out {
			if l.Source != AZSourceTransaction || l.Kind != AZKindRent {
				continue
			}
			allAny++
			if l.Shared {
				yesAny++
			}
			if st.LeaseID != nil && l.LeaseID != nil && *l.LeaseID == *st.LeaseID {
				all++
				if l.Shared {
					yes++
				}
			}
		}
		if all > 0 {
			return 2*yes > all
		}
		return 2*yesAny > allAny
	}
	one := decimal.NewFromInt(1)
	for _, st := range sts {
		if st.Balance == nil || st.Balance.IsZero() || st.ReceivedOn == nil {
			continue
		}
		recv := civilDay(*st.ReceivedOn)
		bal := st.Balance.Round(2)
		ev := EvidenceKey{Kind: "rent_statement", ID: st.ID}
		// The payment: the closest unused booking of the balance.
		best, bestGap := -1, 0
		for i, l := range out {
			if matched[i] || l.Source != AZSourceTransaction || l.Reason == AZReasonDeposit ||
				(l.Kind != AZKindRent && l.Kind != AZKindNebenkosten) || !sameLease(l, st) ||
				l.Amount.Sub(bal).Abs().GreaterThan(one) {
				continue
			}
			paid := civilDay(byID[l.SourceID].BookingDate)
			if paid.Before(recv.AddDate(0, 0, -azPaidBefore)) || paid.After(recv.AddDate(0, azPaidAfter, 0)) {
				continue
			}
			gap := int(paid.Sub(recv).Abs().Hours() / 24)
			if best < 0 || gap < bestGap {
				best, bestGap = i, gap
			}
		}
		if best >= 0 {
			l := &out[best]
			paid := civilDay(byID[l.SourceID].BookingDate)
			l.Kind, l.Default, l.Reason, l.Date = AZKindNebenkosten, true, "", &paid
			if l.LeaseID == nil {
				l.LeaseID = st.LeaseID
			}
			if otherLease(l.LeaseID) {
				l.Default, l.Reason = false, AZReasonOtherLease
			}
			l.Evidence = append(l.Evidence, ev)
			matched[best] = true
			continue
		}
		line := AZLine{Key: AZSourceStatement + ":" + st.ID.String(), Source: AZSourceStatement, SourceID: st.ID,
			Kind: AZKindNebenkosten, Date: &recv, Description: azDesc("Betriebskostenabrechnung", st.Title),
			Amount: bal, LeaseID: st.LeaseID, Shared: shared(st), Reason: AZReasonUnpaid,
			Evidence: []EvidenceKey{ev}}
		// The set-off: a rent booking that differs from the monthly rent by the balance.
		for i, l := range out {
			if matched[i] || l.Source != AZSourceTransaction || l.Kind != AZKindRent || !l.Amount.IsPositive() ||
				!sameLease(l, st) {
				continue
			}
			lid := st.LeaseID
			if lid == nil {
				lid = l.LeaseID
			}
			lease, ok := leases[uuidOr(lid)]
			paid := civilDay(byID[l.SourceID].BookingDate)
			if !ok || paid.Before(recv.AddDate(0, 0, -azSetOffBefore)) || paid.After(recv.AddDate(0, 0, azSetOffAfter)) {
				continue
			}
			m := lease.monthlyAt(paid)
			if !m.IsPositive() || l.Amount.Sub(m.Add(bal)).Abs().GreaterThan(one) {
				continue
			}
			if l.Reason == AZReasonOneOff { // rent + Nachzahlung: explained by the statement
				out[i].Default, out[i].Reason = true, ""
			}
			out[i].Evidence = append(out[i].Evidence, ev)
			matched[i] = true
			line.Reason = AZReasonSetOff
			line.Evidence = append(line.Evidence, EvidenceKey{Kind: "transaction", ID: l.SourceID})
			break
		}
		if otherLease(st.LeaseID) {
			line.Reason = AZReasonOtherLease
		}
		if recv.Year() == year {
			out = append(out, line)
		}
	}
	return out
}

func uuidOr(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

func azCounterparty(o Outflow) string {
	if iban := normIBANAZ(o.CounterpartyIBAN); iban != "" {
		return iban
	}
	return strings.ToLower(strings.TrimSpace(o.Name))
}

func azDesc(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "":
		return truncateAZ(b)
	case b == "" || strings.EqualFold(a, b):
		return truncateAZ(a)
	}
	return truncateAZ(a + " · " + b)
}

func truncateAZ(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:119]) + "…"
	}
	return s
}

func medianAZ(xs []decimal.Decimal) decimal.Decimal {
	if len(xs) == 0 {
		return decimal.Zero
	}
	s := slices.Clone(xs)
	slices.SortFunc(s, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	return s[len(s)/2]
}

func civilDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// azSuggestPeriods proposes periods from the tenancies running in the year (flat m² from the
// tenancy; the room's m² is the person's to enter). In a move the old tenancy usually ends in the
// month the new one starts: that month goes to the tenancy covering more of its days, so the
// suggestions never overlap.
func azSuggestPeriods(year int, housing Housing) []AZPeriod {
	type cand struct {
		p          AZPeriod
		start, end time.Time // the tenancy's days within the year
	}
	jan1, dec31 := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC)
	var cs []cand
	for _, l := range housing.Leases {
		start, end := jan1, dec31
		if l.StartOn != nil {
			if d := civilDay(*l.StartOn); d.After(start) {
				start = d
			}
		}
		if l.EndOn != nil {
			if d := civilDay(*l.EndOn); d.Before(end) {
				end = d
			}
		}
		if end.Before(start) {
			continue
		}
		p := AZPeriod{FromMonth: int(start.Month()), ToMonth: int(end.Month()), LeaseID: &l.ID, Label: l.Title}
		if l.AreaM2 != nil {
			p.FlatM2 = *l.AreaM2
		}
		cs = append(cs, cand{p: p, start: start, end: end})
	}
	slices.SortStableFunc(cs, func(a, b cand) int { return a.start.Compare(b.start) })
	var kept []cand
	for _, c := range cs {
		if n := len(kept); n > 0 && c.p.FromMonth <= kept[n-1].p.ToMonth {
			prev := &kept[n-1]
			if c.p.FromMonth == prev.p.ToMonth {
				// The shared month goes to the tenancy with more of its days.
				monthEnd := time.Date(year, time.Month(c.p.FromMonth)+1, 0, 0, 0, 0, 0, time.UTC)
				if monthEnd.Sub(c.start)+24*time.Hour > time.Duration(prev.end.Day())*24*time.Hour {
					prev.p.ToMonth = c.p.FromMonth - 1
				} else {
					c.p.FromMonth = prev.p.ToMonth + 1
				}
			} else {
				c.p.FromMonth = prev.p.ToMonth + 1 // a longer overlap: the earlier tenancy keeps its months
			}
			if prev.p.ToMonth < prev.p.FromMonth {
				kept = kept[:n-1]
			}
		}
		if c.p.FromMonth <= c.p.ToMonth {
			kept = append(kept, c)
		}
	}
	out := make([]AZPeriod, 0, len(kept))
	for _, c := range kept {
		out = append(out, c.p)
	}
	return out
}

// errNoAZParams is returned for a year without Arbeitszimmer parameters.
var errNoAZParams = fmt.Errorf("%w: no Arbeitszimmer parameters for the year", ErrInvalid)
