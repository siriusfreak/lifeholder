package invest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// EquatePlus «Completed transactions» export (CompletedTransactions_<user id>.xlsx, §9.75): the
// plan's own record of every order — vests delivered or sold to cover, transfers out, sales. A
// sheet of metadata rows (participant, user id, as-of date), then the header
//
//	Order reference | Date | Order type | Quantity | Status | Execution price | Instrument |
//	Product type | Strike price / cost basis | Taxes withheld | Fees | Net proceeds | Net units |
//	Foreign exchange currency | Foreign exchange rate | Net proceeds after foreign exchange
//
// Dates are Excel serial numbers with a time of day; empty cells are left out of the sheet (rows
// are sparse, so cells are read by their reference, not their position). Order types: a
// Sell-to-cover is a vest of Quantity gross shares of which Quantity − Net units were sold at the
// execution price (the value at vest) for Taxes withheld + Fees, Net proceeds the cash left; a
// Delivery is a vest with the tax from the payroll (Net units = Quantity); a Transfer moves shares
// out of the plan (Cancelled ones are skipped); Sell and Purchase (ESPP) are what they say. The
// money columns are in the plan's currency (the execution price's); the exchange rate converts only
// the net proceeds paid out (EUR per plan unit), so the sale is converted at the ECB rate.
//
// Vests are booked exactly as an allocations download of the same vest (matched to the payslip,
// the payslip's value as cost basis), with the order reference as source key; the order's day is
// the vest's (the plan's record: a vest an allocations download booked on another day moves to
// it). Transfers are booked as the confirmation of transfer (transfer_out:<reference>, the same id
// the confirmation's Transaction ID gives). The equateplus plugin reads the workbook
// (invest.PlanReader's ReadPlan).

// CompletedTransactions is the layout of the export (raw "layout" of its events).
const CompletedTransactions = "completed_transactions"

// planCurrency is the currency of the plan's prices: the upload's, else the security's, else US
// dollars when the export converts proceeds into euros (assumed: noted), else euros.
func planCurrency(ctx context.Context, tx pgx.Tx, given, isin string, orders []EquatePlusOrder) (string, bool, error) {
	if given != "" {
		return given, false, nil
	}
	if isin != "" {
		var ccy string
		err := tx.QueryRow(ctx, `SELECT currency FROM instruments WHERE isin = $1 AND currency IS NOT NULL
			ORDER BY updated_at DESC LIMIT 1`, isin).Scan(&ccy)
		if err == nil && currencyPattern.MatchString(ccy) {
			return ccy, false, nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", false, err
		}
	}
	for _, o := range orders {
		if o.FXRate.IsPositive() && fxport.IsEUR(fxCurrencySign(o.FXCurrency)) {
			return "USD", true, nil
		}
	}
	return "EUR", true, nil
}

