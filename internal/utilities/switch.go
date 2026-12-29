package utilities

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	subsport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Switch states (derived, never stored).
const (
	SwitchInBasicSupply = "in_basic_supply"
	SwitchRequested     = "requested"
	SwitchConfirmed     = "confirmed"
	SwitchSupplying     = "supplying"
	SwitchSettling      = "settling"
	SwitchDone          = "done"
	SwitchCancelled     = "cancelled"
)

// Step states.
const (
	StepWaiting   = "waiting"
	StepDue       = "due"
	StepOverdue   = "overdue"
	StepDone      = "done"
	StepDismissed = "dismissed"
	StepNA        = "n/a"
)

// Step names (the marks' keys).
const (
	StepConfirm       = "confirm"
	StepStart         = "start"
	StepCancelPrev    = "cancel_prev"
	StepReadingNew    = "reading_new"
	StepReadingBasic  = "reading_basic"
	StepFinalBillFrom = "final_bill_from"
	StepFinalLateFrom = "final_bill_late_from"
	StepRefundFrom    = "refund_from"
	StepFinalBillVia  = "final_bill_via"
	StepFinalLateVia  = "final_bill_late_via"
	StepRefundVia     = "refund_via"
	StepBonusNew      = "bonus_new"
	StepBonusOld      = "bonus_old"
	StepReswitch      = "reswitch"
)

// Evidence is a record that shows a step happened.
type Evidence struct {
	Kind string // document | reading | receivable | booking
	ID   uuid.UUID
}

// Step is one computed milestone of a switch, or an alert on a contract.
type Step struct {
	Name       string
	TaskKey    string // the to-do's dedupe key ("" = none; a receivable carries it)
	RecvKey    string // the receivable's source key, when a receivable tracks it
	State      string
	Due        *time.Time
	DoneOn     *time.Time
	ContractID *uuid.UUID
	Escalated  bool
	Evidence   []Evidence
	Title      string
	Notes      string
}

// switchInput is everything a switch's steps are computed from.
type switchInput struct {
	Sw       Switch
	From     *Contract
	Via      *Contract
	To       *Contract
	Readings []Reading // the meter's
	Letters  []Letter  // the letters matched to the meter
	Marks    map[string]StepMark
	Recv     map[string]string // receivable source key → status
	Promos   []subsport.BonusPromo
	Today    time.Time
	Locale   string
	// Law is the household's energy-supply law; without one a switch has no final-bill steps
	// (their deadlines are statutory).
	Law legal
}

func (in switchInput) mark(name string) (StepMark, bool) {
	m, ok := in.Marks[name]
	return m, ok
}

// stateOf is a step's state: dismissed/done first, then waiting until opens, due until due (+grace), overdue.
func stateOf(done, dismissed bool, opens, due time.Time, grace int, today time.Time) string {
	switch {
	case dismissed:
		return StepDismissed
	case done:
		return StepDone
	case today.Before(opens):
		return StepWaiting
	case !today.After(due.AddDate(0, 0, grace)):
		return StepDue
	}
	return StepOverdue
}

func (in switchInput) letterFor(kind string, contract *Contract) *Letter {
	for i := range in.Letters {
		l := in.Letters[i]
		if l.Kind == kind && l.Status != LetterIgnored && contract != nil && l.ContractID != nil && *l.ContractID == contract.ID {
			return &in.Letters[i]
		}
	}
	return nil
}

func readingNear(rs []Reading, d time.Time, days int) *Reading {
	var best *Reading
	for i := range rs {
		diff := dayOf(rs[i].ReadOn).Sub(dayOf(d)).Hours() / 24
		if diff < 0 {
			diff = -diff
		}
		if int(diff) <= days && (best == nil || dayOf(rs[i].ReadOn).Sub(dayOf(d)).Abs() < dayOf(best.ReadOn).Sub(dayOf(d)).Abs()) {
			best = &rs[i]
		}
	}
	return best
}

func ddmm(t time.Time) string { return t.Format("02.01.2006") }

