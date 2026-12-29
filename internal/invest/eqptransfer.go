package invest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Shares leaving the share plan for the owner's broker (§9.75). A transfer out of the EquatePlus
// account (the Computershare «Confirmation of transfer», the transfer's allocations download, a
// history export's transfer row) and the receiving IBKR account's transfer_in of the same shares
// are one move between the owner's own accounts, linked like an internal IBKR transfer: same
// security, same quantity, the IBKR day within PlanTransferDays of the execution or settlement day,
// and — when the confirmation names it — the IBKR account it was credited to. The IBKR side then
// inherits the plan's FIFO lots (the vests' days and values) instead of the market value IBKR
// booked; «По годам» nets the pair out. Acquisition lots the owner entered on that IBKR transfer
// stay (never overwritten): when they differ from the inherited cost by more than LotNoticeShare,
// the position says so (LotNotice).

// PlanTransferDays is how far the IBKR side may lie from the plan's execution or settlement day.
const PlanTransferDays = 10

// PlanUnsettledDays is how far the IBKR side may lie from the execution day of a transfer whose
// settlement day is not known (a completed-transactions row: settlement took two weeks).
const PlanUnsettledDays = 21

// planTransferLimit is the days the IBKR side may lie from a transfer out of the plan.
func planTransferLimit(settled *time.Time) int {
	if settled == nil {
		return PlanUnsettledDays
	}
	return PlanTransferDays
}

// planDuplicateWindow is how far apart two records of the plan's one transfer may be (an
// allocations download dated by IBKR's settlement, the confirmation by the execution day).
const planDuplicateWindow = 21 * 24 * time.Hour

// LotNoticeShare is the deviation of the owner's lots from the inherited cost that is reported.
var LotNoticeShare = decimal.RequireFromString("0.02")

// TransferOutSourcePrefix marks a transfer out of the plan read from a confirmation or an
// allocations download.
const TransferOutSourcePrefix = "transfer_out:"

// PDFTextReader reads the text layer of an uploaded PDF (in the documents module's limited parse
// worker); a DocumentSink may implement it. Nil text for a scan.
type PDFTextReader interface {
	PDFPageTexts(ctx context.Context, data []byte) ([]string, error)
}

// pdfTexts is the PDF's text layer, nil when the document sink cannot read one.
func (s *Service) pdfTexts(ctx context.Context, data []byte) []string {
	r, ok := s.docs.(PDFTextReader)
	if !ok || r == nil {
		return nil
	}
	texts, err := r.PDFPageTexts(ctx, data)
	if err != nil {
		return nil
	}
	return texts
}

// TransferAllocationPlan is what a transfer of the plan books (or would book).
type TransferAllocationPlan struct {
	Shares decimal.Decimal
	ISIN   string
	Name   string
	// Date is the transfer day (nil: unknown) and DateSource where it comes from (DateGiven, the
	// confirmation's execution day as DatePlan, DateBroker: the receiving IBKR transfer).
	Date       *time.Time
	DateSource string
	Settled    *time.Time
	// Destination names the receiving account as the confirmation prints it.
	DestinationAccount, DestinationBroker string
	TransactionID                         string
	// Receiving is the IBKR transfer_in of the same shares (nil: none found) and ReceivingLabel its
	// account; Duplicate the plan's transfer already booked from another file.
	Receiving      *uuid.UUID
	ReceivingLabel string
	ReceivingDate  *time.Time
	Duplicate      *uuid.UUID
	// key is the source id of the booking.
	key string
}

// stopNameWords are words of a share class name that name no company.
var stopNameWords = map[string]bool{"class": true, "ordinary": true, "shares": true, "share": true, "common": true,
	"stock": true, "registered": true, "group": true, "holding": true, "holdings": true, "plc": true, "inc": true,
	"corp": true, "corporation": true, "ltd": true, "limited": true, "gmbh": true, "the": true, "and": true}

// nameMatches reports whether a security name printed by the plan names inst.
func nameMatches(name string, inst Instrument) bool {
	hay := strings.ToLower(inst.Name + " " + inst.Symbol)
	for _, w := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) >= 3 && !stopNameWords[w] && strings.Contains(hay, w) {
			return true
		}
	}
	return false
}

