package forecast

import (
	"cmp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	recport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DefaultHorizon is how many days the forecast looks ahead.
const DefaultHorizon = 90

// Account kinds (finance's accounts.kind).
const (
	kindChecking = "checking"
	kindSavings  = "savings"
	kindCard     = "card"
	kindWallet   = "wallet"
	kindBNPL     = "bnpl"
)

// duplicateCategory marks a booking stored twice (§9.15): it counts in no balance.
const duplicateCategory = "transfers.duplicate"

// PrepaymentNotice is a Vorauszahlungsbescheid visible to the caller (the documents adapter
// recognises it): the calendar years it sets Einkommensteuer-Vorauszahlungen for.
type PrepaymentNotice struct {
	DocumentID uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Years      []int
}

// Inputs is everything one forecast is computed from, all read in the viewer's scope.
type Inputs struct {
	Viewer  uuid.UUID
	Today   time.Time // the household's calendar day, 00:00 UTC
	Horizon int       // days ahead (default DefaultHorizon)
	Scope   ListScope

	Accounts      []finport.AccountBalance
	Bookings      []finport.Booking
	Salary        []payport.SalaryMatch
	Subscriptions []subport.PlannedSubscription
	Invoices      []finport.OpenInvoice
	Prepayments   []PrepaymentNotice
	// Receivables are the expected money owed to the viewer's household (receivables/port).
	Receivables []recport.Receivable
	// Planned is the budget's planned spend (envelopes, allowance, pot contributions).
	Planned []budgetport.PlannedSpend
	// Thresholds are the viewer's own settings per account (absent: the default).
	Thresholds map[uuid.UUID]decimal.Decimal
	// Unreliable are the accounts whose bank feed is stale or drifting (finance/port.FeedHealth,
	// §9.24), with that status: their balance is not projected from (no points, no warning).
	Unreliable map[uuid.UUID]string
	// FX converts payments and accounts in other currencies at the latest ECB fixing (§9.53);
	// empty: they stay out, as before.
	FX fxport.Table
	// Calendar is the viewer's household's calendar (ADR 0005): pay days and the prepayment days
	// move off its days off. nil: the installation default (region.Default).
	Calendar region.Calendar
}

// calendar is in's calendar, the installation default when it has none.
func (in Inputs) calendar() region.Calendar {
	if in.Calendar == nil {
		return region.Default().Calendar
	}
	return in.Calendar
}

// Compute builds the forecast. It is pure: the same inputs give the same answer.
func Compute(in Inputs) Forecast {
	if in.Horizon <= 0 {
		in.Horizon = DefaultHorizon
	}
	if in.Scope == "" {
		in.Scope = ListAll
	}
	today := day(in.Today)
	until := today.AddDate(0, 0, in.Horizon)
	accounts := map[uuid.UUID]finport.AccountBalance{}
	for _, a := range in.Accounts {
		accounts[a.ID] = a
	}
	byID := map[uuid.UUID]finport.Booking{}
	for _, b := range in.Bookings {
		byID[b.ID] = b
	}
	natives := toEURSources(&in, today)
	defaults := defaultAccounts(in.Accounts, in.Bookings, today)
	c := collector{today: today, until: until, accounts: accounts, defaults: defaults,
		sharedDefault: sharedDefault(in.Accounts, in.Bookings, today)}

	// Order is priority: a later source's item that repeats an earlier one is dropped (dedupe).
	cal := in.calendar()
	c.add(salaryItems(cal, in.Salary, byID, in.Bookings, today, until))
	subs := subscriptionItems(in.Subscriptions, today, until)
	c.add(subs)
	c.add(invoiceItems(in.Invoices, subs, in.Viewer, today, until))
	c.add(prepaymentItems(cal, in.Prepayments, in.Bookings, accounts, today, until))
	c.add(klarnaItems(in.Bookings, accounts, today, until))
	c.add(receivableItems(in.Receivables, today, until))
	// Planned spend last and never a repeat: a weekly budget share is no other source's payment.
	c.add(plannedItems(in.Planned))
	markForeign(c.items, natives)

	f := Forecast{Today: today, Until: until}
	keep := scopeFilter(in.Scope, in.Viewer)
	for _, it := range c.items {
		if it.AccountID != nil {
			a := accounts[*it.AccountID]
			if !keep(a.OwnerID, a.Shared) || (in.Scope == ListHousehold && !it.Shared) {
				continue
			}
		} else if !keep(it.OwnerID, it.Shared) {
			continue
		}
		f.Items = append(f.Items, it)
		if it.offView {
			continue
		}
		if it.Amount.IsPositive() {
			f.In = f.In.Add(it.Amount)
		} else {
			f.Out = f.Out.Add(it.Amount)
		}
	}
	slices.SortStableFunc(f.Items, func(a, b Item) int {
		return cmp.Or(a.Date.Compare(b.Date), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Label, b.Label))
	})

	days := in.Horizon + 1
	total := make([]decimal.Decimal, days)
	// effect sums each item's euros into the total, so a view can take an item out of it again.
	effect := make([]*decimal.Decimal, len(f.Items))
	addEffect := func(i int, eur decimal.Decimal) {
		if effect[i] == nil {
			effect[i] = &decimal.Decimal{}
		}
		*effect[i] = effect[i].Add(eur)
	}
	bnpl := bnplAccounts(in.Accounts, keep)
	for _, a := range in.Accounts {
		if !keep(a.OwnerID, a.Shared) {
			continue
		}
		af := AccountForecast{ID: a.ID, OwnerID: a.OwnerID, Name: a.Name, BankName: a.BankName, IBANTail: a.IBANTail,
			Kind: a.Kind, Currency: a.Currency, Shared: a.Shared, Balance: a.Balance, BalanceAt: a.BalanceAt,
			FeedHealth: in.Unreliable[a.ID]}
		if t, ok := in.Thresholds[a.ID]; ok {
			af.Threshold, af.ThresholdSet = &t, true
		} else if a.Kind == kindChecking || a.Kind == kindSavings {
			z := decimal.Zero
			af.Threshold = &z
		}
		// A stale or drifting feed: the stored balance may be days old or miss bookings, so the
		// forecast refuses to project from it (and warns about nothing) until the feed is healthy.
		if a.Balance != nil && af.FeedHealth == "" {
			// Bookings after the bank's balance date (a statement import) carry it to today.
			start := balanceOn(a, in.Bookings, today)
			af.Now = &start
			// A non-EUR account enters the euro total at the latest fixing (without one it stays out).
			_, rate, inTotal := in.FX.ToEUR(decimal.Zero, a.Currency, today)
			toEUR := func(v decimal.Decimal) decimal.Decimal {
				if rate.Day.IsZero() {
					return v
				}
				return v.Div(rate.PerEUR).Round(2)
			}
			af.Points = project(start, today, days, f.Items, func(i int, it Item) (decimal.Decimal, bool) {
				v, ok := projectOn(a, it, in, bnpl, today)
				if ok && inTotal && i < len(effect) && dayIndex(it.Date, today) < days {
					addEffect(i, toEUR(v))
				}
				return v, ok
			})
			af.End = af.Points[len(af.Points)-1].Balance
			af.Min, af.MinOn = af.Points[0].Balance, af.Points[0].Date
			if inTotal {
				f.Now = f.Now.Add(toEUR(start))
			}
			for i, p := range af.Points {
				if inTotal {
					total[i] = total[i].Add(toEUR(p.Balance))
				}
				if p.Balance.LessThan(af.Min) {
					af.Min, af.MinOn = p.Balance, p.Date
				}
			}
			// The default threshold warns the account's owner only, and only in a view of everything
			// they see: income another view leaves out (a private salary on a shared account, hidden
			// from the spouse and from the shared view) would otherwise show a shortfall that is not
			// there. A member who set their own threshold on a shared account asked to be warned.
			if af.Threshold != nil && (a.OwnerID == in.Viewer || af.ThresholdSet) && in.Scope != ListHousehold {
				for _, p := range af.Points {
					if p.Balance.LessThan(*af.Threshold) {
						f.Warnings = append(f.Warnings, Warning{AccountID: a.ID, Name: a.Name, Date: p.Date, Balance: p.Balance,
							Threshold: *af.Threshold, Min: af.Min, MinOn: af.MinOn})
						break
					}
				}
			}
		}
		f.Accounts = append(f.Accounts, af)
	}
	loose := project(decimal.Zero, today, days, f.Items, func(i int, it Item) (decimal.Decimal, bool) {
		ok := it.AccountID == nil && !it.offView
		if ok && dayIndex(it.Date, today) < days {
			addEffect(i, it.Amount)
		}
		return it.Amount, ok
	})
	for i := range f.Items {
		f.Items[i].TotalEffect = effect[i]
		// Expected today or overdue: not on the accounts yet, it moves the line from today on.
		if e := effect[i]; e != nil && dayIndex(f.Items[i].Date, today) == 0 {
			if e.IsPositive() {
				f.DueIn = f.DueIn.Add(*e)
			} else {
				f.DueOut = f.DueOut.Add(*e)
			}
		}
	}
	for i := range total {
		f.Total = append(f.Total, Point{Date: today.AddDate(0, 0, i), Balance: total[i].Add(loose[i].Balance)})
	}
	f.Yearly = yearlyPlan(in.Subscriptions, today, keep, accounts, in.Scope)
	return f
}