// finalBillSteps are the final bill, its late reminder and the refund of one ending contract.
func (in switchInput) finalBillSteps(c *Contract, bill, late, refund string) []Step {
	if c == nil || !in.Law.ok() {
		return nil
	}
	id := c.ID
	l := in.Locale
	if c.SupplyTo == nil {
		return []Step{{Name: bill, State: StepWaiting, ContractID: &id,
			Title: texts.Message("final_bill_of_s").Sprintf(c.Provider).Pick(i18n.Locale(l))}}
	}
	end := dayOf(*c.SupplyTo)
	due := in.Law.FinalBillDue(end)
	billMark, hasMark := in.mark(bill)
	got := c.FinalBill.On != nil || (hasMark && billMark.DoneOn != nil)
	var ev []Evidence
	if c.FinalBill.DocumentID != nil {
		ev = append(ev, Evidence{Kind: "document", ID: *c.FinalBill.DocumentID})
	}
	// The ParseBill fallback: a final-bill letter matched to the contract whose period ends near the supply end.
	if lt := in.letterFor(LetterFinalBill, c); lt != nil && lt.Facts.Bill != nil && lt.Facts.Bill.PeriodTo != nil &&
		lt.Facts.Bill.PeriodTo.Sub(end).Abs() <= 7*24*time.Hour {
		got = true
		if lt.DocumentID != nil && c.FinalBill.DocumentID == nil {
			ev = append(ev, Evidence{Kind: "document", ID: *lt.DocumentID})
		}
	}
	dismissed := hasMark && billMark.Dismissed
	var doneOn *time.Time
	if c.FinalBill.On != nil {
		doneOn = c.FinalBill.On
	} else if hasMark {
		doneOn = billMark.DoneOn
	}
	s1 := Step{Name: bill, TaskKey: "utilities.final_bill:" + id.String(), Due: &due, DoneOn: doneOn, ContractID: &id, Evidence: ev,
		State: stateOf(got, dismissed, end.AddDate(0, 0, 1), due, 0, in.Today),
		Title: fmt.Sprintf(texts.Message("final_bill_of_s_by_s").Pick(i18n.Locale(l)), c.Provider, ddmm(due)),
		Notes: fmt.Sprintf(texts.Message("supply_ended_on_s_the_final").Pick(i18n.Locale(l)),
			ddmm(end), ddmm(due))}
	lateDue := due.AddDate(0, 0, 1)
	s2 := Step{Name: late, TaskKey: "utilities.final_bill_late:" + id.String(), Due: &lateDue, ContractID: &id,
		State: stateOf(got, dismissed, lateDue, lateDue, 0, in.Today),
		Title: fmt.Sprintf(texts.Message("final_bill_of_s_is_late").Pick(i18n.Locale(l)), c.Provider),
		Notes: texts.Message("the_40c_abs_1_enwg_deadline").Pick(i18n.Locale(l))}
	if s2.State == StepDone {
		s2.State = StepNA
	}
	steps := []Step{s1, s2}
	// The refund: a receivable tracks it.
	rs := Step{Name: refund, RecvKey: "utilities.refund:" + id.String(), ContractID: &id,
		Title: fmt.Sprintf(texts.Message("refund_from_s").Pick(i18n.Locale(l)), c.Provider)}
	switch {
	case c.FinalBill.Balance == nil:
		rs.State = StepWaiting
	case !c.FinalBill.Balance.IsPositive():
		rs.State = StepNA
	default:
		on := in.Today
		if c.FinalBill.On != nil {
			on = *c.FinalBill.On
		}
		d := in.Law.RefundDue(on)
		rs.Due = &d
		st := in.Recv[rs.RecvKey]
		m, ok := in.mark(refund)
		rs.State = stateOf(st == "paid" || (ok && m.DoneOn != nil), st == "dismissed" || st == "written_off" || (ok && m.Dismissed),
			on, d, 0, in.Today)
		rs.Notes = fmt.Sprintf(texts.Message("the_refund_of_s_is_due").Pick(i18n.Locale(l)), money(*c.FinalBill.Balance), ddmm(d))
	}
	return append(steps, rs)
}

