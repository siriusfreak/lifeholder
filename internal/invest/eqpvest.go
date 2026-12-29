package invest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Placing an allocations vest (§9.75). The download names neither a day nor the security, so it is
// matched to one of the owner's payslip vests (payroll's EquityVest, read through EquityBasis) by
// the plan's matcher (VestMatcher, the equateplus plugin's: at the ECB rate of a day around the
// payslip month, the plan's tax against the payslip's sell-to-cover credit, else the vest's value
// against the payslip's; it refuses when two vests fit about equally well). The vest's day comes from what the owner's records
// already say about that vest (the plan's own record, acquisition lots entered for a later depot
// transfer); a day derived from another vest's pattern is only proposed. The tax decides the
// booking: with a sell-to-cover on the payslip the plan sold whole shares for it; when the payslip
// shows the tax taken from the wage (no sell-to-cover), every share stayed in the plan.

// vestNoteThreshold: a matched vest whose value (or, with a sell-to-cover, tax) deviates more than
// this from the payslip's is reported.
var vestNoteThreshold = decimal.RequireFromString("0.02")

// ErrVestDate is returned when an allocations file cannot be booked without the day the owner
// gives (no record of the vest's day, or several payslip vests fit).
var ErrVestDate = errors.New("invest: the vest date is needed")

// ErrVestUnmatched is returned when no payslip vest fits an allocations vest and the upload does
// not give the day, the security and how the tax was paid.
var ErrVestUnmatched = errors.New("invest: no payslip vest matches the file")

// ErrVestBooked is returned when the payslip vest a file is matched to is booked already from
// another file as a different vest (other shares): two files must not book one payslip vest.
var ErrVestBooked = errors.New("invest: this vest is booked already from another file")

// VestBookedError names the file that booked the payslip vest (errors.Is ErrVestBooked).
type VestBookedError struct {
	Filename string
	Date     time.Time
	Shares   decimal.Decimal
}

func (e *VestBookedError) Error() string {
	return fmt.Sprintf("%v: %q, %s, %s shares", ErrVestBooked, e.Filename, e.Date.Format(time.DateOnly), e.Shares)
}

func (e *VestBookedError) Unwrap() error { return ErrVestBooked }

// Where a vest's cost basis comes from (§20 Abs. 4 S. 1 EStG: the value taxed as wage).
const (
	BasisPayslip = "payslip" // the matched payslip's geldwerter Vorteil, §3 Nr. 39 part included
	BasisPlan    = "plan"    // no payslip matched: the plan's value at vest at the ECB rate of the day
)

// How the tax of a vest was paid.
const (
	TaxPaidSold    = "sold"    // shares sold to cover it
	TaxPaidPayroll = "payroll" // taken from the wage: every share stayed
)

// Sources of a vest or transfer day.
const (
	DateGiven   = "given"   // the owner's
	DatePlan    = "plan"    // the plan's own vest record
	DateLots    = "lots"    // acquisition lots the owner entered for that vest
	DatePattern = "pattern" // proposed from another vest's day (to be confirmed)
	DateBroker  = "broker"  // the receiving broker's transfer of the same shares
	DateNone    = ""
)

// VestMatch is a payslip vest an allocations file may be.
type VestMatch struct {
	Tranche port.VestTranche
	// ValueOff and TaxOff are the relative deviations (0.03 = 3 %); TaxOff is nil without a
	// sell-to-cover on the payslip. Score ranks the candidates.
	ValueOff, Score decimal.Decimal
	TaxOff          *decimal.Decimal
}

// SoldToCover reports whether the payslip shows the tax paid by a sell-to-cover sale.
func (m VestMatch) SoldToCover() bool {
	return m.Tranche.SoldToCover != nil && m.Tranche.SoldToCover.IsPositive()
}

func relOff(got, want decimal.Decimal) decimal.Decimal {
	if !want.IsPositive() {
		return decimal.NewFromInt(1)
	}
	return got.Sub(want).Abs().Div(want)
}