// project walks a balance over days, adding the selected items' deltas on their day (overdue ones
// today).
func project(start decimal.Decimal, today time.Time, days int, items []Item, sel func(int, Item) (decimal.Decimal, bool)) []Point {
	deltas := make([]decimal.Decimal, days)
	for n, it := range items {
		amt, ok := sel(n, it)
		if !ok {
			continue
		}
		i := dayIndex(it.Date, today)
		if i < days {
			deltas[i] = deltas[i].Add(amt)
		}
	}
	out := make([]Point, days)
	bal := start
	for i := range days {
		bal = bal.Add(deltas[i])
		out[i] = Point{Date: today.AddDate(0, 0, i), Balance: bal}
	}
	return out
}

// dayIndex is the day of the horizon an item moves a balance on (an overdue one today).
func dayIndex(d, today time.Time) int { return max(int(d.Sub(today).Hours()/24), 0) }

// projectOn is what an item moves account a by, in a's currency: its own amount when it is booked
// there, the instalment paying the Klarna debt down when a is its owner's BNPL account.
func projectOn(a finport.AccountBalance, it Item, in Inputs, bnpl map[uuid.UUID]uuid.UUID, today time.Time) (decimal.Decimal, bool) {
	switch {
	case it.AccountID != nil && *it.AccountID == a.ID:
		return inAccountCurrency(it, it.Amount, a, in.FX, today)
	case it.Kind == KindKlarna && !it.offView && bnpl[it.OwnerID] == a.ID:
		// The instalment leaves the bank account and pays the Klarna debt down by as much:
		// money moving between own accounts, not spending.
		return inAccountCurrency(it, it.Amount.Neg(), a, in.FX, today)
	}
	return decimal.Zero, false
}

