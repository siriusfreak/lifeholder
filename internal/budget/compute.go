package budget

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// spend is one booking as the budget counts it: Amount is positive for spending, negative for money
// back (a refund in the same category lowers the spending). View says which envelopes may see it.
type spend struct {
	ID uuid.UUID
	// Part is the part of a split booking (finance §9.47; 0 for a booking that is not split): every
	// part counts on its own, in its own category.
	Part     int
	Day      time.Time
	Amount   decimal.Decimal
	Category string
	OwnerID  uuid.UUID
	Account  uuid.UUID
	Shared   bool
	// Person is the member a split part is named for (uuid.Nil: the household's / the owner's): it
	// is that member's spending, never a household envelope's.
	Person uuid.UUID
	View   view
}

// key identifies the row's booking part (a booking's household and personal rows share it).
type spendKey struct {
	id   uuid.UUID
	part int
}

func (s spend) key() spendKey { return spendKey{s.ID, s.Part} }

// view separates the two ways a booking on a shared account is counted. Household envelopes count
// shared bookings as booked (both members must compute the same figure, and a story netting them may
// be private to one member, §9.17); the viewer's own envelopes and allowance count a booking as the
// viewer's stories net it.
type view uint8

const (
	viewBoth      view = iota // counted the same way everywhere
	viewPersonal              // the viewer's own envelopes and allowance only
	viewHousehold             // household envelopes only
)