// matchVests ranks the owner's payslip vests for a with the plan's matcher.
func matchVests(match VestMatcher, a EquatePlusAllocations, tranches []port.VestTranche, rates fxport.Table,
	day *time.Time) (ranked []VestMatch, best *VestMatch, ambiguous bool) {
	vests := make([]PayslipVest, len(tranches))
	for i, t := range tranches {
		lo, hi := monthWindow(t.Period)
		vests[i] = PayslipVest{From: lo, To: hi, Value: t.Value, SoldToCover: t.SoldToCover, Purchase: t.Kind == "purchase"}
	}
	fits, pick, ambiguous := match(a, vests, rates, day)
	at := -1
	for _, f := range fits {
		if f.Index < 0 || f.Index >= len(tranches) {
			continue
		}
		if f.Index == pick {
			at = len(ranked)
		}
		ranked = append(ranked, VestMatch{Tranche: tranches[f.Index], ValueOff: f.ValueOff, Score: f.Score, TaxOff: f.TaxOff})
	}
	if at >= 0 {
		best = &ranked[at]
	}
	return ranked, best, ambiguous
}

// vestDay is what the owner's records say about the day of a vest: the plan's own record, else the
// acquisition day of lots entered for it (the most shares). Otherwise a day following the pattern
// of the person's other vests whose day is known (DatePattern: a proposal only).
func vestDay(t port.VestTranche, all []port.VestTranche) (time.Time, string) {
	if t.Record != nil {
		return t.Record.Date, DatePlan
	}
	if d, ok := lotDay(t); ok {
		return d, DateLots
	}
	for _, o := range all {
		if o.PayslipID == t.PayslipID || o.PersonID != t.PersonID {
			continue
		}
		known, ok := time.Time{}, false
		if o.Record != nil {
			known, ok = o.Record.Date, true
		} else {
			known, ok = lotDay(o)
		}
		if ok {
			return patternDay(o.Period, known, t.Period), DatePattern
		}
	}
	return time.Time{}, DateNone
}

func lotDay(t port.VestTranche) (time.Time, bool) {
	qty := map[time.Time]decimal.Decimal{}
	for _, l := range t.Lots {
		if l.Kind == port.LotTransfer || l.Kind == port.LotVest {
			qty[l.Acquired] = qty[l.Acquired].Add(l.Quantity)
		}
	}
	var best time.Time
	for d, q := range qty {
		if best.IsZero() || q.GreaterThan(qty[best]) || (q.Equal(qty[best]) && d.Before(best)) {
			best = d
		}
	}
	return best, !best.IsZero()
}

// patternDay places a vest of payslip month period like a known one: the last day of the month
// before when the known vest was on the last day of the month before its payslip month, else the
// same day of the month the same number of months from the payslip month.
func patternDay(knownPeriod, known, period time.Time) time.Time {
	months := (known.Year()-knownPeriod.Year())*12 + int(known.Month()) - int(knownPeriod.Month())
	if known.AddDate(0, 0, 1).Day() == 1 {
		// The last day of its month.
		return time.Date(period.Year(), period.Month()+time.Month(months)+1, 0, 0, 0, 0, 0, time.UTC)
	}
	first := time.Date(period.Year(), period.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(known.Day(), last)-1)
}

// VestAllocationPlan is what an allocations vest books (or would book).
type VestAllocationPlan struct {
	Alloc EquatePlusAllocations
	ISIN  string
	Name  string
	// Match is the payslip vest it is (nil: none fits; Candidates then lists the closest).
	Match      *VestMatch
	Candidates []VestMatch
	Ambiguous  bool
	// Date is the vest day (nil: unknown) and DateSource where it comes from; only a day the owner
	// gave or the records settle books.
	Date       *time.Time
	DateSource string
	// TaxPaid is how the tax was paid (TaxPaidSold, TaxPaidPayroll; "" unknown) and SoldShares the
	// shares a sell-to-cover sold.
	TaxPaid    string
	SoldShares decimal.Decimal
	// ValueEUR and TaxEUR are the vest's value and the plan's tax at the ECB rate of Date.
	ValueEUR, TaxEUR *decimal.Decimal
	// BasisEUR is the cost basis of the gross shares: the matched payslip's value (BasisPayslip),
	// else ValueEUR (BasisPlan); nil while neither is known.
	BasisEUR    *decimal.Decimal
	BasisSource string
	// The sell-to-cover sale: price per share and fees in Currency, its day (the vest day unless the
	// plan's record says otherwise) and its proceeds and fees at the ECB rate of that day.
	SalePrice, SaleFee  decimal.Decimal
	SaleDate            *time.Time
	SaleEUR, SaleFeeEUR *decimal.Decimal
	// Booked is this very vest as the records hold it already (the same shares: booking again adds
	// nothing); Conflict another vest booked from another file for the same payslip vest.
	Booked   *BookedVest
	Conflict *VestBookedError
	// FromRecord: the plan's own transaction record (the completed-transactions export) — its day
	// and sale are authoritative and move a vest booked from an allocations download.
	FromRecord bool
	Notes      []string
	// key derives the source ids ("alloc:<hash>" or the plan's order reference).
	key string
}

