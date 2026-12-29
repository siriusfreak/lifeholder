package finance

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// evidence_links is the one place cross-entity links live (ARCHITECTURE.md §9.15). Every pair of
// bookings in finance_tx_pairs is mirrored there as transaction → transaction (a → b), and the bank
// ↔ broker links live only there (transaction → broker_event: invest's table, no FK across modules).
// The pairing run owns the mirror: it rewrites the caller's rows of these roles to match the pairs
// and links the caller owns, in the same transaction, so a pair and its link never disagree (the
// next run repairs rows a cascade or another member's change left behind). A link has its pair's
// visibility: household only when both ends are shared, so a link with a private end is private and
// only its owner sees it.

// Link roles of evidence_links between bookings and to broker events.
const (
	// RoleSettles: one booking pays off or funds the other's account (a card settlement, a PayPal
	// or Klarna funding, the bank side of a purchase paid through a wallet).
	RoleSettles = "settles"
	// RoleTransferPair: the two sides of money moving between own accounts (incl. a broker account).
	RoleTransferPair = "transfer_pair"
	// RoleDuplicateOf: the booking is the other one imported twice.
	RoleDuplicateOf = "duplicate_of"
)

// Subject kinds of the link ends.
const (
	linkKindTransaction = "transaction"
	linkKindBrokerEvent = "broker_event"
)

// pairRole is the evidence_links role of a pair of kind k.
func pairRole(k PairKind) string {
	switch k {
	case PairTransfer:
		return RoleTransferPair
	case PairDuplicate:
		return RoleDuplicateOf
	}
	return RoleSettles
}

// linkWant is one evidence_links row the caller should own.
type linkWant struct {
	From       uuid.UUID
	ToKind     string
	To         uuid.UUID
	Role       string
	Shared     bool
	Confidence float64
	Manual     bool
}

type linkKey struct {
	from   uuid.UUID
	toKind string
	to     uuid.UUID
	role   string
}

func (w linkWant) key() linkKey { return linkKey{w.From, w.ToKind, w.To, w.Role} }

