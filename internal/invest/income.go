package invest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AccountReport is one account's tax year, with the details the UI explains.
type AccountReport struct {
	Account     Account
	Income      port.AccountIncome
	Realized    decimal.Decimal
	Fees        decimal.Decimal
	VP          []VPDetail
	StatementID *uuid.UUID
	// Expected is the income the broker taxes in a year (pots netted, after Teilfreistellung): the
	// larger of the previous year and this one, for the Freistellungsauftrag split.
	Expected decimal.Decimal
}

// IncomeReport is one tax year over the accounts in a list scope, with the cross-account checks
// (see port.CapitalIncome).
type IncomeReport struct {
	Year             int
	Accounts         []AccountReport
	LossCertificates []port.LossCertificateHint
	Exemption        *port.ExemptionPlan
}

var _ port.CapitalIncomeReader = (*Service)(nil)

// Income replays every account visible in ls and reports tax year year.
func (s *Service) Income(ctx context.Context, sc scope.Scope, ls ListScope, year int) (IncomeReport, error) {
	if year < 2000 || year > 2100 {
		return IncomeReport{}, fmt.Errorf("%w: year", ErrInvalid)
	}
	var rep IncomeReport
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ledgers, err := s.replayAll(ctx, tx, ls)
		if err != nil {
			return err
		}
		rep, err = s.incomeOf(ctx, tx, ledgers, year)
		return err
	})
	if err != nil {
		return IncomeReport{}, err
	}
	return rep, nil
}

// accountLedger is one account replayed.
type accountLedger struct {
	account Account
	ledger  *Ledger
}

// replayAll replays every account visible in ls, in listing order.
func (s *Service) replayAll(ctx context.Context, tx pgx.Tx, ls ListScope) ([]accountLedger, error) {
	accounts, err := listAccounts(ctx, tx, ls)
	if err != nil {
		return nil, err
	}
	out := make([]accountLedger, 0, len(accounts))
	for _, a := range accounts {
		l, err := s.replay(ctx, tx, a)
		if err != nil {
			return nil, err
		}
		out = append(out, accountLedger{account: a, ledger: l})
	}
	return out, nil
}

// incomeOf reports tax year year of the replayed accounts, with the cross-account checks.
func (s *Service) incomeOf(ctx context.Context, tx pgx.Tx, ledgers []accountLedger, year int) (IncomeReport, error) {
	rep := IncomeReport{Year: year}
	stmts, err := taxStatements(ctx, tx, year)
	if err != nil {
		return IncomeReport{}, err
	}
	orders, err := exemptions(ctx, tx, year)
	if err != nil {
		return IncomeReport{}, err
	}
	for _, al := range ledgers {
		rep.Accounts = append(rep.Accounts, s.accountReport(al.ledger, al.account, year, stmts, orders))
	}
	advise(&rep, s.clock.Now())
	return rep, nil
}

func (s *Service) accountReport(l *Ledger, a Account, year int, stmts map[uuid.UUID]storedStatement,
	orders map[uuid.UUID]exemption) AccountReport {
	y := l.Year(year)
	// The checks add their warning codes to the year, so they run before Warnings().
	reclaims := l.WithholdingReclaims(year)
	vpChecks := l.VorabpauschaleChecks(year, s.clock.Now())
	inc := port.AccountIncome{
		AccountID: a.ID, OwnerID: a.OwnerID, Visibility: a.Visibility, Broker: string(a.Broker), Label: a.Label,
		Domestic: a.Domestic, Lines: y.Lines(), Withheld: y.Withheld(), Evidence: slices.Clone(y.Evidence),
		Warnings: y.Warnings(), WithholdingReclaims: reclaims, VorabpauschaleChecks: vpChecks,
	}
	if year == s.clock.Now().Year() {
		inc.OpenStocks = openStocks(l.Positions())
	}
	rep := AccountReport{Account: a, Realized: y.Realized(), Fees: y.Fees.Round(2), VP: y.VP,
		Expected: decimal.Max(l.Year(year-1).TaxableEstimate(), y.TaxableEstimate())}
	if st, ok := stmts[a.ID]; ok {
		f := st.fields
		inc.Statement = &port.Statement{CapitalIncome: f.CapitalIncome, StockGains: f.StockGains, StockLosses: f.StockLosses,
			OtherLosses: f.OtherLosses, ExemptionUsed: f.ExemptionUsed, KapESt: f.KapESt, Soli: f.Soli, KiSt: f.KiSt,
			ForeignTaxCredited: f.ForeignTaxCredited, DocumentID: st.document, Confirmed: st.confirmed}
		id := st.id
		rep.StatementID = &id
	}
	if o, ok := orders[a.ID]; ok {
		inc.ExemptionOrder, inc.ExemptionJoint = o.amount, o.joint
	}
	switch {
	case inc.Statement != nil:
		inc.ExemptionUsed = inc.Statement.ExemptionUsed
	case a.Domestic:
		// What the broker would have exempted: its taxable income up to the order.
		inc.ExemptionUsed = decimal.Min(inc.ExemptionOrder, y.TaxableEstimate())
		inc.ExemptionUsedEstimated = true
	}
	rep.Income = inc
	return rep
}

