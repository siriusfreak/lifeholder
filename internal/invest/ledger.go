package invest

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/internal/platform/investtax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The ledger replays one account's events in order and derives what German tax law needs from
// them: FIFO lots per instrument (§20 (4) S. 7 EStG: per depot), realized results per pot, gross
// dividends with foreign withholding, fund lines per category and, for foreign brokers, the
// Vorabpauschale per lot (§18 InvStG). It is pure: no I/O, all inputs given, so the maths is
// table-tested on its own.

// PriceMark is one known unit price in EUR.
type PriceMark struct {
	AsOf     time.Time
	PriceEUR decimal.Decimal
}

// PriceBook holds marks per instrument, sorted by date.
type PriceBook map[uuid.UUID][]PriceMark

// Add inserts a mark keeping the order.
func (b PriceBook) Add(inst uuid.UUID, m PriceMark) {
	marks := b[inst]
	i := sort.Search(len(marks), func(i int) bool { return !marks[i].AsOf.Before(m.AsOf) })
	if i < len(marks) && marks[i].AsOf.Equal(m.AsOf) {
		marks[i] = m
		return
	}
	b[inst] = slices.Insert(marks, i, m)
}

// Near returns the mark closest to day within [day-before, day+after].
func (b PriceBook) Near(inst uuid.UUID, day time.Time, before, after time.Duration) (PriceMark, bool) {
	var best PriceMark
	found := false
	bestDist := time.Duration(1<<63 - 1)
	for _, m := range b[inst] {
		d := m.AsOf.Sub(day)
		if d < -before || d > after {
			continue
		}
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			best, bestDist, found = m, d, true
		}
	}
	return best, found
}

// Latest returns the newest mark.
func (b PriceBook) Latest(inst uuid.UUID) (PriceMark, bool) {
	marks := b[inst]
	if len(marks) == 0 {
		return PriceMark{}, false
	}
	return marks[len(marks)-1], true
}

// Windows for year-start and year-end prices: the last close of December and the first of January
// are what a statement on those dates shows; a mark a few days off still describes the same price
// level, a mark weeks off does not.
const (
	yearEndBefore = 16 * 24 * time.Hour
	yearEndAfter  = 6 * 24 * time.Hour
)

type lot struct {
	qty         decimal.Decimal
	costPerUnit decimal.Decimal // EUR incl. buy fees
	acquired    time.Time
	vpPerUnit   decimal.Decimal // Vorabpauschalen taxed for this lot so far, per unit
	// unknownCost: the owner said the cost is not known; its sale books no result.
	unknownCost bool
	event       uuid.UUID
	kind        EventKind
	received    *time.Time // transfer date, for units that arrived by transfer
	costSource  string
	note        string
	// via is the receiving transfer_in of units inherited from another of the owner's accounts
	// (internal transfer); event is then the event that first acquired them.
	via uuid.UUID
}

// addLot inserts a lot in FIFO order: after every lot acquired on or before its date. Buys and
// transfers replay in date order, so they append; lots of a depot transfer carry their original
// acquisition dates and slot in among older units (§20 (4) S. 7 EStG: first bought, first sold).
func (h *holding) addLot(l lot) {
	i := len(h.lots)
	for i > 0 && h.lots[i-1].acquired.After(l.acquired) {
		i--
	}
	h.lots = slices.Insert(h.lots, i, l)
}

type holding struct {
	inst      Instrument
	lots      []lot
	lastPrice *PriceMark // last trade price, for valuation without marks
	// distPerUnit sums distributions per unit held at payment, per calendar year.
	distPerUnit map[int]decimal.Decimal
}

func (h *holding) qty() decimal.Decimal {
	q := decimal.Zero
	for _, l := range h.lots {
		q = q.Add(l.qty)
	}
	return q
}

func (h *holding) unknownQty() decimal.Decimal {
	q := decimal.Zero
	for _, l := range h.lots {
		if l.unknownCost {
			q = q.Add(l.qty)
		}
	}
	return q
}

func (h *holding) cost() decimal.Decimal {
	c := decimal.Zero
	for _, l := range h.lots {
		c = c.Add(l.qty.Mul(l.costPerUnit))
	}
	return c
}

// VPDetail explains one Vorabpauschale computation for the UI and the agent.
type VPDetail struct {
	InstrumentID uuid.UUID
	ISIN         string
	Name         string
	Category     FundCategory
	ForYear      int // calendar year of the Basiszins; accrues on 2 January of ForYear+1
	Basiszins    decimal.Decimal
	PriceStart   decimal.Decimal
	PriceEnd     decimal.Decimal
	Distribution decimal.Decimal // per unit in ForYear
	PerUnit      decimal.Decimal // before the acquisition-year reduction
	Units        decimal.Decimal
	Amount       decimal.Decimal // EUR, gross before Teilfreistellung
}

type fundAcc struct {
	dist, vp, sale decimal.Decimal
}

// YearResult is one tax year of one account.
type YearResult struct {
	Year                 int
	Dividends            decimal.Decimal
	Interest             decimal.Decimal
	StockGains           decimal.Decimal
	StockLosses          decimal.Decimal
	OtherGains           decimal.Decimal
	OtherLosses          decimal.Decimal
	ForeignTaxPaid       decimal.Decimal
	ForeignTaxCreditable decimal.Decimal
	funds                map[FundCategory]*fundAcc
	WithheldTotal        decimal.Decimal
	KapESt, Soli, KiSt   decimal.Decimal
	unsplitWithheld      decimal.Decimal
	Fees                 decimal.Decimal
	// Bought is what the year's buys cost (EUR, fees included); Sold what its sales brought in
	// (EUR, after fees). Transfers and corporate actions are neither; a sell-to-cover sale is not in
	// Sold either (its proceeds paid the vest's wage tax, they never reached the owner: Vests.SoldToCover).
	Bought, Sold decimal.Decimal
	// Vests are the share plan's vests and ESPP purchases of the year (VestFlow): taxed as wage,
	// not transfers.
	Vests VestFlow
	// transfers are the year's units moved in or out without a trade, by the other account of an
	// internal transfer (uuid.Nil: a transfer from or to outside the owner's accounts).
	transfers map[uuid.UUID]*TransferFlow
	VP        []VPDetail // Vorabpauschalen accruing in this tax year
	Evidence  []uuid.UUID
	warnings  map[string]bool
	divByInst map[uuid.UUID]decimal.Decimal
	whtByInst map[uuid.UUID]decimal.Decimal
	divCount  map[uuid.UUID]int
	// vpReported sums the Vorabpauschalen a domestic broker booked per fund in this tax year;
	// vpExpected is the recomputation for the same funds (domestic accounts only).
	vpReported map[uuid.UUID]decimal.Decimal
	vpExpected map[uuid.UUID]VPDetail
}

