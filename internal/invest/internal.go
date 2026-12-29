package invest

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Internal transfers between the owner's IBKR accounts. IBKR reports a position moved from one
// account to another (linked accounts of one login, or two logins of the same person) as units that
// leave one account and arrive in the other; reconciliation books them as a transfer_out there and
// a transfer_in here. Such a pair is not a sale and not a new acquisition: the receiving account
// takes over the sending account's FIFO lots (original acquisition dates, cost, Vorabpauschalen
// already taxed) instead of asking the owner for a purchase price.
//
// Pairs are matched per owner: both events from an IBKR sync, in two different IBKR accounts, same
// security, equal quantity, at most InternalTransferDays apart, neither linked yet and the receiving
// side without lots the owner entered. The receiving side's lots are derived rows
// (broker_transfer_lots.inherited_from), recomputed from the sending account whenever it changes —
// after every IBKR sync and every edit of acquisition lots — so a correction of the sender's
// lots reaches the receiver. They are never edited by hand (ErrInternalTransfer).

// InternalTransferDays is how far apart the two sides of an internal transfer may be booked.
const InternalTransferDays = 5

// ErrInternalTransfer is returned for an attempt to edit the lots of an internal transfer: they
// follow the sending account.
var ErrInternalTransfer = errors.New("invest: an internal transfer takes its lots from the sending account")

type transferCandidate struct {
	id, account, instrument uuid.UUID
	kind                    EventKind
	day                     time.Time
	qty                     decimal.Decimal
}