// CapitalIncome implements port.CapitalIncomeReader for the tax module: every account the caller
// may see, with its owner, so tax builds each person's Anlage KAP / KAP-INV.
func (s *Service) CapitalIncome(ctx context.Context, sc scope.Scope, year int) (port.CapitalIncome, error) {
	rep, err := s.Income(ctx, sc, ListAll, year)
	if err != nil {
		return port.CapitalIncome{}, err
	}
	out := port.CapitalIncome{Year: year, LossCertificates: rep.LossCertificates, Exemption: rep.Exemption}
	for _, r := range rep.Accounts {
		out.Accounts = append(out.Accounts, r.Income)
	}
	out.Accounts = mergeForeignBrokers(out.Accounts)
	return out, nil
}

// mergeForeignBrokers sums the accounts one person holds at the same foreign broker (two IBKR
// accounts) into one entry per broker: the tax return declares what a foreign broker paid, and
// loss offsetting at a broker (share losses against share gains, §20 (6) EStG) spans all of its
// accounts. Domestic accounts and accounts with a Jahressteuerbescheinigung stay as they are (the
// certificate is per account), and so do accounts filed under "other" (that may be any number of
// different brokers). Accounts of different visibility are merged too (a private account's loss
// must offset a shared one's gain): the entry is then private, so a figure that includes a private
// account is never shown as shared. The other member only ever gets the accounts they may see, so
// their view never merges anything private. Internal transfers between the merged accounts are no sale
// and carry no figures, so nothing is counted twice.
func mergeForeignBrokers(in []port.AccountIncome) []port.AccountIncome {
	type key struct {
		owner  uuid.UUID
		broker string
	}
	idx := map[key]int{}
	var out []port.AccountIncome
	for _, a := range in {
		if a.Domestic || a.Statement != nil || a.Broker == string(BrokerOther) {
			out = append(out, a)
			continue
		}
		k := key{a.OwnerID, a.Broker}
		i, ok := idx[k]
		if !ok {
			idx[k] = len(out)
			out = append(out, a)
			continue
		}
		merged := addIncome(out[i], a)
		if a.Visibility == scope.Private {
			merged.Visibility = scope.Private
		}
		out[i] = merged
	}
	return out
}