func newYear(y int) *YearResult {
	return &YearResult{Year: y, funds: map[FundCategory]*fundAcc{}, warnings: map[string]bool{},
		divByInst: map[uuid.UUID]decimal.Decimal{}, whtByInst: map[uuid.UUID]decimal.Decimal{},
		divCount: map[uuid.UUID]int{}, vpReported: map[uuid.UUID]decimal.Decimal{}, vpExpected: map[uuid.UUID]VPDetail{},
		transfers: map[uuid.UUID]*TransferFlow{}}
}

// TransferFlow is what came into and left an account without a trade in one year: stock awards
// and ESPP shares delivered to the depot, depot transfers from or to another broker, units the
// IBKR reconciliation booked. Each transfer counts at its recorded value (the amount the broker or
// the owner booked with it, its unit price, or the cost of the lots it carries or took); units
// without one at a market price within transferWindow of the day; units with neither are left out
// and counted in Unpriced.
type TransferFlow struct {
	In, Out           decimal.Decimal // EUR
	InCount, OutCount int
	AtMarket          int // transfers valued (in part) at the day's market price
	Unpriced          int // transfers with units of no known value, not in In / Out
}

func (f *TransferFlow) add(o TransferFlow) {
	f.In, f.Out = f.In.Add(o.In), f.Out.Add(o.Out)
	f.InCount, f.OutCount = f.InCount+o.InCount, f.OutCount+o.OutCount
	f.AtMarket, f.Unpriced = f.AtMarket+o.AtMarket, f.Unpriced+o.Unpriced
}

// Transfers sums the year's transfers, leaving out the internal ones whose other account skip
// names (both sides are in the same report, where they cancel).
func (y *YearResult) Transfers(skip func(account uuid.UUID) bool) TransferFlow {
	var out TransferFlow
	for acct, f := range y.transfers {
		if acct != uuid.Nil && skip != nil && skip(acct) {
			continue
		}
		out.add(*f)
	}
	out.In, out.Out = out.In.Round(2), out.Out.Round(2)
	return out
}

// VestFlow is what a share plan delivered in a year: the gross value at vest of every vested share
// (the cost basis, taxed as wage), what the sell-to-cover sales of the vests brought in (not in
// Sold: that money paid the wage tax) and the value of shares the plan withheld for the tax instead (net settlement).
type VestFlow struct {
	Value, SoldToCover, Withheld decimal.Decimal // EUR
	Count                        int
}

func (f *VestFlow) add(o VestFlow) {
	f.Value, f.SoldToCover, f.Withheld = f.Value.Add(o.Value), f.SoldToCover.Add(o.SoldToCover), f.Withheld.Add(o.Withheld)
	f.Count += o.Count
}

// transferWindow is how far from a transfer's day a market price still values it.
const transferWindow = 6 * 24 * time.Hour

// noteTransfer adds one transfer to its year: known is its recorded value, open the units without
// one, valued at the market price of the day if there is one.
func (l *Ledger) noteTransfer(y *YearResult, h *holding, e Event, known, open decimal.Decimal) {
	key := uuid.Nil
	if e.Internal() && e.LinkedAccount != nil {
		key = *e.LinkedAccount
	}
	f := y.transfers[key]
	if f == nil {
		f = &TransferFlow{}
		y.transfers[key] = f
	}
	value := known
	if open.IsPositive() {
		if m, ok := l.prices.Near(h.inst.ID, e.TradeDate, transferWindow, transferWindow); ok {
			value = value.Add(open.Mul(m.PriceEUR))
			f.AtMarket++
		} else if p := h.lastPrice; p != nil && p.AsOf.Sub(e.TradeDate).Abs() <= transferWindow {
			value = value.Add(open.Mul(p.PriceEUR))
			f.AtMarket++
		} else {
			f.Unpriced++
		}
	}
	if e.Kind == KindTransferIn {
		f.In, f.InCount = f.In.Add(value), f.InCount+1
	} else {
		f.Out, f.OutCount = f.Out.Add(value), f.OutCount+1
	}
}

// recordedValue is a transfer's own value: the amount booked with it (EUR), else its unit price;
// ok is false when it has neither.
func recordedValue(e Event) (decimal.Decimal, bool) {
	if !e.AmountEUR.IsZero() {
		return e.AmountEUR.Abs(), true
	}
	if e.Price.IsPositive() {
		fx := e.FXRate
		if !fx.IsPositive() {
			fx = decimal.NewFromInt(1)
		}
		return e.Quantity.Mul(e.Price).Mul(fx), true
	}
	return decimal.Zero, false
}

// transferInValue splits an arriving transfer into its known value and the units without one:
// the lots it carries (entered by the owner, or an internal transfer's from the sending account)
// at their cost, the rest at the amount or unit price recorded with it.
func transferInValue(e Event) (known, open decimal.Decimal) {
	rest := e.Quantity
	for _, tl := range e.Lots {
		if !tl.Quantity.IsPositive() {
			continue
		}
		rest = rest.Sub(tl.Quantity)
		if tl.CostKnown {
			known = known.Add(tl.CostEUR)
		} else {
			open = open.Add(tl.Quantity)
		}
	}
	if !rest.IsPositive() {
		return known, open
	}
	if v, ok := recordedValue(e); ok {
		return known.Add(v.Mul(rest).Div(e.Quantity)), open
	}
	return known, open.Add(rest)
}

// transferOutValue is a leaving transfer's value: the amount recorded with it, else the cost of
// the lots it took; units of unknown cost (or more than the ledger held) are open.
func transferOutValue(e Event, out taken) (known, open decimal.Decimal) {
	if v, ok := recordedValue(e); ok && !e.Internal() {
		return v, decimal.Zero
	}
	for _, pt := range out.parts {
		if pt.lot.unknownCost {
			open = open.Add(pt.qty)
		} else {
			known = known.Add(pt.qty.Mul(pt.lot.costPerUnit))
		}
	}
	return known, open.Add(out.missing)
}

func (y *YearResult) fund(c FundCategory) *fundAcc {
	f := y.funds[c]
	if f == nil {
		f = &fundAcc{}
		y.funds[c] = f
	}
	return f
}

