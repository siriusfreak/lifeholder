package dunning

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// The run's own statuses (pure): after the links are made, each letter the owner has not decided
// about is paid, archived (stale) or open. Everything here is undone by a later run when its reason
// goes (the booking is removed, a newer letter of the case or creditor arrives), and never touches a
// status the owner set or a letter the owner reopened (KeepOpen).

const (
	// quietMonths: a claim nobody wrote about again for this long — no newer letter of its case or
	// from its creditor — is archived. Creditors who mean it escalate within weeks (Mahnung →
	// Inkasso → Mahnbescheid); a reminder that stayed alone for a year was settled or dropped.
	quietMonths = 12
	// barredQuietDays: a time-barred claim is archived once the creditor has been silent this long —
	// a fresh Inkasso letter about an old claim stays open: the Einrede (§ 214 BGB) must be raised.
	barredQuietDays = 90
	// crossedDays: a payment that crossed a reminder or Mahnung (paid on or before its day) settles it
	// once the creditor stayed silent this long.
	crossedDays = 60
)

type outcome struct {
	status string
	reason string
	on     *time.Time
}

// autoEligible reports whether the run may set the letter's status: an open letter the owner did not
// reopen, or one the run itself closed.
func autoEligible(l Letter) bool {
	return l.Status == StatusOpen && !l.KeepOpen ||
		l.StatusAuto && (l.Status == StatusPaid || l.Status == StatusStale)
}

func hasFinding(ev Evaluation, code string) bool {
	return slices.ContainsFunc(ev.Findings, func(f Finding) bool { return f.Code == code })
}

// decide is the run's status for one letter: members are its case (oldest first), newest the day of
// the newest letter of its case or from its creditor, sure whether the payment found settles it.
func decide(v View, members []View, newest time.Time, sure bool, today time.Time) outcome {
	if p := v.Payment; p != nil && sure {
		switch {
		case !paidBefore(v.Letter, *p), p.Basis == BasisReminderDebit, p.Basis == BasisInstalments:
			d := p.Date
			return outcome{status: StatusPaid, on: &d}
		case (v.Stage == StageReminder || v.Stage == StageMahnung) && v.Latest &&
			!today.Before(v.day().AddDate(0, 0, crossedDays)):
			d := p.Date
			return outcome{status: StatusPaid, on: &d}
		}
	}
	// A court order (a title runs 30 years, § 197 BGB) and a public creditor (AO) are never archived.
	if v.PublicLaw || slices.ContainsFunc(members, func(m View) bool { return court(m.Stage) || m.PublicLaw }) {
		return outcome{status: StatusOpen}
	}
	barred := hasFinding(v.Eval, FTimeBarred)
	for _, m := range members {
		barred = barred || m.Latest && hasFinding(m.Eval, FTimeBarred)
	}
	if barred && !today.Before(newest.AddDate(0, 0, barredQuietDays)) {
		return outcome{status: StatusStale, reason: StaleTimeBarred}
	}
	if !today.Before(newest.AddDate(0, quietMonths, 0)) {
		return outcome{status: StatusStale, reason: StaleQuiet}
	}
	return outcome{status: StatusOpen}
}