// addIncome adds account b's figures to a (same person, same foreign broker).
func addIncome(a, b port.AccountIncome) port.AccountIncome {
	if b.Label != "" && b.Label != a.Label {
		a.Label = strings.TrimSpace(a.Label + " + " + b.Label)
	}
	l, m := a.Lines, b.Lines
	l.Dividends = l.Dividends.Add(m.Dividends)
	l.Interest = l.Interest.Add(m.Interest)
	l.StockGains = l.StockGains.Add(m.StockGains)
	l.StockLosses = l.StockLosses.Add(m.StockLosses)
	l.OtherGains = l.OtherGains.Add(m.OtherGains)
	l.OtherLosses = l.OtherLosses.Add(m.OtherLosses)
	l.ForeignTaxPaid = l.ForeignTaxPaid.Add(m.ForeignTaxPaid)
	l.ForeignTaxCreditable = l.ForeignTaxCreditable.Add(m.ForeignTaxCreditable)
	funds := slices.Clone(l.Funds)
	for _, f := range m.Funds {
		found := false
		for i := range funds {
			if funds[i].Category == f.Category {
				g := funds[i]
				g.Distributions = g.Distributions.Add(f.Distributions)
				g.Vorabpauschale = g.Vorabpauschale.Add(f.Vorabpauschale)
				g.SaleResult = g.SaleResult.Add(f.SaleResult)
				g.TaxableAfterExemption = g.TaxableAfterExemption.Add(f.TaxableAfterExemption)
				funds[i] = g
				found = true
				break
			}
		}
		if !found {
			funds = append(funds, f)
		}
	}
	l.Funds = funds
	a.Lines = l
	a.Withheld.Total = a.Withheld.Total.Add(b.Withheld.Total)
	a.Withheld.KapESt = a.Withheld.KapESt.Add(b.Withheld.KapESt)
	a.Withheld.Soli = a.Withheld.Soli.Add(b.Withheld.Soli)
	a.Withheld.KiSt = a.Withheld.KiSt.Add(b.Withheld.KiSt)
	a.Withheld.Split = a.Withheld.Split && b.Withheld.Split
	a.ExemptionOrder = a.ExemptionOrder.Add(b.ExemptionOrder)
	a.ExemptionJoint = a.ExemptionJoint || b.ExemptionJoint
	a.ExemptionUsed = a.ExemptionUsed.Add(b.ExemptionUsed)
	a.ExemptionUsedEstimated = a.ExemptionUsedEstimated || b.ExemptionUsedEstimated
	a.Evidence = append(slices.Clone(a.Evidence), b.Evidence...)
	a.WithholdingReclaims = mergeReclaims(a.WithholdingReclaims, b.WithholdingReclaims)
	a.VorabpauschaleChecks = mergeVPChecks(a.VorabpauschaleChecks, b.VorabpauschaleChecks)
	a.AccountIDs = append(append([]uuid.UUID{}, a.Accounts()...), b.Accounts()...)
	a.OpenStocks = append(slices.Clone(a.OpenStocks), b.OpenStocks...)
	ws := slices.Clone(a.Warnings)
	for _, w := range b.Warnings {
		if !slices.Contains(ws, w) {
			ws = append(ws, w)
		}
	}
	slices.Sort(ws)
	a.Warnings = ws
	return a
}

// BrokerValue is the value held at one broker.
type BrokerValue struct {
	Broker   Broker
	ValueEUR decimal.Decimal
}

// AccountLoss is a share loss stuck at a domestic broker: only a Verlustbescheinigung (requested
// by 15 December, §43a (3) EStG) moves it to the tax return.
type AccountLoss struct {
	AccountID uuid.UUID
	Label     string
	Broker    Broker
	Amount    decimal.Decimal
}

// AccountValue is the value held in one account (several accounts at one broker are listed apart).
type AccountValue struct {
	Account   Account
	ValueEUR  decimal.Decimal
	Positions int
}

// Summary is the KPI row of the Invest page.
type Summary struct {
	Year int
	// ValueEUR is today's value for the running (or a future) year; for a past year it is the
	// value on 31 December of that year (YearEnd), with positions lacking a year-end price at cost.
	ValueEUR             decimal.Decimal
	YearEnd              bool
	Positions            int // positions the value covers
	ByBroker             []BrokerValue
	ByAccount            []AccountValue
	ValuedAtCost         int // positions without a price (today: none at all; past year: none at year end)
	DividendsEUR         decimal.Decimal
	ForeignTaxPaid       decimal.Decimal
	ForeignTaxCreditable decimal.Decimal
	RealizedEUR          decimal.Decimal
	StockLosses          []AccountLoss
	ExemptionOrdered     decimal.Decimal
	ExemptionUsed        decimal.Decimal
	ExemptionAllowance   decimal.Decimal
	ForeignFunds         int        // fund positions at foreign brokers: Vorabpauschale computed here
	VP                   []VPDetail // Vorabpauschalen accruing in Year
	Warnings             []string
}