// bnplAccounts picks, per owner, the Klarna (BNPL) account in view that instalments pay down: the
// owner's own (lowest id), else the only one in view.
func bnplAccounts(accounts []finport.AccountBalance, keep func(uuid.UUID, bool) bool) map[uuid.UUID]uuid.UUID {
	var seen []finport.AccountBalance
	for _, a := range accounts {
		if a.Kind == kindBNPL && a.Balance != nil && keep(a.OwnerID, a.Shared) {
			seen = append(seen, a)
		}
	}
	slices.SortFunc(seen, func(a, b finport.AccountBalance) int { return cmp.Compare(a.ID.String(), b.ID.String()) })
	out := map[uuid.UUID]uuid.UUID{}
	for _, a := range seen {
		if _, ok := out[a.OwnerID]; !ok {
			out[a.OwnerID] = a.ID
		}
	}
	if len(seen) == 1 {
		for _, a := range accounts {
			if _, ok := out[a.OwnerID]; !ok {
				out[a.OwnerID] = seen[0].ID
			}
		}
	}
	return out
}

// scopeFilter keeps an account (or an item without one) by its owner and visibility.
func scopeFilter(ls ListScope, viewer uuid.UUID) func(owner uuid.UUID, shared bool) bool {
	return func(owner uuid.UUID, shared bool) bool {
		switch ls {
		case ListMine:
			return owner == viewer
		case ListHousehold:
			return shared
		}
		return true
	}
}

