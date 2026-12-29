package invest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction. RLS decides what is visible; owner predicates appear only where
// the intent is "mine". Numerics travel as text so no amount ever passes through a float.

// ListScope narrows lists like everywhere in the UI (Мои/Общие/Все).
type ListScope string

// List scopes.
const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Valid reports whether s is known.
func (s ListScope) Valid() bool { return s == ListMine || s == ListHousehold || s == ListAll }

func (s ListScope) orAll() string {
	if s.Valid() {
		return string(s)
	}
	return string(ListAll)
}

// scopePredicate filters alias a by the list scope given as $n.
func scopePredicate(alias, param string) string {
	return `(` + param + ` = 'all' OR (` + param + ` = 'mine' AND ` + alias + `.owner_id = lh_user_id()) OR (` +
		param + ` = 'household' AND ` + alias + `.visibility = 'household'))`
}

func dec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}

func decPtr(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	d := dec(*s)
	return &d
}

func decArg(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.String()
}

// ---- accounts ----

const accountColumns = `a.id, a.owner_id, a.household_id, a.visibility, a.broker, a.account_ref, a.label, a.domestic,
	a.base_currency, a.last_import_at, a.created_at, a.updated_at`

func scanAccount(row pgx.Row) (Account, error) {
	var a Account
	var vis, broker string
	err := row.Scan(&a.ID, &a.OwnerID, &a.HouseholdID, &vis, &broker, &a.AccountRef, &a.Label, &a.Domestic,
		&a.BaseCurrency, &a.LastImportAt, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	a.Visibility, a.Broker = scope.Visibility(vis), Broker(broker)
	return a, err
}

func getAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Account, error) {
	q := `SELECT ` + accountColumns + ` FROM broker_accounts a WHERE a.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanAccount(tx.QueryRow(ctx, q, id))
}

func listAccounts(ctx context.Context, tx pgx.Tx, ls ListScope) ([]Account, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountColumns+` FROM broker_accounts a WHERE `+scopePredicate("a", "$1")+`
		ORDER BY a.broker, a.label, a.id`, ls.orAll())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type newAccount struct {
	broker     Broker
	ref, label string
	domestic   bool
	visibility scope.Visibility
}

// ensureAccount returns the caller's account (broker, ref), creating it if needed.
func ensureAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, n newAccount) (Account, bool, error) {
	if n.visibility == "" {
		n.visibility = scope.Private
	}
	if n.broker == BrokerEquatePlus {
		// Lock order: the owner's IBKR accounts before a share plan (lockOwnedAccount).
		if err := lockIBKRAccounts(ctx, tx); err != nil {
			return Account{}, false, err
		}
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO broker_accounts (owner_id, household_id, visibility, broker, account_ref, label, domestic)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (owner_id, broker, account_ref) DO NOTHING RETURNING id`,
		sc.UserID, sc.HouseholdID, string(n.visibility), string(n.broker), n.ref, n.label, n.domestic).Scan(&id)
	created := err == nil
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM broker_accounts WHERE owner_id = $1 AND broker = $2 AND account_ref = $3`,
			sc.UserID, string(n.broker), n.ref).Scan(&id)
	}
	if err != nil {
		return Account{}, false, err
	}
	a, err := getAccount(ctx, tx, id, true)
	return a, created, err
}

func setAccountLabel(ctx context.Context, tx pgx.Tx, id uuid.UUID, label string) error {
	_, err := tx.Exec(ctx, `UPDATE broker_accounts SET label = $2 WHERE id = $1`, id, label)
	return err
}

// setAccountVisibility changes the account and its derived rows in one transaction (§9.1), then
// re-derives the owner's instrument and price visibility.
func setAccountVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	for _, q := range []string{
		`UPDATE broker_accounts SET visibility = $2 WHERE id = $1`,
		`UPDATE broker_events SET visibility = $2 WHERE account_id = $1`,
		`UPDATE broker_transfer_lots SET visibility = $2 WHERE account_id = $1`,
		`UPDATE positions SET visibility = $2 WHERE account_id = $1`,
		`UPDATE broker_imports SET visibility = $2 WHERE account_id = $1`,
		`UPDATE broker_tax_statements SET visibility = $2 WHERE account_id = $1`,
		`UPDATE exemption_orders SET visibility = $2 WHERE account_id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, id, string(v)); err != nil {
			return err
		}
	}
	return syncInstrumentVisibility(ctx, tx)
}

// syncInstrumentVisibility makes the caller's instruments (and their prices) household exactly
// when one of the caller's shared accounts has an event or position in them.
func syncInstrumentVisibility(ctx context.Context, tx pgx.Tx) error {
	const shared = `EXISTS (SELECT 1 FROM broker_events e WHERE e.instrument_id = i.id AND e.visibility = 'household')
		OR EXISTS (SELECT 1 FROM positions p WHERE p.instrument_id = i.id AND p.visibility = 'household')`
	if _, err := tx.Exec(ctx, `UPDATE instruments i SET visibility = CASE WHEN `+shared+` THEN 'household' ELSE 'private' END
		WHERE i.owner_id = lh_user_id() AND i.visibility <> CASE WHEN `+shared+` THEN 'household' ELSE 'private' END`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE instrument_prices p SET visibility = i.visibility FROM instruments i
		WHERE p.instrument_id = i.id AND p.owner_id = lh_user_id() AND p.visibility <> i.visibility`)
	return err
}

func touchAccountImport(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE broker_accounts SET last_import_at = $2 WHERE id = $1`, id, at)
	return err
}

// ---- instruments and prices ----

const instrumentColumns = `i.id, i.owner_id, i.visibility, i.isin, i.symbol, i.name, i.currency, i.kind, i.fund_category, i.confirmed`

func scanInstrument(row pgx.Row) (Instrument, error) {
	var in Instrument
	var vis, kind string
	var cat, cur *string
	err := row.Scan(&in.ID, &in.OwnerID, &vis, &in.ISIN, &in.Symbol, &in.Name, &cur, &kind, &cat, &in.Confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		return Instrument{}, ErrNotFound
	}
	in.Visibility, in.Kind = scope.Visibility(vis), InstrumentKind(kind)
	in.Name = instrumentName(in.Name)
	if cat != nil {
		in.FundCategory = FundCategory(*cat)
	}
	if cur != nil {
		in.Currency = *cur
	}
	return in, err
}