// Warnings returns the year's warning codes, sorted.
func (y *YearResult) Warnings() []string {
	out := make([]string, 0, len(y.warnings))
	for w := range y.warnings {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// Realized is the net result of all sales in the year (all pots, funds gross).
func (y *YearResult) Realized() decimal.Decimal {
	r := y.StockGains.Sub(y.StockLosses).Add(y.OtherGains).Sub(y.OtherLosses)
	for _, f := range y.funds {
		r = r.Add(f.sale)
	}
	return r.Round(2)
}

// Lines converts the year into the port's KAP / KAP-INV lines.
func (y *YearResult) Lines() port.Lines {
	l := port.Lines{
		Dividends: y.Dividends.Round(2), Interest: y.Interest.Round(2),
		StockGains: y.StockGains.Round(2), StockLosses: y.StockLosses.Round(2),
		OtherGains: y.OtherGains.Round(2), OtherLosses: y.OtherLosses.Round(2),
		ForeignTaxPaid: y.ForeignTaxPaid.Round(2), ForeignTaxCreditable: y.ForeignTaxCreditable.Round(2),
	}
	for _, c := range port.AllFundCategories {
		f := y.funds[c]
		if f == nil {
			continue
		}
		rate := c.Teilfreistellung()
		gross := f.dist.Add(f.vp).Add(f.sale)
		l.Funds = append(l.Funds, port.FundLines{
			Category: c, Distributions: f.dist.Round(2), Vorabpauschale: f.vp.Round(2), SaleResult: f.sale.Round(2),
			Teilfreistellung: rate, TaxableAfterExemption: gross.Mul(decimal.NewFromInt(1).Sub(rate)).Round(2),
		})
	}
	return l
}

// Withheld converts the withheld German taxes.
func (y *YearResult) Withheld() port.Withheld {
	return port.Withheld{Total: y.WithheldTotal.Round(2), KapESt: y.KapESt.Round(2), Soli: y.Soli.Round(2),
		KiSt: y.KiSt.Round(2), Split: !y.WithheldTotal.IsZero() && y.unsplitWithheld.IsZero()}
}

// TaxableEstimate is the positive income the broker would tax before the Sparer-Pauschbetrag,
// with the pots netted the way a German bank nets them: share losses only against share gains,
// other losses against everything (§20 (6) EStG, §43a (3) EStG).
func (y *YearResult) TaxableEstimate() decimal.Decimal {
	stocks := y.StockGains.Sub(y.StockLosses)
	general := y.Dividends.Add(y.Interest).Add(y.OtherGains).Sub(y.OtherLosses)
	for c, f := range y.funds {
		general = general.Add(f.dist.Add(f.vp).Add(f.sale).Mul(decimal.NewFromInt(1).Sub(c.Teilfreistellung())))
	}
	if general.IsNegative() && stocks.IsPositive() {
		stocks = stocks.Add(general)
		general = decimal.Zero
	}
	return decimal.Max(general, decimal.Zero).Add(decimal.Max(stocks, decimal.Zero)).Round(2)
}

// Ledger is the replayed state of one account.
type Ledger struct {
	account  Account
	holdings map[uuid.UUID]*holding
	order    []uuid.UUID // instruments in first-seen order
	years    map[int]*YearResult
	prices   PriceBook
	// vpDone is the last calendar year whose Vorabpauschale was applied.
	vpDone int
	// outflows are the lots each transfer_out took, oldest acquisition first: the receiving side of
	// an internal transfer inherits them.
	outflows map[uuid.UUID]taken
	// first is the calendar year of the first event (0 without events); yearEnds holds what was
	// held on 31 December of every year from first up to the year before now.
	first    int
	yearEnds map[int][]yearEndHolding
}

// yearEndHolding is one position as it stood on 31 December.
type yearEndHolding struct {
	inst      Instrument
	qty, cost decimal.Decimal
	lastPrice *PriceMark
}

// Replay builds the ledger of acct from its events, which must be in (trade_date, seq) order.
// Vorabpauschalen of foreign accounts are computed for every calendar year that ended before now.
func Replay(acct Account, events []Event, prices PriceBook, now time.Time) *Ledger {
	l := &Ledger{account: acct, holdings: map[uuid.UUID]*holding{}, years: map[int]*YearResult{}, prices: prices,
		outflows: map[uuid.UUID]taken{}, yearEnds: map[int][]yearEndHolding{}}
	for _, e := range events {
		l.snapUntil(e.TradeDate.Year() - 1)
		l.vpUntil(e.TradeDate.Year() - 1)
		l.apply(e)
	}
	if len(events) > 0 {
		l.snapUntil(now.Year() - 1)
	}
	l.vpUntil(now.Year() - 1)
	return l
}

// FirstYear is the calendar year of the account's first event (0 without events).
func (l *Ledger) FirstYear() int { return l.first }

// snapUntil records the holdings on 31 December of every year up to last (inclusive) not recorded
// yet. Nothing changes between the last event of a year and the first of a later one, so the
// state before an event of a later year is the state at the end of each year in between.
func (l *Ledger) snapUntil(last int) {
	if l.first == 0 {
		// The first call comes before the first event: nothing was held earlier.
		l.first = last + 1
		return
	}
	for y := l.first; y <= last; y++ {
		if _, done := l.yearEnds[y]; done {
			continue
		}
		snap := []yearEndHolding{}
		for _, id := range l.order {
			h := l.holdings[id]
			if q := h.qty(); q.IsPositive() {
				snap = append(snap, yearEndHolding{inst: h.inst, qty: q, cost: h.cost(), lastPrice: h.lastPrice})
			}
		}
		l.yearEnds[y] = snap
	}
}

// YearEndValue is what an account held on 31 December of a year.
type YearEndValue struct {
	Known     bool            // the year ended and the account existed
	ValueEUR  decimal.Decimal // priced positions at their year-end price, the rest at cost
	CostEUR   decimal.Decimal // cost basis of everything held
	Positions int
	AtCost    int // positions without a year-end price (counted at cost in ValueEUR)
}

// YearEndValue values the holdings of 31 December of year y with the prices of that date: a mark
// within the year-end window (the one the Vorabpauschale uses) or, failing that, a trade of the
// account within the window's December part. A position without either counts at cost, never at
// a later price.
func (l *Ledger) YearEndValue(y int) YearEndValue {
	snap, ok := l.yearEnds[y]
	if !ok {
		return YearEndValue{}
	}
	end := time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC)
	out := YearEndValue{Known: true}
	for _, h := range snap {
		out.Positions++
		out.CostEUR = out.CostEUR.Add(h.cost)
		if m, ok := l.prices.Near(h.inst.ID, end, yearEndBefore, yearEndAfter); ok {
			out.ValueEUR = out.ValueEUR.Add(h.qty.Mul(m.PriceEUR))
		} else if h.lastPrice != nil && !h.lastPrice.AsOf.Before(end.Add(-yearEndBefore)) {
			out.ValueEUR = out.ValueEUR.Add(h.qty.Mul(h.lastPrice.PriceEUR))
		} else {
			out.ValueEUR = out.ValueEUR.Add(h.cost)
			out.AtCost++
		}
	}
	out.ValueEUR, out.CostEUR = out.ValueEUR.Round(2), out.CostEUR.Round(2)
	return out
}

// Year returns the result of tax year y (empty if nothing happened).
func (l *Ledger) Year(y int) *YearResult {
	r := l.years[y]
	if r == nil {
		r = newYear(y)
		l.years[y] = r
	}
	return r
}

// HasWarning reports whether any year carries the warning code.
func (l *Ledger) HasWarning(code string) bool {
	for _, y := range l.years {
		if y.warnings[code] {
			return true
		}
	}
	return false
}

// Positions returns open holdings with their cost and best known price.
func (l *Ledger) Positions() []Position {
	var out []Position
	for _, id := range l.order {
		h := l.holdings[id]
		q := h.qty()
		if q.IsZero() {
			continue
		}
		p := Position{AccountID: l.account.ID, Broker: l.account.Broker, AccountName: l.account.Label,
			Instrument: h.inst, Quantity: q, CostEUR: h.cost().Round(2), UnknownCostQty: h.unknownQty(),
			Lots: h.openLots()}
		if m, ok := l.prices.Latest(id); ok && (h.lastPrice == nil || !m.AsOf.Before(h.lastPrice.AsOf)) {
			price, asOf := m.PriceEUR, m.AsOf
			p.PriceEUR, p.PriceAsOf, p.PriceSource = &price, &asOf, "mark"
		} else if h.lastPrice != nil {
			price, asOf := h.lastPrice.PriceEUR, h.lastPrice.AsOf
			p.PriceEUR, p.PriceAsOf, p.PriceSource = &price, &asOf, "trade"
		}
		out = append(out, p)
	}
	return out
}

func (l *Ledger) holding(inst *Instrument) *holding {
	h := l.holdings[inst.ID]
	if h == nil {
		h = &holding{inst: *inst, distPerUnit: map[int]decimal.Decimal{}}
		l.holdings[inst.ID] = h
		l.order = append(l.order, inst.ID)
	}
	return h
}

func fundCategory(y *YearResult, inst Instrument) FundCategory {
	if inst.FundCategory.Valid() {
		return inst.FundCategory
	}
	y.warnings["unclassified_fund:"+inst.ISIN] = true
	return port.SonstigerFonds
}

func (l *Ledger) apply(e Event) {
	y := l.Year(e.TradeDate.Year())
	l.applyTaxes(y, e)
	switch e.Kind {
	case KindDeposit, KindWithdrawal:
		return
	case KindFee:
		y.Fees = y.Fees.Add(e.AmountEUR.Abs()).Add(e.FeeEUR)
		return
	case KindTransferIn, KindTransferOut:
		// Units arriving or leaving without a sale: no realized result, no tax line.
		if e.Instrument == nil || !e.Quantity.IsPositive() {
			return
		}
		h := l.holding(e.Instrument)
		if e.Kind == KindTransferIn {
			known, open := transferInValue(e)
			if IsVestEvent(e.Source, e.SourceID, e.Kind) {
				// A vest is wage paid in shares, not a transfer: its own column.
				y.Vests.Value, y.Vests.Count = y.Vests.Value.Add(known), y.Vests.Count+1
			} else {
				l.noteTransfer(y, h, e, known, open)
			}
			l.transferIn(h, e)
			return
		}
		var out taken
		if IsNetSettlementEvent(e.Source, e.SourceID, e.Kind) {
			// Shares the plan withheld for the tax never were the employee's: they leave the vest's
			// own lot (same day), not the oldest one FIFO would take — that would swap an older
			// lot's cost for the new one's.
			out = h.consumeAcquiredOn(e.Quantity, e.TradeDate)
		} else {
			out = h.consume(e.Quantity)
		}
		l.outflows[e.ID] = out
		known, open := transferOutValue(e, out)
		if IsNetSettlementEvent(e.Source, e.SourceID, e.Kind) {
			// Withheld for the vest's tax: less delivered by the vest, not a transfer.
			for _, pt := range out.parts {
				if !pt.lot.unknownCost {
					y.Vests.Withheld = y.Vests.Withheld.Add(pt.qty.Mul(pt.lot.costPerUnit))
				}
			}
		} else {
			l.noteTransfer(y, h, e, known, open)
		}
		if out.missing.IsPositive() {
			y.warnings["oversold:"+e.Instrument.ISIN] = true
		}
		if e.Internal() {
			// Moved to another of the owner's accounts, which inherits these very lots.
			return
		}
		for _, pt := range out.parts {
			if pt.lot.costSource == CostUser || pt.lot.costSource == CostUnknown {
				// Units leaving without a sale took acquisition lots the owner entered (e.g. the
				// reconciler removed units that later history explains): those costs are gone.
				y.warnings["lots_reduced:"+e.Instrument.ISIN] = true
			}
		}
		return
	}
	y.Evidence = append(y.Evidence, e.ID)
	if e.Instrument == nil {
		l.applyCash(y, e)
		return
	}
	h := l.holding(e.Instrument)
	inst := h.inst
	switch e.Kind {
	case KindBuy:
		cost := e.AmountEUR.Abs().Add(e.FeeEUR)
		y.Bought = y.Bought.Add(cost)
		h.addLot(lot{qty: e.Quantity, costPerUnit: cost.Div(e.Quantity), acquired: e.TradeDate, event: e.ID, kind: KindBuy,
			costSource: CostTrade})
		h.notePrice(e)
	case KindSell:
		proceeds := e.AmountEUR.Abs().Sub(e.FeeEUR)
		var taken taken
		if IsSellToCoverEvent(e.SourceID, e.Kind) {
			// The plan sells shares of the vest itself to pay its tax, the day it delivers them: the
			// sale takes the vest's own lot, not an older one FIFO would reach — like shares
			// withheld (net settlement). The vest's shares sit in the plan's «Restricted Stock»
			// sub-account until the sale, apart from the delivered shares («Share Plan Account»).
			// Its result is the plan's sale price at the ECB rate of the day less the value taxed
			// as wage (small, but real and declarable). Its proceeds paid the wage tax and never
			// reached the owner: counted under the vest, not in Sold (the net invested).
			y.Vests.SoldToCover = y.Vests.SoldToCover.Add(proceeds)
			taken = h.consumeAcquiredOn(e.Quantity, e.TradeDate)
		} else {
			y.Sold = y.Sold.Add(proceeds)
			taken = h.consume(e.Quantity)
		}
		if taken.missing.IsPositive() {
			y.warnings["oversold:"+inst.ISIN] = true
		}
		// Units whose result this ledger must not compute get none (neither the whole proceeds as
		// gain nor a guess), only a warning code that the Income view explains:
		//   - missing_cost: the owner said the cost is not known (Anschaffungskosten fehlen);
		//   - altbestand: shares bought before 2009, whose gains are not taxable (§52 (28) S. 11 EStG);
		//   - fund_pre2018: fund units bought before 2018 (deemed sale on 31.12.2017, §56 InvStG;
		//     units bought before 2009 with their 100 000 EUR allowance), to be computed by hand.
		cost, vp, excluded := decimal.Zero, decimal.Zero, decimal.Zero
		for _, pt := range taken.parts {
			if code := excludedSale(inst, pt.lot); code != "" {
				y.warnings[code+":"+inst.ISIN] = true
				excluded = excluded.Add(pt.qty)
				continue
			}
			cost = cost.Add(pt.qty.Mul(pt.lot.costPerUnit))
			vp = vp.Add(pt.qty.Mul(pt.lot.vpPerUnit))
		}
		if excluded.IsPositive() {
			proceeds = proceeds.Sub(proceeds.Mul(excluded).Div(e.Quantity))
		}
		h.notePrice(e)
		result := proceeds.Sub(cost)
		switch {
		case inst.Kind.IsFund():
			// §19 (1) InvStG: Vorabpauschalen taxed during the holding period reduce the gain.
			y.fund(fundCategory(y, inst)).sale = y.fund(fundCategory(y, inst)).sale.Add(result.Sub(vp))
		case inst.Kind == InstrumentStock:
			addSigned(&y.StockGains, &y.StockLosses, result)
		default:
			addSigned(&y.OtherGains, &y.OtherLosses, result)
		}
	case KindDividend:
		if inst.Kind.IsFund() {
			f := y.fund(fundCategory(y, inst))
			f.dist = f.dist.Add(e.AmountEUR)
			if q := h.qty(); q.IsPositive() {
				yr := e.TradeDate.Year()
				h.distPerUnit[yr] = h.distPerUnit[yr].Add(e.AmountEUR.Div(q))
			}
		} else {
			y.Dividends = y.Dividends.Add(e.AmountEUR)
			y.divByInst[inst.ID] = y.divByInst[inst.ID].Add(e.AmountEUR)
			if e.AmountEUR.IsPositive() {
				y.divCount[inst.ID]++
			}
		}
	case KindInterest:
		if e.AmountEUR.IsPositive() {
			y.Interest = y.Interest.Add(e.AmountEUR)
		}
	case KindWithholding:
		y.ForeignTaxPaid = y.ForeignTaxPaid.Sub(e.AmountEUR)
		if !inst.Kind.IsFund() {
			y.whtByInst[inst.ID] = y.whtByInst[inst.ID].Sub(e.AmountEUR)
		}
		y.recomputeCredit()
	case KindVorabpauschale:
		// Reported by a domestic broker: the line, and the per-unit amount for later sales.
		f := y.fund(fundCategory(y, inst))
		f.vp = f.vp.Add(e.AmountEUR.Abs())
		y.vpReported[inst.ID] = y.vpReported[inst.ID].Add(e.AmountEUR.Abs())
		h.addVP(e.AmountEUR.Abs())
	case KindCorporateAction:
		if !h.split(e.Quantity) {
			y.warnings["corporate_action:"+inst.ISIN] = true
		}
	}
}

func (l *Ledger) applyCash(y *YearResult, e Event) {
	switch e.Kind {
	case KindInterest:
		if e.AmountEUR.IsPositive() {
			y.Interest = y.Interest.Add(e.AmountEUR)
		}
	case KindDividend:
		y.Dividends = y.Dividends.Add(e.AmountEUR)
	case KindWithholding:
		y.ForeignTaxPaid = y.ForeignTaxPaid.Sub(e.AmountEUR)
	}
}

// applyTaxes books German taxes a domestic broker withheld on the event (negative = paid).
func (l *Ledger) applyTaxes(y *YearResult, e Event) {
	paid := e.TaxEUR.Neg()
	if e.Kind == KindTax {
		paid = paid.Sub(e.AmountEUR)
	}
	if paid.IsZero() {
		return
	}
	y.WithheldTotal = y.WithheldTotal.Add(paid)
	if e.KapEStEUR == nil && e.SoliEUR == nil && e.KiStEUR == nil {
		y.unsplitWithheld = y.unsplitWithheld.Add(paid)
		return
	}
	for _, p := range []struct {
		dst *decimal.Decimal
		v   *decimal.Decimal
	}{{&y.KapESt, e.KapEStEUR}, {&y.Soli, e.SoliEUR}, {&y.KiSt, e.KiStEUR}} {
		if p.v != nil {
			*p.dst = p.dst.Sub(*p.v)
		}
	}
}

// recomputeCredit applies the treaty cap per instrument: creditable = min(paid, 15 % of gross).
func (y *YearResult) recomputeCredit() {
	c := decimal.Zero
	for id, paid := range y.whtByInst {
		if !paid.IsPositive() {
			continue
		}
		limit := decimal.Max(y.divByInst[id], decimal.Zero).Mul(ForeignTaxCreditCap)
		c = c.Add(decimal.Min(paid, limit))
	}
	y.ForeignTaxCreditable = c
}

func addSigned(gains, losses *decimal.Decimal, v decimal.Decimal) {
	if v.IsNegative() {
		*losses = losses.Sub(v)
	} else {
		*gains = gains.Add(v)
	}
}

func (h *holding) notePrice(e Event) {
	if !e.Quantity.IsPositive() {
		return
	}
	p := PriceMark{AsOf: e.TradeDate, PriceEUR: e.AmountEUR.Abs().Div(e.Quantity)}
	if h.lastPrice == nil || !p.AsOf.Before(h.lastPrice.AsOf) {
		h.lastPrice = &p
	}
}

// taken is what a FIFO consumption removed: the portions of the lots it took, oldest acquisition
// first, and how many units were missing (a sale of more than the ledger holds: history before the
// export started).
type taken struct {
	parts   []portion
	missing decimal.Decimal
}

// portion is qty units taken from a lot (lot.qty is the lot's size before the take).
type portion struct {
	qty decimal.Decimal
	lot lot
}

// consume takes qty units FIFO (oldest acquisition first).
func (h *holding) consume(qty decimal.Decimal) taken {
	var out taken
	rest := qty
	for len(h.lots) > 0 && rest.IsPositive() {
		l := &h.lots[0]
		take := decimal.Min(l.qty, rest)
		out.parts = append(out.parts, portion{qty: take, lot: *l})
		l.qty = l.qty.Sub(take)
		rest = rest.Sub(take)
		if l.qty.IsZero() {
			h.lots = h.lots[1:]
		}
	}
	out.missing = rest
	return out
}

// consumeAcquiredOn takes qty from the lots acquired on day, the latest one first, and the rest
// first in, first out (consume).
func (h *holding) consumeAcquiredOn(qty decimal.Decimal, day time.Time) taken {
	var out taken
	rest := qty
	for i := len(h.lots) - 1; i >= 0 && rest.IsPositive(); i-- {
		l := &h.lots[i]
		if !sameDay(l.acquired, day) {
			continue
		}
		take := decimal.Min(l.qty, rest)
		out.parts = append(out.parts, portion{qty: take, lot: *l})
		l.qty = l.qty.Sub(take)
		rest = rest.Sub(take)
		if l.qty.IsZero() {
			h.lots = slices.Delete(h.lots, i, i+1)
		}
	}
	if rest.IsPositive() {
		more := h.consume(rest)
		out.parts = append(out.parts, more.parts...)
		out.missing = more.missing
	}
	return out
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// Cut-off dates of the pre-reform holdings.
var (
	// Shares bought before 2009 are Altbestand: their gains are not taxable (§52 (28) S. 11 EStG).
	altbestandBefore = time.Date(2009, 1, 1, 0, 0, 0, 0, time.UTC)
	// Fund units bought before 2018 were deemed sold on 31.12.2017 (§56 (2) InvStG).
	fundReformBefore = time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC)
)

// excludedSale says why the sale of units from lt books no result ("" = it does).
func excludedSale(inst Instrument, lt lot) string {
	switch {
	case lt.unknownCost:
		return "missing_cost"
	case inst.Kind == InstrumentStock && lt.acquired.Before(altbestandBefore):
		return "altbestand"
	case inst.Kind.IsFund() && lt.acquired.Before(fundReformBefore):
		return "fund_pre2018"
	}
	return ""
}

// transferIn books units that arrived without a trade. With acquisition lots from the owner each
// lot enters at its original date and cost; otherwise the transfer is one lot at the cost the
// broker reported (or nothing), acquired on the transfer date.
func (l *Ledger) transferIn(h *holding, e Event) {
	received := e.TradeDate
	source := CostBroker
	if strings.HasPrefix(e.SourceID, VestSourcePrefix) || strings.HasPrefix(e.SourceID, PurchaseSourcePrefix) {
		source = CostVest
	}
	broker := func(qty decimal.Decimal) lot {
		return lot{qty: qty, costPerUnit: e.AmountEUR.Abs().Div(e.Quantity), acquired: e.TradeDate, event: e.ID,
			kind: KindTransferIn, received: &received, costSource: source}
	}
	if len(e.Lots) == 0 {
		h.addLot(broker(e.Quantity))
		return
	}
	rest := e.Quantity
	for _, tl := range e.Lots {
		if !tl.Quantity.IsPositive() {
			continue
		}
		if tl.Inherited() {
			// The sending account's lot as it left: original date, cost and taxed Vorabpauschalen.
			lt := lot{qty: tl.Quantity, acquired: tl.AcquiredOn, event: e.ID, kind: tl.OriginKind, received: &received,
				costSource: tl.OriginSource, note: tl.Note, via: e.ID, vpPerUnit: tl.VPPerUnit}
			if tl.OriginEvent != nil {
				lt.event = *tl.OriginEvent
			}
			if lt.kind != KindBuy {
				lt.kind = KindTransferIn
			}
			if tl.CostKnown {
				lt.costPerUnit = tl.CostEUR.Div(tl.Quantity)
			} else {
				lt.unknownCost = true
			}
			h.addLot(lt)
			rest = rest.Sub(tl.Quantity)
			continue
		}
		lt := lot{qty: tl.Quantity, acquired: tl.AcquiredOn, event: e.ID, kind: KindTransferIn, received: &received,
			costSource: CostUser, note: tl.Note}
		if tl.CostKnown {
			lt.costPerUnit = tl.CostEUR.Div(tl.Quantity)
		} else {
			lt.unknownCost, lt.costSource = true, CostUnknown
		}
		h.addLot(lt)
		rest = rest.Sub(tl.Quantity)
	}
	if rest.IsPositive() {
		// Lots are validated to sum to the transfer; should the transfer ever hold more, the rest
		// keeps the broker's cost per unit instead of vanishing.
		h.addLot(broker(rest))
	}
}

// openLots lists the lots still held, oldest acquisition first.
func (h *holding) openLots() []OpenLot {
	out := make([]OpenLot, 0, len(h.lots))
	for _, lt := range h.lots {
		if !lt.qty.IsPositive() {
			continue
		}
		o := OpenLot{EventID: lt.event, Kind: lt.kind, Acquired: lt.acquired, Received: lt.received, Quantity: lt.qty,
			CostSource: lt.costSource, Note: lt.note}
		if lt.via != uuid.Nil {
			src, via := lt.event, lt.via
			o.EventID, o.Internal, o.SourceEvent, o.Via = via, true, &src, &via
		}
		if !lt.unknownCost {
			o.CostEUR = lt.qty.Mul(lt.costPerUnit).Round(2)
		}
		out = append(out, o)
	}
	return out
}

// addVP spreads a reported Vorabpauschale over the units held.
func (h *holding) addVP(amount decimal.Decimal) {
	q := h.qty()
	if !q.IsPositive() {
		return
	}
	perUnit := amount.Div(q)
	for i := range h.lots {
		h.lots[i].vpPerUnit = h.lots[i].vpPerUnit.Add(perUnit)
	}
}

// split applies a change in units without cost (stock split, reverse split, bonus shares) to all
// lots proportionally; false when it cannot (nothing held, or units would vanish).
func (h *holding) split(delta decimal.Decimal) bool {
	q := h.qty()
	if delta.IsZero() || !q.IsPositive() || !q.Add(delta).IsPositive() {
		return false
	}
	f := q.Add(delta).Div(q)
	for i := range h.lots {
		l := &h.lots[i]
		l.qty = l.qty.Mul(f)
		l.costPerUnit = l.costPerUnit.Div(f)
		l.vpPerUnit = l.vpPerUnit.Div(f)
	}
	return true
}

// vpUntil computes the Vorabpauschale for every calendar year up to last (inclusive) not done yet.
// For foreign accounts it is booked; a domestic broker computes and withholds it itself and reports
// it as an event, so there it is only recomputed for the check (vpCheck).
func (l *Ledger) vpUntil(last int) {
	if l.vpDone == 0 {
		// The first call comes before the first event: nothing was held earlier.
		l.vpDone = last
	}
	for y := l.vpDone + 1; y <= last; y++ {
		if l.account.Domestic {
			l.vpCheck(y)
		} else {
			l.vpYear(y)
		}
	}
	if last > l.vpDone {
		l.vpDone = last
	}
}

// vpYear applies §18 InvStG for calendar year y to every fund held at its end:
//
//	Basisertrag    = price at year start × Basiszins × 0.7, at most (end − start price + distributions)
//	VP per unit    = max(0, Basisertrag − distributions per unit)
//	in the acquisition year the VP is reduced by 1/12 per full month before the acquisition month
//
// The result accrues on 2 January of y+1 and is booked in that tax year.
func (l *Ledger) vpYear(y int) {
	target := l.Year(y + 1)
	params, hasParams := ParamsFor(y)
	start := time.Date(y-1, 12, 31, 0, 0, 0, 0, time.UTC)
	end := time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC)
	for _, id := range l.order {
		h := l.holdings[id]
		if !h.inst.Kind.IsFund() || !h.qty().IsPositive() {
			continue
		}
		if !hasParams {
			target.warnings[fmt.Sprintf("missing_basiszins:%d", y)] = true
			continue
		}
		ps, ok1 := l.prices.Near(id, start, yearEndBefore, yearEndAfter)
		pe, ok2 := l.prices.Near(id, end, yearEndBefore, yearEndAfter)
		if !ok1 || !ok2 {
			target.warnings[fmt.Sprintf("missing_price:%s:%d", h.inst.ISIN, y)] = true
			continue
		}
		dist := h.distPerUnit[y]
		perUnit := VorabpauschalePerUnit(ps.PriceEUR, pe.PriceEUR, dist, params.Basiszins)
		total, units := decimal.Zero, decimal.Zero
		for i := range h.lots {
			lt := &h.lots[i]
			share := perUnit.Mul(acquisitionFactor(lt.acquired, y))
			lt.vpPerUnit = lt.vpPerUnit.Add(share)
			total = total.Add(share.Mul(lt.qty))
			units = units.Add(lt.qty)
		}
		cat := fundCategory(target, h.inst)
		target.fund(cat).vp = target.fund(cat).vp.Add(total)
		target.VP = append(target.VP, VPDetail{InstrumentID: id, ISIN: h.inst.ISIN, Name: h.inst.Name, Category: cat,
			ForYear: y, Basiszins: params.Basiszins, PriceStart: ps.PriceEUR, PriceEnd: pe.PriceEUR, Distribution: dist,
			PerUnit: perUnit, Units: units, Amount: total.Round(2)})
	}
}