// BookedVest is a vest event the records hold of a payslip vest.
type BookedVest struct {
	EventID uuid.UUID
	Date    time.Time
}

// Bookable reports whether the plan has all it needs to book.
func (p VestAllocationPlan) Bookable() bool {
	return p.Date != nil && p.ISIN != "" && p.TaxPaid != "" && p.Conflict == nil &&
		(p.DateSource == DateGiven || p.DateSource == DatePlan || p.DateSource == DateLots)
}

func (p VestAllocationPlan) saleDay() time.Time {
	if p.SaleDate != nil {
		return *p.SaleDate
	}
	return *p.Date
}

// rows are the vest and its sell-to-cover in the plan's currency, with source ids from the file.
// The vest carries its cost basis in EUR (the payslip's value); the sale the plan's own figures,
// converted at the ECB rate of its day — so it realises the difference between the price the plan
// sold at and the value taxed as wage.
func (p VestAllocationPlan) rows() EquatePlusFile {
	a := p.Alloc
	raw := map[string]string{"layout": AllocVest, "plan": a.Plan, "grants": fmt.Sprint(a.Grants), "tax_withheld": a.Tax.String(),
		"tax_paid": p.TaxPaid, "basis": p.BasisSource}
	if p.FromRecord {
		raw["layout"] = CompletedTransactions
		raw["reference"] = p.key
	}
	if p.Match != nil {
		raw["payslip_month"] = p.Match.Tranche.Period.Format("2006-01")
		raw["payslip_id"] = p.Match.Tranche.PayslipID.String()
	}
	if p.BasisEUR != nil {
		raw["basis_eur"] = p.BasisEUR.StringFixed(2)
	}
	vest := EquatePlusRow{Kind: PlanVest, Date: *p.Date, ISIN: p.ISIN, Name: p.Name, Plan: a.Plan, Quantity: a.Shares,
		Price: a.Price, Currency: a.Currency, Amount: a.Value(), AmountEUR: p.BasisEUR, SourceID: VestSourcePrefix + p.sourceKey(),
		Raw: raw}
	f := EquatePlusFile{Rows: []EquatePlusRow{vest}}
	if p.TaxPaid == TaxPaidSold && p.SoldShares.IsPositive() {
		price := p.SalePrice
		if !price.IsPositive() {
			price = a.Price
		}
		saleRaw := map[string]string{"layout": raw["layout"], "tax_withheld": a.Tax.String()}
		if p.FromRecord {
			saleRaw["reference"] = p.key
		}
		f.Rows = append(f.Rows, EquatePlusRow{Kind: PlanSellToCover, Date: p.saleDay(), ISIN: p.ISIN, Name: p.Name, Plan: a.Plan,
			Quantity: p.SoldShares, Price: price, Currency: a.Currency, Amount: p.SoldShares.Mul(price).Round(2), Fee: p.SaleFee,
			SourceID: SellToCoverSourcePrefix + p.sourceKey(), Raw: saleRaw})
	}
	return f
}

func (p VestAllocationPlan) sourceKey() string {
	if p.key != "" {
		return p.key
	}
	return "alloc:" + p.Alloc.Key
}

// AllocationOptions are what the owner adds to an allocations upload, or what the plan's own
// transaction record says (Record).
type AllocationOptions struct {
	Date    *time.Time
	ISIN    string
	Name    string
	TaxPaid string
	// Record is the plan's transaction record of the vest (completed-transactions export): Date is
	// its order day, Sale the sell-to-cover it executed (nil: none), Key its order reference.
	Record *VestRecordOptions
}

// VestRecordOptions are what the plan's transaction record of a vest gives.
type VestRecordOptions struct {
	Key  string
	Sale *VestSale
}

// VestSale is a sell-to-cover as the plan executed it, in the plan's currency.
type VestSale struct {
	Shares, Price, Fee decimal.Decimal
	Date               time.Time
}