// linkInternalTransfers pairs the caller's unlinked IBKR transfers and returns the pairs linked.
func linkInternalTransfers(ctx context.Context, tx pgx.Tx) ([][2]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT e.id, e.account_id, e.instrument_id, e.kind, e.trade_date, e.quantity::text
		FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id
		WHERE e.owner_id = lh_user_id() AND a.owner_id = lh_user_id() AND a.broker = 'ibkr'
		  AND e.kind IN ('transfer_in', 'transfer_out') AND e.source = 'ibkr_flex' AND e.linked_event_id IS NULL
		  AND e.instrument_id IS NOT NULL AND e.quantity > 0
		  AND NOT EXISTS (SELECT 1 FROM broker_transfer_lots l WHERE l.event_id = e.id AND l.inherited_from IS NULL)
		ORDER BY e.trade_date, e.seq`)
	if err != nil {
		return nil, err
	}
	var ins, outs []transferCandidate
	for rows.Next() {
		var c transferCandidate
		var kind, qty string
		if err := rows.Scan(&c.id, &c.account, &c.instrument, &kind, &c.day, &qty); err != nil {
			rows.Close()
			return nil, err
		}
		c.kind, c.qty = EventKind(kind), dec(qty)
		if c.kind == KindTransferIn {
			ins = append(ins, c)
		} else {
			outs = append(outs, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	used := make([]bool, len(ins))
	var pairs [][2]uuid.UUID
	for _, o := range outs {
		best, bestGap := -1, 0
		for i, in := range ins {
			if used[i] || in.account == o.account || in.instrument != o.instrument || !in.qty.Equal(o.qty) {
				continue
			}
			gap := int(in.day.Sub(o.day).Hours() / 24)
			if gap < 0 {
				gap = -gap
			}
			if gap > InternalTransferDays {
				continue
			}
			if best < 0 || gap < bestGap {
				best, bestGap = i, gap
			}
		}
		if best < 0 {
			continue
		}
		used[best] = true
		pairs = append(pairs, [2]uuid.UUID{o.id, ins[best].id})
	}
	for _, p := range pairs {
		if _, err := tx.Exec(ctx, `UPDATE broker_events SET linked_event_id = CASE id WHEN $1 THEN $2 ELSE $1 END
			WHERE id IN ($1, $2)`, p[0], p[1]); err != nil {
			return nil, err
		}
	}
	return pairs, nil
}

type internalPair struct {
	out, outAccount uuid.UUID
	in, inAccount   uuid.UUID
}

// internalPairs lists the caller's linked transfers, receiving side in FIFO order (a chain A → B
// → C then resolves front to back).
func internalPairs(ctx context.Context, tx pgx.Tx) ([]internalPair, error) {
	rows, err := tx.Query(ctx, `SELECT o.id, o.account_id, i.id, i.account_id
		FROM broker_events i JOIN broker_events o ON o.id = i.linked_event_id
		WHERE i.owner_id = lh_user_id() AND o.owner_id = lh_user_id()
		  AND i.kind = 'transfer_in' AND o.kind = 'transfer_out'
		ORDER BY greatest(i.trade_date, o.trade_date), i.trade_date, i.seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []internalPair
	for rows.Next() {
		var p internalPair
		if err := rows.Scan(&p.out, &p.outAccount, &p.in, &p.inAccount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func sameLots(a, b []TransferLot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if !x.AcquiredOn.Equal(y.AcquiredOn) || !x.Quantity.Equal(y.Quantity) || x.CostKnown != y.CostKnown ||
			!x.CostEUR.Equal(y.CostEUR) || x.OriginKind != y.OriginKind || x.OriginSource != y.OriginSource ||
			!x.VPPerUnit.Equal(y.VPPerUnit) || x.Note != y.Note || (x.InheritedFrom == nil) != (y.InheritedFrom == nil) ||
			(x.InheritedFrom != nil && *x.InheritedFrom != *y.InheritedFrom) ||
			(x.OriginEvent == nil) != (y.OriginEvent == nil) || (x.OriginEvent != nil && *x.OriginEvent != *y.OriginEvent) {
			return false
		}
	}
	return true
}

// syncInternal links new internal transfers of the caller and brings every receiving side's lots
// in line with its sending account, then re-derives the receiving accounts. Runs in the owner's
// scope; it locks all their IBKR accounts first. It returns how many transfers it linked or updated.
func (s *Service) syncInternal(ctx context.Context, tx pgx.Tx, sc scope.Scope, origin string) (int, error) {
	if err := lockIBKRAccounts(ctx, tx); err != nil {
		return 0, err
	}
	touched := map[uuid.UUID]bool{}
	var updatedEvents []uuid.UUID
	plans, err := planAccounts(ctx, tx)
	if err != nil {
		return 0, err
	}
	// Transfers out of a share plan inferred from the IBKR side that no longer hold go first: their
	// IBKR side may then pair with its sender at IBKR or the plan's own record (eqpinfer.go).
	dropped, unlinked, t, err := dropStaleInferred(ctx, tx, plans)
	if err != nil {
		return 0, err
	}
	maps.Copy(touched, t)
	updatedEvents = append(updatedEvents, unlinked...)
	pairs, err := linkInternalTransfers(ctx, tx)
	if err != nil {
		return 0, err
	}
	// Transfers out of a share plan to an IBKR account (eqptransfer.go).
	plan, err := linkPlanTransfers(ctx, tx)
	if err != nil {
		return 0, err
	}
	// IBKR transfers in from the plan whose record the plan has not delivered yet (eqpinfer.go).
	inferred, t, err := inferPlanTransfers(ctx, tx, sc, plans)
	if err != nil {
		return 0, err
	}
	maps.Copy(touched, t)
	plan = append(plan, inferred...)
	pairs = append(pairs, plan...)
	changed := len(pairs) + dropped
	for _, p := range plan {
		// The receiving side keeps lots the owner entered; its ledger still changes (internal now).
		e, err := getEvent(ctx, tx, p[1])
		if err != nil {
			return changed, err
		}
		touched[e.AccountID] = true
	}
	for _, p := range pairs {
		updatedEvents = append(updatedEvents, p[1])
	}
	// Each pass reads the sending ledgers as stored; a receiving account whose lots changed is read
	// again in the next pass, so chains settle (bounded: no lot can travel further than the pairs).
	for range 4 {
		ps, err := internalPairs(ctx, tx)
		if err != nil {
			return changed, err
		}
		ledgers := map[uuid.UUID]*Ledger{}
		updated := 0
		for _, p := range ps {
			l, ok := ledgers[p.outAccount]
			if !ok {
				a, err := getAccount(ctx, tx, p.outAccount, false)
				if err != nil {
					return changed, err
				}
				if l, err = s.replay(ctx, tx, a); err != nil {
					return changed, err
				}
				ledgers[p.outAccount] = l
			}
			want := l.inheritedLots(p.out)
			e, err := getEvent(ctx, tx, p.in)
			if err != nil {
				return changed, err
			}
			if e.HasUserLots() {
				continue // never overwrite the owner's input (linking skips such transfers)
			}
			if sameLots(e.Lots, want) {
				continue
			}
			if err := replaceLots(ctx, tx, sc, e, want); err != nil {
				return changed, err
			}
			touched[p.inAccount] = true
			delete(ledgers, p.inAccount)
			updatedEvents = append(updatedEvents, p.in)
			updated++
		}
		changed += updated
		if updated == 0 {
			break
		}
	}
	for id := range touched {
		a, err := getAccount(ctx, tx, id, false)
		if err != nil {
			return changed, err
		}
		if err := s.refreshPositions(ctx, tx, sc, a, origin); err != nil {
			return changed, err
		}
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range updatedEvents {
		if seen[id] {
			continue
		}
		seen[id] = true
		e, err := getEvent(ctx, tx, id)
		if err != nil {
			return changed, err
		}
		if err := s.publish(ctx, tx, KindTransferUpdated, SubjectEvent, e.ID, e.OwnerID, sc.HouseholdID, e.Visibility, origin,
			map[string]string{"account_id": e.AccountID.String()}); err != nil {
			return changed, err
		}
	}
	return changed, nil
}