// planSecurity is the plan's security when no payslip vest names it: the plan account's, else the
// security of the owner's depots whose name the export prints.
func planSecurity(ctx context.Context, tx pgx.Tx, instrument string) (string, string, error) {
	acct, err := findAccount(ctx, tx, BrokerEquatePlus)
	if err != nil {
		return "", "", err
	}
	if acct != nil {
		isin, err := accountISIN(ctx, tx, acct.ID)
		if err != nil || isin != "" {
			return isin, "", err
		}
	}
	if instrument == "" {
		return "", "", nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT i.isin, i.name, i.symbol FROM broker_events e JOIN instruments i ON i.id = e.instrument_id
		WHERE e.owner_id = lh_user_id()`)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	var hits []string
	var name string
	for rows.Next() {
		var isin, n, sym string
		if err := rows.Scan(&isin, &n, &sym); err != nil {
			return "", "", err
		}
		if nameMatches(instrument, Instrument{Name: n, Symbol: sym}) && !slices.Contains(hits, isin) {
			hits, name = append(hits, isin), n
		}
	}
	if err := rows.Err(); err != nil || len(hits) != 1 {
		return "", "", err
	}
	return hits[0], name, nil
}

// fxCurrencySign is the currency of the export's foreign exchange currency cell («€», «EUR»; "" when
// none).
func fxCurrencySign(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	switch s {
	case "$", "US$":
		return "USD"
	case "€":
		return "EUR"
	case "£":
		return "GBP"
	}
	if currencyPattern.MatchString(s) {
		return s
	}
	return ""
}

// importEquatePlusXLSX books a completed-transactions export (its orders, oldest first).
func (s *Service) importEquatePlusXLSX(ctx context.Context, sc scope.Scope, f ImportFile, orders []EquatePlusOrder) (Import, error) {
	var err error
	var notes []string
	note := func(n string) {
		if !slices.Contains(notes, n) {
			notes = append(notes, n)
		}
	}
	// The security and currency the payslips do not give.
	instrument := ""
	for _, o := range orders {
		if o.Instrument != "" {
			instrument = o.Instrument
			break
		}
	}
	isin, name, ccy := f.ISIN, f.Name, f.Currency
	if isin != "" && !ValidISIN(isin) {
		return Import{}, fmt.Errorf("%w: isin", ErrInvalid)
	}
	if ccy != "" && !currencyPattern.MatchString(ccy) {
		return Import{}, fmt.Errorf("%w: currency", ErrInvalid)
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if isin == "" {
			var n string
			var err error
			if isin, n, err = planSecurity(ctx, tx, instrument); err != nil {
				return err
			}
			name = firstNonEmpty(name, n)
		}
		assumed := false
		var err error
		ccy, assumed, err = planCurrency(ctx, tx, ccy, isin, orders)
		if assumed && ccy != "EUR" {
			note("currency_assumed")
		}
		return err
	})
	if err != nil {
		return Import{}, err
	}
	name = firstNonEmpty(name, instrument)

	// Vests: planned outside the transaction (they read the payslips through EquityBasis).
	var vests []VestAllocationPlan
	var vestNotes []VestDetails
	skipped := 0
	for _, o := range orders {
		if !o.Done() || (o.Kind != OrderSellToCover && o.Kind != OrderDelivery) {
			continue
		}
		if !o.Quantity.IsPositive() || !o.Price.IsPositive() {
			skipped++
			continue
		}
		a := EquatePlusAllocations{Layout: AllocVest, Plan: o.Product, Instrument: o.Instrument, Shares: o.Quantity, Price: o.Price,
			Currency: ccy, Tax: o.Tax, Grants: 1, Key: o.Reference}
		day := o.Date
		opt := AllocationOptions{Date: &day, Name: f.Name, TaxPaid: TaxPaidPayroll, Record: &VestRecordOptions{Key: o.Reference}}
		if f.ISIN != "" {
			opt.ISIN = f.ISIN
		}
		switch {
		case o.Kind == OrderSellToCover && o.Sold().IsPositive():
			opt.TaxPaid = TaxPaidSold
			opt.Record.Sale = &VestSale{Shares: o.Sold(), Price: o.Price, Fee: o.Fees, Date: o.Date}
		case o.Kind == OrderSellToCover && o.NetUnits == nil:
			// No net units printed: still sold to cover, the shares estimated from the tax.
			opt.TaxPaid = TaxPaidSold
		}
		if o.Reference == "" {
			opt.Record.Key = fmt.Sprintf("xlsx:%s:%s", o.Date.Format(time.DateOnly), o.Quantity)
		}
		p, err := s.planVestAllocation(ctx, sc, a, opt)
		if err != nil {
			return Import{}, err
		}
		if p.ISIN == "" {
			p.ISIN = isin
		}
		if p.Name == "" || p.Name == a.Instrument {
			p.Name = firstNonEmpty(p.Name, name)
		}
		if isin == "" && p.ISIN != "" {
			isin = p.ISIN // later rows (transfers) take the security the payslip vests name
		}
		if err := vestPlanError(p); err != nil {
			d := VestDetails{Date: day.Format(time.DateOnly), DateSource: DatePlan, Shares: o.Quantity.String(),
				SoldShares: p.SoldShares.String(), TaxPaid: p.TaxPaid, Reference: o.Reference}
			if p.Conflict != nil {
				d.Notes = []string{"vest_booked_elsewhere"}
				note("vest_booked_elsewhere")
			} else {
				d.Notes = []string{"vest_not_booked"}
				note("vest_not_booked")
			}
			vestNotes = append(vestNotes, d)
			continue
		}
		vests = append(vests, p)
	}
	if isin == "" {
		for _, o := range orders {
			if o.Done() && o.Kind != "" && o.Kind != OrderSellToCover && o.Kind != OrderDelivery {
				return Import{}, fmt.Errorf("%w: the plan's security is unknown; give its ISIN", ErrInvalid)
			}
		}
	}

	var rates fxport.Table
	if !fxport.IsEUR(ccy) && len(orders) > 0 {
		from, to := orders[0].Date, orders[len(orders)-1].Date
		if rates, err = fxport.Load(ctx, s.fx, sc, []string{ccy}, from.AddDate(0, 0, -7), to); err != nil {
			return Import{}, err
		}
	}

	var out Import
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		acct, err := s.resolveEquatePlusAccount(ctx, tx, sc, f)
		if err != nil {
			return err
		}
		id, err := insertImport(ctx, tx, sc, acct.Visibility, &acct.ID, SourceEquatePlus, ImportRunning, f.Filename, nil)
		if err != nil {
			return err
		}
		details := ImportDetails{}
		b := Batch{Broker: BrokerEquatePlus, BaseCurrency: "EUR", Skipped: skipped}
		dups := 0
		for _, p := range vests {
			vb, d, vd, err := s.vestBatch(ctx, tx, acct, p, rates)
			if err != nil {
				return err
			}
			vd.Notes = p.Notes
			for _, n := range p.Notes {
				note(n)
			}
			if vd.MovedFrom != "" {
				note("vest_date_moved")
			}
			b.Merge(vb)
			dups += d
			details.Vests = append(details.Vests, vd)
		}
		details.Vests = append(details.Vests, vestNotes...)
		for _, o := range orders {
			switch {
			case o.Kind == OrderSellToCover || o.Kind == OrderDelivery:
				continue
			case !o.Done():
				b.Skipped++ // cancelled, rejected, pending
				continue
			case o.Kind == "" || !o.Quantity.IsPositive():
				b.Skipped++
				continue
			case o.Kind == OrderTransfer:
				day := o.Date
				p := TransferAllocationPlan{Shares: o.Quantity, ISIN: isin, Name: firstNonEmpty(o.Instrument, name), Date: &day,
					DateSource: DatePlan, TransactionID: o.Reference, key: TransferOutSourcePrefix + o.Reference}
				if o.Reference == "" {
					p.key = fmt.Sprintf("%s%s:%s", TransferOutSourcePrefix, day.Format(time.DateOnly), o.Quantity)
				}
				if err := s.planTransfer(ctx, tx, &p, o.Instrument); err != nil {
					return err
				}
				tb, d, td, tnotes, err := s.transferBatch(ctx, tx, p, SourceEquatePlus)
				if err != nil {
					return err
				}
				for _, n := range tnotes {
					note(n)
				}
				b.Merge(tb)
				dups += d
				details.Transfers = append(details.Transfers, td)
				continue
			}
			// A sale or an ESPP purchase, at the execution price.
			price := o.Price
			if o.Kind == OrderPurchase && !price.IsPositive() {
				price = o.CostBasis
			}
			if !price.IsPositive() {
				b.Skipped++
				continue
			}
			kind := PlanSell
			if o.Kind == OrderPurchase {
				kind = PlanPurchase
			}
			ref := o.Reference
			if ref == "" {
				ref = fmt.Sprintf("xlsx:%s:%s", o.Date.Format(time.DateOnly), o.Quantity)
			}
			row := EquatePlusRow{Kind: kind, Date: o.Date, ISIN: isin, Name: firstNonEmpty(o.Instrument, name), Plan: o.Product,
				Quantity: o.Quantity, Price: price, Currency: ccy, Amount: o.Quantity.Mul(price).Round(2), Fee: o.Fees,
				SourceID: kind.SourcePrefix() + ref, Raw: map[string]string{"layout": CompletedTransactions, "reference": o.Reference,
					"order_type": o.Type, "tax_withheld": o.Tax.String(), "net_proceeds": o.NetProceeds.String()}}
			ob, noRate := EquatePlusBatch(EquatePlusFile{Rows: []EquatePlusRow{row}}, rates)
			if noRate > 0 {
				note("no_rate")
			}
			b.Merge(ob)
		}
		res, err := s.apply(ctx, tx, sc, acct, b, id, SourceEquatePlus, nil, "user")
		if err != nil {
			return err
		}
		res.duplicates += dups
		if details.Linked, err = s.syncPlanTransfers(ctx, tx, sc, acct.ID); err != nil {
			return err
		}
		details.Notes = notes
		res.status, res.account = ImportDone, &acct
		if err := setImportDetails(ctx, tx, id, details); err != nil {
			return err
		}
		if err := s.finish(ctx, tx, sc, id, acct.Visibility, res, "user"); err != nil {
			return err
		}
		out, err = getImport(ctx, tx, id)
		return err
	})
	return out, err
}
