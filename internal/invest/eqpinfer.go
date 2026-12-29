package invest

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Inferred transfers out of the share plan (§9.75). When the owner moves shares from the plan to an
// IBKR account, IBKR's sync books their arrival (a transfer_in) at once, while the plan's own record
// of the move (the confirmation PDF, an allocations download, a completed-transactions row) arrives
// only when the owner uploads it. Until then the shares would count twice (still in the plan, and in
// IBKR) and the IBKR side would carry IBKR's market value instead of the vests' lots.
//
// So an IBKR transfer_in of the owner that nothing is linked to infers the plan's transfer out when
// the owner's plan account
//   - holds at least that quantity of the same security on the IBKR day and every day after it, and
//   - has no transfer out of its own of the same quantity, not linked yet, that could be the same
//     transfer (that one is the plan's record; pairing it is linkPlanTransfers' job),
// and no other IBKR account of the owner has an unlinked transfer out of the same security and
// quantity within InternalTransferDays (then the shares moved between IBKR accounts). Of several
// IBKR transfers in of one security the larger quantity is tried first.
//
// The inferred transfer is booked in the plan account on the IBKR day (source id
// InferredTransferSourcePrefix + the IBKR event) and linked to the IBKR side, which then inherits the
// plan's FIFO lots like any plan transfer. It is derived, never edited: every syncInternal checks it
// again and removes it when the IBKR side is gone or no longer matches, when the plan's own record
// of the transfer has arrived (it then links in its place), when the IBKR side's sender turns out to
// be another IBKR account (an internal transfer whose sending side synced later), or when the plan
// no longer holds the shares it moved.

// InferredTransferSourcePrefix marks a transfer out of the plan inferred from the IBKR side.
const InferredTransferSourcePrefix = "transfer_out_inferred:"

// IsInferredPlanTransfer reports whether e is a transfer out of the plan inferred from IBKR.
func IsInferredPlanTransfer(sourceID string, kind EventKind) bool {
	return kind == KindTransferOut && strings.HasPrefix(sourceID, InferredTransferSourcePrefix)
}