type receivingCandidate struct {
	id      uuid.UUID
	day     time.Time
	isin    string
	name    string
	account string
	label   string
}

// receivingTransfers lists the caller's unlinked IBKR transfer_in events of qty shares, and those
// linked to a transfer out of the plan only inferred (the plan's own record replaces that one).
func receivingTransfers(ctx context.Context, tx pgx.Tx, qty decimal.Decimal) ([]receivingCandidate, error) {
	rows, err := tx.Query(ctx, `SELECT e.id, e.trade_date, i.isin, i.name, i.symbol, a.account_ref, a.label
		FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id JOIN instruments i ON i.id = e.instrument_id
		WHERE e.owner_id = lh_user_id() AND a.broker = 'ibkr' AND e.kind = 'transfer_in' AND e.source = 'ibkr_flex'
		  AND (e.linked_event_id IS NULL OR EXISTS (SELECT 1 FROM broker_events o WHERE o.id = e.linked_event_id
		    AND o.source_id LIKE 'transfer_out_inferred:%'))
		  AND e.quantity = $1::numeric
		ORDER BY e.trade_date`, qty.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []receivingCandidate
	for rows.Next() {
		var c receivingCandidate
		var symbol string
		if err := rows.Scan(&c.id, &c.day, &c.isin, &c.name, &symbol, &c.account, &c.label); err != nil {
			return nil, err
		}
		c.name += " " + symbol
		out = append(out, c)
	}
	return out, rows.Err()
}

// planTransfer fills in a transfer from the owner's records: the receiving IBKR transfer, the
// security, the day, a transfer of the plan already booked.
func (s *Service) planTransfer(ctx context.Context, tx pgx.Tx, p *TransferAllocationPlan, planName string) error {
	cands, err := receivingTransfers(ctx, tx, p.Shares)
	if err != nil {
		return err
	}
	var hit *receivingCandidate
	for i := range cands {
		c := cands[i]
		switch {
		case p.ISIN != "" && c.isin != p.ISIN:
			continue
		case p.ISIN == "" && !nameMatches(planName, Instrument{Name: c.name}):
			continue
		case p.DestinationAccount != "" && c.account != "" && !strings.EqualFold(c.account, p.DestinationAccount):
			continue
		}
		if p.Date != nil && planGap(c.day, *p.Date, p.Settled) > planTransferLimit(p.Settled) {
			continue
		}
		if hit != nil {
			if p.Date == nil {
				hit = nil // two transfers of the same quantity: the day decides
				break
			}
			if planGap(c.day, *p.Date, p.Settled) >= planGap(hit.day, *p.Date, p.Settled) {
				continue
			}
		}
		hit = &c
	}
	if hit != nil {
		id, day := hit.id, hit.day
		p.Receiving, p.ReceivingLabel, p.ReceivingDate = &id, hit.label, &day
		if p.ISIN == "" {
			p.ISIN = hit.isin
		}
		if p.Date == nil {
			p.Date, p.DateSource = &day, DateBroker
		}
	}
	if p.Date == nil {
		// No receiving transfer left (it is linked already): the plan's transfer booked from
		// another file (the confirmation) is this one when it is the only one of these shares.
		rows, err := tx.Query(ctx, `SELECT e.id, e.trade_date, i.isin, i.name, i.symbol FROM broker_events e
			JOIN broker_accounts a ON a.id = e.account_id JOIN instruments i ON i.id = e.instrument_id
			WHERE e.owner_id = lh_user_id() AND a.broker = 'equateplus' AND e.kind = 'transfer_out'
			  AND e.quantity = $1::numeric AND e.source_id NOT LIKE 'withhold:%'
			  AND e.source_id NOT LIKE 'transfer_out_inferred:%'`, p.Shares.String())
		if err != nil {
			return err
		}
		var ids []uuid.UUID
		var days []time.Time
		var isins []string
		for rows.Next() {
			var id uuid.UUID
			var day time.Time
			var isin, name, symbol string
			if err := rows.Scan(&id, &day, &isin, &name, &symbol); err != nil {
				rows.Close()
				return err
			}
			if (p.ISIN != "" && isin != p.ISIN) || (p.ISIN == "" && !nameMatches(planName, Instrument{Name: name, Symbol: symbol})) {
				continue
			}
			ids, days, isins = append(ids, id), append(days, day), append(isins, isin)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 1 {
			p.Date, p.DateSource, p.ISIN = &days[0], DatePlan, isins[0]
		}
	}
	if p.ISIN == "" {
		if acct, err := findAccount(ctx, tx, BrokerEquatePlus); err != nil {
			return err
		} else if acct != nil {
			if p.ISIN, err = accountISIN(ctx, tx, acct.ID); err != nil {
				return err
			}
		}
	}
	if p.ISIN != "" && p.Date != nil {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT e.id FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id
			JOIN instruments i ON i.id = e.instrument_id
			WHERE e.owner_id = lh_user_id() AND a.broker = 'equateplus' AND e.kind = 'transfer_out' AND i.isin = $1
			  AND e.quantity = $2::numeric AND e.trade_date BETWEEN $3 AND $4 AND e.source_id NOT LIKE 'withhold:%'
			  AND e.source_id NOT LIKE 'transfer_out_inferred:%'
			ORDER BY abs(e.trade_date - $5::date) LIMIT 1`,
			p.ISIN, p.Shares.String(), p.Date.Add(-planDuplicateWindow), p.Date.Add(planDuplicateWindow), *p.Date).Scan(&id)
		if err == nil {
			p.Duplicate = &id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return nil
}

// planGap is the days between an IBKR day and the plan's execution or settlement day, the nearer.
func planGap(ibkr, executed time.Time, settled *time.Time) int {
	gap := int(ibkr.Sub(executed).Abs().Hours() / 24)
	if settled != nil {
		gap = min(gap, int(ibkr.Sub(*settled).Abs().Hours()/24))
	}
	return gap
}

// findAccount is the caller's account of a broker (the first), nil when none.
func findAccount(ctx context.Context, tx pgx.Tx, broker Broker) (*Account, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM broker_accounts WHERE owner_id = lh_user_id() AND broker = $1 ORDER BY created_at LIMIT 1`,
		string(broker)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a, err := getAccount(ctx, tx, id, false)
	return &a, err
}

// PlanTransferAllocation reads what a transfer allocations download would book. Read-only.
func (s *Service) planTransferAllocation(ctx context.Context, sc scope.Scope, a EquatePlusAllocations, opt AllocationOptions) (TransferAllocationPlan, error) {
	p := TransferAllocationPlan{Shares: a.Shares, ISIN: opt.ISIN, Name: firstNonEmpty(opt.Name, a.Instrument),
		key: TransferOutSourcePrefix + "alloc:" + a.Key}
	if p.ISIN != "" && !ValidISIN(p.ISIN) {
		return p, fmt.Errorf("%w: isin", ErrInvalid)
	}
	if opt.Date != nil {
		d := dateOnly(*opt.Date)
		if d.After(dateOnly(s.clock.Now())) || d.Year() < 2000 {
			return p, fmt.Errorf("%w: transfer date", ErrInvalid)
		}
		p.Date, p.DateSource = &d, DateGiven
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return s.planTransfer(ctx, tx, &p, a.Instrument) })
	return p, err
}

// transferFromConfirmation is the plan of a parsed confirmation.
func transferFromConfirmation(t EquatePlusTransfer) TransferAllocationPlan {
	day := t.Executed
	p := TransferAllocationPlan{Shares: t.Shares, ISIN: t.ISIN, Name: firstNonEmpty(t.Name, t.Ticker), Date: &day,
		DateSource: DatePlan, Settled: t.Settled, DestinationAccount: t.DestinationAccount, DestinationBroker: t.DestinationBroker,
		TransactionID: t.TransactionID}
	if t.TransactionID != "" {
		p.key = TransferOutSourcePrefix + t.TransactionID
	} else {
		p.key = fmt.Sprintf("%s%s:%s", TransferOutSourcePrefix, day.Format(time.DateOnly), t.Shares)
	}
	return p
}

// bookPlanTransfer books a transfer out of the plan in the caller's EquatePlus account and links it
// to the receiving IBKR transfer.
func (s *Service) bookPlanTransfer(ctx context.Context, sc scope.Scope, f ImportFile, p TransferAllocationPlan, source Source,
	doc *uuid.UUID, planName string) (Import, error) {
	var out Import
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		acct, err := s.resolveEquatePlusAccount(ctx, tx, sc, f)
		if err != nil {
			return err
		}
		if err := s.planTransfer(ctx, tx, &p, planName); err != nil {
			return err
		}
		if p.Date == nil {
			return fmt.Errorf("%w: give the day the shares left the plan", ErrVestDate)
		}
		if p.ISIN == "" {
			return fmt.Errorf("%w: the plan's security is unknown; give its ISIN", ErrInvalid)
		}
		id, err := insertImport(ctx, tx, sc, acct.Visibility, &acct.ID, source, ImportRunning, f.Filename, doc)
		if err != nil {
			return err
		}
		b, dups, td, notes, err := s.transferBatch(ctx, tx, p, source)
		if err != nil {
			return err
		}
		details := ImportDetails{Transfer: &td, Notes: notes}
		res, err := s.apply(ctx, tx, sc, acct, b, id, source, doc, "user")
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

// transferBatch is what booking a planned transfer out of the plan adds (nothing when another file
// booked it already: dups 1, and what this file knows more is merged into that one).
func (s *Service) transferBatch(ctx context.Context, tx pgx.Tx, p TransferAllocationPlan, source Source) (Batch, int, TransferDetails, []string, error) {
	td := TransferDetails{Date: p.Date.Format(time.DateOnly), DateSource: p.DateSource, Shares: p.Shares.String(),
		Destination: p.DestinationAccount, DestinationBroker: p.DestinationBroker, Reference: p.TransactionID}
	if p.Receiving != nil {
		td.Receiving = p.ReceivingLabel
	}
	var notes []string
	if p.Receiving == nil && !(p.Duplicate != nil && transferLinked(ctx, tx, *p.Duplicate)) {
		notes = append(notes, "transfer_not_received")
	}
	raw := map[string]string{"transaction_id": p.TransactionID, "destination_account": p.DestinationAccount,
		"destination_broker": p.DestinationBroker}
	if p.Settled != nil {
		raw["settlement_date"] = p.Settled.Format(time.DateOnly)
	}
	if p.DateSource == DateBroker && p.ReceivingDate != nil {
		raw["settlement_date"] = p.ReceivingDate.Format(time.DateOnly)
	}
	if p.Duplicate != nil && !sameSource(ctx, tx, *p.Duplicate, source, p.key) {
		td.Duplicate = true
		if p.DateSource == DatePlan && p.TransactionID != "" {
			// The plan's own record (confirmation, completed-transactions row) dates the transfer by
			// its execution; one an allocations download dated by the receiving broker takes it.
			if _, err := tx.Exec(ctx, `UPDATE broker_events SET trade_date = $2, updated_at = now()
				WHERE id = $1 AND COALESCE(raw->>'transaction_id', '') = '' AND trade_date <> $2`, *p.Duplicate, *p.Date); err != nil {
				return Batch{}, 0, td, nil, err
			}
		}
		// What this file knows and the booked one does not (the confirmation's settlement day and
		// receiving account after a completed-transactions row): linking needs them.
		if err := mergeTransferRaw(ctx, tx, *p.Duplicate, raw); err != nil {
			return Batch{}, 0, td, nil, err
		}
		return Batch{Broker: BrokerEquatePlus, BaseCurrency: "EUR"}, 1, td, append([]string{"transfer_already_booked"}, notes...), nil
	}
	b, _ := EquatePlusBatch(EquatePlusFile{Rows: []EquatePlusRow{{Kind: PlanTransferOut, Date: *p.Date, ISIN: p.ISIN,
		Name: p.Name, Quantity: p.Shares, SourceID: p.key, Raw: raw}}}, fxport.Table{})
	for i := range b.Events {
		b.Events[i].Currency = "EUR" // no amount: shares only
	}
	return b, 0, td, notes, nil
}

// transferLinked reports whether a transfer out of the plan is linked to the receiving broker's.
func transferLinked(ctx context.Context, tx pgx.Tx, id uuid.UUID) bool {
	var linked bool
	if err := tx.QueryRow(ctx, `SELECT linked_event_id IS NOT NULL FROM broker_events WHERE id = $1`, id).Scan(&linked); err != nil {
		return false
	}
	return linked
}

// mergeTransferRaw adds the fields of raw a booked transfer out of the plan lacks.
func mergeTransferRaw(ctx context.Context, tx pgx.Tx, id uuid.UUID, raw map[string]string) error {
	add := map[string]string{}
	for k, v := range raw {
		if v != "" {
			add[k] = v
		}
	}
	if len(add) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE broker_events SET raw = $2::jsonb || raw WHERE id = $1`, id, rawJSON(add))
	return err
}

// syncPlanTransfers links the plan account's transfers to the receiving IBKR transfers (with every
// other internal transfer of the caller, syncInternal) and returns how many it linked.
func (s *Service) syncPlanTransfers(ctx context.Context, tx pgx.Tx, sc scope.Scope, account uuid.UUID) (int, error) {
	before, err := linkedPlanTransfers(ctx, tx, account)
	if err != nil {
		return 0, err
	}
	if _, err := s.syncInternal(ctx, tx, sc, "user"); err != nil {
		return 0, err
	}
	after, err := linkedPlanTransfers(ctx, tx, account)
	return after - before, err
}

// linkedPlanTransfers counts the plan's own transfers out of a plan account linked to a receiving
// account (an inferred one the plan's record replaced does not count).
func linkedPlanTransfers(ctx context.Context, tx pgx.Tx, account uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM broker_events WHERE account_id = $1 AND kind = 'transfer_out'
		AND linked_event_id IS NOT NULL AND source_id NOT LIKE 'transfer_out_inferred:%'`, account).Scan(&n)
	return n, err
}

// importPlanConfirmation stores a «Confirmation of transfer» PDF as a document and books it.
func (s *Service) importPlanConfirmation(ctx context.Context, sc scope.Scope, f ImportFile, t EquatePlusTransfer) (Import, error) {
	var vis scope.Visibility
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := s.resolveEquatePlusAccount(ctx, tx, sc, f)
		vis = a.Visibility
		return err
	})
	if err != nil {
		return Import{}, err
	}
	docID, err := s.docs.StoreBrokerFile(ctx, sc, BrokerFile{Filename: f.Filename, Data: f.Data, Visibility: vis})
	if err != nil {
		return Import{}, err
	}
	return s.bookPlanTransfer(ctx, sc, f, transferFromConfirmation(t), SourcePDF, &docID, t.Name)
}