// planVestAllocation matches an allocations vest (or the plan's record of one) to the owner's
// payslip vests and decides what to book. Read-only.
func (s *Service) planVestAllocation(ctx context.Context, sc scope.Scope, a EquatePlusAllocations, opt AllocationOptions) (VestAllocationPlan, error) {
	p := VestAllocationPlan{Alloc: a, ISIN: opt.ISIN, Name: opt.Name, TaxPaid: opt.TaxPaid}
	if p.ISIN != "" && !ValidISIN(p.ISIN) {
		return p, fmt.Errorf("%w: isin", ErrInvalid)
	}
	if p.TaxPaid != "" && p.TaxPaid != TaxPaidSold && p.TaxPaid != TaxPaidPayroll {
		return p, fmt.Errorf("%w: tax_paid", ErrInvalid)
	}
	if opt.Date != nil {
		d := dateOnly(*opt.Date)
		if d.After(dateOnly(s.clock.Now())) || d.Year() < 2000 {
			return p, fmt.Errorf("%w: vest date", ErrInvalid)
		}
		p.Date, p.DateSource = &d, DateGiven
	}
	if r := opt.Record; r != nil {
		p.FromRecord, p.key = true, r.Key
		if p.Date != nil {
			p.DateSource = DatePlan
		}
		if r.Sale != nil && r.Sale.Shares.IsPositive() {
			sd := dateOnly(r.Sale.Date)
			p.SoldShares, p.SalePrice, p.SaleFee, p.SaleDate = r.Sale.Shares, r.Sale.Price, r.Sale.Fee, &sd
		}
	}
	// The owner's own payslip vests of the last three years.
	var tranches []port.VestTranche
	now := s.clock.Now().Year()
	for y := now - 2; y <= now; y++ {
		eb, err := s.EquityBasis(ctx, sc, y)
		if err != nil {
			return p, err
		}
		for _, t := range eb.Tranches {
			if t.PersonID == sc.UserID {
				tranches = append(tranches, t)
			}
		}
	}
	var rates fxport.Table
	if !fxport.IsEUR(a.Currency) && len(tranches) > 0 {
		from, to := time.Time{}, time.Time{}
		for _, t := range tranches {
			lo, hi := monthWindow(t.Period)
			if from.IsZero() || lo.Before(from) {
				from = lo
			}
			if hi.After(to) {
				to = hi
			}
		}
		if p.Date != nil {
			from, to = minTime(from, *p.Date), maxTime(to, *p.Date)
		}
		var err error
		if rates, err = fxport.Load(ctx, s.fx, sc, []string{a.Currency}, from.AddDate(0, 0, -7), to); err != nil {
			return p, err
		}
	}
	match, err := s.vestMatcher(BrokerEquatePlus)
	if err != nil {
		return p, err
	}
	ms, best, ambiguous := matchVests(match, a, tranches, rates, p.Date)
	p.Match, p.Ambiguous = best, ambiguous
	if p.Match == nil {
		p.Candidates = ms[:min(len(ms), 3)]
		if p.FromRecord && p.Ambiguous {
			// The plan's own record has its day: without one payslip vest that fits clearly, it
			// books at the plan's value and says so.
			p.Notes = append(p.Notes, "vest_ambiguous")
			p.Ambiguous = false
		}
	}
	if m := p.Match; m != nil {
		t := m.Tranche
		if p.ISIN == "" {
			p.ISIN = t.ISIN
		}
		if p.Name == "" {
			p.Name = t.Name
		}
		if p.Date == nil {
			if d, src := vestDay(t, tranches); src != DateNone {
				p.Date, p.DateSource = &d, src
			}
		}
		if p.TaxPaid == "" {
			p.TaxPaid = TaxPaidPayroll
			if m.SoldToCover() {
				p.TaxPaid = TaxPaidSold
			}
		}
		if m.ValueOff.GreaterThan(vestNoteThreshold) {
			p.Notes = append(p.Notes, "vest_value_differs")
		}
		switch {
		case m.SoldToCover() && m.TaxOff != nil && m.TaxOff.GreaterThan(vestNoteThreshold):
			p.Notes = append(p.Notes, "tax_differs")
		case !m.SoldToCover() && a.Tax.IsPositive():
			// The plan reports a tax the payslip took from the wage: no share was sold for it.
			p.Notes = append(p.Notes, "tax_from_payroll")
		}
		if p.TaxPaid == TaxPaidSold && !m.SoldToCover() || p.TaxPaid == TaxPaidPayroll && m.SoldToCover() {
			p.Notes = append(p.Notes, "tax_paid_overridden")
		}
		// The value taxed as wage is the cost basis of every vested share (§20 Abs. 4 S. 1 EStG).
		v := t.Value.Round(2)
		p.BasisEUR, p.BasisSource = &v, BasisPayslip
		if r := t.Record; r != nil {
			if r.Shares.Equal(a.Shares) {
				p.Booked = &BookedVest{EventID: r.EventID, Date: r.Date}
			} else {
				conflict := &VestBookedError{Date: r.Date, Shares: r.Shares}
				if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
					var err error
					conflict.Filename, err = eventFilename(ctx, tx, r.EventID)
					return err
				}); err != nil {
					return p, err
				}
				p.Conflict = conflict
			}
		}
	}
	if p.Name == "" {
		p.Name = a.Instrument
	}
	if p.TaxPaid == TaxPaidSold && p.SoldShares.IsZero() {
		p.SoldShares = SellToCoverShares(a.Tax, a.Price, a.Shares)
	}
	if p.TaxPaid != TaxPaidSold {
		p.SoldShares = decimal.Zero
	}
	if !p.SalePrice.IsPositive() {
		p.SalePrice = a.Price
	}
	if p.Date != nil {
		if fxport.IsEUR(a.Currency) {
			v, t := a.Value(), a.Tax
			p.ValueEUR, p.TaxEUR = &v, &t
			sale, fee := p.SoldShares.Mul(p.SalePrice).Round(2), p.SaleFee.Round(2)
			p.SaleEUR, p.SaleFeeEUR = &sale, &fee
		} else {
			day := p.saleDay()
			from := minTime(*p.Date, day)
			tbl, err := fxport.Load(ctx, s.fx, sc, []string{a.Currency}, from.AddDate(0, 0, -7), maxTime(*p.Date, day))
			if err != nil {
				return p, err
			}
			if q, ok := tbl.Rate(a.Currency, *p.Date); ok && q.PerEUR.IsPositive() {
				v, t := a.Value().Div(q.PerEUR).Round(2), a.Tax.Div(q.PerEUR).Round(2)
				p.ValueEUR, p.TaxEUR = &v, &t
			}
			if q, ok := tbl.Rate(a.Currency, day); ok && q.PerEUR.IsPositive() {
				sale, fee := p.SoldShares.Mul(p.SalePrice).Round(2).Div(q.PerEUR).Round(2), p.SaleFee.Div(q.PerEUR).Round(2)
				p.SaleEUR, p.SaleFeeEUR = &sale, &fee
			}
		}
		if p.BasisEUR == nil && p.ValueEUR != nil {
			v := *p.ValueEUR
			p.BasisEUR, p.BasisSource = &v, BasisPlan
			p.Notes = append(p.Notes, "basis_plan_price")
		}
	}
	return p, nil
}

