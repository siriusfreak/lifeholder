package networth

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ItemKey names an item across kinds.
type ItemKey struct {
	Kind ItemKind
	ID   uuid.UUID
}

// Inputs is everything the net worth is computed from, read in the viewer's scope (RLS already
// hides the spouse's private rows; the filters below keep the intent visible anyway).
type Inputs struct {
	Viewer uuid.UUID
	// Members of the household, the viewer among them.
	Members []Member
	Days    []time.Time
	// Since is the history start: bookings before it are not loaded (instalments due before it
	// count as paid).
	Since    time.Time
	Accounts []finport.AccountBalance
	Bookings []finport.Booking
	// Undisclosed are the per-day sums of the shared accounts' bookings hidden from the viewer: they
	// count in the balance walked back from the bank's figure, nowhere else.
	Undisclosed []finport.UndisclosedDay
	Unreliable  map[uuid.UUID]bool
	Valuations  []investport.Valuation
	Assets      []Asset
	Liabilities []Liability
	Claims      []Claim
	// Shares are the saved splits of household items (missing: equal split).
	Shares map[ItemKey][]Share
	// OptIn are the viewer's own private bank/broker accounts counted in the household view.
	OptIn map[ItemKey]bool
	// FX converts a non-EUR account's balance at the ECB rate of each day (§9.53); an empty table
	// leaves such accounts out (Excluded).
	FX fxport.Table
}

// Item is one line of the net worth with its value on every day of Inputs.Days.
type Item struct {
	Key     ItemKey
	Name    string
	Detail  string
	OwnerID uuid.UUID
	Shared  bool
	// SubKind is the account kind (bank), asset kind or liability kind.
	SubKind string
	// IncludeHousehold: a private item its owner counts in the household view.
	IncludeHousehold bool
	// Covered: a liability an account counted in the viewer's own view already carries (shown, not
	// counted there). CoveredHousehold: the same for the household view — the account is a household
	// one, or the viewer's own opted-in private one. A household liability is covered only by a
	// household account, so both members count it alike.
	Covered          bool
	CoveredHousehold bool
	Estimated        bool
	// CashUnknown: a broker account whose cash is left out — its events carry no deposits or
	// withdrawals, so only the securities are counted (investport.Valuation.CashUnknown).
	CashUnknown bool
	Unreliable  bool
	Values      []decimal.Decimal
	Classes     []Class
	Present     []bool
	Shares      []Share
	// Plan and Payments for liabilities.
	Plan     *Plan
	Payments Payments
	// Currency is a non-EUR bank account's currency ("" for EUR): Values are then the euro
	// equivalents at the ECB rate of each day, Native the balances in the account's currency and
	// Rates the fixings used (§9.53).
	Currency string
	Native   []decimal.Decimal
	Rates    []fxport.Quote
}

// Point is the net worth on one day.
type Point struct {
	Day time.Time
	// Mine is the viewer's private items + their share of household items.
	Mine Totals
	// Shared is every household item at 100 %; OptIn the viewer's opted-in private items.
	Shared Totals
	OptIn  Totals
	// MemberShared is each member's share of the household items (net).
	MemberShared map[uuid.UUID]decimal.Decimal
	// Estimated: a value of the viewer's own view is estimated; HouseholdEstimated the same for
	// the household view only (household items and the viewer's opted-in ones), so a private,
	// not opted-in item never marks the household chart.
	Estimated          bool
	HouseholdEstimated bool
}

// Result is the computed timeline plus the items as of the last day.
type Result struct {
	Items  []Item
	Points []Point
	// Excluded counts accounts left out: no balance reported, or a currency without an ECB rate.
	Excluded int
	// ExcludedNames are those accounts' names, for the page to say which ones.
	ExcludedNames []string
}

// bankClass is the class of a bank account's balance: a card or BNPL account in debt is a
// liability, a savings account savings, anything else cash.
func bankClass(kind string, v decimal.Decimal) Class {
	switch {
	case (kind == "card" || kind == "bnpl") && v.IsNegative():
		return ClassLiabilities
	case kind == "savings":
		return ClassSavings
	}
	return ClassCash
}

