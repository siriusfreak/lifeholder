package reports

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
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Input is everything one review is computed from, read in the caller's scope.
type Input struct {
	Period Period
	Scope  ListScope
	Viewer uuid.UUID
	Today  time.Time
	// Bookings are the visible bookings of the window (Window(Period)), inflows included.
	Bookings []finport.Outflow
	// Anchors are story purchases outside the window that bookings of the window net against.
	Anchors []finport.Outflow
	// Wages are the visible wage summaries of the period's year (year reviews).
	Wages []payport.WageSummary
	// Vests are the share benefits (RSU vest, ESPP) on the visible payslips of the year (year
	// reviews): part of the gross pay, delivered as shares instead of money.
	Vests []payport.EquityVest
	// Tranches are the year's RSU vests with the plan's own records (invest's EquityBasis): the
	// confirmed shares and value at vest, sell-to-cover sales and shares withheld for the tax.
	Tranches []investport.VestTranche
	// Subs are the visible subscriptions with their price changes in the period.
	Subs []subport.ReviewSubscription
	// FX converts non-EUR bookings at the ECB rate of their booking day and subscriptions at the
	// period's last rate (§9.53); without a rate they count nowhere, as before.
	FX fxport.Table
}

// Window is the booking range a review reads: the twelve months before a month (the usual spend
// and the same month last year), or the previous year for a year.
func Window(p Period) (time.Time, time.Time) {
	return p.From.AddDate(-1, 0, 0), p.To
}

const (
	topUncategorized = "uncategorized"
	topSavings       = "savings"
	topIncome        = "income"
	topMore          = "more"
	incomeOther      = "income.other"
	incomeSalary     = "income.salary"
	// sankeyCategories is how many spending categories get their own node; the rest fold into
	// one «other» node.
	sankeyCategories = 9
)

var (
	hundred = decimal.NewFromInt(100)
	// Unusual spending thresholds (EUR).
	unusualCategoryMin = decimal.NewFromInt(50)
	unusualBookingMin  = decimal.NewFromInt(200)
	largestBookingMin  = decimal.NewFromInt(300)
	changeMinMonth     = decimal.NewFromInt(20)
	changeMinYear      = decimal.NewFromInt(100)
	factorCategory     = decimal.RequireFromString("1.5")
	factorBooking      = decimal.NewFromInt(3)
)

// flow is how one booking counts: income (Key an income category) or spending (Key the category
// it counts under, Amount positive for money spent, negative for money back).
type flow struct {
	day      time.Time
	income   bool
	key      string
	amount   decimal.Decimal
	tx       finport.Outflow
	merchant string
	// ticket: a payment of its own (not money back netted into a purchase).
	ticket bool
}

func top(key string) string {
	if key == "" {
		return topUncategorized
	}
	t, _, _ := strings.Cut(key, ".")
	return t
}

func incomeKey(key string) string {
	if t, _, ok := strings.Cut(key, "."); ok && t == "income" {
		return key
	}
	return incomeOther
}

func merchantOf(o finport.Outflow) string {
	if n := strings.TrimSpace(o.MerchantName); n != "" {
		return n
	}
	return strings.TrimSpace(o.Name)
}

func (in Input) inScope(owner uuid.UUID, shared bool) bool {
	switch in.Scope {
	case ListMine:
		return owner == in.Viewer
	case ListHousehold:
		return shared
	}
	return true
}

// partInScope reports whether a split part counts in the view: like its booking, except that in
// «mine» a shared booking's part named for a member belongs to that member.
func (in Input) partInScope(o finport.Outflow, p finport.OutflowPart) bool {
	if in.Scope == ListMine && o.Shared && p.PersonID != uuid.Nil {
		return p.PersonID == in.Viewer
	}
	return in.inScope(o.OwnerID, o.Shared)
}