// vpCheck recomputes, for a domestic account, the Vorabpauschale of calendar year y the broker
// should book in January of y+1 (no warnings: without prices nothing can be checked, and the
// broker's figure stands).
func (l *Ledger) vpCheck(y int) {
	params, ok := ParamsFor(y)
	if !ok {
		return
	}
	target := l.Year(y + 1)
	for _, id := range l.order {
		h := l.holdings[id]
		if !h.inst.Kind.IsFund() || !h.qty().IsPositive() {
			continue
		}
		d, ok := l.vpDetail(h, y, params, false)
		if ok {
			target.vpExpected[id] = d
		}
	}
}

// vpDetail computes §18 InvStG for holding h in calendar year y without booking it; latest uses the
// newest known price as the year-end price (forecast of the running year).
func (l *Ledger) vpDetail(h *holding, y int, params YearParams, latest bool) (VPDetail, bool) {
	id := h.inst.ID
	ps, ok := l.prices.Near(id, time.Date(y-1, 12, 31, 0, 0, 0, 0, time.UTC), yearEndBefore, yearEndAfter)
	if !ok {
		return VPDetail{}, false
	}
	var pe PriceMark
	if latest {
		m, okM := l.prices.Latest(id)
		if h.lastPrice != nil && (!okM || h.lastPrice.AsOf.After(m.AsOf)) {
			m, okM = *h.lastPrice, true
		}
		if !okM || m.AsOf.Year() != y {
			return VPDetail{}, false
		}
		pe = m
	} else if pe, ok = l.prices.Near(id, time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC), yearEndBefore, yearEndAfter); !ok {
		return VPDetail{}, false
	}
	dist := h.distPerUnit[y]
	perUnit := VorabpauschalePerUnit(ps.PriceEUR, pe.PriceEUR, dist, params.Basiszins)
	total, units := decimal.Zero, decimal.Zero
	for _, lt := range h.lots {
		total = total.Add(perUnit.Mul(acquisitionFactor(lt.acquired, y)).Mul(lt.qty))
		units = units.Add(lt.qty)
	}
	cat := h.inst.FundCategory
	if !cat.Valid() {
		cat = port.SonstigerFonds
	}
	return VPDetail{InstrumentID: id, ISIN: h.inst.ISIN, Name: h.inst.Name, Category: cat, ForYear: y,
		Basiszins: params.Basiszins, PriceStart: ps.PriceEUR, PriceEnd: pe.PriceEUR, Distribution: dist, PerUnit: perUnit,
		Units: units, Amount: total.Round(2)}, true
}