// bonusStep tracks a contract's bonus: a receivable utilities.bonus:<contract>, or the subscription promo's own.
func (in switchInput) bonusStep(name string, c *Contract) *Step {
	if c == nil || c.Bonus.Amount == nil {
		return nil
	}
	id := c.ID
	l := in.Locale
	s := Step{Name: name, ContractID: &id, RecvKey: "utilities.bonus:" + id.String(),
		Title: fmt.Sprintf(texts.Message("bonus_of_s_from_s").Pick(i18n.Locale(l)), money(*c.Bonus.Amount), c.Provider)}
	due := bonusDue(*c)
	paid := c.Bonus.PaidOn != nil
	if p := promoOf(c, in.Promos); p != nil {
		s.RecvKey = "subscriptions.promo_bonus:" + p.PromoID.String()
		paid = paid || p.PaidOn != nil
		if due == nil {
			due = p.ExpectedOn
		}
	}
	st := in.Recv[s.RecvKey]
	paid = paid || st == "paid"
	m, ok := in.mark(name)
	if due == nil {
		s.State = StepWaiting
		if paid {
			s.State = StepDone
		}
		return &s
	}
	s.Due = due
	s.DoneOn = c.Bonus.PaidOn
	s.State = stateOf(paid || (ok && m.DoneOn != nil), st == "dismissed" || (ok && m.Dismissed), due.AddDate(0, 0, -7), *due, 14,
		in.Today)
	s.Notes = fmt.Sprintf(texts.Message("the_bonus_is_expected_by_s").Pick(i18n.Locale(l)),
		ddmm(*due))
	return &s
}

// bonusDue is a contract's bonus day: bonus_due_on, else supply start + condition months + 8 weeks.
func bonusDue(c Contract) *time.Time {
	if c.Bonus.DueOn != nil {
		return c.Bonus.DueOn
	}
	if c.SupplyFrom == nil || c.Bonus.Amount == nil {
		return nil
	}
	months := 0
	if c.Bonus.ConditionMonths != nil {
		months = *c.Bonus.ConditionMonths
	}
	d := addMonths(dayOf(*c.SupplyFrom), months).AddDate(0, 0, 56)
	return &d
}

// promoOf is the subscription promo with a bonus of the contract's subscription (nil: none).
func promoOf(c *Contract, promos []subsport.BonusPromo) *subsport.BonusPromo {
	if c == nil || c.SubscriptionID == nil {
		return nil
	}
	for i := range promos {
		if promos[i].SubscriptionID == *c.SubscriptionID {
			return &promos[i]
		}
	}
	return nil
}