// flows applies the Money page's summary rules (finance stories_summary.go) to the bookings: a
// transfer between own accounts counts nowhere, a loan and its repayment count nowhere, a refund
// or reimbursement counts as (negative) spending of the purchase it pays back on its own day, money
// going out under an income category takes back income of that kind, and everything else counts
// as it is. In the household scope a booking nets only by a shared story and against a shared
// purchase, so nothing private shapes the shared view.
//
// payslips are the people whose gross pay the year review lays out (its payroll layer): their
// payback of a negative payout (finance's taxes.equity_wage_tax, the wage tax on an RSU vest above
// the month's cash pay) is already in the payslip's Lohnsteuer, so it counts as negative salary
// (the net pay that month was below zero) instead of spending: the taxes are drawn once, as gross →
// taxes. Everywhere else (a month, a person without payslips in view) it is tax paid, spending.
func (in Input) flows(payslips map[uuid.UUID]bool) []flow {
	byID := make(map[uuid.UUID]finport.Outflow, len(in.Bookings)+len(in.Anchors))
	for _, o := range in.Anchors {
		byID[o.ID] = o
	}
	for _, o := range in.Bookings {
		byID[o.ID] = o
	}
	var out []flow
	for _, o := range in.Bookings {
		// The household view nets only by shared stories: a private story's row is the owner's alone,
		// so netting by it would make the owner's household figures differ from the spouse's.
		story := in.Scope != ListHousehold || o.StoryShared
		if !fxport.IsEUR(o.Currency) || o.IsTransfer || (story && o.StoryNet == finport.StoryNetNone) {
			continue
		}
		// A split payment (finance §9.47) counts part by part in the parts' categories; a part named
		// for a member of a shared booking is that member's in the «mine» view.
		if len(o.Parts) > 0 && o.Amount.Sign() < 0 && !(story && o.StoryNet == finport.StoryNetPurchase) {
			for _, p := range o.Parts {
				if !in.partInScope(o, p) {
					continue
				}
				if top(p.CategoryKey) == topIncome {
					out = append(out, flow{day: o.BookingDate, income: true, key: incomeKey(p.CategoryKey), amount: p.Amount, tx: o})
					continue
				}
				out = append(out, flow{day: o.BookingDate, key: p.CategoryKey, amount: p.Amount.Neg(), tx: o, merchant: merchantOf(o),
					ticket: true})
			}
			continue
		}
		if !in.inScope(o.OwnerID, o.Shared) {
			continue
		}
		if story && o.StoryNet == finport.StoryNetPurchase && o.StoryAnchor != uuid.Nil {
			if a, ok := byID[o.StoryAnchor]; ok && !a.IsTransfer && (in.Scope != ListHousehold || a.Shared) {
				out = append(out, flow{day: o.BookingDate, key: a.CategoryKey, amount: o.Amount.Neg(), tx: o, merchant: merchantOf(a)})
				continue
			}
		}
		switch o.Amount.Sign() {
		case 1:
			out = append(out, flow{day: o.BookingDate, income: true, key: incomeKey(o.CategoryKey), amount: o.Amount, tx: o})
		case -1:
			// Money going out under an income category (a salary paid back, a reversed credit) takes
			// back income of that kind rather than being spending, like a refund lowers its purchase's
			// category: an income line may turn negative (more went back than came in).
			if top(o.CategoryKey) == topIncome {
				out = append(out, flow{day: o.BookingDate, income: true, key: incomeKey(o.CategoryKey), amount: o.Amount, tx: o})
				continue
			}
			if o.CategoryKey == finport.CategoryEquityWageTax && payslips[o.OwnerID] {
				out = append(out, flow{day: o.BookingDate, income: true, key: incomeSalary, amount: o.Amount, tx: o})
				continue
			}
			out = append(out, flow{day: o.BookingDate, key: o.CategoryKey, amount: o.Amount.Neg(), tx: o, merchant: merchantOf(o),
				ticket: true})
		}
	}
	return out
}

// inEUR converts non-EUR bookings (and their split parts, adding up exactly) at the ECB rate of
// the booking day and drops those without a rate (§9.53); EUR bookings pass unchanged, so every
// total is the sum of its rows.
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

// agg is one period's sums.
type agg struct {
	income   map[string]decimal.Decimal
	incomeN  map[string]int
	spend    map[string]decimal.Decimal // by top-level category, savings.* excluded
	spendN   map[string]int
	invested decimal.Decimal
}

func aggregate(fs []flow, p Period) agg {
	a := agg{income: map[string]decimal.Decimal{}, incomeN: map[string]int{}, spend: map[string]decimal.Decimal{},
		spendN: map[string]int{}}
	for _, f := range fs {
		if !p.contains(f.day) {
			continue
		}
		switch {
		case f.income:
			a.income[f.key] = a.income[f.key].Add(f.amount)
			a.incomeN[f.key]++
		case top(f.key) == topSavings:
			a.invested = a.invested.Add(f.amount)
		default:
			k := top(f.key)
			a.spend[k] = a.spend[k].Add(f.amount)
			a.spendN[k]++
		}
	}
	// Income of a kind that more went out of than came in stays a negative income line: it lowers
	// the period's income and is never spending (the Sankey draws it as money given back).
	return a
}