func getInstrument(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Instrument, error) {
	return scanInstrument(tx.QueryRow(ctx, `SELECT `+instrumentColumns+` FROM instruments i WHERE i.id = $1`, id))
}

// upsertInstrument returns the caller's instrument for the ISIN. A source fills in what is still
// unknown (a stored name that is no name, see notANamePattern, counts as unknown); a
// classification the user confirmed is never overwritten.
func upsertInstrument(ctx context.Context, tx pgx.Tx, sc scope.Scope, info InstrumentInfo) (uuid.UUID, error) {
	var cur any
	if len(info.Currency) == 3 {
		cur = info.Currency
	}
	kind := info.Kind
	if !kind.Valid() {
		kind = InstrumentOther
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO instruments (owner_id, household_id, isin, symbol, name, currency, kind)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (owner_id, isin) DO UPDATE SET
		  symbol = CASE WHEN instruments.symbol = '' THEN EXCLUDED.symbol ELSE instruments.symbol END,
		  name = CASE WHEN instruments.name !~ '[[:alpha:]]' OR instruments.name ~* $8 THEN EXCLUDED.name
		              ELSE instruments.name END,
		  currency = COALESCE(instruments.currency, EXCLUDED.currency),
		  kind = CASE WHEN instruments.confirmed OR EXCLUDED.kind = 'other' THEN instruments.kind ELSE EXCLUDED.kind END,
		  fund_category = CASE WHEN instruments.confirmed OR EXCLUDED.kind IN ('etf', 'fund') OR EXCLUDED.kind = 'other'
		                       THEN instruments.fund_category ELSE NULL END
		RETURNING id`,
		sc.UserID, sc.HouseholdID, info.ISIN, info.Symbol, instrumentName(info.Name), cur, string(kind), notANamePattern).Scan(&id)
	return id, err
}

func classifyInstrument(ctx context.Context, tx pgx.Tx, id uuid.UUID, kind InstrumentKind, cat FundCategory) error {
	var c any
	if cat != "" {
		c = string(cat)
	}
	_, err := tx.Exec(ctx, `UPDATE instruments SET kind = $2, fund_category = $3, confirmed = true WHERE id = $1`, id, string(kind), c)
	return err
}

func upsertPrice(ctx context.Context, tx pgx.Tx, sc scope.Scope, inst uuid.UUID, vis scope.Visibility, asOf time.Time,
	price decimal.Decimal, source Source) error {
	_, err := tx.Exec(ctx, `INSERT INTO instrument_prices (owner_id, household_id, visibility, instrument_id, as_of, price_eur, source)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7)
		ON CONFLICT (instrument_id, as_of) DO UPDATE SET price_eur = EXCLUDED.price_eur, source = EXCLUDED.source
		WHERE instrument_prices.source <> 'manual' OR EXCLUDED.source = 'manual'`,
		sc.UserID, sc.HouseholdID, string(vis), inst, asOf, price.String(), string(source))
	return err
}

func loadPrices(ctx context.Context, tx pgx.Tx, instruments []uuid.UUID) (PriceBook, error) {
	book := PriceBook{}
	if len(instruments) == 0 {
		return book, nil
	}
	rows, err := tx.Query(ctx, `SELECT instrument_id, as_of, price_eur::text FROM instrument_prices
		WHERE instrument_id = ANY($1) ORDER BY instrument_id, as_of`, instruments)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var asOf time.Time
		var p string
		if err := rows.Scan(&id, &asOf, &p); err != nil {
			return nil, err
		}
		book[id] = append(book[id], PriceMark{AsOf: asOf, PriceEUR: dec(p)})
	}
	return book, rows.Err()
}

// ---- events ----

const eventColumns = `e.id, e.owner_id, e.visibility, e.account_id, e.kind, e.trade_date, e.quantity::text, e.price::text,
	e.currency, e.amount::text, e.fee::text, e.fx_rate::text, e.amount_eur::text, e.fee_eur::text, e.tax_eur::text,
	e.kapest_eur::text, e.soli_eur::text, e.kist_eur::text, e.description, e.source, e.source_id, e.created_at, ` +
	`i.id, i.owner_id, i.visibility, i.isin, i.symbol, i.name, i.currency, i.kind, i.fund_category, i.confirmed, ` +
	`le.id, la.id, la.label`

// eventFrom joins the instrument and, for an internal transfer, the other side with its account.
// Both joins run under RLS: the other side of a transfer the caller may not see stays NULL, so a
// shared account never reveals the owner's private one.
const eventFrom = ` FROM broker_events e LEFT JOIN instruments i ON i.id = e.instrument_id
	LEFT JOIN broker_events le ON le.id = e.linked_event_id LEFT JOIN broker_accounts la ON la.id = le.account_id`

func scanEvent(row pgx.Row) (Event, error) {
	var e Event
	var vis, kind, source string
	var qty, price, kap, soli, kist *string
	var amount, fee, fx, amountEUR, feeEUR, taxEUR string
	var instID, instOwner *uuid.UUID
	var instVis, isin, symbol, name, instCur, instKind, cat *string
	var confirmed *bool
	var linkedLabel *string
	err := row.Scan(&e.ID, &e.OwnerID, &vis, &e.AccountID, &kind, &e.TradeDate, &qty, &price, &e.Currency, &amount, &fee,
		&fx, &amountEUR, &feeEUR, &taxEUR, &kap, &soli, &kist, &e.Description, &source, &e.SourceID, &e.CreatedAt,
		&instID, &instOwner, &instVis, &isin, &symbol, &name, &instCur, &instKind, &cat, &confirmed,
		&e.Linked, &e.LinkedAccount, &linkedLabel)
	if errors.Is(err, pgx.ErrNoRows) {
		return Event{}, ErrNotFound
	}
	if err != nil {
		return Event{}, err
	}
	e.Visibility, e.Kind, e.Source = scope.Visibility(vis), EventKind(kind), Source(source)
	if qty != nil {
		e.Quantity = dec(*qty)
	}
	if price != nil {
		e.Price = dec(*price)
	}
	e.Amount, e.Fee, e.FXRate, e.AmountEUR, e.FeeEUR, e.TaxEUR = dec(amount), dec(fee), dec(fx), dec(amountEUR), dec(feeEUR), dec(taxEUR)
	e.KapEStEUR, e.SoliEUR, e.KiStEUR = decPtr(kap), decPtr(soli), decPtr(kist)
	if linkedLabel != nil {
		e.LinkedLabel = *linkedLabel
	}
	// The instrument is the event owner's; under RLS it is visible whenever the event is (the
	// visibility sync keeps it so), and a missing join only drops the security details.
	if instID != nil && isin != nil {
		in := Instrument{ID: *instID, OwnerID: *instOwner, Visibility: scope.Visibility(*instVis), ISIN: *isin,
			Symbol: *symbol, Name: instrumentName(*name), Kind: InstrumentKind(*instKind), Confirmed: *confirmed}
		if instCur != nil {
			in.Currency = *instCur
		}
		if cat != nil {
			in.FundCategory = FundCategory(*cat)
		}
		e.Instrument = &in
	}
	return e, nil
}

type insertEventArgs struct {
	sc         scope.Scope
	account    Account
	instrument *uuid.UUID
	importID   uuid.UUID
	documentID *uuid.UUID
	source     Source
	e          NewEvent
}

// insertEvent stores an event unless the account already has its source id; ok is false then.
func insertEvent(ctx context.Context, tx pgx.Tx, a insertEventArgs) (uuid.UUID, bool, error) {
	e := a.e
	var qty, price any
	if !e.Quantity.IsZero() {
		qty = e.Quantity.String()
	}
	if !e.Price.IsZero() {
		price = e.Price.String()
	}
	fx := e.FXRate
	if !fx.IsPositive() {
		fx = decimal.NewFromInt(1)
	}
	var importID any = a.importID
	if a.importID == uuid.Nil {
		importID = nil // derived (an inferred plan transfer): no import
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO broker_events (owner_id, household_id, visibility, account_id, instrument_id, kind,
		trade_date, quantity, price, currency, amount, fee, fx_rate, amount_eur, fee_eur, tax_eur, kapest_eur, soli_eur,
		kist_eur, description, source, source_id, import_id, document_id, raw)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9::numeric, $10, $11::numeric, $12::numeric, $13::numeric,
		$14::numeric, $15::numeric, $16::numeric, $17::numeric, $18::numeric, $19::numeric, $20, $21, $22, $23, $24, $25)
		ON CONFLICT (account_id, source, source_id) DO NOTHING RETURNING id`,
		a.sc.UserID, a.sc.HouseholdID, string(a.account.Visibility), a.account.ID, a.instrument, string(e.Kind), e.TradeDate,
		qty, price, e.Currency, e.Amount.Round(2).String(), e.Fee.Round(2).String(), fx.String(), e.AmountEUR.Round(2).String(),
		e.FeeEUR.Round(2).String(), e.TaxEUR.Round(2).String(), decArg(e.KapEStEUR), decArg(e.SoliEUR), decArg(e.KiStEUR),
		truncate(e.Description, 300), string(a.source), e.SourceID, importID, a.documentID, rawJSON(e.Raw)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

// enrichFromDocument looks for the same transaction imported from another source (a TR CSV row for
// the Abrechnung PDF of the same trade) and adds the document's tax split to it. ok reports a match.
func enrichFromDocument(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, inst *uuid.UUID, e NewEvent, doc uuid.UUID) (bool, error) {
	var id uuid.UUID
	var qty any
	if !e.Quantity.IsZero() {
		qty = e.Quantity.String()
	}
	err := tx.QueryRow(ctx, `SELECT id FROM broker_events WHERE account_id = $1 AND instrument_id IS NOT DISTINCT FROM $2
		AND kind = $3 AND trade_date = $4 AND source <> 'broker_pdf' AND abs(amount_eur - $5::numeric) <= 0.01
		AND ($6::numeric IS NULL OR quantity IS NULL OR quantity = $6::numeric)
		ORDER BY seq LIMIT 1 FOR UPDATE`,
		accountID, inst, string(e.Kind), e.TradeDate, e.AmountEUR.String(), qty).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE broker_events SET kapest_eur = COALESCE(kapest_eur, $2::numeric),
		soli_eur = COALESCE(soli_eur, $3::numeric), kist_eur = COALESCE(kist_eur, $4::numeric),
		tax_eur = CASE WHEN tax_eur = 0 THEN $5::numeric ELSE tax_eur END, document_id = COALESCE(document_id, $6)
		WHERE id = $1`, id, decArg(e.KapEStEUR), decArg(e.SoliEUR), decArg(e.KiStEUR), e.TaxEUR.String(), doc)
	return true, err
}

// reconSourcePrefix marks the transfer events IBKR sync books to match open positions.
const reconSourcePrefix = "recon:"

// reconEvent is a stored reconciling transfer.
type reconEvent struct {
	id   uuid.UUID
	isin string
	qty  decimal.Decimal // signed: transfer_in > 0
	day  time.Time
	tag  string // how it was dated (reconOpen, reconChange, reconPre; "" for older ones)
}

func reconEvents(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) ([]reconEvent, error) {
	rows, err := tx.Query(ctx, `SELECT e.id, i.isin, e.kind, e.quantity::text, e.trade_date, e.source_id FROM broker_events e
		JOIN instruments i ON i.id = e.instrument_id
		WHERE e.account_id = $1 AND e.source = 'ibkr_flex' AND e.source_id LIKE 'recon:%'
		  -- A transfer the owner described with acquisition lots is theirs now: it still explains the
		  -- position (ledgerNet counts it) but the reconciler never drops or replaces it.
		  -- Lots inherited from the sending side of an internal transfer do not count: they are derived.
		  AND NOT EXISTS (SELECT 1 FROM broker_transfer_lots l WHERE l.event_id = e.id AND l.inherited_from IS NULL)
		ORDER BY e.trade_date, e.seq`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reconEvent
	for rows.Next() {
		var r reconEvent
		var kind, qty, sourceID string
		if err := rows.Scan(&r.id, &r.isin, &kind, &qty, &r.day, &sourceID); err != nil {
			return nil, err
		}
		r.tag = reconTag(sourceID)
		r.qty = dec(qty)
		if EventKind(kind) == KindTransferOut {
			r.qty = r.qty.Neg()
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// deleteEvents removes events and the lots they inherited as the receiving side of an internal
// transfer. Lots the owner entered stay and make the delete fail (their foreign key).
func deleteEvents(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM broker_transfer_lots WHERE event_id = ANY($1) AND inherited_from IS NOT NULL`, ids); err != nil {
		return err
	}
	if err := deleteCostBasisLinks(ctx, tx, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM broker_events WHERE id = ANY($1)`, ids)
	return err
}

// accountEvents returns all events of an account in FIFO order.
func accountEvents(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) ([]Event, error) {
	rows, err := tx.Query(ctx, `SELECT `+eventColumns+eventFrom+` WHERE e.account_id = $1 ORDER BY e.trade_date, e.seq`, accountID)
	if err != nil {
		return nil, err
	}
	evs, err := collectEvents(rows)
	if err != nil {
		return nil, err
	}
	return evs, attachLots(ctx, tx, evs, `l.account_id = $1`, accountID)
}

// ---- transfer lots ----

const lotColumns = `l.id, l.event_id, l.position, l.acquired_on, l.quantity::text, l.cost_known, l.currency, l.price::text,
	l.total::text, l.fees::text, l.fx_rate::text, l.cost_eur::text, l.note, l.inherited_from, l.origin_event_id,
	l.origin_kind, l.origin_source, l.vp_per_unit::text, l.source_payslip_id`

func scanLot(row pgx.Row) (TransferLot, error) {
	var tl TransferLot
	var qty, fees, fx, vp string
	var price, total, cost, okind, osource *string
	if err := row.Scan(&tl.ID, &tl.EventID, &tl.Position, &tl.AcquiredOn, &qty, &tl.CostKnown, &tl.Currency, &price, &total,
		&fees, &fx, &cost, &tl.Note, &tl.InheritedFrom, &tl.OriginEvent, &okind, &osource, &vp, &tl.SourcePayslipID); err != nil {
		return TransferLot{}, err
	}
	tl.Quantity, tl.Fees, tl.FXRate, tl.Price, tl.Total = dec(qty), dec(fees), dec(fx), decPtr(price), decPtr(total)
	tl.VPPerUnit = dec(vp)
	if okind != nil {
		tl.OriginKind = EventKind(*okind)
	}
	if osource != nil {
		tl.OriginSource = *osource
	}
	if cost != nil {
		tl.CostEUR = dec(*cost)
	}
	return tl, nil
}

// attachLots loads the lots matching where ($1 = arg) and hangs them on their events.
func attachLots(ctx context.Context, tx pgx.Tx, evs []Event, where string, arg any) error {
	if len(evs) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT `+lotColumns+` FROM broker_transfer_lots l WHERE `+where+` ORDER BY l.event_id, l.position`, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	byEvent := map[uuid.UUID][]TransferLot{}
	for rows.Next() {
		tl, err := scanLot(rows)
		if err != nil {
			return err
		}
		byEvent[tl.EventID] = append(byEvent[tl.EventID], tl)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range evs {
		evs[i].Lots = byEvent[evs[i].ID]
	}
	return nil
}

func eventLots(ctx context.Context, tx pgx.Tx, e *Event) error {
	evs := []Event{*e}
	if err := attachLots(ctx, tx, evs, `l.event_id = $1`, e.ID); err != nil {
		return err
	}
	e.Lots = evs[0].Lots
	return nil
}

// replaceLots stores lots as the complete list of event e (owned by the caller): the owner's own
// lots, or the lots inherited from the sending side of an internal transfer.
func replaceLots(ctx context.Context, tx pgx.Tx, sc scope.Scope, e Event, lots []TransferLot) error {
	if _, err := tx.Exec(ctx, `DELETE FROM broker_transfer_lots WHERE event_id = $1`, e.ID); err != nil {
		return err
	}
	for i, tl := range lots {
		var cost, okind, osource any
		if tl.CostKnown {
			cost = tl.CostEUR.String()
		}
		if tl.InheritedFrom != nil {
			okind, osource = string(tl.OriginKind), tl.OriginSource
		}
		if _, err := tx.Exec(ctx, `INSERT INTO broker_transfer_lots (owner_id, household_id, visibility, account_id, event_id,
			position, acquired_on, quantity, cost_known, currency, price, total, fees, fx_rate, cost_eur, note,
			inherited_from, origin_event_id, origin_kind, origin_source, vp_per_unit, source_payslip_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9, $10, $11::numeric, $12::numeric, $13::numeric, $14::numeric,
			$15::numeric, $16, $17, $18, $19, $20, $21::numeric, $22)`,
			sc.UserID, sc.HouseholdID, string(e.Visibility), e.AccountID, e.ID, i, tl.AcquiredOn, tl.Quantity.String(),
			tl.CostKnown, tl.Currency, decArg(tl.Price), decArg(tl.Total), tl.Fees.String(), tl.FXRate.String(), cost,
			truncate(tl.Note, 200), tl.InheritedFrom, tl.OriginEvent, okind, osource, tl.VPPerUnit.String(),
			tl.SourcePayslipID); err != nil {
			return err
		}
	}
	return nil
}

func deleteLots(ctx context.Context, tx pgx.Tx, eventID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM broker_transfer_lots WHERE event_id = $1`, eventID)
	return tag.RowsAffected(), err
}

func collectEvents(rows pgx.Rows) ([]Event, error) {
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EventFilter narrows the event list.
type EventFilter struct {
	Scope     ListScope
	AccountID *uuid.UUID
	Kind      EventKind
	Year      int
	Cursor    string
	Limit     int
}

func listEvents(ctx context.Context, tx pgx.Tx, f EventFilter, after *eventCursor) ([]Event, error) {
	var afterDate *time.Time
	var afterSeq *int64
	if after != nil {
		afterDate, afterSeq = &after.Date, &after.Seq
	}
	var kind any
	if f.Kind != "" {
		kind = string(f.Kind)
	}
	var year any
	if f.Year > 0 {
		year = f.Year
	}
	rows, err := tx.Query(ctx, `SELECT `+eventColumns+`, e.seq`+eventFrom+`
		WHERE `+scopePredicate("e", "$1")+`
		  AND ($2::uuid IS NULL OR e.account_id = $2) AND ($3::text IS NULL OR e.kind = $3)
		  AND ($4::int IS NULL OR extract(year FROM e.trade_date) = $4)
		  AND ($5::date IS NULL OR (e.trade_date, e.seq) < ($5, $6::bigint))
		ORDER BY e.trade_date DESC, e.seq DESC LIMIT $7`,
		f.Scope.orAll(), f.AccountID, kind, year, afterDate, afterSeq, f.Limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var seq int64
		e, err := scanEventSeq(rows, &seq)
		if err != nil {
			return nil, err
		}
		e.seq = seq
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	ids := make([]uuid.UUID, 0, len(out))
	for _, e := range out {
		if e.Kind == KindTransferIn {
			ids = append(ids, e.ID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	return out, attachLots(ctx, tx, out, `l.event_id = ANY($1)`, ids)
}

// scanEventSeq scans eventColumns plus a trailing seq.
func scanEventSeq(rows pgx.Rows, seq *int64) (Event, error) {
	return scanEvent(seqRow{rows, seq})
}

type seqRow struct {
	rows pgx.Rows
	seq  *int64
}

func (r seqRow) Scan(dest ...any) error { return r.rows.Scan(append(dest, r.seq)...) }

func getEvent(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Event, error) {
	e, err := scanEvent(tx.QueryRow(ctx, `SELECT `+eventColumns+eventFrom+` WHERE e.id = $1`, id))
	if err != nil {
		return Event{}, err
	}
	return e, eventLots(ctx, tx, &e)
}

// ---- positions ----

type positionChange struct {
	id         uuid.UUID
	instrument uuid.UUID
}

// replacePositions writes the ledger's open positions of an account and removes closed ones. It
// returns the positions whose quantity changed (incl. closed ones, already deleted).
func replacePositions(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, ps []Position) ([]positionChange, error) {
	type cur struct {
		id  uuid.UUID
		qty decimal.Decimal
	}
	existing := map[uuid.UUID]cur{}
	rows, err := tx.Query(ctx, `SELECT id, instrument_id, quantity::text FROM positions WHERE account_id = $1`, a.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var c cur
		var inst uuid.UUID
		var q string
		if err := rows.Scan(&c.id, &inst, &q); err != nil {
			rows.Close()
			return nil, err
		}
		c.qty = dec(q)
		existing[inst] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var changed []positionChange
	for _, p := range ps {
		var price, source any
		var asOf *time.Time
		if p.PriceEUR != nil {
			price, asOf, source = p.PriceEUR.String(), p.PriceAsOf, p.PriceSource
		}
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO positions (owner_id, household_id, visibility, account_id, instrument_id,
			quantity, cost_eur, price_eur, price_as_of, price_source, unknown_cost_qty)
			VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8::numeric, $9, $10, $11::numeric)
			ON CONFLICT (account_id, instrument_id) DO UPDATE SET quantity = EXCLUDED.quantity, cost_eur = EXCLUDED.cost_eur,
			  price_eur = EXCLUDED.price_eur, price_as_of = EXCLUDED.price_as_of, price_source = EXCLUDED.price_source,
			  unknown_cost_qty = EXCLUDED.unknown_cost_qty
			RETURNING id`,
			sc.UserID, sc.HouseholdID, string(a.Visibility), a.ID, p.Instrument.ID, p.Quantity.String(), p.CostEUR.String(),
			price, asOf, source, p.UnknownCostQty.String()).Scan(&id)
		if err != nil {
			return nil, err
		}
		old, had := existing[p.Instrument.ID]
		delete(existing, p.Instrument.ID)
		if !had || !old.qty.Equal(p.Quantity) {
			changed = append(changed, positionChange{id: id, instrument: p.Instrument.ID})
		}
	}
	for inst, c := range existing {
		if _, err := tx.Exec(ctx, `DELETE FROM positions WHERE id = $1`, c.id); err != nil {
			return nil, err
		}
		changed = append(changed, positionChange{id: c.id, instrument: inst})
	}
	return changed, nil
}