// switchSteps computes a switch's milestones on in.Today.
func switchSteps(in switchInput) []Step {
	today := dayOf(in.Today)
	in.Today = today
	l := in.Locale
	sw := in.Sw
	var out []Step
	to := in.To
	if to != nil {
		toID := to.ID
		requested := dayOf(to.CreatedAt)
		if sw.RequestedOn != nil {
			requested = dayOf(*sw.RequestedOn)
		}
		expected := sw.ExpectedStart
		if to.SupplyFrom != nil {
			expected = to.SupplyFrom
		}
		// 1. The new contract's confirmation.
		due := requested.AddDate(0, 0, 14)
		m, ok := in.mark(StepConfirm)
		s := Step{Name: StepConfirm, TaskKey: "utilities.switch:" + sw.ID.String() + ":confirm", Due: &due, DoneOn: to.ConfirmedOn,
			ContractID: &toID,
			State:      stateOf(to.ConfirmedOn != nil || (ok && m.DoneOn != nil), ok && m.Dismissed, due.AddDate(0, 0, -7), due, 0, today),
			Title:      fmt.Sprintf(texts.Message("confirmation_of_the_contract_with_s").Pick(i18n.Locale(l)), to.Provider),
			Notes:      texts.Message("the_new_supplier_must_confirm_the").Pick(i18n.Locale(l))}
		if lt := in.letterFor(LetterContractConfirmation, to); lt != nil && lt.DocumentID != nil {
			s.Evidence = append(s.Evidence, Evidence{Kind: "document", ID: *lt.DocumentID})
		}
		if expected != nil && s.State != StepDone && s.State != StepDismissed && !today.Before(dayOf(*expected).AddDate(0, 0, -7)) {
			s.Escalated = true
			if s.State == StepWaiting {
				s.State = StepDue
			}
		}
		out = append(out, s)
		// 2. The delivery start.
		m, ok = in.mark(StepStart)
		startLetter := in.letterFor(LetterSupplyStart, to)
		s = Step{Name: StepStart, TaskKey: "utilities.switch:" + sw.ID.String() + ":start", ContractID: &toID,
			Title: fmt.Sprintf(texts.Message("start_of_supply_by_s").Pick(i18n.Locale(l)), to.Provider),
			Notes: texts.Message("the_supplier_confirms_the_start_of").Pick(i18n.Locale(l))}
		startDone := (ok && m.DoneOn != nil) || startLetter != nil || (to.SupplyFrom != nil && to.ConfirmedOn != nil && to.Status(today) == StatusActive)
		if startLetter != nil && startLetter.DocumentID != nil {
			s.Evidence = append(s.Evidence, Evidence{Kind: "document", ID: *startLetter.DocumentID})
		}
		if expected == nil {
			s.State = StepWaiting
			if startDone {
				s.State = StepDone
			}
		} else {
			d := dayOf(*expected).AddDate(0, 0, -7)
			s.Due = &d
			s.State = stateOf(startDone, ok && m.Dismissed, d.AddDate(0, 0, -7), d, 0, today)
		}
		out = append(out, s)
		// 3. The previous supply cancelled by the new supplier.
		prev := in.Via
		if prev == nil {
			prev = in.From
		}
		m, ok = in.mark(StepCancelPrev)
		s = Step{Name: StepCancelPrev, TaskKey: "utilities.switch:" + sw.ID.String() + ":cancel_prev"}
		if prev == nil {
			s.State = StepNA
		} else {
			pid := prev.ID
			s.ContractID = &pid
			cancel := in.letterFor(LetterCancellation, prev)
			done := prev.SupplyTo != nil || cancel != nil || (ok && m.DoneOn != nil)
			if cancel != nil && cancel.DocumentID != nil {
				s.Evidence = append(s.Evidence, Evidence{Kind: "document", ID: *cancel.DocumentID})
			}
			s.Title = fmt.Sprintf(texts.Message("cancellation_with_s").Pick(i18n.Locale(l)), prev.Provider)
			s.Notes = texts.Message("on_a_switch_the_new_supplier").Pick(i18n.Locale(l))
			if prev.SupplyType == SupplyBasic {
				s.Notes += texts.Message("the_basic_supply_can_be_cancelled").Pick(i18n.Locale(l))
			}
			if expected == nil {
				s.State = StepWaiting
				if done {
					s.State = StepDone
				}
			} else {
				d := dayOf(*expected).AddDate(0, 0, -3)
				s.Due = &d
				s.State = stateOf(done, ok && m.Dismissed, d.AddDate(0, 0, -7), d, 0, today)
			}
		}
		out = append(out, s)
		// 4. The reading on the first day of the new supply, for both suppliers.
		if to.SupplyFrom != nil {
			d := dayOf(*to.SupplyFrom)
			m, ok = in.mark(StepReadingNew)
			r := readingNear(in.Readings, d, 3)
			s = Step{Name: StepReadingNew, TaskKey: "utilities.reading:" + sw.MeterID.String() + ":" + d.Format(time.DateOnly), Due: &d,
				ContractID: &toID,
				State:      stateOf(r != nil || (ok && m.DoneOn != nil), ok && m.Dismissed, d.AddDate(0, 0, -3), d, 3, today),
				Title:      fmt.Sprintf(texts.Message("meter_reading_on_s").Pick(i18n.Locale(l)), ddmm(d)),
				Notes:      texts.Message("read_the_meter_on_the_switch").Pick(i18n.Locale(l))}
			if r != nil {
				s.DoneOn = &r.ReadOn
				s.Evidence = append(s.Evidence, Evidence{Kind: "reading", ID: r.ID})
			}
			out = append(out, s)
		}
	}
	// 5. The reading at the start of the basic supply (often in the past).
	if v := in.Via; v != nil && v.SupplyFrom != nil {
		d := dayOf(*v.SupplyFrom)
		vid := v.ID
		m, ok := in.mark(StepReadingBasic)
		r := readingNear(in.Readings, d, 7)
		due := d
		if due.Before(today) {
			due = today.AddDate(0, 0, 7)
		}
		s := Step{Name: StepReadingBasic, TaskKey: "utilities.reading:" + sw.MeterID.String() + ":" + d.Format(time.DateOnly), Due: &due,
			ContractID: &vid, State: stateOf(r != nil || (ok && m.DoneOn != nil), ok && m.Dismissed, d.AddDate(0, 0, -3), due, 0, today),
			Title: fmt.Sprintf(texts.Message("reading_at_the_start_of_the").Pick(i18n.Locale(l)), ddmm(d))}
		if r != nil {
			s.DoneOn = &r.ReadOn
			s.Evidence = append(s.Evidence, Evidence{Kind: "reading", ID: r.ID})
		}
		note := texts.Message("send_the_reading_of_that_day").Pick(i18n.Locale(l))
		if r == nil {
			if val, ok := valueAt(usableReadings(in.Readings), d); ok {
				note += fmt.Sprintf(texts.Message("there_is_no_reading_of_that").Pick(i18n.Locale(l)), val.Round(0))
			} else {
				note += texts.Message("without_a_reading_of_that_day").Pick(i18n.Locale(l))
			}
		}
		s.Notes = note
		out = append(out, s)
	}
	// 6–9. Final bills and refunds of the old supplier and of the basic supplier.
	out = append(out, in.finalBillSteps(in.From, StepFinalBillFrom, StepFinalLateFrom, StepRefundFrom)...)
	if in.Via != nil {
		out = append(out, in.finalBillSteps(in.Via, StepFinalBillVia, StepFinalLateVia, StepRefundVia)...)
	}
	// 11–12. Bonuses.
	if s := in.bonusStep(StepBonusNew, to); s != nil {
		out = append(out, *s)
	}
	if in.From != nil && in.From.Bonus.PaidOn == nil {
		if s := in.bonusStep(StepBonusOld, in.From); s != nil {
			out = append(out, *s)
		}
	}
	return out
}