// VorabpauschalePerUnit is §18 (1) InvStG for one unit held the whole year.
func VorabpauschalePerUnit(priceStart, priceEnd, distPerUnit, basiszins decimal.Decimal) decimal.Decimal {
	base := priceStart.Mul(basiszins).Mul(vpFactor)
	growth := decimal.Max(priceEnd.Sub(priceStart).Add(distPerUnit), decimal.Zero)
	base = decimal.Min(base, growth)
	return decimal.Max(base.Sub(distPerUnit), decimal.Zero)
}

// acquisitionFactor is §18 (2) InvStG: units bought in year y count (13 − month) / 12.
func acquisitionFactor(acquired time.Time, y int) decimal.Decimal {
	if acquired.Year() != y {
		return decimal.NewFromInt(1)
	}
	return decimal.NewFromInt(int64(13 - int(acquired.Month()))).Div(decimal.NewFromInt(12))
}

// inheritedLots turns the lots a transfer_out took into the receiving side's lots (oldest
// acquisition first, at most MaxInheritedLots; units beyond that keep the broker's cost there).
func (l *Ledger) inheritedLots(out uuid.UUID) []TransferLot {
	tk, ok := l.outflows[out]
	if !ok {
		return nil
	}
	var lots []TransferLot
	for _, pt := range tk.parts {
		if !pt.qty.IsPositive() || len(lots) >= MaxInheritedLots {
			continue
		}
		src := out
		tl := TransferLot{Position: len(lots), AcquiredOn: pt.lot.acquired, Quantity: pt.qty, Currency: "EUR",
			FXRate: decimal.NewFromInt(1), Note: truncate(pt.lot.note, 200), InheritedFrom: &src,
			OriginKind: pt.lot.kind, OriginSource: pt.lot.costSource, VPPerUnit: pt.lot.vpPerUnit.Round(12)}
		if pt.lot.event != uuid.Nil {
			origin := pt.lot.event
			tl.OriginEvent = &origin
		}
		if tl.OriginKind != KindBuy {
			tl.OriginKind = KindTransferIn
		}
		switch tl.OriginSource {
		case CostTrade, CostUser, CostBroker, CostVest, CostUnknown:
		default:
			tl.OriginSource = CostBroker
		}
		if !pt.lot.unknownCost {
			tl.CostKnown = true
			tl.CostEUR = pt.qty.Mul(pt.lot.costPerUnit).Round(2)
		}
		lots = append(lots, tl)
	}
	return lots
}