// syncPairLinks makes the caller's evidence_links rows of the pair roles match the pairs the caller
// owns (kept) plus broker; with brokerKnown false the caller's broker rows are left alone (invest is
// not wired, so the run cannot tell which still hold). It returns how many rows it wrote or removed.
func syncPairLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, kept []pairRow, broker []linkWant, brokerKnown bool) (int, error) {
	want := map[linkKey]linkWant{}
	for _, p := range kept {
		if p.OwnerID != sc.UserID {
			continue
		}
		conf := p.Confidence
		if p.Manual {
			conf = 1
		}
		w := linkWant{From: p.A, ToKind: linkKindTransaction, To: p.B, Role: pairRole(p.Kind), Shared: p.Shared,
			Confidence: conf, Manual: p.Manual}
		want[w.key()] = w
	}
	if brokerKnown {
		for _, w := range broker {
			want[w.key()] = w
		}
	}
	rows, err := tx.Query(ctx, `SELECT id, from_id, to_kind, to_id, role, visibility = 'household',
			COALESCE(confidence, 0)::float8, manual
		FROM evidence_links
		WHERE owner_id = lh_user_id() AND from_kind = 'transaction' AND role = ANY($1)
		  AND (to_kind = 'transaction' OR ($2 AND to_kind = 'broker_event'))`,
		[]string{RoleSettles, RoleTransferPair, RoleDuplicateOf}, brokerKnown)
	if err != nil {
		return 0, err
	}
	type have struct {
		id uuid.UUID
		w  linkWant
	}
	existing, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (have, error) {
		var h have
		err := r.Scan(&h.id, &h.w.From, &h.w.ToKind, &h.w.To, &h.w.Role, &h.w.Shared, &h.w.Confidence, &h.w.Manual)
		return h, err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	seen := map[linkKey]bool{}
	for _, h := range existing {
		w, ok := want[h.w.key()]
		if !ok || seen[h.w.key()] {
			if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE id = $1`, h.id); err != nil {
				return n, err
			}
			n++
			continue
		}
		seen[h.w.key()] = true
		if w.Shared != h.w.Shared || w.Manual != h.w.Manual || round3(w.Confidence) != round3(h.w.Confidence) {
			if _, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = $2, confidence = $3, manual = $4 WHERE id = $1`,
				h.id, string(visOf(w.Shared)), round3(w.Confidence), w.Manual); err != nil {
				return n, err
			}
			n++
		}
	}
	for k, w := range want {
		if seen[k] {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
				to_id, role, confidence, manual) VALUES ($1, $2, $3, 'transaction', $4, $5, $6, $7, $8, $9)
			ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO UPDATE
			SET visibility = EXCLUDED.visibility, confidence = EXCLUDED.confidence, manual = EXCLUDED.manual`,
			sc.UserID, sc.HouseholdID, string(visOf(w.Shared)), w.From, w.ToKind, w.To, w.Role, round3(w.Confidence),
			w.Manual); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// rejections are the «not a pair» decisions the caller sees (finance_link_rejections): their own,
// and the other member's on two shared ends one of which that member owns. Both bind the caller's
// run; others names the pairs another member rejected (the caller may not confirm them).
type rejections struct {
	pairs  map[pairKey]bool
	dups   map[pairKey]bool
	broker map[[2]uuid.UUID]bool // booking, broker event
	others map[rejKey]bool
	// household are the rejections every member sees (the caller's shared ones and the other
	// member's): only these may undo a pair the other member owns.
	household map[rejKey]bool
	own       []rejRow
}

// rejKey is one rejection: its kind and its two ends (pair and duplicate: unordered).
type rejKey struct {
	kind string
	a, b uuid.UUID
}

// rejRow is one of the caller's rejections, for keeping its visibility right.
type rejRow struct {
	id     uuid.UUID
	key    rejKey
	shared bool
}

// Rejection kinds.
const (
	rejectPair      = "pair"
	rejectDuplicate = "duplicate"
	rejectBroker    = "broker"
)

// rejOf is the key of a rejection of kind between a and b.
func rejOf(kind string, a, b uuid.UUID) rejKey {
	if kind != rejectBroker {
		k := keyOf(a, b)
		a, b = k.lo, k.hi
	}
	return rejKey{kind, a, b}
}

func (r rejections) has(k rejKey) bool {
	switch k.kind {
	case rejectPair:
		return r.pairs[keyOf(k.a, k.b)]
	case rejectDuplicate:
		return r.dups[keyOf(k.a, k.b)]
	}
	return r.broker[[2]uuid.UUID{k.a, k.b}]
}

func linkRejections(ctx context.Context, tx pgx.Tx, me uuid.UUID) (rejections, error) {
	out := rejections{pairs: map[pairKey]bool{}, dups: map[pairKey]bool{}, broker: map[[2]uuid.UUID]bool{},
		others: map[rejKey]bool{}, household: map[rejKey]bool{}}
	// RLS: the caller's own rows and the household-visible ones of the other member.
	rows, err := tx.Query(ctx, `SELECT id, owner_id, kind, a_id, b_id, visibility = 'household' FROM finance_link_rejections`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, owner, a, b uuid.UUID
		var kind string
		var shared bool
		if err := rows.Scan(&id, &owner, &kind, &a, &b, &shared); err != nil {
			return out, err
		}
		k := rejOf(kind, a, b)
		switch kind {
		case rejectPair:
			out.pairs[keyOf(a, b)] = true
		case rejectDuplicate:
			out.dups[keyOf(a, b)] = true
		case rejectBroker:
			out.broker[[2]uuid.UUID{a, b}] = true
		default:
			continue
		}
		if owner == me {
			out.own = append(out.own, rejRow{id: id, key: k, shared: shared})
		} else {
			out.others[k] = true
		}
		if shared {
			out.household[k] = true
		}
	}
	return out, rows.Err()
}

// rejectionShared is the visibility a rejection gets: household (binding the other member's run)
// only when both ends are shared and the person who decided owns one of them; a decision about two
// bookings of the other member stays the decider's own.
func rejectionShared(me uuid.UUID, aShared, bShared bool, aOwner, bOwner uuid.UUID) bool {
	return aShared && bShared && (aOwner == me || bOwner == me)
}

// syncRejectionVisibility keeps the caller's rejections' visibility in line with their ends (an
// account shared or unshared since). broker is nil when invest is not wired (broker rows then stay).
func syncRejectionVisibility(ctx context.Context, tx pgx.Tx, me uuid.UUID, rej rejections, txs map[uuid.UUID]pairTx,
	broker *brokerMoves) error {
	for _, r := range rej.own {
		ta, okA := txs[r.key.a]
		want := false
		switch r.key.kind {
		case rejectBroker:
			if broker == nil {
				continue
			}
			m, okM := broker.byID[r.key.b]
			want = okA && okM && rejectionShared(me, ta.Shared, m.Shared, ta.OwnerID, m.OwnerID)
		default:
			tb, okB := txs[r.key.b]
			want = okA && okB && rejectionShared(me, ta.Shared, tb.Shared, ta.OwnerID, tb.OwnerID)
		}
		if want == r.shared {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE finance_link_rejections SET visibility = $2 WHERE id = $1`, r.id,
			string(visOf(want))); err != nil {
			return err
		}
	}
	return nil
}