// importTransferAllocations books a transfer allocations download.
func (s *Service) importTransferAllocations(ctx context.Context, sc scope.Scope, f ImportFile, a EquatePlusAllocations) (Import, error) {
	p := TransferAllocationPlan{Shares: a.Shares, ISIN: f.ISIN, Name: firstNonEmpty(f.Name, a.Instrument),
		key: TransferOutSourcePrefix + "alloc:" + a.Key}
	if p.ISIN != "" && !ValidISIN(p.ISIN) {
		return Import{}, fmt.Errorf("%w: isin", ErrInvalid)
	}
	if f.Date != nil {
		d := dateOnly(*f.Date)
		if d.After(dateOnly(s.clock.Now())) || d.Year() < 2000 {
			return Import{}, fmt.Errorf("%w: transfer date", ErrInvalid)
		}
		p.Date, p.DateSource = &d, DateGiven
	}
	return s.bookPlanTransfer(ctx, sc, f, p, SourceEquatePlus, nil, a.Instrument)
}

// ---- linking ----

type planOut struct {
	id, instrument uuid.UUID
	day            time.Time
	settled        *time.Time
	qty            decimal.Decimal
	destination    string
}

type planIn struct {
	id, instrument uuid.UUID
	day            time.Time
	qty            decimal.Decimal
	accountRef     string
}