// yearTotals sums one tax year's account reports the way the KPI row and the year table show
// them: dividends gross (fund distributions included), withholding, realized result, the
// Vorabpauschale, German taxes withheld and the Sparer-Pauschbetrag.
type yearTotals struct {
	Dividends, ForeignTaxPaid, ForeignTaxCreditable, Realized decimal.Decimal
	Vorabpauschale, Withheld, ExemptionOrdered, ExemptionUsed decimal.Decimal
	Bought, Sold                                              decimal.Decimal
	people                                                    map[uuid.UUID]bool
}

func (t *yearTotals) add(r AccountReport) {
	if t.people == nil {
		t.people = map[uuid.UUID]bool{}
	}
	t.people[r.Account.OwnerID] = true
	l := r.Income.Lines
	t.Dividends = t.Dividends.Add(l.Dividends)
	for _, f := range l.Funds {
		t.Dividends = t.Dividends.Add(f.Distributions)
		t.Vorabpauschale = t.Vorabpauschale.Add(f.Vorabpauschale)
	}
	t.ForeignTaxPaid = t.ForeignTaxPaid.Add(l.ForeignTaxPaid)
	t.ForeignTaxCreditable = t.ForeignTaxCreditable.Add(l.ForeignTaxCreditable)
	t.Realized = t.Realized.Add(r.Realized)
	t.Withheld = t.Withheld.Add(r.Income.Withheld.Total)
	t.ExemptionOrdered = t.ExemptionOrdered.Add(r.Income.ExemptionOrder)
	t.ExemptionUsed = t.ExemptionUsed.Add(r.Income.ExemptionUsed)
}

// allowance is the Sparer-Pauschbetrag of the people whose accounts were added (at least one).
func (t *yearTotals) allowance(year int) decimal.Decimal {
	params, ok := ParamsFor(year)
	if !ok {
		params, _ = ParamsFor(2026)
	}
	return params.SparerPauschbetrag.Mul(decimal.NewFromInt(int64(max(len(t.people), 1))))
}