// eventFilename is the name of the file an event was imported from ("" when none is known).
func eventFilename(ctx context.Context, tx pgx.Tx, id uuid.UUID) (string, error) {
	var name string
	err := tx.QueryRow(ctx, `SELECT COALESCE(i.filename, '') FROM broker_events e LEFT JOIN broker_imports i ON i.id = e.import_id
		WHERE e.id = $1`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// vestPlanError is why a plan cannot book, for the HTTP answer.
func vestPlanError(p VestAllocationPlan) error {
	switch {
	case p.Conflict != nil:
		return p.Conflict
	case p.Ambiguous:
		return fmt.Errorf("%w: several payslip vests fit the file; give the vest date", ErrVestDate)
	case p.Match == nil && (p.Date == nil || p.ISIN == "" || p.TaxPaid == ""):
		return fmt.Errorf("%w: give the vest date, the ISIN and how the tax was paid", ErrVestUnmatched)
	case p.ISIN == "":
		return fmt.Errorf("%w: the plan's security is unknown; give its ISIN", ErrInvalid)
	case p.Date == nil || !p.Bookable():
		return fmt.Errorf("%w: confirm the vest date", ErrVestDate)
	}
	return nil
}

// existingVestEvents finds a vest and a sell-to-cover of the plan account the records already hold
// for this vest (booked from another file: a history export, a release PDF, an allocations
// download): same security, the same shares, within vestWindow of day. Their ids, or nil.
func existingVestEvents(ctx context.Context, tx pgx.Tx, account uuid.UUID, isin string, day time.Time, shares, sold decimal.Decimal) (vest, stc *uuid.UUID, err error) {
	rows, err := tx.Query(ctx, `SELECT e.id, e.kind, e.source_id, e.quantity::text FROM broker_events e
		JOIN instruments i ON i.id = e.instrument_id
		WHERE e.account_id = $1 AND i.isin = $2 AND e.trade_date BETWEEN $3 AND $4 AND e.kind IN ('transfer_in', 'sell')
		ORDER BY abs(e.trade_date - $5::date), e.seq`,
		account, isin, day.Add(-vestWindow), day.Add(vestWindow), day)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var kind, src, qty string
		if err := rows.Scan(&id, &kind, &src, &qty); err != nil {
			return nil, nil, err
		}
		q := dec(qty)
		switch {
		case kind == string(KindTransferIn) && vest == nil && q.Equal(shares) && strings.HasPrefix(src, VestSourcePrefix):
			vest = &id
		case kind == string(KindSell) && stc == nil && sold.IsPositive() && q.Equal(sold) && IsSellToCoverEvent(src, KindSell):
			stc = &id
		}
	}
	return vest, stc, rows.Err()
}

// bookedVest finds the vest events the records hold of p (nil: none).
func bookedVest(ctx context.Context, tx pgx.Tx, account uuid.UUID, p VestAllocationPlan) (vest, stc *uuid.UUID, err error) {
	vest, stc, err = bookedVestEvents(ctx, tx, account, p)
	if err != nil || vest == nil || stc != nil || !p.SoldShares.IsPositive() {
		return vest, stc, err
	}
	// The booked vest's own sell-to-cover, whatever shares it sold: an allocations download
	// estimates them from the tax alone (SellToCoverShares), the plan's record also sold for the
	// fees — one share more is the same sale, never a second one.
	var id uuid.UUID
	err = tx.QueryRow(ctx, `SELECT s.id FROM broker_events v JOIN broker_events s ON s.account_id = v.account_id
		AND s.kind = 'sell' AND s.source = v.source AND s.source_id = $2 || substr(v.source_id, length($3) + 1)
		WHERE v.id = $1 LIMIT 1`, *vest, SellToCoverSourcePrefix, VestSourcePrefix).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return vest, nil, nil
	case err != nil:
		return nil, nil, err
	}
	return vest, &id, nil
}