// settle sets the run's statuses on ls (sure: per letter, whether its payment settles it), the
// letters evaluated under law and rules (views). A case whose newest letter is paid is paid as a
// whole.
func settle(law dunninglaw.Law, rules region.DeadlineRules, ls []Letter, sure map[uuid.UUID]bool, today time.Time, res *CheckResult) {
	vs := views(law, rules, ls, today)
	byCase := map[uuid.UUID][]View{}
	for _, v := range vs {
		if v.Status != StatusDismissed {
			byCase[v.CaseID] = append(byCase[v.CaseID], v)
		}
	}
	for k := range byCase {
		slices.SortStableFunc(byCase[k], func(a, b View) int {
			switch {
			case earlier(a.Letter, b.Letter):
				return -1
			case earlier(b.Letter, a.Letter):
				return 1
			}
			return 0
		})
	}
	// apart reports whether two cases name different claims (a letter of one conflicts with one of
	// the other): a creditor's letter about another invoice says nothing about this claim.
	apart := func(a, b uuid.UUID) bool {
		for _, x := range byCase[a] {
			for _, y := range byCase[b] {
				if conflict(x.Letter, y.Letter) {
					return true
				}
			}
		}
		return false
	}
	// newest is the day of the newest letter of v's case, or from its creditor about what may be the
	// same claim (no conflicting amount or number).
	newest := func(v View) time.Time {
		n := v.day()
		for _, w := range vs {
			if w.Status == StatusDismissed || !w.day().After(n) {
				continue
			}
			if w.CaseID == v.CaseID || sameParty(w.Letter, v.Letter) && !apart(w.CaseID, v.CaseID) {
				n = w.day()
			}
		}
		return n
	}
	out := map[uuid.UUID]outcome{}
	for _, v := range vs {
		if v.Status != StatusDismissed && autoEligible(v.Letter) {
			out[v.ID] = decide(v, byCase[v.CaseID], newest(v), sure[v.ID], today)
		}
	}
	for _, members := range byCase {
		last := members[len(members)-1]
		var paidOn *time.Time
		if o, ok := out[last.ID]; ok {
			if o.status == StatusPaid {
				paidOn = o.on
			}
		} else if last.Status == StatusPaid {
			paidOn = last.StatusOn
		}
		if paidOn == nil {
			continue
		}
		for _, m := range members[:len(members)-1] {
			if !paysToo(last, m) {
				continue
			}
			if o, ok := out[m.ID]; ok && o.status != StatusPaid {
				out[m.ID] = outcome{status: StatusPaid, on: paidOn}
			}
		}
	}
	for i := range ls {
		if o, ok := out[ls[i].ID]; ok {
			apply(&ls[i], o, today, res)
		}
	}
}

// paysToo reports whether the payment that settled the case's newest letter last also settles the
// earlier letter m: m shares a reference or invoice with last, names no amount, or the payment is one
// of m's amounts. A debit found for an amountless reminder (the month's bill) does not pay an older
// Mahnung of another amount. An owner's paid (no payment seen) pays the case.
func paysToo(last, m View) bool {
	p := last.Payment
	if p == nil || last.Status == StatusPaid && !last.StatusAuto {
		return true
	}
	if sharesRef(last.allRefs(), m.allRefs()) || sharesRef(last.InvoiceRefs, m.InvoiceRefs) {
		return true
	}
	if a, ok := last.link(RoleInvoice); ok {
		if b, ok := m.link(RoleInvoice); ok && a.ToID == b.ToID {
			return true
		}
	}
	amounts := claimAmounts(m.Letter, m.invoice())
	return len(amounts) == 0 || slices.ContainsFunc(amounts, p.Amount.Equal)
}

func sameDay(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}

// apply writes the run's outcome on l.
func apply(l *Letter, o outcome, today time.Time, res *CheckResult) {
	switch o.status {
	case StatusOpen:
		if l.Status == StatusOpen {
			return
		}
		l.Status, l.StatusAuto, l.StatusOn, l.StaleReason = StatusOpen, false, nil, ""
		l.TaskDue = nil // open again: a new to-do
		res.Opened++
	case StatusPaid:
		if l.Status == StatusPaid && l.StatusAuto && sameDay(l.StatusOn, o.on) {
			return
		}
		if l.Status != StatusPaid {
			res.Paid++
		}
		l.Status, l.StatusAuto, l.StatusOn, l.StaleReason = StatusPaid, true, o.on, ""
	case StatusStale:
		if l.Status == StatusStale && l.StaleReason == o.reason {
			return
		}
		if l.Status != StatusStale {
			t := today
			l.StatusOn = &t
			res.Stale++
		}
		l.Status, l.StatusAuto, l.StaleReason = StatusStale, true, o.reason
	}
}