// collector gathers items, places those without an account on their owner's main account and
// drops repeats.
type collector struct {
	today, until time.Time
	accounts     map[uuid.UUID]finport.AccountBalance
	defaults     map[uuid.UUID]uuid.UUID // owner -> main checking account
	// sharedDefault is the household's main shared checking account (nil: none in view).
	sharedDefault *uuid.UUID
	items         []Item
}

func (c *collector) add(items []Item) {
	for _, it := range items {
		if it.AccountID != nil {
			if _, ok := c.accounts[*it.AccountID]; !ok {
				// Booked on an account the viewer does not see (the other member's private one):
				// listed, but it moves no balance in this view, and never lands on another account.
				it.AccountID, it.offView = nil, true
			}
		}
		if it.AccountID == nil && !it.offView && it.Shared {
			// A shared item (a shared envelope's spending) is the household's: it goes on the
			// shared main account, or stays without an account (in the total only) rather than
			// landing on its owner's private account as theirs alone.
			if c.sharedDefault != nil {
				id := *c.sharedDefault
				it.AccountID = &id
			}
		} else if it.AccountID == nil && !it.offView {
			if id, ok := c.defaults[it.OwnerID]; ok {
				// A private item may sit on a shared account in its owner's view; the shared view
				// drops it (Item.Shared), so the spouse never sees it.
				a := c.accounts[id]
				it.AccountID = &id
				it.Shared = it.Shared && a.Shared
			}
		}
		if it.Date.Before(c.today) {
			it.Date, it.Overdue = c.today, true
		}
		if it.Date.After(c.until) || (!it.planned && c.repeats(it)) {
			continue
		}
		c.items = append(c.items, it)
	}
}

// plannedItems turns the budget's planned spend into items: envelope and allowance shares are
// estimates (KindBudget), pot contributions KindPot.
func plannedItems(ps []budgetport.PlannedSpend) []Item {
	out := make([]Item, 0, len(ps))
	for _, p := range ps {
		if p.Amount.IsZero() {
			continue
		}
		it := Item{Date: day(p.Date), Amount: p.Amount, Label: p.Label, SourceKind: p.SourceKind, SourceID: p.SourceID,
			OwnerID: p.OwnerID, Shared: p.Shared, planned: true}
		if p.AccountID != nil {
			acc := *p.AccountID
			it.AccountID = &acc
		}
		switch p.Kind {
		case budgetport.KindPot:
			it.Kind = KindPot
		default:
			it.Kind, it.Estimated = KindBudget, true
		}
		out = append(out, it)
	}
	return out
}