// balanceOn is an account's balance at the end of day d: the reported balance with the bookings
// between its date and d added or taken back. Duplicates (§9.15) count in no balance.
func balanceOn(a finport.AccountBalance, bookings []finport.Booking, d time.Time) decimal.Decimal {
	bal := *a.Balance
	at := d
	if a.BalanceAt != nil {
		at = day(*a.BalanceAt)
	}
	for _, b := range bookings {
		if b.AccountID != a.ID || b.CategoryKey == duplicateCategory {
			continue
		}
		bd := day(b.BookingDate)
		switch {
		case bd.After(d) && !bd.After(at):
			bal = bal.Sub(b.Amount)
		case bd.After(at) && !bd.After(d):
			bal = bal.Add(b.Amount)
		}
	}
	return bal
}

// undisclosedOn is what the bookings hidden from the viewer change in a's balance walked back from
// its reported date to the end of day d (balanceOn's walk over their per-day sums).
func undisclosedOn(a finport.AccountBalance, days []finport.UndisclosedDay, d time.Time) decimal.Decimal {
	var shift decimal.Decimal
	at := d
	if a.BalanceAt != nil {
		at = day(*a.BalanceAt)
	}
	for _, u := range days {
		if u.AccountID != a.ID {
			continue
		}
		ud := day(u.Day)
		switch {
		case ud.After(d) && !ud.After(at):
			shift = shift.Sub(u.Amount)
		case ud.After(at) && !ud.After(d):
			shift = shift.Add(u.Amount)
		}
	}
	return shift
}

// AssetValueOn is a manual asset's value at the end of d, and whether it is held then.
func AssetValueOn(a Asset, d time.Time) (decimal.Decimal, bool) {
	d = day(d)
	if a.DisposedOn != nil && !d.Before(day(*a.DisposedOn)) {
		return decimal.Zero, false
	}
	if a.AcquiredOn != nil && d.Before(day(*a.AcquiredOn)) {
		return decimal.Zero, false
	}
	if !a.Linear || a.AcquiredOn == nil || a.PurchasePrice == nil || a.DepreciationYrs <= 0 {
		return a.Value, true
	}
	months := monthsBetween(day(*a.AcquiredOn), d)
	total := a.DepreciationYrs * 12
	if months >= total {
		return decimal.Min(a.ResidualValue, *a.PurchasePrice), true
	}
	loss := a.PurchasePrice.Sub(a.ResidualValue).Mul(decimal.NewFromInt(int64(months))).Div(decimal.NewFromInt(int64(total)))
	v := a.PurchasePrice.Sub(loss).Round(2)
	if v.LessThan(a.ResidualValue) {
		v = a.ResidualValue
	}
	return v, true
}

// monthsBetween counts whole months from a to b (0 when b is before a).
func monthsBetween(a, b time.Time) int {
	m := (b.Year()-a.Year())*12 + int(b.Month()) - int(a.Month())
	if b.Day() < a.Day() {
		m--
	}
	return max(m, 0)
}

// DefaultShares splits an item equally among the members; the remainder of the cents goes to the
// first member (by id).
func DefaultShares(members []Member) []Share {
	if len(members) == 0 {
		return nil
	}
	ids := memberIDs(members)
	n := decimal.NewFromInt(int64(len(ids)))
	each := hundred.Div(n).RoundDown(2)
	out := make([]Share, len(ids))
	rest := hundred
	for i, id := range ids {
		out[i] = Share{UserID: id, Pct: each}
		rest = rest.Sub(each)
	}
	out[0].Pct = out[0].Pct.Add(rest)
	return out
}

func memberIDs(members []Member) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ID)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return ids
}

// Split divides v by the shares to the cent: every part is rounded down to the cent and the
// remaining cents go to the parts in order (largest share first), so the parts always add up to v.
func Split(v decimal.Decimal, shares []Share) map[uuid.UUID]decimal.Decimal {
	out := map[uuid.UUID]decimal.Decimal{}
	if len(shares) == 0 {
		return out
	}
	order := slices.Clone(shares)
	slices.SortStableFunc(order, func(a, b Share) int {
		if c := b.Pct.Cmp(a.Pct); c != 0 {
			return c
		}
		return strings.Compare(a.UserID.String(), b.UserID.String())
	})
	neg := v.IsNegative()
	abs := v.Abs()
	rest := abs
	for _, s := range order {
		part := abs.Mul(s.Pct).Div(hundred).RoundDown(2)
		out[s.UserID] = part
		rest = rest.Sub(part)
	}
	cent := decimal.RequireFromString("0.01")
	for i := 0; rest.IsPositive() && i < 10000; i++ {
		s := order[i%len(order)]
		if s.Pct.IsZero() {
			// A member with 0 % never takes a cent unless everyone has 0 %.
			if !order[0].Pct.IsZero() {
				continue
			}
		}
		out[s.UserID] = out[s.UserID].Add(cent)
		rest = rest.Sub(cent)
	}
	if neg {
		for k, p := range out {
			out[k] = p.Neg()
		}
	}
	return out
}