// MaxInheritedLots bounds the lots one internal transfer inherits (broker_transfer_lots.position).
const MaxInheritedLots = 1000

// ---- values on a date (invest/port.ValuationAtReader, ADR 0006 §5) ----

// priceWindow is how old a price may be and still value a position on a day: the year-end window
// of the ledger (a mark a few days off describes the same price level, one weeks off does not).
const priceWindow = yearEndBefore

var _ port.ValuationAtReader = (*Service)(nil)

// ValuationAt implements port.ValuationAtReader.
func (s *Service) ValuationAt(ctx context.Context, sc scope.Scope, account uuid.UUID, on time.Time) (port.AccountValue, error) {
	var out port.AccountValue
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := getAccount(ctx, tx, account, false)
		if err != nil {
			return err
		}
		out, err = accountValueAt(ctx, tx, a, on)
		return err
	})
	return out, err
}

// ValuationsAt implements port.ValuationAtReader.
func (s *Service) ValuationsAt(ctx context.Context, sc scope.Scope, on time.Time) ([]port.AccountValue, error) {
	var out []port.AccountValue
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		accts, err := listAccounts(ctx, tx, ListAll)
		if err != nil {
			return err
		}
		for _, a := range accts {
			v, err := accountValueAt(ctx, tx, a, on)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return nil
	})
	return out, err
}