// switchState derives the state of a switch from its contracts and steps.
func switchState(in switchInput, steps []Step) string {
	today := dayOf(in.Today)
	to, via := in.To, in.Via
	switch {
	case to != nil && to.WithdrawnOn != nil:
		return SwitchCancelled
	case to == nil && via != nil && via.Status(today) == StatusActive:
		return SwitchInBasicSupply
	case to == nil:
		return SwitchRequested
	}
	switch to.Status(today) {
	case StatusRequested:
		return SwitchRequested
	case StatusConfirmed:
		return SwitchConfirmed
	}
	open := func(names ...string) bool {
		for _, s := range steps {
			if slices.Contains(names, s.Name) && s.State != StepDone && s.State != StepDismissed && s.State != StepNA {
				return true
			}
		}
		return false
	}
	if open(StepFinalBillFrom, StepFinalBillVia) {
		return SwitchSupplying
	}
	if open(StepRefundFrom, StepRefundVia, StepBonusNew, StepBonusOld) {
		return SwitchSettling
	}
	return SwitchDone
}

// nextStep is the most urgent open step (overdue, then due, then the next waiting one).
func nextStep(steps []Step) *Step {
	rank := map[string]int{StepOverdue: 0, StepDue: 1, StepWaiting: 2}
	var best *Step
	for i := range steps {
		r, ok := rank[steps[i].State]
		if !ok {
			continue
		}
		if best == nil || r < rank[best.State] || (r == rank[best.State] && earlier(steps[i].Due, best.Due)) {
			best = &steps[i]
		}
	}
	return best
}

func earlier(a, b *time.Time) bool {
	if a == nil {
		return false
	}
	return b == nil || a.Before(*b)
}

// ---- contract alerts ----

