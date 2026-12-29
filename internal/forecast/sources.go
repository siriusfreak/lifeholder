package forecast

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- salary ----

// salaryHistory is how many recent salary credits decide the pay day and amount.
const salaryHistory = 3

// salaryGrace is how many days a salary may come later than its learnt pay day: until then it is
// shown as overdue today; a pay day further back without a fitting credit ends the series.
const salaryGrace = 7

// salaryItems continues each person's salary from one employer: the latest regular credit's
// amount, on the pay day learnt from the recent matches (days from the payslip month's last working
// day in cal, so a salary paid on the last working day or on the 1st stays there), for the months
// after the last matched one. A month whose salary already arrived (matched or not) is left out;
// one a few days late shows today. The series stops when a later payslip says nothing arrived or
// nothing is paid out (missing, no_payout), when a pay day passed more than salaryGrace days ago
// without a fitting credit, or when the last matched month is more than three months back.
func salaryItems(cal region.Calendar, matches []payport.SalaryMatch, byID map[uuid.UUID]finport.Booking,
	bookings []finport.Booking, today, until time.Time) []Item {
	type credit struct {
		m payport.SalaryMatch
		b finport.Booking
	}
	groupKey := func(m payport.SalaryMatch) string {
		return m.PersonID.String() + "|" + strings.ToLower(strings.TrimSpace(m.Employer))
	}
	groups := map[string][]credit{}
	// stoppedFrom is the earliest payslip month per group whose payslip says the money did not come.
	stoppedFrom := map[string]time.Time{}
	// bonusMonths are the payslip months per group that are no regular month: Einmalbezüge or an
	// RSU vest (the payout far off the usual, or none at all). The projection steps over them
	// rather than reading their missing or unusual credit as the salary having stopped.
	bonusMonths := map[string]map[time.Time]*time.Time{}
	for _, m := range matches {
		if m.PayslipID == uuid.Nil {
			continue
		}
		if m.Bonus {
			k := groupKey(m)
			if bonusMonths[k] == nil {
				bonusMonths[k] = map[time.Time]*time.Time{}
			}
			var paid *time.Time
			if m.BookingDate != nil && m.Received != nil && m.Received.IsPositive() {
				d := day(*m.BookingDate)
				paid = &d
			}
			if cur, ok := bonusMonths[k][day(m.Period)]; !ok || (cur == nil && paid != nil) {
				bonusMonths[k][day(m.Period)] = paid
			}
			continue
		}
		if m.Status == payport.SalaryMissing || m.Status == payport.SalaryNoPayout {
			k := groupKey(m)
			if cur, ok := stoppedFrom[k]; !ok || day(m.Period).Before(cur) {
				stoppedFrom[k] = day(m.Period)
			}
			continue
		}
		if m.Received == nil || m.BookingDate == nil || m.TransactionID == uuid.Nil ||
			(m.Status != payport.SalaryMatched && m.Status != payport.SalaryDiffers && m.Status != payport.SalaryDismissed) {
			continue
		}
		b, ok := byID[m.TransactionID]
		if !ok || !m.Received.IsPositive() {
			continue
		}
		key := groupKey(m)
		groups[key] = append(groups[key], credit{m, b})
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []Item
	for _, k := range keys {
		cs := groups[k]
		slices.SortFunc(cs, func(a, b credit) int {
			return cmp.Or(a.m.Period.Compare(b.m.Period), a.m.BookingDate.Compare(*b.m.BookingDate))
		})
		last := cs[len(cs)-1]
		lastPeriod := day(last.m.Period)
		// A salary whose last matched month is more than three months back has probably stopped.
		if monthDiff(lastPeriod, today) > 3 {
			continue
		}
		// A later payslip without the money (or without a payout at all): the salary has stopped.
		if from, ok := stoppedFrom[k]; ok && from.After(lastPeriod) {
			continue
		}
		recent := cs[max(0, len(cs)-salaryHistory):]
		offsets := make([]int, len(recent))
		for i, c := range recent {
			offsets[i] = int(day(*c.m.BookingDate).Sub(lastWorkday(cal, day(c.m.Period))).Hours() / 24)
		}
		offset := median(offsets)
		amount := *last.m.Received
		shared := last.m.Visibility == scope.Household && last.b.Shared
		label := strings.TrimSpace(last.m.Employer)
		acc := last.b.AccountID
		lastPaid := day(*last.m.BookingDate)
		for n := 1; n <= 6; n++ {
			period := addMonths(lastPeriod, n, 1)
			date := payDay(cal, lastWorkday(cal, period).AddDate(0, 0, offset), offset)
			if date.After(until) {
				break
			}
			if paid, ok := bonusMonths[k][day(period)]; ok {
				// A bonus or vest month the payslip explains: its credit (if any) is no regular
				// salary to project, and its absence does not end the series.
				if paid != nil && paid.After(lastPaid) {
					lastPaid = *paid
				}
				continue
			}
			if paid, ok := salaryCredit(bookings, acc, amount, date, today, lastPaid); ok {
				lastPaid = paid
				continue
			}
			if date.Before(today.AddDate(0, 0, -salaryGrace)) {
				// The pay day is well past and nothing fitting arrived: the salary has stopped
				// (or changed beyond recognition); projecting further would hide a shortfall.
				break
			}
			it := Item{Date: date, AccountID: &acc, Amount: amount, Kind: KindSalary, Label: label,
				SourceKind: "payslip", SourceID: last.m.PayslipID, OwnerID: last.m.PersonID, Shared: shared}
			if date.Before(today) {
				it.Date, it.Overdue = today, true
			}
			out = append(out, it)
		}
	}
	return out
}

// lastWorkday is the month's last working day in cal: the usual salary day.
func lastWorkday(cal region.Calendar, month time.Time) time.Time {
	d := monthEnd(month)
	for !cal.IsWorkday(d, region.ForWork) {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

// payDay moves a pay day off weekends and the days off of cal: back for a day at or before the
// month's end (salaries are paid before), forward after it.
func payDay(cal region.Calendar, d time.Time, offset int) time.Time {
	for !cal.IsWorkday(d, region.ForWork) {
		if offset <= 0 {
			d = d.AddDate(0, 0, -1)
		} else {
			d = d.AddDate(0, 0, 1)
		}
	}
	return d
}

// salaryCredit finds a credit of about the amount (±15 %) on the account from two weeks before the
// expected day to salaryGrace days after it (not after today), at least 15 days after the
// previous salary: that month's salary, matched to a payslip or not yet.
func salaryCredit(bookings []finport.Booking, account uuid.UUID, amount decimal.Decimal, expected, today, lastPaid time.Time) (time.Time, bool) {
	tol := amount.Mul(decimal.RequireFromString("0.15"))
	to := expected.AddDate(0, 0, salaryGrace)
	if today.Before(to) {
		to = today
	}
	for _, b := range bookings {
		if b.AccountID != account || !b.Amount.IsPositive() || b.IsTransfer || !salaryLike(b) || !b.BookingDate.After(lastPaid.AddDate(0, 0, 15)) ||
			b.BookingDate.Before(expected.AddDate(0, 0, -14)) || b.BookingDate.After(to) {
			continue
		}
		if b.Amount.Sub(amount).Abs().LessThanOrEqual(tol) {
			return day(b.BookingDate), true
		}
	}
	return time.Time{}, false
}

// salaryLike reports whether a credit may be a salary: not one the stories run (§9.17) placed
// elsewhere — a reimbursement or a person's money back (netted against the purchase, no income) —
// nor money between people or own accounts. Any other category stays possible: the credit already
// matches the salary's amount and pay day, and a salary the categoriser got wrong (other.misc, a
// spending category) must still count as paid rather than be forecast again.
func salaryLike(b finport.Booking) bool {
	c := b.CategoryKey
	return c != reimbursementCategory && !strings.HasPrefix(c, "transfers.")
}

// reimbursementCategory is the stories run's category of a reimbursement credit.
const reimbursementCategory = "income.reimbursement"

// ---- subscriptions ----

// subscriptionItems places the next charges of every confirmed subscription in the horizon. A
// charge expected in the last five days that has not been booked yet is shown today, as overdue.
func subscriptionItems(subs []subport.PlannedSubscription, today, until time.Time) []Item {
	var out []Item
	for _, s := range subs {
		if !s.Amount.IsPositive() || !fxport.IsEUR(s.Currency) {
			continue
		}
		for _, d := range chargeDays(s, today, until) {
			acc := s.AccountID
			it := Item{Date: d, AccountID: acc, Amount: s.Amount.Neg(), Kind: KindSubscription, Label: s.Name,
				SourceKind: "subscription", SourceID: s.ID, OwnerID: s.OwnerID, Shared: s.Visibility == scope.Household,
				Estimated: s.Variable}
			if d.Before(today) {
				it.Date, it.Overdue = today, true
			}
			out = append(out, it)
		}
	}
	return out
}

// subscriptionMissGrace is how many days after its expected day a charge not booked yet still
// counts (shown today as overdue).
const subscriptionMissGrace = 5

// chargeDays lists a subscription's charge days from today − subscriptionMissGrace (a just-missed
// one; the caller shows it today) to until, ending with its contract. A subscription whose
// expected charge is more than one cycle overdue has stopped charging (the detector has not
// noticed yet): it gets none.
func chargeDays(s subport.PlannedSubscription, today, until time.Time) []time.Time {
	var next time.Time
	switch {
	case s.NextCharge != nil:
		next = day(*s.NextCharge)
	case s.LastCharge != nil:
		next = step(day(*s.LastCharge), s.Cadence, 0)
	default:
		return nil
	}
	anchor := next.Day()
	grace := today.AddDate(0, 0, -subscriptionMissGrace)
	if step(next, s.Cadence, anchor).Before(grace) {
		return nil
	}
	var out []time.Time
	for i := 0; i < 400 && !next.After(until); i++ {
		if s.TermEnd != nil && next.After(day(*s.TermEnd)) {
			break
		}
		if !next.Before(grace) {
			out = append(out, next)
		}
		next = step(next, s.Cadence, anchor)
	}
	return out
}

func step(d time.Time, cadence string, anchor int) time.Time {
	switch cadence {
	case subport.CadenceWeekly:
		return d.AddDate(0, 0, 7)
	case subport.CadenceQuarterly:
		return addMonths(d, 3, anchor)
	case subport.CadenceHalfYearly:
		return addMonths(d, 6, anchor)
	case subport.CadenceYearly:
		return addMonths(d, 12, anchor)
	}
	return addMonths(d, 1, anchor)
}

func perYear(cadence string) int64 {
	switch cadence {
	case subport.CadenceWeekly:
		return 52
	case subport.CadenceQuarterly:
		return 4
	case subport.CadenceHalfYearly:
		return 2
	case subport.CadenceYearly:
		return 1
	}
	return 12
}

// ---- invoices ----

// invoiceDefaultTerm is the payment term assumed for an invoice that states none: the receipt
// matcher's, so an invoice it still keeps as awaiting is not shown overdue here.
const invoiceDefaultTerm = 30

// invoiceItems are the viewer's own invoices awaiting payment, on their due day (an overdue one
// today). They are private: merchant and amount come from the viewer's mail. An invoice collected
// by direct debit pays itself: it is left out once due, and when a subscription of the same
// merchant is charged around its due day (the subscription stands for it, whatever the amount).
//
// A document that is a copy of an open mail invoice (the same merchant and amount, dated within a
// week: the bill mailed and its scan on Drive) is the same bill: only the mail counts, and a direct
// debit either copy states holds for it.
func invoiceItems(invs []finport.OpenInvoice, subs []Item, viewer uuid.UUID, today, until time.Time) []Item {
	var out []Item
	invs = dropDocumentCopies(invs)
	for _, inv := range invs {
		if !inv.Amount.IsPositive() || !fxport.IsEUR(inv.Currency) {
			continue
		}
		var d time.Time
		switch {
		case inv.DueOn != nil:
			d = day(*inv.DueOn)
		case inv.Date != nil:
			d = day(*inv.Date).AddDate(0, 0, invoiceDefaultTerm)
		default:
			d = today.AddDate(0, 0, 7)
		}
		// An invoice months overdue is most likely paid some way the matcher did not see.
		if d.Before(today.AddDate(0, 0, -60)) || d.After(until) {
			continue
		}
		label := strings.TrimSpace(inv.Merchant)
		if inv.DirectDebit && (d.Before(today) || chargedAround(subs, label, d)) {
			continue
		}
		sourceKind := "mail_extraction"
		if inv.Document {
			sourceKind = "document"
		}
		it := Item{Date: d, Amount: inv.Amount.Neg(), Kind: KindInvoice, Label: label,
			SourceKind: sourceKind, SourceID: inv.ExtractionID, OwnerID: viewer}
		if d.Before(today) {
			it.Date, it.Overdue = today, true
		}
		out = append(out, it)
	}
	return out
}

// dropDocumentCopies leaves out the document invoices that copy an open mail invoice.
func dropDocumentCopies(invs []finport.OpenInvoice) []finport.OpenInvoice {
	dated := func(inv finport.OpenInvoice) *time.Time {
		if inv.Date != nil {
			return inv.Date
		}
		return inv.DueOn
	}
	out := make([]finport.OpenInvoice, 0, len(invs))
	var copies []finport.OpenInvoice
	for _, inv := range invs {
		if inv.Document {
			copies = append(copies, inv)
		} else {
			out = append(out, inv)
		}
	}
	mails := len(out)
	for _, doc := range copies {
		twin := -1
		for i := range mails {
			m := out[i]
			dm, dd := dated(m), dated(doc)
			k := nameKey(m.Merchant)
			if k != "" && k == nameKey(doc.Merchant) && m.Amount.Equal(doc.Amount) && m.Currency == doc.Currency &&
				dm != nil && dd != nil && absDays(day(*dm), day(*dd)) <= 7 {
				twin = i
				break
			}
		}
		if twin < 0 {
			out = append(out, doc)
			continue
		}
		out[twin].DirectDebit = out[twin].DirectDebit || doc.DirectDebit
		if out[twin].DueOn == nil {
			out[twin].DueOn = doc.DueOn
		}
	}
	return out
}

// chargedAround reports whether a subscription item of the merchant falls within three weeks of d.
func chargedAround(subs []Item, merchant string, d time.Time) bool {
	m := nameKey(merchant)
	if m == "" {
		return false
	}
	for _, s := range subs {
		n := nameKey(s.Label)
		if n != "" && (strings.Contains(n, m) || strings.Contains(m, n)) && absDays(s.Date, d) <= 21 {
			return true
		}
	}
	return false
}

// nameKey is a merchant name's first word of three letters or more, lower case («Stadtwerke
// Berlin GmbH» → «stadtwerke»).
func nameKey(s string) string {
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) >= 3 {
			return w
		}
	}
	return ""
}

// ---- Einkommensteuer-Vorauszahlungen ----

// prepaymentItems places the quarterly prepayments (10.3., 10.6., 10.9., 10.12., §37 Abs. 1 EStG,
// moved off weekends and the holidays of cal, §108 Abs. 3 AO) of every year a
// Vorauszahlungsbescheid sets, and of the running and next year when the bank shows at least two
// prepayments in the last 13 months. The amount is the last prepayment's; without one only the
// date is known.
func prepaymentItems(cal region.Calendar, notices []PrepaymentNotice, bookings []finport.Booking,
	accounts map[uuid.UUID]finport.AccountBalance, today, until time.Time) []Item {
	var paid []finport.Booking
	for _, b := range bookings {
		if b.Amount.IsNegative() && !b.IsTransfer && b.BookingDate.After(today.AddDate(0, -13, 0)) && isPrepayment(b) {
			if _, ok := accounts[b.AccountID]; ok {
				paid = append(paid, b)
			}
		}
	}
	type yearSrc struct {
		owner  uuid.UUID
		shared bool
		doc    uuid.UUID
	}
	years := map[int]yearSrc{}
	for _, n := range notices {
		for _, y := range n.Years {
			cur, ok := years[y]
			// A shared notice wins over a private one: the item may then be shared.
			if !ok || (!cur.shared && n.Visibility == scope.Household) {
				years[y] = yearSrc{owner: n.OwnerID, shared: n.Visibility == scope.Household, doc: n.DocumentID}
			}
		}
	}
	var last *finport.Booking
	if len(paid) > 0 {
		last = &paid[len(paid)-1]
		if len(paid) >= 2 {
			for _, y := range []int{today.Year(), today.Year() + 1} {
				if _, ok := years[y]; !ok {
					years[y] = yearSrc{owner: last.OwnerID, shared: last.Shared}
				}
			}
		}
	}
	ys := make([]int, 0, len(years))
	for y := range years {
		ys = append(ys, y)
	}
	slices.Sort(ys)
	var out []Item
	for _, y := range ys {
		src := years[y]
		for _, m := range []time.Month{time.March, time.June, time.September, time.December} {
			d := cal.NextWorkday(time.Date(y, m, 10, 0, 0, 0, 0, time.UTC), region.ForDeadline)
			if d.Before(today) || d.After(until) {
				continue
			}
			it := Item{Date: d, Kind: KindTaxPrepay, Label: "Einkommensteuer-Vorauszahlung", OwnerID: src.owner, Shared: src.shared}
			if src.doc != uuid.Nil {
				it.SourceKind, it.SourceID = "document", src.doc
			}
			if last != nil {
				acc := last.AccountID
				it.AccountID, it.Amount = &acc, last.Amount
				it.Shared = it.Shared && last.Shared
				if it.SourceKind == "" {
					it.SourceKind, it.SourceID = "transaction", last.ID
				}
			} else {
				it.AmountUnknown, it.Estimated = true, true
			}
			out = append(out, it)
		}
	}
	return out
}

// isPrepayment reads a debit as an Einkommensteuer-Vorauszahlung: paid to a Finanzamt with
// prepayment wording, or around a quarter's due day (10.3., 10.6., 10.9., 10.12.). A back-payment
// for an assessed year (Nachzahlung, or a purpose naming an earlier year) is not one: its amount
// says nothing about the coming quarters.
func isPrepayment(b finport.Booking) bool {
	name := strings.ToLower(b.Name)
	purpose := strings.ToLower(b.Purpose)
	if !strings.Contains(name, "finanzamt") && !strings.Contains(purpose, "finanzamt") && !strings.Contains(purpose, "steuernr") {
		return false
	}
	if strings.Contains(purpose, "nachzahl") || strings.Contains(purpose, "erstatt") || strings.Contains(purpose, "säumnis") ||
		strings.Contains(purpose, "saeumnis") {
		return false
	}
	for _, w := range []string{"vorauszahl", "est-vz", "est vz", "est.vz", "est-vor"} {
		if strings.Contains(purpose, w) {
			return true
		}
	}
	if namesEarlierYear(purpose, b.BookingDate.Year()) {
		return false
	}
	m, d := b.BookingDate.Month(), b.BookingDate.Day()
	return (m == time.March || m == time.June || m == time.September || m == time.December) && d >= 5 && d <= 16
}

// namesEarlierYear reports whether s names a calendar year (2000…) before year: «ESt 2024».
func namesEarlierYear(s string, year int) bool {
	rs := []rune(s)
	for i := 0; i+4 <= len(rs); i++ {
		if (i > 0 && unicode.IsDigit(rs[i-1])) || (i+4 < len(rs) && unicode.IsDigit(rs[i+4])) {
			continue
		}
		y := 0
		ok := true
		for _, r := range rs[i : i+4] {
			if !unicode.IsDigit(r) {
				ok = false
				break
			}
			y = y*10 + int(r-'0')
		}
		if ok && y >= 2000 && y < year {
			return true
		}
	}
	return false
}

// ---- Klarna instalments ----

// Klarna plans («in 3 Raten»): equal debits naming Klarna about a month apart.
const (
	klarnaMinGap   = 20
	klarnaMaxGap   = 40
	klarnaLookback = 120
)

// klarnaItems continues instalment plans still running: two or more equal bank debits naming
// Klarna, about a month apart, the last within 40 days. When a Klarna purchase k times the
// instalment comes before them, the plan has k − paid instalments left; otherwise it is taken for
// a plan of three (estimated).
func klarnaItems(bookings []finport.Booking, accounts map[uuid.UUID]finport.AccountBalance, today, until time.Time) []Item {
	type key struct {
		acc   uuid.UUID
		cents int64
	}
	series := map[key][]finport.Booking{}
	var purchases []finport.Booking
	for _, b := range bookings {
		a, ok := accounts[b.AccountID]
		if !ok || !b.Amount.IsNegative() || b.CategoryKey == duplicateCategory {
			continue
		}
		if a.Kind == kindBNPL {
			purchases = append(purchases, b)
			continue
		}
		// The bank side of an instalment may be paired with the Klarna account as an internal
		// transfer: it still leaves the bank account, so it counts.
		if a.Kind == kindWallet || a.Kind == kindCard || b.BookingDate.Before(today.AddDate(0, 0, -klarnaLookback)) {
			continue
		}
		if !strings.Contains(strings.ToLower(b.Name+" "+b.Purpose), "klarna") {
			continue
		}
		k := key{b.AccountID, b.Amount.Abs().Shift(2).IntPart()}
		series[k] = append(series[k], b)
	}
	keys := make([]key, 0, len(series))
	for k := range series {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int {
		return cmp.Or(cmp.Compare(a.acc.String(), b.acc.String()), cmp.Compare(a.cents, b.cents))
	})
	var out []Item
	for _, k := range keys {
		bs := series[k]
		slices.SortFunc(bs, func(a, b finport.Booking) int { return a.BookingDate.Compare(b.BookingDate) })
		if len(bs) < 2 || bs[len(bs)-1].BookingDate.Before(today.AddDate(0, 0, -klarnaMaxGap)) {
			continue
		}
		gaps := make([]int, 0, len(bs)-1)
		ok := true
		shared := true
		for i, b := range bs {
			shared = shared && b.Shared
			if i == 0 {
				continue
			}
			g := absDays(b.BookingDate, bs[i-1].BookingDate)
			if g < klarnaMinGap || g > klarnaMaxGap {
				ok = false
			}
			gaps = append(gaps, g)
		}
		if !ok {
			continue
		}
		gap := median(gaps)
		// Without the purchase the plan's length is unknown: the usual one is «in 3 Raten», so one
		// more is expected after two instalments and none after three.
		left, estimated, label := max(0, 3-len(bs)), true, "Klarna"
		if p, n, found := klarnaPurchase(purchases, bs, k.cents); found {
			left, estimated = n-len(bs), false
			if name := strings.TrimSpace(cmp.Or(p.MerchantName, p.Name)); name != "" {
				label = "Klarna · " + name
			}
			shared = shared && p.Shared
		}
		last := bs[len(bs)-1]
		amount := last.Amount
		for i := 1; i <= left; i++ {
			d := day(last.BookingDate).AddDate(0, 0, gap*i)
			if d.After(until) {
				break
			}
			acc := last.AccountID
			out = append(out, Item{Date: d, AccountID: &acc, Amount: amount, Kind: KindKlarna, Label: label,
				SourceKind: "transaction", SourceID: last.ID, OwnerID: last.OwnerID, Shared: shared, Estimated: estimated})
		}
	}
	return out
}

// klarnaPurchase finds the single BNPL purchase the instalments repay: up to 35 days before the
// first of them, k × the instalment (2 ≤ k ≤ 12, within a cent per instalment), k above the
// instalments seen.
func klarnaPurchase(purchases, instalments []finport.Booking, cents int64) (finport.Booking, int, bool) {
	first := instalments[0].BookingDate
	var found []finport.Booking
	var ks []int
	for _, p := range purchases {
		lag := int(first.Sub(p.BookingDate).Hours() / 24)
		if lag < -3 || lag > 35 || cents == 0 {
			continue
		}
		total := p.Amount.Abs().Shift(2).IntPart()
		k := (total + cents/2) / cents
		if k < 2 || k > 12 || int(k) <= len(instalments)-1 {
			continue
		}
		if d := k*cents - total; d >= k || d <= -k {
			continue
		}
		found = append(found, p)
		ks = append(ks, int(k))
	}
	if len(found) != 1 {
		return finport.Booking{}, 0, false
	}
	return found[0], ks[0], true
}

// ---- yearly set-aside ----

// yearlyPlan spreads the yearly and half-yearly subscriptions over the months.
func yearlyPlan(subs []subport.PlannedSubscription, today time.Time, keep func(uuid.UUID, bool) bool,
	accounts map[uuid.UUID]finport.AccountBalance, ls ListScope) Yearly {
	var y Yearly
	twelve := decimal.NewFromInt(12)
	for _, s := range subs {
		if (s.Cadence != subport.CadenceYearly && s.Cadence != subport.CadenceHalfYearly) || !s.Amount.IsPositive() {
			continue
		}
		shared := s.Visibility == scope.Household
		visible := keep(s.OwnerID, shared)
		if s.AccountID != nil {
			if a, ok := accounts[*s.AccountID]; ok {
				visible = keep(a.OwnerID, a.Shared)
			}
		}
		if !visible || (ls == ListHousehold && !shared) {
			continue
		}
		p := YearlyPayment{SubscriptionID: s.ID, OwnerID: s.OwnerID, Name: s.Name, Category: s.Category, Cadence: s.Cadence,
			AccountID: s.AccountID, Shared: s.Visibility == scope.Household, Amount: s.Amount}
		p.PerYear = s.Amount.Mul(decimal.NewFromInt(perYear(s.Cadence)))
		p.Monthly = p.PerYear.Div(twelve).Round(2)
		if days := chargeDays(s, today, today.AddDate(1, 0, 1)); len(days) > 0 {
			next := days[0]
			if next.Before(today) {
				next = today
			}
			p.NextCharge = &next
			p.MonthsLeft = max(1, monthsBetween(today, next))
			p.Needed = s.Amount.Div(decimal.NewFromInt(int64(p.MonthsLeft))).Round(2)
		}
		y.Items = append(y.Items, p)
		y.Monthly = y.Monthly.Add(p.Monthly)
		y.Needed = y.Needed.Add(p.Needed)
	}
	slices.SortFunc(y.Items, func(a, b YearlyPayment) int {
		return cmp.Or(b.Monthly.Cmp(a.Monthly), cmp.Compare(a.Name, b.Name))
	})
	return y
}

// monthsBetween counts calendar months from a to b (b's month − a's month; partial months count
// when b's day is later).
func monthsBetween(a, b time.Time) int {
	n := (b.Year()-a.Year())*12 + int(b.Month()) - int(a.Month())
	if b.Day() > a.Day() {
		n++
	}
	return n
}

// monthDiff is b's calendar month minus a's.
func monthDiff(a, b time.Time) int { return (b.Year()-a.Year())*12 + int(b.Month()) - int(a.Month()) }

func median(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[(len(s)-1)/2]
}