// spends turns finance's bookings into spending rows: transfers between own accounts (pairs, pot
// moves), duplicates, income, money lent to a person and its repayment (stories, §9.17) count
// nowhere; a non-EUR booking counts at the ECB rate of its booking day (§9.53; without a rate it
// counts nowhere). A refund or reimbursement a story nets against its purchase counts in the
// purchase's category and account (when the purchase is among the rows) — in the personal view only:
// a shared booking a story touches also gets a household row as booked, and a private refund never
// reaches a household envelope.
func spends(rows, anchors []finport.Outflow, fx fxport.Table) []spend {
	rows, anchors = inEUR(rows, fx), inEUR(anchors, fx)
	byID := make(map[uuid.UUID]finport.Outflow, len(rows)+len(anchors))
	for _, r := range anchors {
		byID[r.ID] = r
	}
	for _, r := range rows {
		byID[r.ID] = r
	}
	out := make([]spend, 0, len(rows))
	for _, r := range rows {
		if r.IsTransfer {
			continue
		}
		// Money in that nobody categorised (a friend paying back, an unknown credit) is no refund
		// of any spending: counted as «other», it made the allowance's spending negative and the
		// forecast plan more than its limit.
		if r.CategoryKey == "" && len(r.Parts) == 0 && r.StoryNet == "" && r.Amount.IsPositive() {
			continue
		}
		// A split booking (§9.47) counts part by part; a booking a story nets counts as a whole.
		if len(r.Parts) > 0 && r.StoryNet == "" {
			for i, p := range r.Parts {
				s := spend{ID: r.ID, Part: i + 1, Day: civil(r.BookingDate), Amount: p.Amount.Neg(), Category: p.CategoryKey,
					OwnerID: r.OwnerID, Account: r.AccountID, Shared: r.Shared, View: viewBoth}
				// Only a shared booking's part is attributed to a member: a private booking is its
				// owner's spending whoever the item was for.
				if r.Shared {
					s.Person = p.PersonID
				} else {
					s.View = viewPersonal
				}
				if spendingCategory(s.Category) {
					out = append(out, s)
				}
			}
			continue
		}
		own := spend{ID: r.ID, Day: civil(r.BookingDate), Amount: r.Amount.Neg(), Category: r.CategoryKey,
			OwnerID: r.OwnerID, Account: r.AccountID, Shared: r.Shared}
		if own.Category == "" {
			own.Category = "other.misc"
		}
		personal := viewPersonal
		if r.Shared {
			if r.StoryNet == "" {
				personal = viewBoth
			} else if spendingCategory(own.Category) {
				hh := own
				hh.View = viewHousehold
				out = append(out, hh)
			}
		}
		if r.StoryNet == finport.StoryNetNone {
			continue
		}
		s := own
		s.View = personal
		if r.StoryNet == finport.StoryNetPurchase {
			if a, ok := byID[r.StoryAnchor]; ok && a.ID != r.ID {
				s.Category, s.Account, s.OwnerID, s.Shared = a.CategoryKey, a.AccountID, a.OwnerID, a.Shared
				if s.Category == "" {
					s.Category = "other.misc"
				}
			}
		}
		if !spendingCategory(s.Category) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// inEUR converts non-EUR bookings (and their split parts) at the ECB rate of the booking day and
// drops those without a rate; EUR bookings pass unchanged.
func inEUR(rows []finport.Outflow, fx fxport.Table) []finport.Outflow {
	out := make([]finport.Outflow, 0, len(rows))
	for _, r := range rows {
		if fxport.IsEUR(r.Currency) {
			out = append(out, r)
			continue
		}
		amounts := make([]decimal.Decimal, len(r.Parts))
		for i, p := range r.Parts {
			amounts[i] = p.Amount
		}
		eur, parts, _, ok := fx.SplitToEUR(r.Amount, amounts, r.Currency, r.BookingDate)
		if !ok {
			continue
		}
		r.Amount, r.Currency = eur, "EUR"
		if len(r.Parts) > 0 {
			r.Parts = slices.Clone(r.Parts)
			for i := range r.Parts {
				r.Parts[i].Amount = parts[i]
			}
		}
		out = append(out, r)
	}
	return out
}

// spendingCategory reports whether a category is spending at all: not income, not a transfer.
func spendingCategory(key string) bool {
	return !strings.HasPrefix(key, "income") && !strings.HasPrefix(key, "transfers")
}

// inCategory reports whether a booking's category falls under the envelope's key (a top-level key
// covers its children).
func inCategory(envelope, booking string) bool {
	return booking == envelope || strings.HasPrefix(booking, envelope+".")
}

// counts reports whether a spending row may count for an envelope as the viewer sees it (before
// attribution: a row counts in one envelope at most).
func (e Envelope) counts(viewer uuid.UUID, s spend) bool {
	if !inCategory(e.CategoryKey, s.Category) {
		return false
	}
	if e.Visibility == scope.Household {
		return e.Source == SourceShared && s.View != viewPersonal && s.Shared && s.Person == uuid.Nil
	}
	if s.View == viewHousehold || e.OwnerID != viewer || (s.Person != uuid.Nil && s.Person != e.OwnerID) {
		return false
	}
	switch e.Source {
	case SourceShared:
		return s.Shared
	case SourceMine:
		return s.OwnerID == e.OwnerID && !s.Shared
	}
	return true
}

// claims says, per spending row, the one envelope it counts in (uuid.Nil: none) and whether the
// allowance may still count it.
type claims struct {
	env  []uuid.UUID
	free []bool
}

// attribute counts every booking once: household envelopes take the shared bookings first (the same
// for both members), then the viewer's private envelopes take what is left; among candidates the
// most specific category key wins (shopping.clothes before shopping), then the narrower source
// (shared, mine, all). The allowance counts only what no envelope took.
func attribute(envs []Envelope, viewer uuid.UUID, rows []spend) claims {
	c := claims{env: make([]uuid.UUID, len(rows)), free: make([]bool, len(rows))}
	byHousehold := map[spendKey]bool{}
	pick := func(s spend, household bool) uuid.UUID {
		var best *Envelope
		for i := range envs {
			e := &envs[i]
			if (e.Visibility == scope.Household) != household || !e.counts(viewer, s) {
				continue
			}
			if best == nil || moreSpecific(*e, *best) {
				best = e
			}
		}
		if best == nil {
			return uuid.Nil
		}
		return best.ID
	}
	for i, s := range rows {
		if s.View == viewPersonal {
			continue
		}
		if id := pick(s, true); id != uuid.Nil {
			c.env[i] = id
			byHousehold[s.key()] = true
		}
	}
	for i, s := range rows {
		if s.View == viewHousehold || c.env[i] != uuid.Nil || byHousehold[s.key()] {
			continue
		}
		c.env[i] = pick(s, false)
		c.free[i] = c.env[i] == uuid.Nil
	}
	return c
}

var sourceRank = map[string]int{SourceShared: 0, SourceMine: 1, SourceAll: 2}

func moreSpecific(a, b Envelope) bool {
	da, db := strings.Count(a.CategoryKey, "."), strings.Count(b.CategoryKey, ".")
	if da != db {
		return da > db
	}
	if sourceRank[a.Source] != sourceRank[b.Source] {
		return sourceRank[a.Source] < sourceRank[b.Source]
	}
	return a.ID.String() < b.ID.String()
}

// maxRolloverPeriods bounds how many earlier periods a rollover carries.
const maxRolloverPeriods = 12

// rolloverStart is the first period an envelope's rollover reads.
func rolloverStart(e Envelope, rule Rule, p Period) Period {
	sinceStart := rule.PeriodAt(e.Since).Start
	first := p
	for range maxRolloverPeriods {
		prev := rule.Prev(first)
		if prev.Start.Before(sinceStart) {
			break
		}
		first = prev
	}
	return first
}

// payingLookback is how far back the paying account of an envelope is chosen from.
const payingLookback = 90

// envelopeStatus computes an envelope in period p from the spending rows (which must cover the
// rollover periods and the paying-account lookback) and their attribution.
func envelopeStatus(e Envelope, rule Rule, p Period, rows []spend, c claims, today time.Time) EnvelopeStatus {
	st := EnvelopeStatus{Envelope: e}
	mine := func(i int) bool { return c.env[i] == e.ID }
	if e.Rollover {
		for q := rolloverStart(e, rule, p); q.Start.Before(p.Start); q = rule.Next(q) {
			st.Carry = st.Carry.Add(e.Amount.Sub(sumIn(rows, mine, q)))
		}
	}
	st.Limit = e.Amount.Add(st.Carry)
	st.Spent = sumIn(rows, mine, p)
	st.Remaining = st.Limit.Sub(st.Spent)
	st.Percent, st.Level = usage(st.Spent, st.Limit)
	st.PayingAccount = payingAccount(rows, mine, today)
	return st
}

func sumIn(rows []spend, sel func(int) bool, p Period) decimal.Decimal {
	var t decimal.Decimal
	for i, s := range rows {
		if p.Contains(s.Day) && sel(i) {
			t = t.Add(s.Amount)
		}
	}
	return t
}

// usage is spent / limit as a whole percent and its level (a limit at or below zero is over as soon
// as anything is spent).
func usage(spent, limit decimal.Decimal) (int, string) {
	if !limit.IsPositive() {
		if spent.IsPositive() || limit.IsNegative() {
			return 100, LevelOver
		}
		return 0, LevelOK
	}
	pct := int(spent.Mul(decimal.NewFromInt(100)).Div(limit).Floor().IntPart())
	pct = max(pct, 0)
	switch {
	case pct >= 100:
		return pct, LevelOver
	case pct >= WarnPercent:
		return pct, LevelWarn
	}
	return pct, LevelOK
}

// payingAccount is the account with the most spending of the selected rows in the last 90 days.
func payingAccount(rows []spend, sel func(int) bool, today time.Time) *uuid.UUID {
	since := today.AddDate(0, 0, -payingLookback)
	sums := map[uuid.UUID]decimal.Decimal{}
	for i, s := range rows {
		if s.Day.Before(since) || s.Day.After(today) || !s.Amount.IsPositive() || !sel(i) {
			continue
		}
		sums[s.Account] = sums[s.Account].Add(s.Amount)
	}
	if len(sums) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(sums))
	for id := range sums {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int {
		return cmp.Or(sums[b].Cmp(sums[a]), strings.Compare(a.String(), b.String()))
	})
	return &ids[0]
}

// allowanceCounts reports whether a row counts against the viewer's allowance: spending on their
// own private accounts (the chosen ones, else all) and split parts named for them on a shared
// account, that no envelope took, savings excluded.
func allowanceCounts(a Allowance, viewer uuid.UUID, s spend, free bool) bool {
	if !free || s.View == viewHousehold || strings.HasPrefix(s.Category, "savings") {
		return false
	}
	// A split part named for the viewer on a shared account is theirs (§9.47); one named for the
	// other member never is.
	if s.Person != uuid.Nil {
		return s.Person == viewer && s.Shared
	}
	if s.Shared || s.OwnerID != viewer {
		return false
	}
	return len(a.AccountIDs) == 0 || slices.Contains(a.AccountIDs, s.Account)
}

func allowanceStatus(a Allowance, viewer uuid.UUID, rows []spend, c claims, p Period, today time.Time) AllowanceStatus {
	st := AllowanceStatus{Allowance: a}
	sel := func(i int) bool { return allowanceCounts(a, viewer, rows[i], c.free[i]) }
	// Refunds may outweigh the period's spending; the allowance then has nothing spent, never
	// less (its remaining is not more than its amount).
	st.Spent = decimal.Max(sumIn(rows, sel, p), decimal.Zero)
	st.Remaining = a.Amount.Sub(st.Spent)
	st.Percent, st.Level = usage(st.Spent, a.Amount)
	st.PayingAccount = payingAccount(rows, sel, today)
	return st
}

// monthsUntil is the number of whole months from today's month to the target's, at least 1 while
// the target lies ahead (a target later in the month still leaves this month), 0 once it is past.
func monthsUntil(today, target time.Time) int {
	if target.Before(today) {
		return 0
	}
	n := (target.Year()-today.Year())*12 + int(target.Month()) - int(today.Month())
	if target.Day() >= today.Day() {
		n++
	}
	return max(n, 1)
}

// potStatus computes a pot's progress from what it holds.
func potStatus(p Pot, saved decimal.Decimal, known bool, today time.Time) PotStatus {
	st := PotStatus{Pot: p, Saved: saved, SavedKnown: known}
	if known && p.Target.IsPositive() {
		pct := saved.Mul(decimal.NewFromInt(100)).Div(p.Target).Floor().IntPart()
		st.Progress = int(min(max(pct, 0), 100))
	}
	rest := p.Target.Sub(saved)
	st.Done = known && !rest.IsPositive()
	if st.Done || p.Archived {
		st.MonthlyNeed = decimal.Zero
		return st
	}
	if p.TargetDate != nil {
		n := monthsUntil(today, civil(*p.TargetDate))
		st.MonthsLeft = &n
		switch {
		case !known:
		case n == 0:
			st.MonthlyNeed = rest
		default:
			st.MonthlyNeed = rest.Div(decimal.NewFromInt(int64(n))).RoundUp(2)
		}
		return st
	}
	if p.Monthly != nil {
		st.MonthlyNeed = *p.Monthly
		if known && rest.LessThan(st.MonthlyNeed) {
			st.MonthlyNeed = rest
		}
	}
	return st
}
