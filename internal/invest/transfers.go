package invest

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Depot transfers (Depotübertrag): units that arrived from another broker. A transfer_in says when
// the units arrived; its acquisition lots, entered by the owner, say when and at what cost they
// were originally bought. The ledger then treats each lot as bought on its original date
// (holding period, FIFO order, cost basis of later sales), and IBKR reconciliation keeps its
// hands off a transfer that has lots (reconEvents).

// ErrLotsQuantity is returned when the lots do not add up to the transferred quantity.
var ErrLotsQuantity = errors.New("invest: the lots must add up to the transferred quantity")

// ErrLotsBelowSold is returned when edited lots would make a transfer entered by hand smaller than
// what was already sold (or transferred out) from it.
var ErrLotsBelowSold = errors.New("invest: fewer units than were already sold")

// KindTransferUpdated is published when the acquisition lots of a transfer change.
const KindTransferUpdated = "invest.transfer_updated"

// MaxLots bounds the lots of one transfer.
const MaxLots = 100

// Upper bounds of the amounts, far above any household depot and below the columns' precision
// (broker_events.amount and positions.cost_eur are numeric(14,2)): a typo gets a 400, not a
// numeric overflow.
var (
	maxLotQuantity = decimal.NewFromInt(1_000_000_000)
	maxLotPrice    = decimal.NewFromInt(1_000_000_000)
	maxLotAmount   = decimal.NewFromInt(10_000_000_000) // in the lot currency and in EUR, per lot and summed
	maxFXRate      = decimal.NewFromInt(1_000_000)
)

// LotInput is one acquisition lot as the owner enters it. A lot of known cost has exactly one of
// Price (per unit) and Total (for the lot, excl. fees) in Currency; a foreign currency needs
// FXRate (EUR per unit of Currency) or CostEUR (the Anschaffungskosten in EUR incl. fees).
// UnknownCost is the explicit "cost not known" remainder: no amounts at all.
type LotInput struct {
	AcquiredOn  time.Time
	Quantity    decimal.Decimal
	UnknownCost bool
	Currency    string
	Price       *decimal.Decimal
	Total       *decimal.Decimal
	Fees        *decimal.Decimal
	FXRate      *decimal.Decimal
	CostEUR     *decimal.Decimal
	Note        string
	// PayslipID: the lot was taken from this payslip's RSU/ESPP value (a lot suggestion); it must
	// be one of the caller's payslips with such a value.
	PayslipID *uuid.UUID
}

// TransferInput is an incoming transfer entered by hand.
type TransferInput struct {
	AccountID  uuid.UUID
	ISIN       string
	Name       string
	ReceivedOn time.Time
	From       string // the previous broker, for the description
	Lots       []LotInput
}

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// lotRules is what a lot list is checked against.
type lotRules struct {
	quantity   *decimal.Decimal // the transferred quantity; nil when the lots define it (manual transfer)
	received   time.Time        // the transfer date: no lot was bought after it
	today      time.Time
	currencies map[string]bool // allowed besides EUR; empty = any
}

func lotErr(i int, what string) error {
	return fmt.Errorf("%w: lot %d: %s", ErrInvalid, i+1, what)
}

func exact(d decimal.Decimal, places int32) bool { return d.Equal(d.Round(places)) }

