package tax

import (
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Which notices count (ARCHITECTURE.md §9.37). An Änderungsbescheid (§§ 164 Abs. 2, 172 ff. AO)
// replaces the earlier assessment of the same case: only the newest assessment per case is compared
// with the return and opens an Einspruch. Two copies of the same notice (an ELSTER PDF and a paper
// scan, or one copy per spouse of a joint notice) are one notice: same case, same date.

// noticeCase names the assessment case a notice belongs to: the tax year and the joint assessment,
// else the Steuernummer, else the owner (separate assessments of the spouses are separate cases).
func noticeCase(n TaxNotice) string {
	y := strconv.Itoa(n.TaxYear)
	if n.Joint != nil && *n.Joint {
		return y + ":joint"
	}
	if st := reDigits.ReplaceAllString(n.Steuernummer, ""); len(st) >= 8 {
		return y + ":st:" + st
	}
	return y + ":owner:" + n.OwnerID.String()
}

func issued(n TaxNotice) time.Time {
	if n.IssuedOn != nil {
		return *n.IssuedOn
	}
	return time.Time{}
}

// noticeOrder sorts by issue date, then the viewer's own copy after another's (so it wins a tie),
// then by update.
func noticeOrder(viewer uuid.UUID) func(a, b TaxNotice) int {
	return func(a, b TaxNotice) int {
		if c := issued(a).Compare(issued(b)); c != 0 {
			return c
		}
		am, bm := a.OwnerID == viewer, b.OwnerID == viewer
		if am != bm {
			if am {
				return 1
			}
			return -1
		}
		return a.UpdatedAt.Compare(b.UpdatedAt)
	}
}

// distinctAssessments are the assessments of year (0: all) with copies of the same notice folded
// into one (the viewer's own copy preferred); each Abrechnung of an original and of an
// Änderungsbescheid stays.
func distinctAssessments(notices []TaxNotice, year int, viewer uuid.UUID) []TaxNotice {
	var as []TaxNotice
	for _, n := range notices {
		if n.Kind == NoticeAssessment && (year == 0 || n.TaxYear == year) {
			as = append(as, n)
		}
	}
	slices.SortStableFunc(as, noticeOrder(viewer))
	keep := map[string]int{}
	var out []TaxNotice
	for _, n := range as {
		k := noticeCase(n) + ":" + issued(n).Format("2006-01-02")
		if i, ok := keep[k]; ok {
			out[i] = n // a later copy of the same notice
			continue
		}
		keep[k] = len(out)
		out = append(out, n)
	}
	return out
}

// currentAssessments are the newest assessment per case of year (0: all): an Änderungsbescheid
// replaces the notice it changes.
func currentAssessments(notices []TaxNotice, year int, viewer uuid.UUID) []TaxNotice {
	ds := distinctAssessments(notices, year, viewer)
	last := map[string]int{}
	for i, n := range ds {
		last[noticeCase(n)] = i
	}
	var out []TaxNotice
	for i, n := range ds {
		if last[noticeCase(n)] == i {
			out = append(out, n)
		}
	}
	return out
}

func noticeIDs(ns []TaxNotice) map[uuid.UUID]bool {
	out := make(map[uuid.UUID]bool, len(ns))
	for _, n := range ns {
		out[n.ID] = true
	}
	return out
}

// PrepaymentPlan lists, per notice (by document), the prepayments it makes due (§37 EStG). Every
// quarter is expected at its day (10.3., 10.6., 10.9., 10.12., moved off weekends and holidays) from
// the newest notice made known by then. A notice made known after a quarter's day does not make that
// quarter due again at the new amount: an increase for quarters already due is one Erhöhungsbetrag,
// due within one month after the Bekanntgabe (§37 Abs. 4 Satz 2 EStG,
// https://www.gesetze-im-internet.de/estg/__37.html); a decrease is settled by the Finanzamt and
// expects no payment. A notice setting a quarter for the first time after its day owes the whole
// amount that way. The Erhöhungsbetrag shares a row with a quarter due the same day (one debit).
//
// The days are moved off the weekends and holidays of the household's deadline rules (nil = the
// installation default).
func PrepaymentPlan(notices []TaxNotice, rules region.DeadlineRules) map[uuid.UUID][]NoticePayment {
	rules = rulesOr(rules)
	sorted := slices.Clone(notices)
	slices.SortStableFunc(sorted, noticeOrder(uuid.Nil))
	type set struct {
		doc    uuid.UUID
		bek    *time.Time
		amount decimal.Decimal
	}
	byDue := map[time.Time][]set{}
	var dues []time.Time
	for _, n := range sorted {
		bek := n.Bekanntgabe
		if bek == nil {
			bek = n.IssuedOn
		}
		for _, p := range n.Prepayments {
			if _, ok := byDue[p.Due]; !ok {
				dues = append(dues, p.Due)
			}
			byDue[p.Due] = append(byDue[p.Due], set{doc: n.DocumentID, bek: bek, amount: p.Amount})
		}
	}
	slices.SortFunc(dues, time.Time.Compare)
	out := map[uuid.UUID][]NoticePayment{}
	add := func(doc uuid.UUID, due time.Time, amount decimal.Decimal) {
		for i, p := range out[doc] {
			if p.Due.Equal(due) {
				out[doc][i].Expected = p.Expected.Sub(amount)
				return
			}
		}
		out[doc] = append(out[doc], NoticePayment{Kind: PayPrepayment, Due: due, Expected: amount.Neg()})
	}
	for _, due := range dues {
		current := decimal.Zero // what the notices known on the day set
		var gov *set
		for i := range byDue[due] {
			s := byDue[due][i]
			if s.bek == nil || !s.bek.After(due) {
				gov, current = &byDue[due][i], s.amount
				continue
			}
			// Made known after the day: only an increase is owed, a month after the Bekanntgabe.
			if inc := s.amount.Sub(current); inc.IsPositive() {
				add(s.doc, afterMonths(rules, *s.bek, 1, region.Tax), inc)
			}
			current = s.amount
		}
		if gov != nil && gov.amount.IsPositive() {
			add(gov.doc, rollTax(rules, due), gov.amount)
		}
	}
	for doc := range out {
		slices.SortFunc(out[doc], func(a, b NoticePayment) int { return a.Due.Compare(b.Due) })
	}
	return out
}

// prepaymentYear is the year a prepayment row of n belongs to: the quarter's year, or for an
// Erhöhungsbetrag the year of the last quarter already due at the Bekanntgabe.
func prepaymentYear(n TaxNotice, p NoticePayment) int {
	bek := n.Bekanntgabe
	if bek == nil {
		bek = n.IssuedOn
	}
	y := 0
	for _, pp := range n.Prepayments {
		if pp.Due.Year() == p.Due.Year() && pp.Due.Month() == p.Due.Month() && (bek == nil || !bek.After(pp.Due)) {
			return pp.Due.Year()
		}
		if bek != nil && bek.After(pp.Due) && pp.Due.Year() > y {
			y = pp.Due.Year()
		}
	}
	if y == 0 {
		y = p.Due.Year()
	}
	return y
}