func sum(m map[string]decimal.Decimal) decimal.Decimal {
	s := decimal.Zero
	for _, v := range m {
		s = s.Add(v)
	}
	return s
}

func (a agg) totals(covered bool) Totals {
	t := Totals{Income: sum(a.income), Spending: sum(a.spend), Invested: a.invested, Covered: covered}
	t.Saved = t.Income.Sub(t.Spending)
	t.Rate = rate(t.Saved, t.Income)
	return t
}

// Compute builds the review.
func Compute(in Input) Review {
	in.Bookings, in.Anchors = inEUR(in.Bookings, in.FX), inEUR(in.Anchors, in.FX)
	p := in.Period
	var payroll []PayrollLine
	payslips := map[uuid.UUID]bool{}
	if p.Kind == PeriodYear {
		payroll = in.payroll()
		for _, l := range payroll {
			payslips[l.PersonID] = true
		}
	}
	fs := in.flows(payslips)
	// The bank data starts with the first booking in view: earlier months have no comparison.
	var dataStart time.Time
	for _, f := range fs {
		if dataStart.IsZero() || f.day.Before(dataStart) {
			dataStart = f.day
		}
	}
	covered := func(q Period) bool { return !dataStart.IsZero() && !dataStart.After(q.From.AddDate(0, 0, 7)) }

	cur := aggregate(fs, p)
	prevP := p.Previous()
	prev := aggregate(fs, prevP)
	r := Review{Period: p, Scope: in.Scope, Partial: !in.Today.IsZero() && !in.Today.After(p.To),
		Totals: cur.totals(true), Previous: prev.totals(covered(prevP))}
	var last agg
	lastP := p.LastYear()
	if p.Kind == PeriodMonth {
		last = aggregate(fs, lastP)
		lt := last.totals(covered(lastP))
		r.LastYear = &lt
	}

	for k, v := range cur.income {
		r.Income = append(r.Income, IncomeLine{Key: k, Amount: v, Count: cur.incomeN[k]})
	}
	slices.SortFunc(r.Income, func(a, b IncomeLine) int { return cmp.Or(b.Amount.Cmp(a.Amount), strings.Compare(a.Key, b.Key)) })

	for k, v := range cur.spend {
		line := CategoryLine{Key: k, Amount: v, Count: cur.spendN[k]}
		if r.Previous.Covered {
			x := prev.spend[k]
			line.Previous = &x
		}
		if r.LastYear != nil && r.LastYear.Covered {
			x := last.spend[k]
			line.LastYear = &x
		}
		r.Spending = append(r.Spending, line)
	}
	slices.SortFunc(r.Spending, func(a, b CategoryLine) int { return cmp.Or(b.Amount.Cmp(a.Amount), strings.Compare(a.Key, b.Key)) })

	minChange := changeMinMonth
	if p.Kind == PeriodYear {
		minChange = changeMinYear
	}
	if r.Previous.Covered {
		r.Changes = append(r.Changes, changes(cur, prev, "previous", minChange)...)
	}
	if r.LastYear != nil && r.LastYear.Covered {
		r.Changes = append(r.Changes, changes(cur, last, "last_year", minChange)...)
	}
	r.Unusual = unusual(fs, p, covered)
	r.Merchant = merchants(fs, p)
	r.Subs = in.subscriptions()
	if p.Kind == PeriodYear {
		for m := range 12 {
			mp := MonthPeriod(p.From.Year(), time.Month(m+1))
			a := aggregate(fs, mp)
			r.Months = append(r.Months, MonthTotals{Month: mp.From, Income: sum(a.income), Spending: sum(a.spend), Invested: a.invested})
		}
		r.Payroll = payroll
	}
	r.Sankey = buildSankey(r)
	return r
}