// buildLots validates the owner's lots and computes their EUR cost.
func buildLots(in []LotInput, r lotRules) ([]TransferLot, decimal.Decimal, error) {
	if len(in) == 0 || len(in) > MaxLots {
		return nil, decimal.Zero, fmt.Errorf("%w: 1..%d lots", ErrInvalid, MaxLots)
	}
	out := make([]TransferLot, len(in))
	sum := decimal.Zero
	for i, l := range in {
		day := dateOnly(l.AcquiredOn)
		switch {
		case l.AcquiredOn.IsZero() || day.Year() < 1900:
			return nil, decimal.Zero, lotErr(i, "acquisition date")
		case day.After(dateOnly(r.today)):
			return nil, decimal.Zero, lotErr(i, "acquisition date in the future")
		case !r.received.IsZero() && day.After(dateOnly(r.received)):
			return nil, decimal.Zero, lotErr(i, "acquired after the transfer arrived")
		case !l.Quantity.IsPositive() || !exact(l.Quantity, 8):
			return nil, decimal.Zero, lotErr(i, "quantity must be positive with at most 8 decimals")
		case l.Quantity.GreaterThan(maxLotQuantity):
			return nil, decimal.Zero, lotErr(i, "quantity too large")
		}
		note := strings.TrimSpace(l.Note)
		if len([]rune(note)) > 200 {
			return nil, decimal.Zero, lotErr(i, "note too long")
		}
		tl := TransferLot{Position: i, AcquiredOn: day, Quantity: l.Quantity, Note: note, Currency: "EUR",
			FXRate: decimal.NewFromInt(1), SourcePayslipID: l.PayslipID}
		if l.UnknownCost {
			if l.Price != nil || l.Total != nil || l.CostEUR != nil || l.FXRate != nil || (l.Fees != nil && !l.Fees.IsZero()) {
				return nil, decimal.Zero, lotErr(i, "a lot of unknown cost has no amounts")
			}
			out[i] = tl
			sum = sum.Add(l.Quantity)
			continue
		}
		tl.CostKnown = true
		cur := strings.ToUpper(strings.TrimSpace(l.Currency))
		if cur == "" {
			cur = "EUR"
		}
		if !currencyPattern.MatchString(cur) || (cur != "EUR" && len(r.currencies) > 0 && !r.currencies[cur]) {
			return nil, decimal.Zero, lotErr(i, "currency must be EUR or the security's currency")
		}
		tl.Currency = cur
		if (l.Price == nil) == (l.Total == nil) {
			return nil, decimal.Zero, lotErr(i, "give either the price per unit or the total")
		}
		var gross decimal.Decimal
		if l.Price != nil {
			if !l.Price.IsPositive() || !exact(*l.Price, 8) {
				return nil, decimal.Zero, lotErr(i, "price must be positive")
			}
			if l.Price.GreaterThan(maxLotPrice) {
				return nil, decimal.Zero, lotErr(i, "price too large")
			}
			p := *l.Price
			tl.Price, gross = &p, p.Mul(l.Quantity)
		} else {
			if !l.Total.IsPositive() || !exact(*l.Total, 2) {
				return nil, decimal.Zero, lotErr(i, "total must be positive with at most 2 decimals")
			}
			t := *l.Total
			tl.Total, gross = &t, t
		}
		if l.Fees != nil {
			if l.Fees.IsNegative() || !exact(*l.Fees, 2) {
				return nil, decimal.Zero, lotErr(i, "fees must not be negative")
			}
			tl.Fees = *l.Fees
		}
		native := gross.Add(tl.Fees)
		if native.GreaterThan(maxLotAmount) {
			return nil, decimal.Zero, lotErr(i, "amount too large")
		}
		switch {
		case cur == "EUR":
			tl.CostEUR = native.Round(2)
		case l.CostEUR != nil:
			if !l.CostEUR.IsPositive() || !exact(*l.CostEUR, 2) || l.CostEUR.GreaterThan(maxLotAmount) {
				return nil, decimal.Zero, lotErr(i, "EUR total must be positive and plausible")
			}
			tl.CostEUR = *l.CostEUR
			tl.FXRate = l.CostEUR.Div(native).Round(10)
			if !tl.FXRate.IsPositive() {
				return nil, decimal.Zero, lotErr(i, "EUR total too small")
			}
		case l.FXRate != nil:
			if !l.FXRate.IsPositive() || !exact(*l.FXRate, 10) || l.FXRate.GreaterThan(maxFXRate) {
				return nil, decimal.Zero, lotErr(i, "exchange rate must be positive and plausible")
			}
			tl.FXRate = *l.FXRate
			tl.CostEUR = native.Mul(tl.FXRate).Round(2)
		default:
			return nil, decimal.Zero, lotErr(i, "a foreign currency needs the exchange rate or the EUR total")
		}
		if tl.CostEUR.GreaterThan(maxLotAmount) {
			return nil, decimal.Zero, lotErr(i, "amount too large")
		}
		out[i] = tl
		sum = sum.Add(l.Quantity)
	}
	if sum.GreaterThan(maxLotQuantity) || lotsCostEUR(out).GreaterThan(maxLotAmount) {
		return nil, decimal.Zero, fmt.Errorf("%w: lots too large in total", ErrInvalid)
	}
	if r.quantity != nil && !sum.Equal(*r.quantity) {
		return nil, decimal.Zero, fmt.Errorf("%w: lots %s, transferred %s", ErrLotsQuantity, sum.String(), r.quantity.String())
	}
	return out, sum, nil
}

// lotsCostEUR sums the known costs.
func lotsCostEUR(lots []TransferLot) decimal.Decimal {
	c := decimal.Zero
	for _, l := range lots {
		if l.CostKnown {
			c = c.Add(l.CostEUR)
		}
	}
	return c
}

// transferEvent reads a transfer_in visible to the caller (others: not found).
func transferEvent(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Event, error) {
	e, err := getEvent(ctx, tx, id)
	if err != nil {
		return Event{}, err
	}
	if e.Kind != KindTransferIn || e.Instrument == nil || !e.Quantity.IsPositive() {
		return Event{}, ErrNotFound
	}
	if e.FromPlan, err = planLinked(ctx, tx, e); err != nil {
		return Event{}, err
	}
	return e, nil
}