// sharesFor is the split of a household item: the saved one when it still names exactly the
// current members, else the equal split.
func sharesFor(in Inputs, key ItemKey) []Share {
	saved, ok := in.Shares[key]
	if ok && sameMembers(saved, in.Members) {
		return saved
	}
	return DefaultShares(in.Members)
}

func sameMembers(shares []Share, members []Member) bool {
	if len(shares) != len(members) {
		return false
	}
	for _, m := range members {
		if !slices.ContainsFunc(shares, func(s Share) bool { return s.UserID == m.ID }) {
			return false
		}
	}
	return true
}

// counts reports whether a bank account is valued: it has a reported balance, and a non-EUR one
// has an ECB rate on the last day asked for (§9.53).
func counts(a finport.AccountBalance, in Inputs) bool {
	if a.Balance == nil {
		return false
	}
	if fxport.IsEUR(a.Currency) {
		return true
	}
	if len(in.Days) == 0 {
		return false
	}
	_, ok := in.FX.Rate(a.Currency, day(in.Days[len(in.Days)-1]))
	return ok
}

// Evaluate builds the items and the timeline.
func Evaluate(in Inputs) Result {
	var res Result
	n := len(in.Days)
	newItem := func(key ItemKey, owner uuid.UUID, shared bool) Item {
		it := Item{Key: key, OwnerID: owner, Shared: shared, Values: make([]decimal.Decimal, n), Classes: make([]Class, n),
			Present: make([]bool, n)}
		if shared {
			it.Shares = sharesFor(in, key)
		}
		return it
	}
	visible := func(owner uuid.UUID, shared bool) bool { return shared || owner == in.Viewer }

	for _, a := range in.Accounts {
		if !visible(a.OwnerID, a.Shared) {
			continue
		}
		if !counts(a, in) {
			res.Excluded++
			res.ExcludedNames = append(res.ExcludedNames, a.Name)
			continue
		}
		key := ItemKey{ItemBank, a.ID}
		it := newItem(key, a.OwnerID, a.Shared)
		it.Name, it.Detail, it.SubKind = a.Name, a.BankName, a.Kind
		it.IncludeHousehold = !a.Shared && in.OptIn[key]
		it.Unreliable = in.Unreliable[a.ID]
		foreign := !fxport.IsEUR(a.Currency)
		if foreign {
			it.Currency = fxport.Normalize(a.Currency)
			it.Native, it.Rates = make([]decimal.Decimal, n), make([]fxport.Quote, n)
		}
		for i, d := range in.Days {
			v := balanceOn(a, in.Bookings, day(d)).Add(undisclosedOn(a, in.Undisclosed, day(d)))
			if foreign {
				// Converted at the day's fixing; a day before the first fixing has no value.
				eur, q, ok := in.FX.ToEUR(v, a.Currency, day(d))
				it.Native[i], it.Rates[i] = v, q
				it.Values[i], it.Classes[i], it.Present[i] = eur, bankClass(a.Kind, eur), ok
				continue
			}
			it.Values[i], it.Classes[i], it.Present[i] = v, bankClass(a.Kind, v), true
		}
		res.Items = append(res.Items, it)
	}

	dayIdx := map[time.Time]int{}
	for i, d := range in.Days {
		dayIdx[day(d)] = i
	}
	brokers := map[uuid.UUID]int{}
	for _, v := range in.Valuations {
		shared := v.Visibility == scope.Household
		if !visible(v.OwnerID, shared) {
			continue
		}
		i, ok := dayIdx[day(v.Day)]
		if !ok {
			continue
		}
		idx, seen := brokers[v.AccountID]
		if !seen {
			key := ItemKey{ItemBroker, v.AccountID}
			it := newItem(key, v.OwnerID, shared)
			it.Name, it.Detail = cmp.Or(strings.TrimSpace(v.Label), v.Broker), v.Broker
			it.IncludeHousehold = !shared && in.OptIn[key]
			for j := range it.Classes {
				it.Classes[j] = ClassBroker
			}
			res.Items = append(res.Items, it)
			idx = len(res.Items) - 1
			brokers[v.AccountID] = idx
		}
		it := &res.Items[idx]
		it.Values[i] = it.Values[i].Add(v.Securities).Add(v.Cash)
		it.Present[i] = true
		it.Estimated = it.Estimated || v.PriceMissing || !v.Cash.IsZero()
		it.CashUnknown = it.CashUnknown || v.CashUnknown
	}

	for _, a := range in.Assets {
		if !visible(a.OwnerID, a.Shared) {
			continue
		}
		it := newItem(ItemKey{ItemAsset, a.ID}, a.OwnerID, a.Shared)
		it.Name, it.SubKind, it.IncludeHousehold = a.Name, string(a.Kind), !a.Shared && a.IncludeHousehold
		for i, d := range in.Days {
			v, ok := AssetValueOn(a, d)
			it.Values[i], it.Classes[i], it.Present[i] = v, ClassAssets, ok
		}
		res.Items = append(res.Items, it)
	}

	for _, c := range in.Claims {
		if !visible(c.OwnerID, c.Shared) || !c.Amount.IsPositive() {
			continue
		}
		it := newItem(ItemKey{ItemReceivable, c.ID}, c.OwnerID, c.Shared)
		it.Name, it.SubKind = c.Name, c.Kind
		for i, d := range in.Days {
			d = day(d)
			held := (c.Since == nil || !d.Before(day(*c.Since))) && (c.SettledOn == nil || d.Before(day(*c.SettledOn)))
			if held {
				it.Values[i], it.Present[i] = c.Amount, true
			}
			it.Classes[i] = ClassReceivables
		}
		res.Items = append(res.Items, it)
	}

	plans := map[uuid.UUID]Plan{}
	for _, l := range in.Liabilities {
		plans[l.ID] = BuildPlan(l)
	}
	payments := MatchPayments(in.Liabilities, plans, in.Bookings, in.Since)
	counted := map[uuid.UUID]finport.AccountBalance{}
	for _, a := range in.Accounts {
		if visible(a.OwnerID, a.Shared) && counts(a, in) {
			counted[a.ID] = a
		}
	}
	for _, l := range in.Liabilities {
		if !visible(l.OwnerID, l.Shared) {
			continue
		}
		it := newItem(ItemKey{ItemLiability, l.ID}, l.OwnerID, l.Shared)
		it.Name, it.Detail, it.SubKind = l.Name, l.Creditor, string(l.Kind)
		it.IncludeHousehold = !l.Shared && l.IncludeHousehold
		if l.AccountID != nil {
			if acc, ok := counted[*l.AccountID]; ok {
				optedIn := acc.OwnerID == in.Viewer && in.OptIn[ItemKey{ItemBank, acc.ID}]
				if l.Shared {
					it.Covered, it.CoveredHousehold = acc.Shared, acc.Shared
				} else {
					it.Covered, it.CoveredHousehold = true, acc.Shared || optedIn
				}
			}
		}
		plan := plans[l.ID]
		it.Plan, it.Payments = &plan, payments[l.ID]
		for i, d := range in.Days {
			bal, ok := l.BalanceOn(plan, it.Payments, d)
			it.Values[i], it.Classes[i], it.Present[i] = bal.Neg(), ClassLiabilities, ok
		}
		res.Items = append(res.Items, it)
	}

	res.Points = make([]Point, n)
	for i, d := range in.Days {
		p := Point{Day: day(d), MemberShared: map[uuid.UUID]decimal.Decimal{}}
		for _, m := range in.Members {
			p.MemberShared[m.ID] = decimal.Zero
		}
		for _, it := range res.Items {
			if !it.Present[i] {
				continue
			}
			v, c := it.Values[i], it.Classes[i]
			switch {
			case it.Shared:
				if it.Covered {
					continue
				}
				p.Shared.add(c, v)
				parts := Split(v, it.Shares)
				p.Mine.add(c, parts[in.Viewer])
				// Values are signed (a liability is negative), so the parts add up to each member's net.
				for id, part := range parts {
					p.MemberShared[id] = p.MemberShared[id].Add(part)
				}
				p.Estimated = p.Estimated || it.Estimated
				p.HouseholdEstimated = p.HouseholdEstimated || it.Estimated
			case it.OwnerID == in.Viewer:
				if !it.Covered {
					p.Mine.add(c, v)
					p.Estimated = p.Estimated || it.Estimated
				}
				if it.IncludeHousehold && !it.CoveredHousehold {
					p.OptIn.add(c, v)
					p.HouseholdEstimated = p.HouseholdEstimated || it.Estimated
				}
			}
		}
		res.Points[i] = p
	}
	return res
}