// Summary computes the KPIs for tax year year over the list scope.
func (s *Service) Summary(ctx context.Context, sc scope.Scope, ls ListScope, year int) (Summary, error) {
	if year < 2000 || year > 2100 {
		return Summary{}, fmt.Errorf("%w: year", ErrInvalid)
	}
	var rep IncomeReport
	var ledgers []accountLedger
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if ledgers, err = s.replayAll(ctx, tx, ls); err != nil {
			return err
		}
		rep, err = s.incomeOf(ctx, tx, ledgers, year)
		return err
	})
	if err != nil {
		return Summary{}, err
	}
	out := Summary{Year: year}
	var t yearTotals
	domestic := map[uuid.UUID]bool{}
	warnings := map[string]bool{}
	for _, r := range rep.Accounts {
		domestic[r.Account.ID] = r.Account.Domestic
		t.add(r)
		out.VP = append(out.VP, r.VP...)
		l := r.Income.Lines
		losses := l.StockLosses.Sub(l.StockGains)
		if r.Income.Statement != nil {
			losses = r.Income.Statement.StockLosses
		}
		if r.Account.Domestic && losses.IsPositive() {
			out.StockLosses = append(out.StockLosses, AccountLoss{AccountID: r.Account.ID, Label: r.Account.Label,
				Broker: r.Account.Broker, Amount: losses})
		}
		for _, w := range r.Income.Warnings {
			warnings[w] = true
		}
	}
	out.DividendsEUR, out.ForeignTaxPaid, out.ForeignTaxCreditable = t.Dividends, t.ForeignTaxPaid, t.ForeignTaxCreditable
	out.RealizedEUR, out.ExemptionOrdered, out.ExemptionUsed = t.Realized, t.ExemptionOrdered, t.ExemptionUsed
	out.ExemptionAllowance = t.allowance(year)
	byBroker := map[Broker]decimal.Decimal{}
	var brokers []Broker
	addBroker := func(b Broker, v decimal.Decimal) {
		if _, seen := byBroker[b]; !seen {
			brokers = append(brokers, b)
		}
		byBroker[b] = byBroker[b].Add(v)
	}
	byAccount := map[uuid.UUID]int{}
	for _, r := range rep.Accounts {
		byAccount[r.Account.ID] = len(out.ByAccount)
		out.ByAccount = append(out.ByAccount, AccountValue{Account: r.Account})
	}
	positions, err := s.positionsOnly(ctx, sc, ls)
	if err != nil {
		return Summary{}, err
	}
	for _, p := range positions {
		if p.Instrument.Kind.IsFund() && !domestic[p.AccountID] {
			out.ForeignFunds++
		}
	}
	if year < s.clock.Now().Year() {
		// A past year shows what was held on its 31 December, never today's value.
		out.YearEnd = true
		for _, al := range ledgers {
			v := al.ledger.YearEndValue(year)
			if !v.Known || v.Positions == 0 {
				continue
			}
			i := byAccount[al.account.ID]
			out.ByAccount[i].ValueEUR, out.ByAccount[i].Positions = v.ValueEUR, v.Positions
			out.ValueEUR = out.ValueEUR.Add(v.ValueEUR)
			out.Positions += v.Positions
			out.ValuedAtCost += v.AtCost
			addBroker(al.account.Broker, v.ValueEUR)
		}
	} else {
		for _, p := range positions {
			if i, ok := byAccount[p.AccountID]; ok {
				out.ByAccount[i].ValueEUR = out.ByAccount[i].ValueEUR.Add(p.ValueEUR())
				out.ByAccount[i].Positions++
			}
			v := p.ValueEUR()
			out.Positions++
			if p.PriceEUR == nil {
				out.ValuedAtCost++
				if p.UnknownCostQty.IsPositive() {
					// Valued at cost, but part of the units has no cost: the value is understated.
					warnings["incomplete_cost:"+p.Instrument.ISIN] = true
				}
			}
			addBroker(p.Broker, v)
			out.ValueEUR = out.ValueEUR.Add(v)
		}
	}
	for _, b := range brokers {
		out.ByBroker = append(out.ByBroker, BrokerValue{Broker: b, ValueEUR: byBroker[b]})
	}
	for w := range warnings {
		out.Warnings = append(out.Warnings, w)
	}
	slices.Sort(out.Warnings)
	return out, nil
}

// MaxYears bounds the year table: years before it are left out (a depot older than that is
// summarised from its first year within the bound).
const MaxYears = 40

// YearRow is one calendar year of the year table.
type YearRow struct {
	Year         int
	Bought, Sold decimal.Decimal // buys (fees included) and sale proceeds (after fees)
	// Transfers: units that came in or left without a trade (TransferFlow), internal transfers
	// between two accounts of the scope left out.
	Transfers TransferFlow
	// Vests: the share plan's vests (gross value at vest, taxed as wage), apart from Transfers.
	Vests              VestFlow
	Dividends          decimal.Decimal // gross, fund distributions included
	ForeignTaxPaid     decimal.Decimal
	Realized           decimal.Decimal
	Vorabpauschale     decimal.Decimal // accruing in this tax year (for the previous calendar year)
	Withheld           decimal.Decimal // German taxes the brokers withheld
	ExemptionUsed      decimal.Decimal
	ExemptionAllowance decimal.Decimal
	Current            bool            // the running year: the value is today's
	ValueEUR           decimal.Decimal // at year end (or today), positions without a price at cost
	CostEUR            decimal.Decimal // cost basis of what was held then
	Positions, AtCost  int
}

// YearsReport is the year table over a list scope, newest year first.
type YearsReport struct {
	Rows []YearRow
	// Withholding: some account in the scope is at a domestic broker, so German taxes withheld are
	// known (a foreign broker withholds none; the tax return settles it).
	Withholding bool
}