// planAccounts are the caller's own share plan accounts.
func planAccounts(ctx context.Context, tx pgx.Tx) ([]Account, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM broker_accounts WHERE owner_id = lh_user_id() AND broker = 'equateplus'
		ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(ids))
	for _, id := range ids {
		a, err := getAccount(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// planCovers reports whether the plan's events (without skip) hold at least qty of isin at the end
// of day and on every later day.
func planCovers(evs []Event, skip uuid.UUID, isin string, day time.Time, qty decimal.Decimal) bool {
	kept := make([]Event, 0, len(evs))
	for _, e := range evs {
		if e.ID != skip {
			kept = append(kept, e)
		}
	}
	net := ledgerNet(kept)
	if net.at(isin, day).LessThan(qty) {
		return false
	}
	for _, p := range net[isin] {
		if p.day.After(day) && p.qty.LessThan(qty) {
			return false
		}
	}
	return true
}

// samePlanTransfer reports whether the plan's own record o may be the transfer that arrived at IBKR
// as qty units of inst on day in the account accountRef: the rule linkPlanTransfers pairs by (the
// nearer of execution and settlement day within planTransferLimit, the named destination), widened
// to any record executed within planDuplicateWindow so that no guess is made next to a record
// that may still be paired.
func samePlanTransfer(o planOut, inst uuid.UUID, qty decimal.Decimal, day time.Time, accountRef string) bool {
	if o.instrument != inst || !o.qty.Equal(qty) ||
		(o.destination != "" && accountRef != "" && !strings.EqualFold(o.destination, accountRef)) {
		return false
	}
	return planGap(day, o.day, o.settled) <= planTransferLimit(o.settled) || o.day.Sub(day).Abs() <= planDuplicateWindow
}

// unlinkedPlanRecord reports whether one of the plan's unlinked records outs may be that transfer.
func unlinkedPlanRecord(outs []planOut, inst uuid.UUID, qty decimal.Decimal, day time.Time, accountRef string) bool {
	for _, o := range outs {
		if samePlanTransfer(o, inst, qty, day, accountRef) {
			return true
		}
	}
	return false
}

// ibkrSenderFor reports whether another IBKR account of the caller than account has an unlinked
// transfer out of qty units of inst within InternalTransferDays of day, which linkInternalTransfers
// would pair with an IBKR transfer in of these: the shares moved between IBKR accounts.
func ibkrSenderFor(ctx context.Context, tx pgx.Tx, account, inst uuid.UUID, qty decimal.Decimal, day time.Time) (bool, error) {
	var found bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id
		WHERE e.owner_id = lh_user_id() AND a.owner_id = lh_user_id() AND a.broker = 'ibkr' AND e.account_id <> $1
		  AND e.kind = 'transfer_out' AND e.source = 'ibkr_flex' AND e.linked_event_id IS NULL
		  AND e.instrument_id = $2 AND e.quantity = $3::numeric AND abs(e.trade_date - $4::date) <= $5
		  AND NOT EXISTS (SELECT 1 FROM broker_transfer_lots l WHERE l.event_id = e.id AND l.inherited_from IS NULL))`,
		account, inst, qty.String(), day, InternalTransferDays).Scan(&found)
	return found, err
}

// dropStaleInferred removes the caller's inferred transfers out of the plan that no longer hold
// (see above) and returns how many, the IBKR sides that lost their link and the accounts whose
// events changed.
func dropStaleInferred(ctx context.Context, tx pgx.Tx, plans []Account) (int, []uuid.UUID, map[uuid.UUID]bool, error) {
	touched := map[uuid.UUID]bool{}
	var unlinked []uuid.UUID
	n := 0
	for _, a := range plans {
		evs, err := accountEvents(ctx, tx, a.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		records, err := unlinkedPlanOuts(ctx, tx, &a.ID)
		if err != nil {
			return 0, nil, nil, err
		}
		var stale []uuid.UUID
		for _, o := range evs {
			if !IsInferredPlanTransfer(o.SourceID, o.Kind) {
				continue
			}
			ok, inAccount, err := inferredStillHolds(ctx, tx, evs, records, o)
			if err != nil {
				return 0, nil, nil, err
			}
			if ok {
				continue
			}
			stale = append(stale, o.ID)
			if inAccount != uuid.Nil {
				touched[inAccount] = true
				unlinked = append(unlinked, *o.Linked)
			}
			// Later checks of this account see it gone.
			evs = removeEvent(evs, o.ID)
		}
		if len(stale) == 0 {
			continue
		}
		// The IBKR side's inherited lots go with it (inherited_from cascades) and its link is
		// cleared (linked_event_id SET NULL): it may then link to the plan's own record.
		if err := deleteEvents(ctx, tx, stale); err != nil {
			return 0, nil, nil, err
		}
		touched[a.ID] = true
		n += len(stale)
	}
	return n, unlinked, touched, nil
}

// inferredStillHolds checks one inferred transfer o against the plan's events evs and its unlinked
// records; inAccount is the IBKR side's account when it still exists.
func inferredStillHolds(ctx context.Context, tx pgx.Tx, evs []Event, records []planOut, o Event) (bool, uuid.UUID, error) {
	if o.Linked == nil || o.Instrument == nil {
		return false, uuid.Nil, nil
	}
	var inAccount uuid.UUID
	var inInst *uuid.UUID
	var kind, qty, source, ref string
	var inDay time.Time
	err := tx.QueryRow(ctx, `SELECT e.account_id, e.instrument_id, e.kind, COALESCE(e.quantity, 0)::text, e.source, e.trade_date,
		  a.account_ref
		FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id WHERE e.id = $1`, *o.Linked).
		Scan(&inAccount, &inInst, &kind, &qty, &source, &inDay, &ref)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, uuid.Nil, nil
	}
	if err != nil {
		return false, uuid.Nil, err
	}
	switch {
	case kind != string(KindTransferIn) || source != string(SourceIBKR) || inInst == nil || *inInst != o.Instrument.ID ||
		!dec(qty).Equal(o.Quantity):
		return false, inAccount, nil
	case unlinkedPlanRecord(records, o.Instrument.ID, o.Quantity, inDay, ref):
		// The plan's own record arrived: it takes the IBKR side.
		return false, inAccount, nil
	case !planCovers(evs, o.ID, o.Instrument.ISIN, o.TradeDate, o.Quantity):
		return false, inAccount, nil
	}
	// The IBKR side's sender is another IBKR account of the owner: it takes the IBKR side.
	internal, err := ibkrSenderFor(ctx, tx, inAccount, o.Instrument.ID, o.Quantity, inDay)
	if err != nil || internal {
		return false, inAccount, err
	}
	return true, inAccount, nil
}

func removeEvent(evs []Event, id uuid.UUID) []Event {
	out := evs[:0:0]
	for _, e := range evs {
		if e.ID != id {
			out = append(out, e)
		}
	}
	return out
}

type unlinkedIn struct {
	id, account, instrument uuid.UUID
	isin, accountRef        string
	day                     time.Time
	qty                     decimal.Decimal
}

// unlinkedIBKRTransfersIn lists the caller's IBKR transfers in that nothing is linked to, the larger
// quantity of a security first (a small transfer from elsewhere must not take the plan's shares
// from the transfer that moved them all), then by day.
func unlinkedIBKRTransfersIn(ctx context.Context, tx pgx.Tx) ([]unlinkedIn, error) {
	rows, err := tx.Query(ctx, `SELECT e.id, e.account_id, e.instrument_id, i.isin, a.account_ref, e.trade_date, e.quantity::text
		FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id JOIN instruments i ON i.id = e.instrument_id
		WHERE e.owner_id = lh_user_id() AND a.owner_id = lh_user_id() AND a.broker = 'ibkr'
		  AND e.kind = 'transfer_in' AND e.source = 'ibkr_flex' AND e.linked_event_id IS NULL AND e.quantity > 0
		ORDER BY i.isin, e.quantity DESC, e.trade_date, e.seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []unlinkedIn
	for rows.Next() {
		var c unlinkedIn
		var qty string
		if err := rows.Scan(&c.id, &c.account, &c.instrument, &c.isin, &c.accountRef, &c.day, &qty); err != nil {
			return nil, err
		}
		c.qty = dec(qty)
		out = append(out, c)
	}
	return out, rows.Err()
}

// inferPlanTransfers books and links a transfer out of the plan for every unlinked IBKR transfer in
// the plan explains (see above). It returns the pairs (plan side, IBKR side) and the accounts whose
// events changed.
func inferPlanTransfers(ctx context.Context, tx pgx.Tx, sc scope.Scope, plans []Account) ([][2]uuid.UUID, map[uuid.UUID]bool, error) {
	touched := map[uuid.UUID]bool{}
	ins, err := unlinkedIBKRTransfersIn(ctx, tx)
	if err != nil || len(ins) == 0 {
		return nil, touched, err
	}
	planEvents := make([][]Event, len(plans))
	records := make([][]planOut, len(plans))
	for i, a := range plans {
		if planEvents[i], err = accountEvents(ctx, tx, a.ID); err != nil {
			return nil, nil, err
		}
		if records[i], err = unlinkedPlanOuts(ctx, tx, &a.ID); err != nil {
			return nil, nil, err
		}
	}
	var pairs [][2]uuid.UUID
	for _, in := range ins {
		internal, err := ibkrSenderFor(ctx, tx, in.account, in.instrument, in.qty, in.day)
		if err != nil {
			return nil, nil, err
		}
		if internal {
			continue // moved between the owner's IBKR accounts (linkInternalTransfers' pair)
		}
		hit := -1
		for i := range plans {
			if unlinkedPlanRecord(records[i], in.instrument, in.qty, in.day, in.accountRef) {
				hit = -1 // the plan's own record waits to be paired: no guess
				break
			}
			if hit < 0 && planCovers(planEvents[i], uuid.Nil, in.isin, in.day, in.qty) {
				hit = i
			}
		}
		if hit < 0 {
			continue
		}
		a := plans[hit]
		inst := in.instrument
		e := NewEvent{ISIN: in.isin, Kind: KindTransferOut, TradeDate: in.day, Quantity: in.qty, Currency: "EUR",
			FXRate: decimal.NewFromInt(1), SourceID: InferredTransferSourcePrefix + in.id.String(),
			Description: "Transfer out to IBKR, inferred from the IBKR transfer in (EquatePlus)",
			Raw:         map[string]string{"inferred_from": in.id.String(), "settlement_date": in.day.Format(time.DateOnly)}}
		id, ok, err := insertEvent(ctx, tx, insertEventArgs{sc: sc, account: a, instrument: &inst, source: SourceEquatePlus, e: e})
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			continue // booked already (its link was lost): dropStaleInferred removes it on the next run
		}
		if _, err := tx.Exec(ctx, `UPDATE broker_events SET linked_event_id = CASE id WHEN $1 THEN $2 ELSE $1 END
			WHERE id IN ($1, $2)`, id, in.id); err != nil {
			return nil, nil, err
		}
		pairs = append(pairs, [2]uuid.UUID{id, in.id})
		touched[a.ID], touched[in.account] = true, true
		if planEvents[hit], err = accountEvents(ctx, tx, a.ID); err != nil {
			return nil, nil, err
		}
	}
	return pairs, touched, nil
}