// Transfer returns an incoming transfer with its lots.
func (s *Service) Transfer(ctx context.Context, sc scope.Scope, id uuid.UUID) (Event, error) {
	var out Event
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = transferEvent(ctx, tx, id)
		return err
	})
	return out, err
}

// lockTransfer reads the caller's transfer and locks its account (the IBKR sync holds the same
// lock while it reconciles).
func (s *Service) lockTransfer(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Event, Account, error) {
	e, err := transferEvent(ctx, tx, id)
	if err != nil {
		return Event{}, Account{}, err
	}
	if e.OwnerID != sc.UserID {
		return Event{}, Account{}, ErrForbidden
	}
	a, err := s.lockOwnedAccount(ctx, tx, sc, e.AccountID)
	if err != nil {
		return Event{}, Account{}, err
	}
	// Re-read under the lock: a sync may have changed it meanwhile.
	e, err = transferEvent(ctx, tx, id)
	return e, a, err
}

func (s *Service) rules(e Event, quantity *decimal.Decimal) lotRules {
	r := lotRules{quantity: quantity, received: e.TradeDate, today: s.clock.Now(), currencies: map[string]bool{}}
	for _, c := range []string{e.Currency, e.Instrument.Currency} {
		if currencyPattern.MatchString(c) && c != "EUR" {
			r.currencies[c] = true
		}
	}
	if e.Instrument.Currency == "" {
		r.currencies = nil // the security's currency is not known: any
	}
	return r
}

// SetTransferLots replaces the acquisition lots of a transfer_in (owner only). For a transfer
// booked by a sync the lots must add up to its quantity; for one entered by hand they define it.
func (s *Service) SetTransferLots(ctx context.Context, sc scope.Scope, id uuid.UUID, in []LotInput) (Event, error) {
	if slices.ContainsFunc(in, func(l LotInput) bool { return l.PayslipID != nil }) {
		var cur Event
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			cur, err = transferEvent(ctx, tx, id)
			return err
		}); err != nil {
			return Event{}, err
		}
		if cur.OwnerID != sc.UserID {
			return Event{}, ErrForbidden
		}
		if err := s.checkLotPayslips(ctx, sc, in, cur.TradeDate, lotPayslips(cur)); err != nil {
			return Event{}, err
		}
	}
	var out Event
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, a, err := s.lockTransfer(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if locked, err := lockedInternal(ctx, tx, e); err != nil {
			return err
		} else if locked {
			return ErrInternalTransfer
		}
		manual := e.IsManualTransfer()
		var want *decimal.Decimal
		if !manual {
			q := e.Quantity
			want = &q
		}
		lots, sum, err := buildLots(in, s.rules(e, want))
		if err != nil {
			return err
		}
		var oversoldBefore bool
		if manual && sum.LessThan(e.Quantity) {
			l, err := s.replay(ctx, tx, a)
			if err != nil {
				return err
			}
			oversoldBefore = l.HasWarning("oversold:" + e.Instrument.ISIN)
		}
		if err := replaceLots(ctx, tx, sc, e, lots); err != nil {
			return err
		}
		if err := syncCostBasisLinks(ctx, tx, sc, e.ID, lots); err != nil {
			return err
		}
		if manual {
			if err := setManualTransfer(ctx, tx, e.ID, sum, lotsCostEUR(lots)); err != nil {
				return err
			}
			if sum.LessThan(e.Quantity) && !oversoldBefore {
				// A smaller transfer must still cover every later sale and outgoing transfer.
				l, err := s.replay(ctx, tx, a)
				if err != nil {
					return err
				}
				if l.HasWarning("oversold:" + e.Instrument.ISIN) {
					return fmt.Errorf("%w: %s", ErrLotsBelowSold, e.Instrument.ISIN)
				}
			}
		}
		if err := s.transferChanged(ctx, tx, sc, a, e.ID); err != nil {
			return err
		}
		out, err = transferEvent(ctx, tx, id)
		return err
	})
	return out, err
}

// DeleteTransferLots removes a transfer's lots (owner only): a synced transfer falls back to the
// cost the broker reported; a transfer entered by hand is deleted with them. deleted reports the
// latter.
func (s *Service) DeleteTransferLots(ctx context.Context, sc scope.Scope, id uuid.UUID) (deleted bool, err error) {
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, a, err := s.lockTransfer(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if locked, err := lockedInternal(ctx, tx, e); err != nil {
			return err
		} else if locked {
			return ErrInternalTransfer
		}
		if _, err := deleteLots(ctx, tx, e.ID); err != nil {
			return err
		}
		if err := syncCostBasisLinks(ctx, tx, sc, e.ID, nil); err != nil {
			return err
		}
		if e.IsManualTransfer() {
			if err := deleteEvents(ctx, tx, []uuid.UUID{e.ID}); err != nil {
				return err
			}
			deleted = true
		}
		return s.transferChanged(ctx, tx, sc, a, e.ID)
	})
	return deleted, err
}