// alertInput is a contract with what its alerts depend on.
type alertInput struct {
	C Contract
	// ConfirmedSwitch: a switch away from it has a confirmed (or supplying) new contract.
	ConfirmedSwitch bool
	// NewerSwitch: a switch from this contract exists (the reswitch reminder is done).
	NewerSwitch bool
	Prices      []Price
	Today       time.Time
	Locale      string
	// BasicLaw is the shared law text of a price increase (subscriptions' price-right wording), added to the
	// price_change notes of a basic supply only.
	BasicLaw string
	// Law is the household's energy-supply law; without one a contract has no statutory alerts (basic
	// and substitute supply, a price increase's special cancellation, a debit after the end).
	Law legal
}

// contractAlerts are a contract's own to-dos: Grundversorgung, Ersatzversorgung, a price increase with its
// Sonderkündigungsrecht, the reminder to switch again before the minimum term ends, and debits after the end.
func contractAlerts(in alertInput) []Step {
	c := in.C
	today := dayOf(in.Today)
	l := in.Locale
	id := c.ID
	var out []Step
	status := c.Status(today)
	if !in.Law.ok() {
		return reswitchAlert(in, c, status, today)
	}
	if c.SupplyType == SupplyBasic && in.Law.isSupply(SupplyBasic) && status == StatusActive && !in.ConfirmedSwitch {
		due := today.AddDate(0, 0, 3)
		out = append(out, Step{Name: "basic_supply", TaskKey: "utilities.basic_supply:" + id.String(), Due: &due, State: StepDue,
			ContractID: &id,
			Title:      fmt.Sprintf(texts.Message("basic_supply_by_s_an_expensive").Pick(i18n.Locale(l)), c.Provider),
			Notes:      texts.Message("you_are_in_the_basic_supply").Pick(i18n.Locale(l))})
	}
	if c.SupplyType == SupplySubstitute && in.Law.isSupply(SupplySubstitute) && status == StatusActive && c.SupplyFrom != nil {
		due := addMonths(dayOf(*c.SupplyFrom), 3).AddDate(0, 0, -28)
		out = append(out, Step{Name: "substitute_supply", TaskKey: "utilities.substitute_supply:" + id.String(), Due: &due,
			State: stateOf(false, false, dayOf(*c.SupplyFrom), due, 0, today), ContractID: &id,
			Title: fmt.Sprintf(texts.Message("substitute_supply_by_s_pick_a").Pick(i18n.Locale(l)), c.Provider),
			Notes: fmt.Sprintf(texts.Message("the_substitute_supply_ends_by_law").Pick(i18n.Locale(l)),
				ddmm(in.Law.SubstituteEnd(*c.SupplyFrom)))})
	}
	// Price increases.
	ps := slices.Clone(in.Prices)
	slices.SortFunc(ps, func(a, b Price) int { return a.ValidFrom.Compare(b.ValidFrom) })
	for i, p := range ps {
		if p.Cause != CauseAdjustment || i == 0 || status == StatusEnded || status == StatusWithdrawn {
			continue
		}
		prev := ps[i-1]
		if !higher(p, prev) {
			continue
		}
		eff := dayOf(p.ValidFrom)
		due := eff.AddDate(0, 0, -1)
		if p.SpecialUntil != nil {
			due = dayOf(*p.SpecialUntil)
		}
		if due.Before(today.AddDate(0, 0, -30)) {
			continue
		}
		basic := c.SupplyType == SupplyBasic
		notes := fmt.Sprintf(texts.Message("prices_rise_from_s_that_gives").Pick(i18n.Locale(l)), ddmm(eff))
		if basic {
			notes = fmt.Sprintf(texts.Message("basic_supply_prices_rise_from_s").Pick(i18n.Locale(l)), ddmm(eff))
			if in.BasicLaw != "" {
				notes += " " + in.BasicLaw
			}
		}
		if p.NotifiedOn != nil && dayOf(*p.NotifiedOn).After(in.Law.PriceNoticeLatest(eff, basic)) {
			notes += fmt.Sprintf(texts.Message("the_notice_of_s_came_too").Pick(i18n.Locale(l)),
				ddmm(*p.NotifiedOn))
		}
		var ev []Evidence
		if p.DocumentID != nil {
			ev = append(ev, Evidence{Kind: "document", ID: *p.DocumentID})
		}
		out = append(out, Step{Name: "price_change", TaskKey: "utilities.price_change:" + id.String() + ":" + eff.Format(time.DateOnly),
			Due: &due, State: stateOf(false, false, dayOf(p.ValidFrom).AddDate(0, -3, 0), due, 0, today), ContractID: &id, Evidence: ev,
			Title: fmt.Sprintf(texts.Message("s_raises_prices_from_s_special").Pick(i18n.Locale(l)),
				c.Provider, ddmm(eff), ddmm(due)), Notes: notes})
	}
	out = append(out, reswitchAlert(in, c, status, today)...)
	// Debits after the end.
	for _, d := range c.LateDebits {
		due := in.Law.SepaRefundEnd(d.On).AddDate(0, 0, -7)
		on := d.On
		out = append(out, Step{Name: "debit_after_end", TaskKey: "utilities.debit_after_end:" + id.String() + ":" + d.Booking.String(),
			Due: &due, DoneOn: nil, State: stateOf(false, false, on, due, 0, today), ContractID: &id,
			Evidence: []Evidence{{Kind: "booking", ID: d.Booking}},
			Title:    fmt.Sprintf(texts.Message("s_debited_s_after_the_supply").Pick(i18n.Locale(l)), c.Provider, money(d.Amount)),
			Notes: fmt.Sprintf(texts.Message("the_debit_of_s_came_after").Pick(i18n.Locale(l)),
				ddmm(on), ddmm(in.Law.SepaRefundEnd(on)))})
	}
	return out
}