func changes(cur, base agg, against string, minDelta decimal.Decimal) []Change {
	keys := map[string]bool{}
	for k := range cur.spend {
		keys[k] = true
	}
	for k := range base.spend {
		keys[k] = true
	}
	var out []Change
	for k := range keys {
		d := cur.spend[k].Sub(base.spend[k])
		if d.Abs().LessThan(minDelta) {
			continue
		}
		out = append(out, Change{Key: k, Against: against, Amount: cur.spend[k], Base: base.spend[k], Delta: d})
	}
	slices.SortFunc(out, func(a, b Change) int { return cmp.Or(b.Delta.Abs().Cmp(a.Delta.Abs()), strings.Compare(a.Key, b.Key)) })
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func median(xs []decimal.Decimal) decimal.Decimal {
	if len(xs) == 0 {
		return decimal.Zero
	}
	s := slices.Clone(xs)
	slices.SortFunc(s, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return s[n/2-1].Add(s[n/2]).Div(decimal.NewFromInt(2)).Round(2)
}

// unusual flags, for a month, categories above 1.5 × their median month of the covered twelve
// months before (≥ 3 months of data, ≥ 50 € above) and single payments ≥ 200 € at least three times
// the category's median payment (≥ 5 earlier payments); for a year, its largest one-off payments.
func unusual(fs []flow, p Period, covered func(Period) bool) []Unusual {
	var out []Unusual
	tickets := map[string][]decimal.Decimal{} // earlier payments per category
	var baseMonths []Period
	if p.Kind == PeriodMonth {
		for i := 12; i >= 1; i-- {
			q := MonthPeriod(p.From.AddDate(0, -i, 0).Year(), p.From.AddDate(0, -i, 0).Month())
			if covered(q) {
				baseMonths = append(baseMonths, q)
			}
		}
	} else if prev := p.Previous(); covered(prev) {
		baseMonths = append(baseMonths, prev)
	}
	for _, f := range fs {
		if f.income || !f.ticket || top(f.key) == topSavings {
			continue
		}
		for _, q := range baseMonths {
			if q.contains(f.day) {
				tickets[top(f.key)] = append(tickets[top(f.key)], f.amount)
				break
			}
		}
	}
	cur := aggregate(fs, p)
	if p.Kind == PeriodMonth && len(baseMonths) >= 3 {
		months := make([]agg, len(baseMonths))
		for i, q := range baseMonths {
			months[i] = aggregate(fs, q)
		}
		for k, v := range cur.spend {
			xs := make([]decimal.Decimal, len(months))
			for i, m := range months {
				xs[i] = m.spend[k]
			}
			med := median(xs)
			if v.GreaterThan(med.Mul(factorCategory)) && v.Sub(med).GreaterThanOrEqual(unusualCategoryMin) {
				out = append(out, Unusual{Kind: UnusualCategory, Key: k, Amount: v, Baseline: med})
			}
		}
	}
	// A year's largest payments leave out what recurs (rent, a monthly insurance): a merchant paid
	// in four or more months of the year.
	months := map[string]map[time.Month]bool{}
	if p.Kind == PeriodYear {
		for _, f := range fs {
			if f.ticket && p.contains(f.day) && f.merchant != "" {
				if months[f.merchant] == nil {
					months[f.merchant] = map[time.Month]bool{}
				}
				months[f.merchant][f.day.Month()] = true
			}
		}
	}
	var bookings []Unusual
	for _, f := range fs {
		if f.income || !f.ticket || top(f.key) == topSavings || !p.contains(f.day) {
			continue
		}
		k := top(f.key)
		u := Unusual{Kind: UnusualBooking, Key: k, Amount: f.amount, TxID: f.tx.ID, Date: f.day, Name: f.merchant}
		if p.Kind == PeriodYear {
			if f.amount.GreaterThanOrEqual(largestBookingMin) && len(months[f.merchant]) < 4 {
				u.Baseline = median(tickets[k])
				bookings = append(bookings, u)
			}
			continue
		}
		if ts := tickets[k]; len(ts) >= 5 && f.amount.GreaterThanOrEqual(unusualBookingMin) {
			if med := median(ts); f.amount.GreaterThanOrEqual(med.Mul(factorBooking)) {
				u.Baseline = med
				bookings = append(bookings, u)
			}
		}
	}
	slices.SortFunc(bookings, func(a, b Unusual) int { return cmp.Or(b.Amount.Cmp(a.Amount), a.Date.Compare(b.Date)) })
	if len(bookings) > 5 {
		bookings = bookings[:5]
	}
	slices.SortFunc(out, func(a, b Unusual) int {
		return cmp.Or(b.Amount.Sub(b.Baseline).Cmp(a.Amount.Sub(a.Baseline)), strings.Compare(a.Key, b.Key))
	})
	return append(out, bookings...)
}

func merchants(fs []flow, p Period) []Merchant {
	type acc struct {
		amount decimal.Decimal
		n      int
	}
	m := map[string]*acc{}
	for _, f := range fs {
		if f.income || top(f.key) == topSavings || !p.contains(f.day) || f.merchant == "" {
			continue
		}
		a := m[f.merchant]
		if a == nil {
			a = &acc{}
			m[f.merchant] = a
		}
		a.amount = a.amount.Add(f.amount)
		if f.ticket {
			a.n++
		}
	}
	var out []Merchant
	for n, a := range m {
		if a.amount.Sign() > 0 {
			out = append(out, Merchant{Name: n, Amount: a.amount, Count: a.n})
		}
	}
	slices.SortFunc(out, func(a, b Merchant) int { return cmp.Or(b.Amount.Cmp(a.Amount), strings.Compare(a.Name, b.Name)) })
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// monthly is a charge per month (yearly ones / 12).
func monthly(amount decimal.Decimal, cadence string) decimal.Decimal {
	switch cadence {
	case subport.CadenceWeekly:
		return amount.Mul(decimal.NewFromInt(52)).Div(decimal.NewFromInt(12))
	case subport.CadenceQuarterly:
		return amount.Div(decimal.NewFromInt(3))
	case subport.CadenceHalfYearly:
		return amount.Div(decimal.NewFromInt(6))
	case subport.CadenceYearly:
		return amount.Div(decimal.NewFromInt(12))
	}
	return amount
}

// cadenceBack is the day one charge before on, for the cadence.
func cadenceBack(on time.Time, cadence string) time.Time {
	switch cadence {
	case subport.CadenceWeekly:
		return on.AddDate(0, 0, -7)
	case subport.CadenceQuarterly:
		return on.AddDate(0, -3, 0)
	case subport.CadenceHalfYearly:
		return on.AddDate(0, -6, 0)
	case subport.CadenceYearly:
		return on.AddDate(-1, 0, 0)
	}
	return on.AddDate(0, -1, 0)
}

func (in Input) subscriptions() Subscriptions {
	p := in.Period
	out := Subscriptions{Monthly: decimal.Zero}
	// A first charge is news only when the bank data in view reaches one charge further back: in the
	// first imported months every running subscription has its first detected charge.
	var dataStart time.Time
	for _, b := range in.Bookings {
		if dataStart.IsZero() || b.BookingDate.Before(dataStart) {
			dataStart = b.BookingDate
		}
	}
	for _, s := range in.Subs {
		shared := s.Visibility == scope.Household
		if !in.inScope(s.OwnerID, shared) {
			continue
		}
		item := SubItem{ID: s.ID, Name: s.Name, Category: s.Category, Cadence: s.Cadence, Status: s.Status, Amount: s.Amount,
			OwnerID: s.OwnerID, Shared: shared}
		if s.FirstCharge != nil && p.contains(*s.FirstCharge) && !dataStart.IsZero() &&
			!dataStart.After(cadenceBack(*s.FirstCharge, s.Cadence)) {
			x := item
			x.On = s.FirstCharge
			out.New = append(out.New, x)
		}
		for _, c := range s.PriceChanges {
			if !p.contains(c.On) {
				continue
			}
			x := item
			on, old := c.On, c.Old
			x.On, x.OldAmount, x.Amount = &on, &old, c.New
			out.Changed = append(out.Changed, x)
		}
		if s.CancelledOn != nil && p.contains(*s.CancelledOn) {
			x := item
			x.On = s.CancelledOn
			out.Cancelled = append(out.Cancelled, x)
		}
		if s.Status == "active" {
			// A subscription in another currency costs its amount at the period's last fixing.
			on := p.To
			if !in.Today.IsZero() && in.Today.Before(on) {
				on = in.Today
			}
			if amount, _, ok := in.FX.ToEUR(s.Amount, s.Currency, on); ok {
				out.Monthly = out.Monthly.Add(monthly(amount, s.Cadence))
				out.Active++
			}
		}
	}
	out.Monthly = out.Monthly.Round(2)
	byDay := func(a, b SubItem) int {
		return cmp.Or(a.On.Compare(*b.On), strings.Compare(a.Name, b.Name))
	}
	slices.SortFunc(out.New, byDay)
	slices.SortFunc(out.Changed, byDay)
	slices.SortFunc(out.Cancelled, byDay)
	return out
}

// payroll sums the visible wage summaries per person: in the household scope only the shared
// ones (a spouse's gross pay reaches the household view only when they shared the payslips), in
// the mine scope only the caller's own.
func (in Input) payroll() []PayrollLine {
	by := map[uuid.UUID]*PayrollLine{}
	var order []uuid.UUID
	for _, w := range in.Wages {
		if w.Year != in.Period.From.Year() || !in.inScope(w.PersonID, w.Visibility == scope.Household) {
			continue
		}
		l := by[w.PersonID]
		if l == nil {
			l = &PayrollLine{PersonID: w.PersonID}
			by[w.PersonID] = l
			order = append(order, w.PersonID)
		}
		// The generic amounts the country's payroll pack summed (ADR 0007 §4): gross pay before the
		// pension deferral = taxes withheld + the social insurance the employee bore + the deferral
		// + net (DE: a Firmenzahler's subsidy is not in the social contributions, the Entgeltumwandlung
		// is the deferral).
		l.Gross = l.Gross.Add(w.GrossPay)
		l.Taxes = l.Taxes.Add(w.WithheldTax)
		l.Social = l.Social.Add(w.SocialContrib)
		l.BAV = l.BAV.Add(w.PensionDeferral)
	}
	shares := in.vestShares()
	var out []PayrollLine
	for _, id := range order {
		l := by[id]
		l.Net = l.Gross.Sub(l.Taxes).Sub(l.Social).Sub(l.BAV)
		if s, ok := shares[id]; ok {
			// Never more than the net: the payslip's net holds the share benefit.
			l.Shares, l.Plan = decimal.Max(decimal.Zero, decimal.Min(s.value, l.Net)), s.plan
		}
		if l.Gross.Sign() > 0 && l.Net.Sign() > 0 {
			out = append(out, *l)
		}
	}
	// The caller first.
	slices.SortStableFunc(out, func(a, b PayrollLine) int {
		return cmp.Compare(boolRank(a.PersonID != in.Viewer), boolRank(b.PersonID != in.Viewer))
	})
	return out
}

// personShares is one person's net pay of the year that was delivered as shares.
type personShares struct {
	value decimal.Decimal
	plan  string // the plan's broker (e.g. equateplus) when every counted vest names the same one
	named bool   // a vest set plan (a vest naming another one, or none, clears it)
}

// vestShares is what each person's vests of the year delivered as shares, in EUR. A payslip taxes
// an RSU vest's full value at vest (geldwerter Vorteil, in the gross and so in the net) and takes it
// back out of the payout (the shares go to the plan's depot); the shares the plan sold to cover the
// tax come back as a «Sell to Cover» credit and are paid out in money. So the shares delivered are
// worth value − sell to cover. The plan's own confirmation, when imported, says it exactly: the
// vested shares less those sold to cover or withheld for the tax (net settlement), at the value per
// share at vest. An ESPP purchase's benefit is the discount, delivered as shares too (the
// contributions paid for them out of the net are not in the payslip data and stay «not on these
// accounts»). A vest payroll only inferred from a payslip (no share line) counts only when the plan
// confirms it. A later sale of the shares is no salary and is not counted here.
//
// Scope as the wage summaries: in the household view only shared payslips, and the plan's records
// and name only when they are shared too (a private depot shapes nothing there).
func (in Input) vestShares() map[uuid.UUID]personShares {
	year := in.Period.From.Year()
	tranches := make(map[uuid.UUID]investport.VestTranche, len(in.Tranches))
	for _, t := range in.Tranches {
		if t.Period.Year() == year && in.inScope(t.PersonID, t.Visibility == scope.Household) {
			tranches[t.PayslipID] = t
		}
	}
	out := map[uuid.UUID]personShares{}
	// The plan's record is the month's total (every vest lot of the month window): payroll emits
	// one vest per share line of a payslip (two RSU grants vesting together, an RSU next to an
	// ESPP purchase), so the record counts once, for the payslip's first RSU vest, and a further
	// RSU vest of that payslip is already in it.
	used := map[uuid.UUID]bool{}
	for _, v := range in.Vests {
		if v.Period.Year() != year || !v.Amount.IsPositive() || !in.inScope(v.PersonID, v.Visibility == scope.Household) {
			continue
		}
		t := tranches[v.PayslipID]
		if v.Kind == payport.EquityPurchase {
			// The plan makes no tranche for a purchase: the record is the RSU's.
			t = investport.VestTranche{}
		} else if hasRecord(v, t) {
			if used[v.PayslipID] {
				continue
			}
			used[v.PayslipID] = true
		}
		value, plan, ok := vestDelivered(v, t)
		if !ok || !value.IsPositive() {
			continue
		}
		s := out[v.PersonID]
		switch {
		case !s.named:
			s.plan, s.named = plan, true
		case s.plan != plan:
			s.plan = ""
		}
		s.value = s.value.Add(value)
		out[v.PersonID] = s
	}
	return out
}

// hasRecord reports whether t carries the plan's usable confirmation of v's payslip.
func hasRecord(v payport.EquityVest, t investport.VestTranche) bool {
	r := t.Record
	return t.PayslipID == v.PayslipID && r != nil && r.Shares.IsPositive() && r.PriceEUR.IsPositive()
}

// vestDelivered is the value of the shares one vest delivered (see vestShares) and the plan's
// broker when the plan confirmed it; ok is false when the vest does not count. The tax-free
// §3 Nr. 39 part (v.TaxFree) is in the vest's value but not in the payslip's gross (line 3, the
// Steuer-Brutto), so it is not in the net either and is taken off what the net delivered.
func vestDelivered(v payport.EquityVest, t investport.VestTranche) (decimal.Decimal, string, bool) {
	value, plan, ok := vestValue(v, t)
	if ok && v.TaxFree != nil && v.TaxFree.IsPositive() {
		value = decimal.Max(decimal.Zero, value.Sub(*v.TaxFree))
	}
	return value, plan, ok
}

func vestValue(v payport.EquityVest, t investport.VestTranche) (decimal.Decimal, string, bool) {
	if r := t.Record; hasRecord(v, t) {
		sold := decimal.Zero
		for _, s := range t.Sales {
			if s.SellToCover {
				sold = sold.Add(s.Quantity)
			}
		}
		plan := ""
		for _, l := range t.Lots {
			if l.Kind == investport.LotVest && l.Broker != "" {
				plan = l.Broker
				break
			}
		}
		if !sold.IsPositive() && !t.NetSettled.IsPositive() && v.SoldToCover != nil {
			// The plan's export without its sell-to-cover rows: the payslip's credit says it.
			return decimal.Max(decimal.Zero, r.ValueEUR.Sub(*v.SoldToCover)).Round(2), plan, true
		}
		kept := r.Shares.Sub(sold).Sub(t.NetSettled)
		return decimal.Max(decimal.Zero, kept.Mul(r.PriceEUR)).Round(2), plan, true
	}
	if v.Inferred {
		return decimal.Zero, "", false
	}
	if v.Kind == payport.EquityPurchase || v.SoldToCover == nil {
		return v.Amount, "", true
	}
	return decimal.Max(decimal.Zero, v.Amount.Sub(*v.SoldToCover)), "", true
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// sankeyBuilder collects nodes and links; a node's value is the larger of what flows in and out.
type sankeyBuilder struct {
	nodes []Node
	index map[string]int
	links []Link
}

func (b *sankeyBuilder) node(n Node) string {
	if _, ok := b.index[n.ID]; !ok {
		b.index[n.ID] = len(b.nodes)
		b.nodes = append(b.nodes, n)
	}
	return n.ID
}

func (b *sankeyBuilder) link(from, to string, v decimal.Decimal) {
	if v.Sign() > 0 {
		b.links = append(b.links, Link{Source: from, Target: to, Value: v})
	}
}

func (b *sankeyBuilder) build() Sankey {
	in, out := map[string]decimal.Decimal{}, map[string]decimal.Decimal{}
	for _, l := range b.links {
		out[l.Source] = out[l.Source].Add(l.Value)
		in[l.Target] = in[l.Target].Add(l.Value)
	}
	var nodes []Node
	for _, n := range b.nodes {
		n.Value = decimal.Max(in[n.ID], out[n.ID])
		if n.Value.Sign() > 0 {
			nodes = append(nodes, n)
		}
	}
	return Sankey{Nodes: nodes, Links: b.links}
}

// buildSankey lays the period out as flows: income sources (and money back, and reserves when
// the period spent more than came in) → all money → spending categories, income given back,
// invested and kept. What flows in equals what flows out at every node, to the cent: categories +
// invested + kept − reserves − money back = income (net: the income given back is income's own
// minus, drawn from all money to its node). In a year review with payslips, gross pay per person flows into
// taxes, social contributions, bAV and the net salary, whose booked part feeds the salary node; the
// part delivered as shares (RSU vests) flows to the shares node, the rest «not on these accounts».
func buildSankey(r Review) Sankey {
	b := &sankeyBuilder{index: map[string]int{}}
	col := 0
	var salary decimal.Decimal
	for _, l := range r.Income {
		if l.Key == incomeSalary {
			salary = l.Amount
		}
	}
	layer := len(r.Payroll) > 0 && salary.Sign() > 0
	if layer {
		col = 1
	}
	hub := b.node(Node{ID: "hub", Kind: NodeHub, Column: col + 1})
	if layer {
		net, shares := decimal.Zero, decimal.Zero
		var plan *string // the plan's broker when all shares went to the same one
		sal := b.node(Node{ID: "income:" + incomeSalary, Kind: NodeIncome, Key: incomeSalary, Column: 1})
		for _, p := range r.Payroll {
			g := b.node(Node{ID: "gross:" + p.PersonID.String(), Kind: NodeGross, PersonID: p.PersonID, Column: 0})
			b.link(g, b.node(Node{ID: "deduction:" + deductionTaxes, Kind: NodeDeduction, Key: deductionTaxes, Column: 1}), p.Taxes)
			b.link(g, b.node(Node{ID: "deduction:" + deductionSoc, Kind: NodeDeduction, Key: deductionSoc, Column: 1}), p.Social)
			b.link(g, b.node(Node{ID: "deduction:" + deductionBAV, Kind: NodeDeduction, Key: deductionBAV, Column: 1}), p.BAV)
			b.link(g, sal, p.Net)
			net = net.Add(p.Net)
			shares = shares.Add(p.Shares)
			if p.Shares.IsPositive() {
				switch {
				case plan == nil:
					plan = &p.Plan
				case *plan != p.Plan:
					plan = new(string)
				}
			}
		}
		// Net pay delivered as shares to the equity plan's depot (RSU vests): not on any bank account,
		// and not salary when the shares are sold later.
		if shares.IsPositive() {
			b.link(sal, b.node(Node{ID: "shares", Kind: NodeShares, Key: *plan, Column: 2}), shares)
		}
		switch d := net.Sub(shares).Sub(salary); d.Sign() {
		case 1: // net pay neither credited to an account in view nor delivered as shares
			b.link(sal, b.node(Node{ID: "deduction:" + deductionOut, Kind: NodeDeduction, Key: deductionOut, Column: 2}), d)
		case -1: // salary credits no payslip explains (bonus, back pay, missing payslips)
			b.link(b.node(Node{ID: "extra", Kind: NodeExtra, Column: 0}), sal, d.Neg())
		}
	}
	for _, l := range r.Income {
		b.link(b.node(Node{ID: "income:" + l.Key, Kind: NodeIncome, Key: l.Key, Column: col}), hub, l.Amount)
		// More of the kind went back than came in (a salary paid back to the employer): money given
		// back, not spending under an income name.
		b.link(hub, b.node(Node{ID: "income_back:" + l.Key, Kind: NodeIncomeBack, Key: l.Key, Column: col + 2}), l.Amount.Neg())
	}
	refunds := decimal.Zero
	var cats []CategoryLine
	for _, c := range r.Spending {
		if c.Amount.Sign() < 0 {
			refunds = refunds.Sub(c.Amount)
		} else if c.Amount.Sign() > 0 {
			cats = append(cats, c)
		}
	}
	if r.Totals.Invested.Sign() < 0 {
		refunds = refunds.Sub(r.Totals.Invested)
	}
	b.link(b.node(Node{ID: "refunds", Kind: NodeRefunds, Column: col}), hub, refunds)
	kept := r.Totals.Saved.Sub(r.Totals.Invested)
	if kept.Sign() < 0 {
		b.link(b.node(Node{ID: "reserves", Kind: NodeReserves, Column: col}), hub, kept.Neg())
	}
	more := decimal.Zero
	for i, c := range cats {
		if i >= sankeyCategories && len(cats) > sankeyCategories+1 {
			more = more.Add(c.Amount)
			continue
		}
		b.link(hub, b.node(Node{ID: "category:" + c.Key, Kind: NodeCategory, Key: c.Key, Column: col + 2}), c.Amount)
	}
	b.link(hub, b.node(Node{ID: "category:" + topMore, Kind: NodeCategory, Key: topMore, Column: col + 2}), more)
	b.link(hub, b.node(Node{ID: "invested", Kind: NodeInvested, Column: col + 2}), r.Totals.Invested)
	b.link(hub, b.node(Node{ID: "kept", Kind: NodeKept, Column: col + 2}), kept)
	return b.build()
}

// rate is a share in percent with one decimal (nil without a base).
func rate(part, whole decimal.Decimal) *float64 {
	if whole.Sign() <= 0 {
		return nil
	}
	f, _ := part.Div(whole).Mul(hundred).Round(1).Float64()
	return &f
}