// pairPlanTransfers pairs transfers out of the plan with IBKR transfers in (pure): same security,
// same quantity, within PlanTransferDays of the execution or settlement day, the named destination
// account when there is one; the nearest IBKR day wins.
func pairPlanTransfers(outs []planOut, ins []planIn) [][2]uuid.UUID {
	used := make([]bool, len(ins))
	var pairs [][2]uuid.UUID
	for _, o := range outs {
		best, bestGap := -1, 0
		for i, in := range ins {
			if used[i] || in.instrument != o.instrument || !in.qty.Equal(o.qty) ||
				(o.destination != "" && in.accountRef != "" && !strings.EqualFold(o.destination, in.accountRef)) {
				continue
			}
			gap := planGap(in.day, o.day, o.settled)
			if gap > planTransferLimit(o.settled) {
				continue
			}
			if best < 0 || gap < bestGap {
				best, bestGap = i, gap
			}
		}
		if best >= 0 {
			used[best] = true
			pairs = append(pairs, [2]uuid.UUID{o.id, ins[best].id})
		}
	}
	return pairs
}

// unlinkedPlanOuts lists the caller's transfers out of a share plan (of account, nil: any) that
// are the plan's own records (not shares withheld for tax, not inferred) and not linked yet.
func unlinkedPlanOuts(ctx context.Context, tx pgx.Tx, account *uuid.UUID) ([]planOut, error) {
	rows, err := tx.Query(ctx, `SELECT e.id, e.instrument_id, e.trade_date, e.quantity::text,
		  COALESCE(e.raw->>'settlement_date', ''), COALESCE(e.raw->>'destination_account', '')
		FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id
		WHERE e.owner_id = lh_user_id() AND a.owner_id = lh_user_id() AND a.broker = 'equateplus'
		  AND ($1::uuid IS NULL OR e.account_id = $1)
		  AND e.kind = 'transfer_out' AND e.linked_event_id IS NULL AND e.instrument_id IS NOT NULL AND e.quantity > 0
		  AND e.source_id NOT LIKE 'withhold:%' AND e.source_id NOT LIKE 'transfer_out_inferred:%'
		ORDER BY e.trade_date, e.seq`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var outs []planOut
	for rows.Next() {
		var o planOut
		var qty, settled string
		if err := rows.Scan(&o.id, &o.instrument, &o.day, &qty, &settled, &o.destination); err != nil {
			return nil, err
		}
		o.qty = dec(qty)
		if d, err := time.Parse(time.DateOnly, settled); err == nil {
			o.settled = &d
		}
		outs = append(outs, o)
	}
	return outs, rows.Err()
}

// linkPlanTransfers links the caller's unlinked transfers out of a share plan to the IBKR transfers
// that received them, and returns the pairs.
func linkPlanTransfers(ctx context.Context, tx pgx.Tx) ([][2]uuid.UUID, error) {
	outs, err := unlinkedPlanOuts(ctx, tx, nil)
	if err != nil || len(outs) == 0 {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT e.id, e.instrument_id, e.trade_date, e.quantity::text, a.account_ref
		FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id
		WHERE e.owner_id = lh_user_id() AND a.owner_id = lh_user_id() AND a.broker = 'ibkr'
		  AND e.kind = 'transfer_in' AND e.source = 'ibkr_flex' AND e.linked_event_id IS NULL
		  AND e.instrument_id IS NOT NULL AND e.quantity > 0
		ORDER BY e.trade_date, e.seq`)
	if err != nil {
		return nil, err
	}
	var ins []planIn
	for rows.Next() {
		var in planIn
		var qty string
		if err := rows.Scan(&in.id, &in.instrument, &in.day, &qty, &in.accountRef); err != nil {
			rows.Close()
			return nil, err
		}
		in.qty = dec(qty)
		ins = append(ins, in)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pairs := pairPlanTransfers(outs, ins)
	for _, p := range pairs {
		if _, err := tx.Exec(ctx, `UPDATE broker_events SET linked_event_id = CASE id WHEN $1 THEN $2 ELSE $1 END
			WHERE id IN ($1, $2)`, p[0], p[1]); err != nil {
			return nil, err
		}
	}
	return pairs, nil
}

// planLinked reports whether e is the receiving side of a transfer out of a share plan: its lots
// the owner may still enter (they win over the inherited ones).
func planLinked(ctx context.Context, tx pgx.Tx, e Event) (bool, error) {
	if e.Linked == nil || e.Kind != KindTransferIn {
		return false, nil
	}
	var broker string
	err := tx.QueryRow(ctx, `SELECT a.broker FROM broker_events o JOIN broker_accounts a ON a.id = o.account_id
		WHERE o.id = $1`, *e.Linked).Scan(&broker)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return broker == string(BrokerEquatePlus), err
}

// lockedInternal reports whether e's lots follow the sending account (ErrInternalTransfer): an
// internal transfer, except one from a share plan.
func lockedInternal(ctx context.Context, tx pgx.Tx, e Event) (bool, error) {
	if !e.Internal() {
		return false, nil
	}
	plan, err := planLinked(ctx, tx, e)
	return !plan, err
}

// ---- notices ----

// LotNotice says that the acquisition lots the owner entered on a transfer from the share plan
// differ from what the plan's vests give those shares.
type LotNotice struct {
	EventID  uuid.UUID
	Quantity decimal.Decimal
	OwnCost  decimal.Decimal // the owner's lots, EUR
	VestCost decimal.Decimal // the inherited lots, EUR
	// OwnFrom..OwnTo and VestFrom..VestTo are the acquisition days.
	OwnFrom, OwnTo, VestFrom, VestTo time.Time
}

// lotNotices finds, for the positions ps (IBKR accounts), the transfers from the plan whose owner
// lots differ from the inherited ones by more than LotNoticeShare, and hangs them on the positions.
func (s *Service) lotNotices(ctx context.Context, tx pgx.Tx, ps []Position) error {
	idx := map[[2]uuid.UUID]int{}
	for i, p := range ps {
		if p.Broker == BrokerIBKR {
			idx[[2]uuid.UUID{p.AccountID, p.Instrument.ID}] = i
		}
	}
	if len(idx) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT i.id, i.account_id, i.instrument_id, o.id, o.account_id
		FROM broker_events i JOIN broker_events o ON o.id = i.linked_event_id
		JOIN broker_accounts oa ON oa.id = o.account_id
		WHERE i.kind = 'transfer_in' AND o.kind = 'transfer_out' AND oa.broker = 'equateplus'
		  AND EXISTS (SELECT 1 FROM broker_transfer_lots l WHERE l.event_id = i.id AND l.inherited_from IS NULL)`)
	if err != nil {
		return err
	}
	type pair struct{ in, inAcct, inst, out, outAcct uuid.UUID }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.in, &p.inAcct, &p.inst, &p.out, &p.outAcct); err != nil {
			rows.Close()
			return err
		}
		if _, ok := idx[[2]uuid.UUID{p.inAcct, p.inst}]; ok {
			pairs = append(pairs, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	ledgers := map[uuid.UUID]*Ledger{}
	for _, p := range pairs {
		l, ok := ledgers[p.outAcct]
		if !ok {
			a, err := getAccount(ctx, tx, p.outAcct, false)
			if errors.Is(err, ErrNotFound) {
				continue // the plan account is not the caller's to see
			}
			if err != nil {
				return err
			}
			if l, err = s.replay(ctx, tx, a); err != nil {
				return err
			}
			ledgers[p.outAcct] = l
		}
		e, err := getEvent(ctx, tx, p.in)
		if err != nil {
			return err
		}
		if n, ok := lotNotice(e, l.inheritedLots(p.out)); ok {
			i := idx[[2]uuid.UUID{p.inAcct, p.inst}]
			ps[i].LotNotices = append(ps[i].LotNotices, n)
		}
	}
	return nil
}

// lotNotice compares the owner's lots of e with the lots the plan would give it (pure).
func lotNotice(e Event, inherited []TransferLot) (LotNotice, bool) {
	n := LotNotice{EventID: e.ID, Quantity: e.Quantity}
	span := func(from, to *time.Time, d time.Time) {
		if from.IsZero() || d.Before(*from) {
			*from = d
		}
		if d.After(*to) {
			*to = d
		}
	}
	for _, l := range e.Lots {
		if l.Inherited() {
			continue
		}
		n.OwnCost = n.OwnCost.Add(l.CostEUR)
		span(&n.OwnFrom, &n.OwnTo, l.AcquiredOn)
	}
	for _, l := range inherited {
		n.VestCost = n.VestCost.Add(l.CostEUR)
		span(&n.VestFrom, &n.VestTo, l.AcquiredOn)
	}
	if len(inherited) == 0 || !n.VestCost.IsPositive() {
		return n, false
	}
	return n, relOff(n.OwnCost, n.VestCost).GreaterThan(LotNoticeShare)
}