func bookedVestEvents(ctx context.Context, tx pgx.Tx, account uuid.UUID, p VestAllocationPlan) (vest, stc *uuid.UUID, err error) {
	vest, stc, err = existingVestEvents(ctx, tx, account, p.ISIN, *p.Date, p.Alloc.Shares, p.SoldShares)
	if err != nil || p.Booked == nil || (vest != nil && (stc != nil || !p.SoldShares.IsPositive())) {
		return vest, stc, err
	}
	// The payslip vest's own record, booked on a day further off (an allocations download dated
	// by another vest's pattern).
	v2, s2, err := existingVestEvents(ctx, tx, account, p.ISIN, p.Booked.Date, p.Alloc.Shares, p.SoldShares)
	if err != nil {
		return nil, nil, err
	}
	if vest == nil {
		vest = v2
	}
	if stc == nil {
		stc = s2
	}
	return vest, stc, nil
}

// vestBatch is what booking p adds to the plan account: its events less those the records hold
// already (counted in dups). A vest booked from another file on another day is moved to the day
// of the plan's own record (FromRecord), its cost and sale set to the record's figures, and
// details.MovedFrom says from when.
func (s *Service) vestBatch(ctx context.Context, tx pgx.Tx, acct Account, p VestAllocationPlan, rates fxport.Table) (Batch, int, VestDetails, error) {
	details := VestDetails{Date: p.Date.Format(time.DateOnly), DateSource: p.DateSource, Shares: p.Alloc.Shares.String(),
		SoldShares: p.SoldShares.String(), TaxPaid: p.TaxPaid, Basis: p.BasisSource, Reference: p.key}
	if p.Match != nil {
		details.Month = p.Match.Tranche.Period.Format("2006-01")
	}
	if p.BasisEUR != nil {
		details.BasisEUR = p.BasisEUR.StringFixed(2)
	}
	b, noRate := EquatePlusBatch(p.rows(), rates)
	if noRate > 0 {
		return Batch{}, 0, details, fmt.Errorf("%w: no ECB exchange rate for %s on the vest day", ErrBadFile, p.Alloc.Currency)
	}
	for _, e := range b.Events {
		if e.Kind == KindSell {
			details.SaleEUR = e.AmountEUR.StringFixed(2)
		}
	}
	vest, stc, err := bookedVest(ctx, tx, acct.ID, p)
	if err != nil {
		return Batch{}, 0, details, err
	}
	dups := 0
	keep := b.Events[:0]
	for _, e := range b.Events {
		var have *uuid.UUID
		switch e.Kind {
		case KindTransferIn:
			have = vest
		case KindSell:
			have = stc
		}
		if have == nil || sameSource(ctx, tx, *have, SourceEquatePlus, e.SourceID) {
			keep = append(keep, e)
			continue
		}
		dups++
		if p.FromRecord {
			moved, err := moveVestEvent(ctx, tx, *have, e)
			if err != nil {
				return Batch{}, 0, details, err
			}
			if moved != nil && e.Kind == KindTransferIn {
				details.MovedFrom = moved.Format(time.DateOnly)
			}
		}
	}
	b.Events = keep
	return b, dups, details, nil
}