// CreateTransfer books units that arrived from another broker, with their acquisition lots
// (owner of the account only).
func (s *Service) CreateTransfer(ctx context.Context, sc scope.Scope, in TransferInput) (Event, error) {
	isin := strings.ToUpper(strings.TrimSpace(in.ISIN))
	if !ValidISIN(isin) {
		return Event{}, fmt.Errorf("%w: ISIN", ErrInvalid)
	}
	received := dateOnly(in.ReceivedOn)
	if in.ReceivedOn.IsZero() || received.After(dateOnly(s.clock.Now())) || received.Year() < 1900 {
		return Event{}, fmt.Errorf("%w: transfer date", ErrInvalid)
	}
	name, from := strings.TrimSpace(in.Name), strings.TrimSpace(in.From)
	if len([]rune(name)) > 200 || len([]rune(from)) > 80 {
		return Event{}, fmt.Errorf("%w: name or previous broker too long", ErrInvalid)
	}
	if err := s.checkLotPayslips(ctx, sc, in.Lots, received, nil); err != nil {
		return Event{}, err
	}
	var out Event
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := s.lockOwnedAccount(ctx, tx, sc, in.AccountID)
		if err != nil {
			return err
		}
		instID, err := upsertInstrument(ctx, tx, sc, InstrumentInfo{ISIN: isin, Name: name})
		if err != nil {
			return err
		}
		inst, err := getInstrument(ctx, tx, instID)
		if err != nil {
			return err
		}
		probe := Event{Currency: "EUR", TradeDate: received, Instrument: &inst}
		lots, sum, err := buildLots(in.Lots, s.rules(probe, nil))
		if err != nil {
			return err
		}
		desc := "Transfer from another broker"
		if from != "" {
			desc += ": " + from
		}
		id, err := insertManualTransfer(ctx, tx, sc, a, instID, received, sum, lotsCostEUR(lots), desc)
		if err != nil {
			return err
		}
		e, err := transferEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := replaceLots(ctx, tx, sc, e, lots); err != nil {
			return err
		}
		if err := syncCostBasisLinks(ctx, tx, sc, e.ID, lots); err != nil {
			return err
		}
		if err := s.transferChanged(ctx, tx, sc, a, id); err != nil {
			return err
		}
		out, err = transferEvent(ctx, tx, id)
		return err
	})
	return out, err
}

// transferChanged re-derives the account's positions and tells the UI and the tax module. Lots of
// an IBKR account travel on with its internal transfers: the receiving accounts follow.
func (s *Service) transferChanged(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, eventID uuid.UUID) error {
	if err := s.refreshPositions(ctx, tx, sc, a, "user"); err != nil {
		return err
	}
	if err := s.publish(ctx, tx, KindTransferUpdated, SubjectEvent, eventID, a.OwnerID, a.HouseholdID, a.Visibility, "user",
		map[string]string{"account_id": a.ID.String()}); err != nil {
		return err
	}
	if a.Broker != BrokerIBKR {
		return nil
	}
	_, err := s.syncInternal(ctx, tx, sc, "user")
	return err
}

func insertManualTransfer(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, inst uuid.UUID, day time.Time,
	qty, costEUR decimal.Decimal, desc string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO broker_events (owner_id, household_id, visibility, account_id, instrument_id, kind,
		trade_date, quantity, currency, amount, fx_rate, amount_eur, description, source, source_id, raw)
		VALUES ($1, $2, $3, $4, $5, 'transfer_in', $6, $7::numeric, 'EUR', $8::numeric, 1, $8::numeric, $9, 'manual', $10,
		'{"reason": "manual_transfer"}') RETURNING id`,
		sc.UserID, sc.HouseholdID, string(a.Visibility), a.ID, inst, day, qty.String(), costEUR.Round(2).String(),
		truncate(desc, 300), manualTransferPrefix+uuid.NewString()).Scan(&id)
	return id, err
}

func setManualTransfer(ctx context.Context, tx pgx.Tx, id uuid.UUID, qty, costEUR decimal.Decimal) error {
	_, err := tx.Exec(ctx, `UPDATE broker_events SET quantity = $2::numeric, amount = $3::numeric, amount_eur = $3::numeric
		WHERE id = $1`, id, qty.String(), costEUR.Round(2).String())
	return err
}