func accountValueAt(ctx context.Context, tx pgx.Tx, a Account, on time.Time) (port.AccountValue, error) {
	evs, err := accountEvents(ctx, tx, a.ID)
	if err != nil {
		return port.AccountValue{}, err
	}
	var ids []uuid.UUID
	for _, e := range evs {
		if e.Instrument != nil && !slices.Contains(ids, e.Instrument.ID) {
			ids = append(ids, e.Instrument.ID)
		}
	}
	prices, err := loadPrices(ctx, tx, ids)
	if err != nil {
		return port.AccountValue{}, err
	}
	return valueAt(a, evs, prices, on), nil
}

// valueAt is a's value at the end of on: valueAccount's figures for the day (what net worth shows)
// and their origin. evs are in (trade_date, seq) order.
func valueAt(a Account, evs []Event, prices PriceBook, on time.Time) port.AccountValue {
	day := time.Date(on.Year(), on.Month(), on.Day(), 0, 0, 0, 0, time.UTC)
	out := port.AccountValue{Valuation: port.Valuation{AccountID: a.ID, OwnerID: a.OwnerID, Visibility: a.Visibility,
		Broker: string(a.Broker), Label: a.Label, Day: day}, Origin: port.ValueUnknown, Reason: port.ReasonNoEvents}
	vs := valueAccount(a, evs, prices, []time.Time{day})
	if len(vs) == 0 {
		return out
	}
	out.Valuation, out.Origin, out.Reason = vs[0], port.ValueBrokerMark, ""
	if out.CashUnknown {
		out.Origin, out.Reason = port.ValueUnknown, port.ReasonCashUnknown
		return out
	}
	n := 0
	for n < len(evs) && !evs[n].TradeDate.After(day) {
		n++
	}
	l := Replay(a, evs[:n], prices, day)
	fresh := func(at time.Time) bool { return !at.After(day) && day.Sub(at) <= priceWindow }
	for _, id := range l.order {
		h := l.holdings[id]
		if !h.qty().IsPositive() {
			continue
		}
		// The price valueAccount values the position with: the mark, unless the position's own trade
		// is newer.
		m, marked := markOnOrBefore(prices[id], day)
		byMark := marked && (h.lastPrice == nil || !m.AsOf.Before(h.lastPrice.AsOf))
		switch {
		case byMark && fresh(m.AsOf):
		case !byMark && h.lastPrice != nil && fresh(h.lastPrice.AsOf):
			out.Origin = port.ValueComputed
		default:
			out.Origin, out.Reason = port.ValueUnknown, port.ReasonPriceMissing
			return out
		}
	}
	if len(l.order) == 0 || out.Securities.IsZero() || !out.Cash.IsZero() {
		out.Origin = port.ValueComputed // the cash is what the events add up to
	}
	return out
}