// moveVestEvent sets a vest or sell-to-cover booked from another file to the figures of the plan's
// own record: its day, and for the vest its cost, for the sale its price, fees and proceeds.
// Returns the day it had when that changed (nil: same day).
func moveVestEvent(ctx context.Context, tx pgx.Tx, id uuid.UUID, e NewEvent) (*time.Time, error) {
	var was time.Time
	if err := tx.QueryRow(ctx, `SELECT trade_date FROM broker_events WHERE id = $1 FOR UPDATE`, id).Scan(&was); err != nil {
		return nil, err
	}
	raw := map[string]string{"plan_record": e.SourceID}
	if !was.Equal(e.TradeDate) {
		raw["moved_from"] = was.Format(time.DateOnly)
	}
	var err error
	if e.Kind == KindTransferIn {
		raw["basis"], raw["basis_eur"] = e.Raw["basis"], e.Raw["basis_eur"]
		_, err = tx.Exec(ctx, `UPDATE broker_events SET trade_date = $2, amount_eur = $3::numeric, raw = raw || $4::jsonb,
			updated_at = now() WHERE id = $1`, id, e.TradeDate, e.AmountEUR.Round(2).String(), rawJSON(raw))
	} else {
		// The shares too: the plan's record sold what it sold (an allocations download only estimated it).
		_, err = tx.Exec(ctx, `UPDATE broker_events SET trade_date = $2, quantity = $10::numeric, price = $3::numeric,
			amount = $4::numeric, fee = $5::numeric, fx_rate = $6::numeric, amount_eur = $7::numeric, fee_eur = $8::numeric,
			raw = raw || $9::jsonb, updated_at = now() WHERE id = $1`, id, e.TradeDate, e.Price.String(), e.Amount.Round(2).String(),
			e.Fee.Round(2).String(), e.FXRate.String(), e.AmountEUR.Round(2).String(), e.FeeEUR.Round(2).String(), rawJSON(raw),
			e.Quantity.String())
	}
	if err != nil || was.Equal(e.TradeDate) {
		return nil, err
	}
	return &was, nil
}

