package subscriptions

import (
	"cmp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Shared subscriptions («в складчину», §9.13): the owner of a subscription names the people outside
// the app who share it and how. What each owes follows from the subscription's charges (computed on
// read, never stored); what each paid is the pool's payments: credits the run matched (pool_match.go)
// or a person assigned, cash, and charges a participant paid to the provider themselves.

// Share kinds of a participant.
const (
	ShareEqual   = "equal"   // an equal part of what the percentage and fixed shares leave, like the owner
	SharePercent = "percent" // a percentage of each charge
	ShareFixed   = "fixed"   // a fixed amount per charge
)

// Pool payment kinds and directions.
const (
	PayBank     = "bank"     // a credit on a booking from the participant
	PayCash     = "cash"     // handed over (in: from the participant; out: back to them)
	PayProvider = "provider" // the participant paid a charge to the provider themselves
	DirIn       = "in"
	DirOut      = "out"
)

// maxPoolMembers bounds a pool (a family plan has six seats).
const maxPoolMembers = 20

// PoolMember is a participant besides the owner.
type PoolMember struct {
	ID             uuid.UUID
	SubscriptionID uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	Name           string
	MatchWords     string
	IBANs          []string
	ShareKind      string
	ShareValue     *decimal.Decimal
	// ShareHistory are the earlier shares, oldest first (each in effect up to its Until).
	ShareHistory []poolShareTerm
	JoinedOn     time.Time
	LeftOn       *time.Time
	Position     int
	BehindFor    *time.Time
	// BehindSeq is the episode of the «behind» to-do (its dedupe key): bumped whenever one closes, so
	// the same first unpaid charge behind again opens a new to-do instead of finding the closed one.
	BehindSeq int
}

// poolShareTerm is a share in effect up to and including Until (after the previous one's).
type poolShareTerm struct {
	Until time.Time
	Kind  string
	Value *decimal.Decimal
}

// termsOn is m with the share in effect on day.
func (m PoolMember) termsOn(day time.Time) PoolMember {
	for _, h := range m.ShareHistory {
		if !day.After(h.Until) {
			m.ShareKind, m.ShareValue = h.Kind, h.Value
			break
		}
	}
	return m
}

// shareChange is the share history after m's share becomes kind/value from day from on: what was in
// effect before from stays (the current terms become a history entry up to the day before), later
// history is dropped. A change from the join day or earlier rewrites every charge: no history.
func (m PoolMember) shareChange(from time.Time) []poolShareTerm {
	last := from.AddDate(0, 0, -1)
	if last.Before(m.JoinedOn) {
		return nil
	}
	var out []poolShareTerm
	for _, h := range m.ShareHistory {
		if h.Until.Before(last) {
			out = append(out, h)
			continue
		}
		h.Until = last
		return append(out, h)
	}
	return append(out, poolShareTerm{Until: last, Kind: m.ShareKind, Value: m.ShareValue})
}

// activeOn reports whether m shares the charges of day.
func (m PoolMember) activeOn(day time.Time) bool {
	return !day.Before(m.JoinedOn) && (m.LeftOn == nil || !day.After(*m.LeftOn))
}

// PoolPayment is a stored payment of a pool.
type PoolPayment struct {
	ID             uuid.UUID
	SubscriptionID uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	MemberID       *uuid.UUID
	Kind           string
	Direction      string
	TransactionID  *uuid.UUID
	PaidOn         time.Time
	Amount         decimal.Decimal
	Currency       string
	Note           string
	Manual         bool
	Rejected       bool
	// Read-side: the booking's payer name and account the caller sees ("" when not seen).
	BookingName string
	AccountName string
}

// signed is what the payment adds to its participant's paid total.
func (p PoolPayment) signed() decimal.Decimal {
	if p.Direction == DirOut {
		return p.Amount.Neg()
	}
	return p.Amount
}

// poolCharge is one charge the pool shares: a subscription charge the owner paid, or one a
// participant paid to the provider (PaidBy).
type poolCharge struct {
	ID     uuid.UUID
	On     time.Time
	Amount decimal.Decimal
	Source string // bank | mail | provider
	PaidBy *uuid.UUID
	// Parts is the charge's split: the participants' parts and the owner's.
	Parts     map[uuid.UUID]decimal.Decimal
	OwnerPart decimal.Decimal
}

// splitCharge divides one charge of amount between the owner and the members active that day (with
// the terms in effect that day): fixed shares owe their amount, percentage shares their part; the
// equal shares (the owner is always one) split what is left, and the owner takes the rest, so the
// parts add up to the charge exactly. The percentage parts are cut to the cent with the remaining
// cents going to the largest remainders (never more than their total of the charge); an equal part
// is rounded down when rounding up would leave the owner less than nothing.
func splitCharge(amount decimal.Decimal, active []PoolMember) (map[uuid.UUID]decimal.Decimal, decimal.Decimal) {
	dues := make(map[uuid.UUID]decimal.Decimal, len(active))
	rest := amount
	equal := 1
	hundred := decimal.NewFromInt(100)
	var pct []PoolMember
	pctSum := decimal.Zero
	for _, m := range active {
		switch m.ShareKind {
		case ShareFixed:
			dues[m.ID] = m.ShareValue.Round(2)
			rest = rest.Sub(dues[m.ID])
		case SharePercent:
			pct = append(pct, m)
			pctSum = pctSum.Add(*m.ShareValue)
		default:
			equal++
		}
	}
	if len(pct) > 0 {
		total := amount.Mul(pctSum).Div(hundred).Round(2)
		type rem struct {
			id   uuid.UUID
			frac decimal.Decimal
		}
		rems := make([]rem, len(pct))
		given := decimal.Zero
		for i, m := range pct {
			exact := amount.Mul(*m.ShareValue).Div(hundred)
			cut := exact.RoundFloor(2)
			dues[m.ID] = cut
			given = given.Add(cut)
			rems[i] = rem{m.ID, exact.Sub(cut)}
		}
		slices.SortStableFunc(rems, func(a, b rem) int { return b.frac.Cmp(a.frac) })
		cent := decimal.RequireFromString("0.01")
		for i := 0; given.LessThan(total) && i < len(rems); i++ {
			dues[rems[i].id] = dues[rems[i].id].Add(cent)
			given = given.Add(cent)
		}
		rest = rest.Sub(given)
	}
	left := decimal.Max(rest, decimal.Zero)
	n := decimal.NewFromInt(int64(equal))
	part := left.Div(n).Round(2)
	if part.Mul(decimal.NewFromInt(int64(equal - 1))).GreaterThan(left) {
		part = left.Div(n).RoundFloor(2)
	}
	owner := amount
	for _, m := range active {
		if m.ShareKind != ShareFixed && m.ShareKind != SharePercent {
			dues[m.ID] = part
		}
		owner = owner.Sub(dues[m.ID])
	}
	return dues, owner
}

// poolMemberState is what one participant owes and paid.
type poolMemberState struct {
	Member PoolMember
	// SharePerPeriod is their part of the current price with today's participants (0: not active).
	SharePerPeriod decimal.Decimal
	Due            decimal.Decimal
	Paid           decimal.Decimal
	// Owes = Due − Paid; negative: paid ahead.
	Owes       decimal.Decimal
	LastPaidOn *time.Time
	// PaidUntil is the last day their payments cover (nil: not even the first charge).
	PaidUntil *time.Time
	// PeriodsBehind counts the charges not (fully) covered; PeriodsAhead the whole periods paid ahead.
	PeriodsBehind int
	PeriodsAhead  int
	// FirstUnpaid is the first charge not fully covered.
	FirstUnpaid *time.Time
	// dues are their parts per charge, in date order (for the amount fit of the matching).
	dues []poolDue
}

type poolDue struct {
	On     time.Time
	Amount decimal.Decimal
}

// poolState is the pool computed for one subscription.
type poolState struct {
	Charges  []poolCharge
	Members  []poolMemberState
	OwnerDue decimal.Decimal
	// OwnerShare is the owner's part of the current price.
	OwnerShare decimal.Decimal
	Charged    decimal.Decimal
	Collected  decimal.Decimal
	OwedToMe   decimal.Decimal
	// Currency and Price are what the pool counts in (poolTerms).
	Currency string
	Price    decimal.Decimal
	// HiddenPaid is what the other member's private payments add (in Collected, no history entry).
	HiddenPaid decimal.Decimal
	today      time.Time
}

// poolStart is the first day a pool shares charges: the earliest joined day.
func poolStart(members []PoolMember) (time.Time, bool) {
	if len(members) == 0 {
		return time.Time{}, false
	}
	start := members[0].JoinedOn
	for _, m := range members[1:] {
		if m.JoinedOn.Before(start) {
			start = m.JoinedOn
		}
	}
	return start, true
}

// poolTerms is the currency the pool counts in and the price of one period in it: the
// subscription's, unless its charges are all in another currency (a manual «20 USD» subscription
// the detection attached euro debits to: the money moves in euros), then the latest charge's.
func poolTerms(sub Subscription, charges []Charge) (string, decimal.Decimal) {
	var latest *Charge
	for i := range charges {
		c := &charges[i]
		if c.Currency == "" || c.Currency == sub.Currency || sub.Currency == "" {
			return cmp.Or(sub.Currency, c.Currency, "EUR"), sub.Amount
		}
		if latest == nil || c.ChargedOn.After(latest.ChargedOn) {
			latest = c
		}
	}
	if latest == nil {
		return cmp.Or(sub.Currency, "EUR"), sub.Amount
	}
	return latest.Currency, latest.Amount.Abs()
}

// computePool works out the pool of sub from its charges (the caller's view), the participants
// and the payments (rejected ones are left out): each charge from the first participant's join is
// split between the owner and those active that day.
func computePool(sub Subscription, charges []Charge, members []PoolMember, payments []PoolPayment, today time.Time) poolState {
	return computePoolWith(sub, charges, members, payments, nil, today)
}

// computePoolWith is computePool with the other member's private payments per participant
// (subscription_pool_private_totals: amounts only) counted as paid.
func computePoolWith(sub Subscription, charges []Charge, members []PoolMember, payments []PoolPayment,
	hidden map[uuid.UUID]decimal.Decimal, today time.Time) poolState {
	st := poolState{today: today}
	st.Currency, st.Price = poolTerms(sub, charges)
	start, ok := poolStart(members)
	if !ok {
		return st
	}
	for _, c := range charges {
		if c.ChargedOn.Before(start) || c.Currency != "" && c.Currency != st.Currency {
			continue
		}
		st.Charges = append(st.Charges, poolCharge{ID: c.ID, On: day(c.ChargedOn), Amount: c.Amount.Abs(), Source: c.Source})
	}
	paid := map[uuid.UUID]decimal.Decimal{}
	last := map[uuid.UUID]time.Time{}
	for _, p := range payments {
		if p.Rejected || p.MemberID == nil {
			continue
		}
		if p.Kind == PayProvider {
			id := *p.MemberID
			st.Charges = append(st.Charges, poolCharge{ID: p.ID, On: day(p.PaidOn), Amount: p.Amount, Source: PayProvider, PaidBy: &id})
		} else {
			st.Collected = st.Collected.Add(p.signed())
		}
		paid[*p.MemberID] = paid[*p.MemberID].Add(p.signed())
		if p.Direction == DirIn && (last[*p.MemberID].IsZero() || p.PaidOn.After(last[*p.MemberID])) {
			last[*p.MemberID] = day(p.PaidOn)
		}
	}
	for _, m := range members {
		if x, ok := hidden[m.ID]; ok {
			paid[m.ID] = paid[m.ID].Add(x)
			st.Collected = st.Collected.Add(x)
			st.HiddenPaid = st.HiddenPaid.Add(x)
		}
	}
	slices.SortStableFunc(st.Charges, func(a, b poolCharge) int {
		return cmp.Or(a.On.Compare(b.On), cmp.Compare(a.ID.String(), b.ID.String()))
	})
	states := make([]poolMemberState, len(members))
	for i, m := range members {
		states[i].Member = m
	}
	for ci := range st.Charges {
		c := &st.Charges[ci]
		var active []PoolMember
		for _, m := range members {
			if m.activeOn(c.On) {
				active = append(active, m.termsOn(c.On))
			}
		}
		dues, owner := splitCharge(c.Amount, active)
		c.Parts, c.OwnerPart = dues, owner
		st.OwnerDue = st.OwnerDue.Add(owner)
		st.Charged = st.Charged.Add(c.Amount)
		for i := range states {
			if d, ok := dues[states[i].Member.ID]; ok {
				states[i].Due = states[i].Due.Add(d)
				states[i].dues = append(states[i].dues, poolDue{On: c.On, Amount: d})
			}
		}
	}
	var current []PoolMember
	for _, m := range members {
		if m.activeOn(today) {
			current = append(current, m)
		}
	}
	shares, ownerShare := splitCharge(st.Price, current)
	st.OwnerShare = ownerShare
	next := poolNextCharge(sub, st.Charges, today)
	for i := range states {
		s := &states[i]
		s.SharePerPeriod = shares[s.Member.ID]
		s.Paid = paid[s.Member.ID]
		s.Owes = s.Due.Sub(s.Paid)
		if l, ok := last[s.Member.ID]; ok {
			s.LastPaidOn = &l
		}
		coverage(s, sub.Cadence, next)
		if s.Owes.IsPositive() {
			st.OwedToMe = st.OwedToMe.Add(s.Owes)
		}
	}
	st.Members = states
	return st
}

// poolNextCharge is the day of the next charge the pool expects: the subscription's next charge,
// else one period after the last charge, else today.
func poolNextCharge(sub Subscription, charges []poolCharge, today time.Time) time.Time {
	var last time.Time
	if n := len(charges); n > 0 {
		last = charges[n-1].On
	}
	if sub.NextCharge != nil && day(*sub.NextCharge).After(last) {
		return day(*sub.NextCharge)
	}
	if !last.IsZero() && sub.Cadence.Valid() {
		return sub.Cadence.Next(last, 0)
	}
	return today
}

// coverage fills PaidUntil, PeriodsBehind, PeriodsAhead and FirstUnpaid: the payments cover the
// dues in date order; what is left over covers whole periods ahead at today's share.
func coverage(s *poolMemberState, c Cadence, next time.Time) {
	left := s.Paid
	cent := decimal.RequireFromString("0.01")
	for i, d := range s.dues {
		if left.Add(cent).GreaterThanOrEqual(d.Amount) {
			left = left.Sub(d.Amount)
			continue
		}
		on := d.On
		s.FirstUnpaid = &on
		s.PeriodsBehind = len(s.dues) - i
		if i > 0 {
			u := d.On.AddDate(0, 0, -1)
			s.PaidUntil = &u
		}
		return
	}
	if len(s.dues) == 0 && !s.Paid.IsPositive() {
		return
	}
	if s.Member.LeftOn != nil && !next.Before(*s.Member.LeftOn) {
		u := *s.Member.LeftOn
		s.PaidUntil = &u
		return
	}
	if s.SharePerPeriod.IsPositive() && left.IsPositive() {
		s.PeriodsAhead = int(left.Add(cent).Div(s.SharePerPeriod).IntPart())
	}
	until := next
	for range s.PeriodsAhead {
		if !c.Valid() {
			break
		}
		until = c.Next(until, next.Day())
	}
	u := until.AddDate(0, 0, -1)
	s.PaidUntil = &u
}

// shareAt is m's part of the charge closest before on (the first one when none is before; the
// current share when they owe nothing yet): what one period's transfer from them looks like.
func (s poolMemberState) shareAt(on time.Time) decimal.Decimal {
	out := s.SharePerPeriod
	for i, d := range s.dues {
		if i == 0 || !d.On.After(on.AddDate(0, 0, 31)) {
			out = d.Amount
		}
	}
	return out
}