func listPositions(ctx context.Context, tx pgx.Tx, ls ListScope, account *uuid.UUID) ([]Position, error) {
	rows, err := tx.Query(ctx, `SELECT p.id, p.owner_id, p.visibility, p.account_id, a.broker, a.label,
		p.quantity::text, p.cost_eur::text, p.unknown_cost_qty::text, p.price_eur::text, p.price_as_of, p.price_source, `+instrumentColumns+`
		FROM positions p JOIN broker_accounts a ON a.id = p.account_id JOIN instruments i ON i.id = p.instrument_id
		WHERE `+scopePredicate("p", "$1")+` AND ($2::uuid IS NULL OR p.account_id = $2)
		ORDER BY a.broker, i.name, i.isin`, ls.orAll(), account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Position
	for rows.Next() {
		var p Position
		var vis, broker, qty, cost, unknown string
		var price, source *string
		var in Instrument
		var ivis, kind string
		var cat, cur *string
		if err := rows.Scan(&p.ID, &p.OwnerID, &vis, &p.AccountID, &broker, &p.AccountName, &qty, &cost, &unknown, &price,
			&p.PriceAsOf, &source, &in.ID, &in.OwnerID, &ivis, &in.ISIN, &in.Symbol, &in.Name, &cur, &kind, &cat,
			&in.Confirmed); err != nil {
			return nil, err
		}
		in.Visibility, in.Kind = scope.Visibility(ivis), InstrumentKind(kind)
		in.Name = instrumentName(in.Name)
		if cat != nil {
			in.FundCategory = FundCategory(*cat)
		}
		if cur != nil {
			in.Currency = *cur
		}
		p.Visibility, p.Broker, p.Quantity, p.CostEUR, p.PriceEUR, p.Instrument = scope.Visibility(vis), Broker(broker),
			dec(qty), dec(cost), decPtr(price), in
		p.UnknownCostQty = dec(unknown)
		if source != nil {
			p.PriceSource = *source
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- imports ----

// An IBKR sync still queued or running a day after it was opened was abandoned: it ends
// (finished, failed or handed to the next run) within hours, and the daily run closes the one
// before it. Such a run is read as failed with error code "stalled" instead of showing "running"
// for ever; the stored row is left alone, so a run that does finish later still records its
// outcome. PDF imports are not covered: their job waits (snoozes hourly) while the LLM budget is
// spent and finishes the run itself once it can, so an old pending PDF is still pending.
const staleImport = `status IN ('queued', 'running') AND source = 'ibkr_flex' AND created_at < now() - interval '1 day'`

const importColumns = `id, owner_id, visibility, account_id, source,
	CASE WHEN ` + staleImport + ` THEN 'failed' ELSE status END,
	filename, document_id, added, duplicates, skipped,
	CASE WHEN ` + staleImport + ` THEN 'stalled' ELSE error_code END,
	details, finished_at, created_at`

func scanImport(row pgx.Row) (Import, error) {
	var im Import
	var vis, source, status string
	var code *string
	var details []byte
	err := row.Scan(&im.ID, &im.OwnerID, &vis, &im.AccountID, &source, &status, &im.Filename, &im.DocumentID,
		&im.Added, &im.Duplicates, &im.Skipped, &code, &details, &im.FinishedAt, &im.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Import{}, ErrNotFound
	}
	if len(details) > 0 {
		// Unknown or malformed details only lose the diagnostics.
		_ = json.Unmarshal(details, &im.Details)
	}
	im.Visibility, im.Source, im.Status = scope.Visibility(vis), Source(source), ImportStatus(status)
	if code != nil {
		im.ErrorCode = *code
	}
	return im, err
}

func insertImport(ctx context.Context, tx pgx.Tx, sc scope.Scope, vis scope.Visibility, account *uuid.UUID, source Source,
	status ImportStatus, filename string, doc *uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO broker_imports (owner_id, household_id, visibility, account_id, source, status, filename, document_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		sc.UserID, sc.HouseholdID, string(vis), account, string(source), string(status), truncate(filename, 255), doc).Scan(&id)
	return id, err
}

// insertIBKRImport opens a run of one connection; IBKR runs start private (finishIBKRImport decides).
func insertIBKRImport(ctx context.Context, tx pgx.Tx, sc scope.Scope, conn uuid.UUID, status ImportStatus) (uuid.UUID, error) {
	id, err := insertImport(ctx, tx, sc, scope.Private, nil, SourceIBKR, status, "", nil)
	if err != nil {
		return uuid.Nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE broker_imports SET connection_id = $2 WHERE id = $1`, id, conn)
	return id, err
}

// activeIBKRImport is the open run of a connection whose sync job is still queued, running or
// waiting for a retry; ok is false when no such job exists (an open run without a job is stale and
// does not block a new sync).
func activeIBKRImport(ctx context.Context, tx pgx.Tx, conn uuid.UUID) (uuid.UUID, bool, error) {
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM river_job WHERE kind = 'invest.ibkr_sync'
		AND state IN ('available', 'pending', 'running', 'retryable', 'scheduled')
		AND args->>'connection_id' = $1)`, conn.String()).Scan(&busy); err != nil || !busy {
		return uuid.Nil, false, err
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM broker_imports WHERE source = 'ibkr_flex' AND connection_id = $1
		AND status IN ('queued', 'running') ORDER BY created_at DESC LIMIT 1`, conn).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// The job has not opened its run yet (a scheduled sync): nothing to show, but no second job.
		last, lerr := lastIBKRImport(ctx, tx, conn)
		if lerr != nil || last == nil {
			return uuid.Nil, false, lerr
		}
		return last.ID, true, nil
	}
	return id, err == nil, err
}

// openIBKRImport opens a run for a scheduled sync of a connection; a retry (resume) continues that
// connection's newest unfinished one instead of opening another.
func openIBKRImport(ctx context.Context, tx pgx.Tx, sc scope.Scope, conn uuid.UUID, resume bool) (uuid.UUID, error) {
	if !resume {
		// A fresh scheduled run supersedes an earlier one of this connection that never finished
		// (its job was interrupted, e.g. by a restart): close it so it does not stay "running".
		if _, err := tx.Exec(ctx, `UPDATE broker_imports SET status = 'failed', error_code = 'interrupted',
			finished_at = now() WHERE owner_id = lh_user_id() AND source = 'ibkr_flex' AND connection_id = $1
			AND status IN ('queued', 'running')`, conn); err != nil {
			return uuid.Nil, err
		}
		return insertIBKRImport(ctx, tx, sc, conn, ImportRunning)
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM broker_imports WHERE owner_id = lh_user_id() AND source = 'ibkr_flex'
		AND connection_id = $1 AND status IN ('queued', 'running') ORDER BY created_at DESC LIMIT 1`, conn).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return insertIBKRImport(ctx, tx, sc, conn, ImportRunning)
	}
	return id, err
}

func getImport(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Import, error) {
	return scanImport(tx.QueryRow(ctx, `SELECT `+importColumns+` FROM broker_imports WHERE id = $1`, id))
}

type importResult struct {
	status                     ImportStatus
	added, duplicates, skipped int
	errorCode                  string
	account                    *Account
}

func finishImport(ctx context.Context, tx pgx.Tx, id uuid.UUID, r importResult, at time.Time) error {
	var code any
	if r.errorCode != "" {
		code = r.errorCode
	}
	var account any
	var vis any
	if r.account != nil {
		account, vis = r.account.ID, string(r.account.Visibility)
	}
	var finished any
	if r.status == ImportDone || r.status == ImportFailed {
		finished = at
	}
	_, err := tx.Exec(ctx, `UPDATE broker_imports SET status = $2, added = $3, duplicates = $4, skipped = $5,
		error_code = $6, finished_at = $7, account_id = COALESCE($8, account_id), visibility = COALESCE($9, visibility)
		WHERE id = $1`, id, string(r.status), r.added, r.duplicates, r.skipped, code, finished, account, vis)
	return err
}

// abandonImport closes a run whose job will not run again; a run already finished is left as is.
func abandonImport(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE broker_imports SET status = 'failed', error_code = 'stalled', finished_at = $2
		WHERE id = $1 AND status IN ('queued', 'running')`, id, at)
	return err
}

// setImportDetails stores an import's details.
func setImportDetails(ctx context.Context, tx pgx.Tx, id uuid.UUID, d ImportDetails) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE broker_imports SET details = $2 WHERE id = $1`, id, raw)
	return err
}

// progressImport adds one IBKR window's counts to a running import and stores its details.
func progressImport(ctx context.Context, tx pgx.Tx, id uuid.UUID, r importResult, d ImportDetails, account *Account) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	var acct, vis any
	if account != nil {
		acct, vis = account.ID, string(account.Visibility)
	}
	_, err = tx.Exec(ctx, `UPDATE broker_imports SET added = added + $2, duplicates = duplicates + $3, skipped = skipped + $4,
		details = $5, account_id = COALESCE(account_id, $6), visibility = COALESCE($7, visibility) WHERE id = $1`,
		id, r.added, r.duplicates, r.skipped, raw, acct, vis)
	return err
}

// lastIBKRImport is the newest run of one of the caller's connections.
func lastIBKRImport(ctx context.Context, tx pgx.Tx, conn uuid.UUID) (*Import, error) {
	im, err := scanImport(tx.QueryRow(ctx, `SELECT `+importColumns+` FROM broker_imports
		WHERE owner_id = lh_user_id() AND source = 'ibkr_flex' AND connection_id = $1
		ORDER BY created_at DESC, id DESC LIMIT 1`, conn))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &im, nil
}

func listImports(ctx context.Context, tx pgx.Tx, ls ListScope, limit int) ([]Import, error) {
	rows, err := tx.Query(ctx, `SELECT `+importColumns+` FROM broker_imports b WHERE `+scopePredicate("b", "$1")+`
		ORDER BY created_at DESC, id DESC LIMIT $2`, ls.orAll(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Import
	for rows.Next() {
		im, err := scanImport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, im)
	}
	return out, rows.Err()
}

// ---- IBKR connections ----

const connectionColumns = `id, owner_id, label, query_id, status, error_code, last_sync_at, created_at, covered_from, covered_to,
	account_refs, token_sealed`

// myConnections lists the caller's connections, oldest first.
func myConnections(ctx context.Context, tx pgx.Tx) ([]IBKRConnection, error) {
	rows, err := tx.Query(ctx, `SELECT `+connectionColumns+` FROM ibkr_connections WHERE owner_id = lh_user_id()
		ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IBKRConnection
	for rows.Next() {
		c, _, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// firstConnection is the caller's oldest connection (ErrNoIBKR when none).
func firstConnection(ctx context.Context, tx pgx.Tx, forUpdate bool) (IBKRConnection, string, error) {
	q := `SELECT ` + connectionColumns + ` FROM ibkr_connections WHERE owner_id = lh_user_id() ORDER BY created_at, id LIMIT 1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanConnection(tx.QueryRow(ctx, q))
}

// connectionByID reads (and locks) one of the caller's connections; others are ErrNoIBKR.
func connectionByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (IBKRConnection, string, error) {
	return scanConnection(tx.QueryRow(ctx, `SELECT `+connectionColumns+`
		FROM ibkr_connections WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id))
}

func scanConnection(row pgx.Row) (IBKRConnection, string, error) {
	var c IBKRConnection
	var status, sealed string
	var code *string
	err := row.Scan(&c.ID, &c.OwnerID, &c.Label, &c.QueryID, &status, &code, &c.LastSyncAt, &c.CreatedAt, &c.CoveredFrom,
		&c.CoveredTo, &c.AccountRefs, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return IBKRConnection{}, "", ErrNoIBKR
	}
	c.Status = IBKRStatus(status)
	if code != nil {
		c.ErrorCode = *code
	}
	return c, sealed, err
}

func countConnections(ctx context.Context, tx pgx.Tx) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM ibkr_connections WHERE owner_id = lh_user_id()`).Scan(&n)
	return n, err
}

func insertConnection(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, label, sealed, queryID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO ibkr_connections (id, owner_id, household_id, label, token_sealed, query_id)
		VALUES ($1, $2, $3, $4, $5, $6)`, id, sc.UserID, sc.HouseholdID, label, sealed, queryID)
	return err
}

// updateConnection changes the given fields (nil: unchanged); new credentials re-activate it.
func updateConnection(ctx context.Context, tx pgx.Tx, id uuid.UUID, label, sealed, queryID *string) error {
	_, err := tx.Exec(ctx, `UPDATE ibkr_connections SET label = COALESCE($2, label),
		token_sealed = COALESCE($3, token_sealed), query_id = COALESCE($4, query_id),
		status = CASE WHEN $3::text IS NULL AND $4::text IS NULL THEN status ELSE 'active' END,
		error_code = CASE WHEN $3::text IS NULL AND $4::text IS NULL THEN error_code ELSE NULL END
		WHERE id = $1`, id, label, sealed, queryID)
	return err
}

func setConnectionState(ctx context.Context, tx pgx.Tx, id uuid.UUID, status IBKRStatus, code string, synced *time.Time) error {
	var c any
	if code != "" {
		c = code
	}
	_, err := tx.Exec(ctx, `UPDATE ibkr_connections SET status = $2, error_code = $3, last_sync_at = COALESCE($4, last_sync_at)
		WHERE id = $1`, id, string(status), c, synced)
	return err
}

// extendCoverage widens the connection's covered range by [from, to] (the ranges a sync imports
// are adjacent or overlapping, so the result stays contiguous).
func extendCoverage(ctx context.Context, tx pgx.Tx, id uuid.UUID, from, to time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE ibkr_connections SET covered_from = LEAST(COALESCE(covered_from, $2::date), $2::date),
		covered_to = GREATEST(COALESCE(covered_to, $3::date), $3::date) WHERE id = $1`, id, from, to)
	return err
}

// resetCoverage forgets the covered range: the next sync backfills from history_start again.
func resetCoverage(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE ibkr_connections SET covered_from = NULL, covered_to = NULL WHERE id = $1`, id)
	return err
}

// addAccountRefs remembers the IBKR accounts a connection's query returned and reports the ones it
// had not returned before.
func addAccountRefs(ctx context.Context, tx pgx.Tx, id uuid.UUID, refs []string) ([]string, error) {
	var known []string
	if err := tx.QueryRow(ctx, `SELECT account_refs FROM ibkr_connections WHERE id = $1`, id).Scan(&known); err != nil {
		return nil, err
	}
	var added []string
	for _, r := range refs {
		if r != "" && !slices.Contains(known, r) && !slices.Contains(added, r) {
			added = append(added, r)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	all := append(slices.Clone(known), added...)
	slices.Sort(all)
	if len(all) > 50 {
		all = all[:50]
	}
	_, err := tx.Exec(ctx, `UPDATE ibkr_connections SET account_refs = $2 WHERE id = $1`, id, all)
	return added, err
}

func deleteConnection(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM ibkr_connections WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNoIBKR
	}
	return err
}

// ibkrAccountsByRef returns the caller's IBKR accounts by account number.
func ibkrAccountsByRef(ctx context.Context, tx pgx.Tx) (map[string]Account, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountColumns+` FROM broker_accounts a
		WHERE a.owner_id = lh_user_id() AND a.broker = 'ibkr' ORDER BY a.account_ref`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out[a.AccountRef] = a
	}
	return out, rows.Err()
}

// lockIBKRAccounts locks every IBKR account of the caller in id order: syncs of two connections
// that share accounts, and the internal-transfer pass, then serialise instead of deadlocking.
func lockIBKRAccounts(ctx context.Context, tx pgx.Tx) error {
	// Every path that locks an IBKR account or a share plan takes them all this way first (sync
	// windows, reconciliation, lockOwnedAccount, ensureAccount), so the lock order is always the
	// IBKR accounts by id, then the plan.
	_, err := tx.Exec(ctx, `SELECT id FROM broker_accounts WHERE owner_id = lh_user_id() AND broker = 'ibkr'
		ORDER BY id FOR UPDATE`)
	return err
}

// ---- tax statements and exemption orders ----

func upsertTaxStatement(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, st TaxStatement, doc *uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO broker_tax_statements (owner_id, household_id, visibility, account_id, year,
		capital_income, stock_gains, stock_losses, other_losses, exemption_used, kapest, soli, kist, foreign_tax_credited, document_id)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8::numeric, $9::numeric, $10::numeric, $11::numeric,
		$12::numeric, $13::numeric, $14::numeric, $15)
		ON CONFLICT (account_id, year) DO UPDATE SET capital_income = EXCLUDED.capital_income,
		  stock_gains = EXCLUDED.stock_gains, stock_losses = EXCLUDED.stock_losses, other_losses = EXCLUDED.other_losses,
		  exemption_used = EXCLUDED.exemption_used, kapest = EXCLUDED.kapest, soli = EXCLUDED.soli, kist = EXCLUDED.kist,
		  foreign_tax_credited = EXCLUDED.foreign_tax_credited, document_id = EXCLUDED.document_id, confirmed = false`,
		sc.UserID, sc.HouseholdID, string(a.Visibility), a.ID, st.Year, st.CapitalIncome.String(), st.StockGains.String(),
		st.StockLosses.String(), st.OtherLosses.String(), st.ExemptionUsed.String(), st.KapESt.String(), st.Soli.String(),
		st.KiSt.String(), st.ForeignTaxCredited.String(), doc)
	return err
}

type storedStatement struct {
	id        uuid.UUID
	ownerID   uuid.UUID
	accountID uuid.UUID
	year      int
	fields    TaxStatement
	document  *uuid.UUID
	confirmed bool
}

func taxStatements(ctx context.Context, tx pgx.Tx, year int) (map[uuid.UUID]storedStatement, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id, account_id, year, capital_income::text, stock_gains::text,
		stock_losses::text, other_losses::text, exemption_used::text, kapest::text, soli::text, kist::text,
		foreign_tax_credited::text, document_id, confirmed FROM broker_tax_statements WHERE year = $1`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]storedStatement{}
	for rows.Next() {
		var s storedStatement
		var v [9]string
		if err := rows.Scan(&s.id, &s.ownerID, &s.accountID, &s.year, &v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &v[6], &v[7],
			&v[8], &s.document, &s.confirmed); err != nil {
			return nil, err
		}
		s.fields = TaxStatement{Year: s.year, CapitalIncome: dec(v[0]), StockGains: dec(v[1]), StockLosses: dec(v[2]),
			OtherLosses: dec(v[3]), ExemptionUsed: dec(v[4]), KapESt: dec(v[5]), Soli: dec(v[6]), KiSt: dec(v[7]),
			ForeignTaxCredited: dec(v[8])}
		out[s.accountID] = s
	}
	return out, rows.Err()
}

func statementOwner(ctx context.Context, tx pgx.Tx, id uuid.UUID) (uuid.UUID, scope.Visibility, error) {
	var owner uuid.UUID
	var vis string
	err := tx.QueryRow(ctx, `SELECT owner_id, visibility FROM broker_tax_statements WHERE id = $1`, id).Scan(&owner, &vis)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, "", ErrNotFound
	}
	return owner, scope.Visibility(vis), err
}

func confirmTaxStatement(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE broker_tax_statements SET confirmed = true WHERE id = $1`, id)
	return err
}

type exemption struct {
	amount decimal.Decimal
	joint  bool
}

func upsertExemption(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, year int, amount decimal.Decimal, joint bool) error {
	_, err := tx.Exec(ctx, `INSERT INTO exemption_orders (owner_id, household_id, visibility, account_id, year, amount, joint)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7)
		ON CONFLICT (account_id, year) DO UPDATE SET amount = EXCLUDED.amount, joint = EXCLUDED.joint`,
		sc.UserID, sc.HouseholdID, string(a.Visibility), a.ID, year, amount.String(), joint)
	return err
}

func exemptions(ctx context.Context, tx pgx.Tx, year int) (map[uuid.UUID]exemption, error) {
	rows, err := tx.Query(ctx, `SELECT account_id, amount::text, joint FROM exemption_orders WHERE year = $1`, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]exemption{}
	for rows.Next() {
		var id uuid.UUID
		var amount string
		var joint bool
		if err := rows.Scan(&id, &amount, &joint); err != nil {
			return nil, err
		}
		out[id] = exemption{amount: dec(amount), joint: joint}
	}
	return out, rows.Err()
}