// importVestAllocations books an allocations vest into the caller's EquatePlus account.
func (s *Service) importVestAllocations(ctx context.Context, sc scope.Scope, f ImportFile, a EquatePlusAllocations) (Import, error) {
	p, err := s.planVestAllocation(ctx, sc, a, AllocationOptions{Date: f.Date, ISIN: f.ISIN, Name: f.Name, TaxPaid: f.TaxPaid})
	if err != nil {
		return Import{}, err
	}
	if err := vestPlanError(p); err != nil {
		return Import{}, err
	}
	rates, err := s.planRates(ctx, sc, p)
	if err != nil {
		return Import{}, err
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
		b, dups, vd, err := s.vestBatch(ctx, tx, acct, p, rates)
		if err != nil {
			return err
		}
		details := ImportDetails{Notes: p.Notes, Vest: &vd}
		res, err := s.apply(ctx, tx, sc, acct, b, id, SourceEquatePlus, nil, "user")
		if err != nil {
			return err
		}
		res.duplicates += dups
		if details.Linked, err = s.syncPlanTransfers(ctx, tx, sc, acct.ID); err != nil {
			return err
		}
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

// planRates are the ECB rates a plan's rows convert with (none for EUR).
func (s *Service) planRates(ctx context.Context, sc scope.Scope, p VestAllocationPlan) (fxport.Table, error) {
	if fxport.IsEUR(p.Alloc.Currency) {
		return fxport.Table{}, nil
	}
	day := p.saleDay()
	return fxport.Load(ctx, s.fx, sc, []string{p.Alloc.Currency}, minTime(*p.Date, day).AddDate(0, 0, -7), maxTime(*p.Date, day))
}

// sameSource reports whether the stored event id carries source and sourceID (then insertEvent
// sees the duplicate itself).
func sameSource(ctx context.Context, tx pgx.Tx, id uuid.UUID, source Source, sourceID string) bool {
	var src, sid string
	if err := tx.QueryRow(ctx, `SELECT source, source_id FROM broker_events WHERE id = $1`, id).Scan(&src, &sid); err != nil {
		return false
	}
	return src == string(source) && sid == sourceID
}

// EquatePlusPreview is what an EquatePlus allocations download would book (§9.75). Read-only.
type EquatePlusPreview struct {
	Layout   string
	Vest     *VestAllocationPlan
	Transfer *TransferAllocationPlan
	// Events are what the import books (none while the day is unknown), each new or a duplicate of
	// a record the plan account already holds.
	Events []PreviewEvent
}

// PreviewEquatePlusCSV reads an allocations download and says what ImportEquatePlusCSV would book
// with the same options. Other EquatePlus exports are not previewed (ErrBadFile).
func (s *Service) PreviewEquatePlusCSV(ctx context.Context, sc scope.Scope, f ImportFile) (EquatePlusPreview, error) {
	read, err := s.planReader(BrokerEquatePlus)
	if err != nil {
		return EquatePlusPreview{}, err
	}
	a, ok, err := read.ReadAllocations(f.Data)
	if !ok {
		return EquatePlusPreview{}, fmt.Errorf("%w: not an EquatePlus allocations download", ErrBadFile)
	}
	if err != nil {
		return EquatePlusPreview{}, err
	}
	opt := AllocationOptions{Date: f.Date, ISIN: f.ISIN, Name: f.Name, TaxPaid: f.TaxPaid}
	out := EquatePlusPreview{Layout: a.Layout}
	if a.Layout == AllocTransfer {
		p, err := s.planTransferAllocation(ctx, sc, a, opt)
		if err != nil {
			return out, err
		}
		out.Transfer = &p
		if p.Date != nil {
			st := PreviewNew
			var match *uuid.UUID
			if p.Duplicate != nil {
				st, match = PreviewDuplicate, p.Duplicate
			}
			out.Events = append(out.Events, PreviewEvent{Kind: KindTransferOut, TradeDate: *p.Date, ISIN: p.ISIN, Name: p.Name,
				Quantity: p.Shares, Status: st, MatchID: match})
		}
		return out, nil
	}
	p, err := s.planVestAllocation(ctx, sc, a, opt)
	if err != nil {
		return out, err
	}
	out.Vest = &p
	if p.Date == nil || p.ISIN == "" || p.TaxPaid == "" {
		return out, nil
	}
	var vest, stc *uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		acct, err := findAccount(ctx, tx, BrokerEquatePlus)
		if err != nil || acct == nil {
			return err
		}
		vest, stc, err = bookedVest(ctx, tx, acct.ID, p)
		return err
	})
	if err != nil {
		return out, err
	}
	status := func(id *uuid.UUID) PreviewEventStatus {
		if id != nil {
			return PreviewDuplicate
		}
		return PreviewNew
	}
	ev := PreviewEvent{Index: 0, Kind: KindTransferIn, TradeDate: *p.Date, ISIN: p.ISIN, Name: p.Name, Quantity: a.Shares,
		Status: status(vest), MatchID: vest}
	if p.BasisEUR != nil {
		ev.AmountEUR = *p.BasisEUR
	}
	out.Events = append(out.Events, ev)
	if p.TaxPaid == TaxPaidSold && p.SoldShares.IsPositive() {
		sale := PreviewEvent{Index: 1, Kind: KindSell, TradeDate: p.saleDay(), ISIN: p.ISIN, Name: p.Name, Quantity: p.SoldShares,
			Status: status(stc), MatchID: stc}
		if p.SaleEUR != nil {
			sale.AmountEUR = *p.SaleEUR
		}
		out.Events = append(out.Events, sale)
	}
	return out, nil
}