// Years reports every calendar year from the first event in the scope to now, from the same
// replay and the same tax-year figures as Summary and Income.
func (s *Service) Years(ctx context.Context, sc scope.Scope, ls ListScope) (YearsReport, error) {
	var out YearsReport
	now := s.clock.Now().Year()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ledgers, err := s.replayAll(ctx, tx, ls)
		if err != nil {
			return err
		}
		first := 0
		for _, al := range ledgers {
			out.Withholding = out.Withholding || al.account.Domestic
			if f := al.ledger.FirstYear(); f != 0 && (first == 0 || f < first) {
				first = f
			}
		}
		if first == 0 {
			return nil
		}
		first = max(first, now-MaxYears+1, 2000)
		inScope := map[uuid.UUID]bool{}
		for _, al := range ledgers {
			inScope[al.account.ID] = true
		}
		within := func(acct uuid.UUID) bool { return inScope[acct] }
		for y := min(now, 2100); y >= first; y-- {
			rep, err := s.incomeOf(ctx, tx, ledgers, y)
			if err != nil {
				return err
			}
			var t yearTotals
			row := YearRow{Year: y, Current: y == now}
			for _, r := range rep.Accounts {
				t.add(r)
			}
			for _, al := range ledgers {
				yr := al.ledger.Year(y)
				t.Bought, t.Sold = t.Bought.Add(yr.Bought), t.Sold.Add(yr.Sold)
				row.Transfers.add(yr.Transfers(within))
				row.Vests.add(yr.Vests)
				if row.Current {
					continue
				}
				v := al.ledger.YearEndValue(y)
				row.ValueEUR, row.CostEUR = row.ValueEUR.Add(v.ValueEUR), row.CostEUR.Add(v.CostEUR)
				row.Positions, row.AtCost = row.Positions+v.Positions, row.AtCost+v.AtCost
			}
			row.Bought, row.Sold = t.Bought.Round(2), t.Sold.Round(2)
			row.Vests.Value, row.Vests.SoldToCover = row.Vests.Value.Round(2), row.Vests.SoldToCover.Round(2)
			row.Vests.Withheld = row.Vests.Withheld.Round(2)
			row.Dividends, row.ForeignTaxPaid, row.Realized = t.Dividends, t.ForeignTaxPaid, t.Realized
			row.Vorabpauschale, row.Withheld = t.Vorabpauschale, t.Withheld
			row.ExemptionUsed, row.ExemptionAllowance = t.ExemptionUsed, t.allowance(y)
			out.Rows = append(out.Rows, row)
		}
		return nil
	})
	if err != nil {
		return YearsReport{}, err
	}
	if len(out.Rows) > 0 && out.Rows[0].Current {
		// Today's value, exactly as the KPI row shows it.
		positions, err := s.positionsOnly(ctx, sc, ls)
		if err != nil {
			return YearsReport{}, err
		}
		r := &out.Rows[0]
		for _, p := range positions {
			r.ValueEUR = r.ValueEUR.Add(p.ValueEUR())
			r.CostEUR = r.CostEUR.Add(p.CostEUR)
			r.Positions++
			if p.PriceEUR == nil {
				r.AtCost++
			}
		}
	}
	return out, nil
}

// openStocks are the share positions of known cost with a price (port.AccountIncome.OpenStocks):
// funds and ETFs (KAP-INV, Teilfreistellung) and bonds are not in the Aktientopf.
func openStocks(ps []Position) []port.OpenStock {
	var out []port.OpenStock
	for _, p := range ps {
		if p.Instrument.Kind != InstrumentStock || p.PriceEUR == nil || p.UnknownCostQty.IsPositive() || !p.Quantity.IsPositive() {
			continue
		}
		value := p.ValueEUR()
		out = append(out, port.OpenStock{InstrumentID: p.Instrument.ID, ISIN: p.Instrument.ISIN, Name: p.Instrument.Name,
			Quantity: p.Quantity, CostEUR: p.CostEUR, ValueEUR: value, Unrealized: value.Sub(p.CostEUR).Round(2),
			PriceAsOf: p.PriceAsOf})
	}
	return out
}