// reswitchAlert is the reminder to switch again before the minimum term ends (after the bonus the tariff is
// dearer): the contract's own term, with or without a law.
func reswitchAlert(in alertInput, c Contract, status string, today time.Time) []Step {
	l := in.Locale
	id := c.ID
	var out []Step
	if c.MinTermUntil != nil && c.SupplyType == SupplyNormal && (status == StatusActive || status == StatusConfirmed) && !in.NewerSwitch {
		end := dayOf(*c.MinTermUntil)
		lastNotice := addMonths(end, -1) // §188 BGB: 31.03 → 29.02, not 02.03
		if c.Notice.Value != nil {
			lastNotice = noticeBefore(end, *c.Notice.Value, c.Notice.Unit)
		}
		due := lastNotice.AddDate(0, 0, -21)
		if !end.Before(today) {
			out = append(out, Step{Name: StepReswitch, TaskKey: "utilities.reswitch:" + id.String() + ":" + end.Format(time.DateOnly),
				Due: &due, State: stateOf(false, false, due.AddDate(0, 0, -14), due, 0, today), ContractID: &id,
				Title: fmt.Sprintf(texts.Message("switch_away_from_s_before_s").Pick(i18n.Locale(l)), c.Provider, ddmm(lastNotice)),
				Notes: fmt.Sprintf(texts.Message("the_minimum_term_ends_on_s").Pick(i18n.Locale(l)),
					ddmm(end), bonusNote(l, c), ddmm(lastNotice))})
		}
	}
	return out
}

// bonusNote is the reswitch note's sentence on the contract's bonus: paid (the tariff is dearer from now on), still
// expected, or nothing without a bonus.
func bonusNote(l string, c Contract) string {
	switch {
	case c.Bonus.Amount == nil:
		return ""
	case c.Bonus.PaidOn != nil:
		return fmt.Sprintf(texts.Message("the_bonus_was_paid_on_s").Pick(i18n.Locale(l)),
			ddmm(*c.Bonus.PaidOn))
	}
	if due := bonusDue(c); due != nil {
		return fmt.Sprintf(texts.Message("the_bonus_of_s_is_expected").Pick(i18n.Locale(l)), money(*c.Bonus.Amount), ddmm(*due))
	}
	return fmt.Sprintf(texts.Message("the_bonus_of_s_is_not").Pick(i18n.Locale(l)), money(*c.Bonus.Amount))
}

func higher(p, prev Price) bool {
	gt := func(a, b *decimal.Decimal) bool { return a != nil && b != nil && a.GreaterThan(*b) }
	return gt(p.UnitPriceCt, prev.UnitPriceCt) || gt(p.BasePriceMonth, prev.BasePriceMonth)
}