// repeats reports whether an item of another kind already stands for the same payment: same
// account (or none known), within a week, amounts within 1 €.
func (c *collector) repeats(it Item) bool {
	for _, x := range c.items {
		if x.Kind == it.Kind || it.AmountUnknown || x.planned {
			continue
		}
		if it.AccountID != nil && x.AccountID != nil && *it.AccountID != *x.AccountID {
			continue
		}
		if absDays(x.Date, it.Date) <= 7 && x.Amount.Sub(it.Amount).Abs().LessThanOrEqual(decimal.NewFromInt(1)) {
			return true
		}
	}
	return false
}

// defaultAccounts picks each owner's main account for items without one: their checking account
// with the most debits in the last 90 days (else their only checking account).
func defaultAccounts(accounts []finport.AccountBalance, bookings []finport.Booking, today time.Time) map[uuid.UUID]uuid.UUID {
	debits := map[uuid.UUID]int{}
	since := today.AddDate(0, 0, -90)
	for _, b := range bookings {
		if b.Amount.IsNegative() && !b.BookingDate.Before(since) {
			debits[b.AccountID]++
		}
	}
	out := map[uuid.UUID]uuid.UUID{}
	best := map[uuid.UUID]int{}
	sorted := slices.Clone(accounts)
	slices.SortFunc(sorted, func(a, b finport.AccountBalance) int { return cmp.Compare(a.ID.String(), b.ID.String()) })
	for _, a := range sorted {
		if a.Kind != kindChecking {
			continue
		}
		if cur, ok := best[a.OwnerID]; !ok || debits[a.ID] > cur {
			out[a.OwnerID], best[a.OwnerID] = a.ID, debits[a.ID]
		}
	}
	return out
}

// sharedDefault picks the household's main shared checking account: the one with the most debits
// in the last 90 days (lowest id on a tie); nil when none is in view.
func sharedDefault(accounts []finport.AccountBalance, bookings []finport.Booking, today time.Time) *uuid.UUID {
	debits := map[uuid.UUID]int{}
	since := today.AddDate(0, 0, -90)
	for _, b := range bookings {
		if b.Amount.IsNegative() && !b.BookingDate.Before(since) {
			debits[b.AccountID]++
		}
	}
	var best *finport.AccountBalance
	for i, a := range accounts {
		if a.Kind != kindChecking || !a.Shared {
			continue
		}
		if best == nil || debits[a.ID] > debits[best.ID] ||
			(debits[a.ID] == debits[best.ID] && a.ID.String() < best.ID.String()) {
			best = &accounts[i]
		}
	}
	if best == nil {
		return nil
	}
	id := best.ID
	return &id
}

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

func absDays(a, b time.Time) int {
	d := int(a.Sub(b).Hours() / 24)
	if d < 0 {
		return -d
	}
	return d
}

// addMonths moves t by n months keeping the day (anchor), clamped to the month's length.
func addMonths(t time.Time, n, anchor int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	if anchor < 1 {
		anchor = t.Day()
	}
	return time.Date(first.Year(), first.Month(), min(anchor, last), 0, 0, 0, 0, time.UTC)
}

func monthEnd(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC)
}

// receivableItems are the money owed to the caller (§9.28) expected within the horizon, on the day
// it is expected and always estimated (the day is the debtor's); an overdue or undated receivable
// is left out — nobody knows when it comes, and a shortfall must not hide behind it.
func receivableItems(rs []recport.Receivable, today, until time.Time) []Item {
	var out []Item
	for _, r := range rs {
		if r.ExpectedBy == nil || r.Outstanding == nil || !r.Outstanding.IsPositive() || !fxport.IsEUR(r.Currency) {
			continue
		}
		d := day(*r.ExpectedBy)
		if d.Before(today) || d.After(until) {
			continue
		}
		label := r.Title
		if label == "" {
			label = r.Counterparty
		}
		out = append(out, Item{Date: d, Amount: *r.Outstanding, Kind: KindReceivable, Label: label,
			SourceKind: "receivable", SourceID: r.ID, OwnerID: r.OwnerID, Shared: r.Shared, Estimated: true})
	}
	return out
}