// ---- the German capital-tax ledger (investtax.Ledger, ADR 0006 §5) ----

// CapitalTax is the German capital-tax ledger over this service: the KAP and KAP-INV figures of
// CapitalIncome (the FIFO ledger above, kapchecks.go, fundtype.go, params.go, wht.go) as its year
// facts, the Verlustbescheinigung and Freistellungsauftrag checks as its findings, and the broker
// tax-certificate reader (pdf.go). The German pack registers it (Registrar.CapitalTax); it moves
// into packs/de with the German pack modules.
func (s *Service) CapitalTax() investtax.Ledger { return deCapitalTax{svc: s} }

type deCapitalTax struct{ svc *Service }

var (
	_ investtax.Ledger    = deCapitalTax{}
	_ investtax.Extractor = deCapitalTax{}
)

func (deCapitalTax) Jurisdiction() string { return "DE" }

// YearFacts are CapitalIncome's figures (port.CapitalIncome).
func (l deCapitalTax) YearFacts(ctx context.Context, sc scope.Scope, year int) (any, error) {
	return l.svc.CapitalIncome(ctx, sc, year)
}

// Checks are kapchecks.go's cross-account checks of the year.
func (l deCapitalTax) Checks(ctx context.Context, sc scope.Scope, year int) ([]investtax.Finding, error) {
	ci, err := l.svc.CapitalIncome(ctx, sc, year)
	if err != nil {
		return nil, err
	}
	return kapFindings(ci), nil
}

// The codes of the German ledger's findings.
const (
	// CheckLossCertificate: a domestic broker holds a loss pot that gains elsewhere could offset if
	// its Verlustbescheinigung is requested by 15 December (§43a (3) S. 4 EStG).
	CheckLossCertificate = "de:loss_certificate"
	// CheckExemptionOver: the Freistellungsaufträge exceed the Sparer-Pauschbetrag.
	CheckExemptionOver = "de:exemption_over_allowance"
	// CheckExemptionSplit: a different split of the Freistellungsaufträge over the domestic brokers
	// saves withheld tax.
	CheckExemptionSplit = "de:exemption_split"
)

// kapFindings turns the checks CapitalIncome carries into findings: every loss certificate still
// to request, and the Freistellungsauftrag plan of a year whose orders can still change.
func kapFindings(ci port.CapitalIncome) []investtax.Finding {
	var out []investtax.Finding
	for _, h := range ci.LossCertificates {
		if h.DeadlinePassed {
			continue
		}
		owner, effect, due := h.OwnerID, h.TaxEffect, h.Deadline
		out = append(out, investtax.Finding{Code: CheckLossCertificate, Key: h.AccountID.String() + ":" + h.Pot,
			Severity: taxsys.SevAction, Person: &owner, Effect: &effect, Deadline: &due, Private: h.Visibility != scope.Household,
			Params: map[string]string{"account": h.Label, "pot": h.Pot, "loss_eur": h.Loss.StringFixed(2),
				"offsettable_eur": h.Offsettable.StringFixed(2)}})
	}
	if p := ci.Exemption; p != nil && p.Applicable && (p.OverAllowance || p.NeedsChange) {
		f := investtax.Finding{Code: CheckExemptionSplit, Key: fmt.Sprint(p.Year), Severity: taxsys.SevHint,
			Private: p.Visibility != scope.Household, Params: map[string]string{"allowance_eur": p.Allowance.StringFixed(2),
				"ordered_eur": p.Ordered.StringFixed(2), "used_eur": p.Used.StringFixed(2)}}
		if p.OverAllowance {
			f.Code, f.Severity = CheckExemptionOver, taxsys.SevWarn
		}
		if p.TaxOnUnused.IsPositive() {
			effect := p.TaxOnUnused
			f.Effect = &effect
		}
		out = append(out, f)
	}
	return out
}
