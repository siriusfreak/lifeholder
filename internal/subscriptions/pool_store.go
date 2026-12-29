package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL of the pools («в складчину») over a scoped transaction; RLS decides what is visible.

// poolLinkKind is the evidence_links kind of a pool payment that settles a credit (pool payment →
// transaction, role settles): receivables reads it as a credit taken, and this module reads the
// receivables' settles links the same way.
const poolLinkKind = "subscription_pool"

const poolMemberColumns = `id, subscription_id, owner_id, visibility, name, match_words, ibans, share_kind, share_value::text,
	share_history, joined_on, left_on, position, behind_for, behind_seq`

// poolShareJSON is one entry of share_history.
type poolShareJSON struct {
	Until string  `json:"until"`
	Kind  string  `json:"kind"`
	Value *string `json:"value"`
}

func encodeShareHistory(h []poolShareTerm) (string, error) {
	out := make([]poolShareJSON, len(h))
	for i, x := range h {
		out[i] = poolShareJSON{Until: x.Until.Format(time.DateOnly), Kind: x.Kind}
		if x.Value != nil {
			v := x.Value.StringFixed(2)
			out[i].Value = &v
		}
	}
	b, err := json.Marshal(out)
	return string(b), err
}

func decodeShareHistory(raw []byte) ([]poolShareTerm, error) {
	var in []poolShareJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := make([]poolShareTerm, 0, len(in))
	for _, x := range in {
		until, err := time.Parse(time.DateOnly, x.Until)
		if err != nil {
			return nil, err
		}
		v, err := optAmount(x.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, poolShareTerm{Until: until, Kind: x.Kind, Value: v})
	}
	return out, nil
}

func scanPoolMember(r pgx.CollectableRow) (PoolMember, error) {
	var m PoolMember
	var vis string
	var value *string
	var hist []byte
	if err := r.Scan(&m.ID, &m.SubscriptionID, &m.OwnerID, &vis, &m.Name, &m.MatchWords, &m.IBANs, &m.ShareKind, &value,
		&hist, &m.JoinedOn, &m.LeftOn, &m.Position, &m.BehindFor, &m.BehindSeq); err != nil {
		return m, err
	}
	m.Visibility = scope.Visibility(vis)
	var err error
	if m.ShareValue, err = optAmount(value); err != nil {
		return m, err
	}
	m.JoinedOn = day(m.JoinedOn)
	m.ShareHistory, err = decodeShareHistory(hist)
	return m, err
}

// lockPools serialises the pool writes of a household (both members' runs, a person's assignment):
// each sees the other's committed rows before deciding a credit.
func lockPools(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('subscriptions.pool:' || $1::text, 0))`, sc.HouseholdID)
	return err
}

// poolHiddenTotals reads what the other member's private bank payments add per participant
// (subscription_pool_private_totals; the caller's own private payments are rows they see).
func poolHiddenTotals(ctx context.Context, tx pgx.Tx, subIDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	rows, err := tx.Query(ctx, `SELECT member_id, amount::text FROM subscription_pool_private_totals
		WHERE owner_id <> lh_user_id() AND ($1::uuid[] IS NULL OR subscription_id = ANY($1))`, subIDs)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]decimal.Decimal{}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var a string
		if err := rows.Scan(&id, &a); err != nil {
			return nil, err
		}
		x, err := decimal.NewFromString(a)
		if err != nil {
			return nil, err
		}
		out[id] = out[id].Add(x)
	}
	return out, rows.Err()
}

// syncPoolPrivateTotals rewrites the caller's private totals: per participant of a shared
// subscription, the sum of the caller's private bank payments (rejected ones left out).
func syncPoolPrivateTotals(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	if _, err := tx.Exec(ctx, `DELETE FROM subscription_pool_private_totals t WHERE t.owner_id = lh_user_id()
		AND NOT EXISTS (SELECT 1 FROM subscription_pool_payments p JOIN subscriptions s ON s.id = p.subscription_id
			WHERE p.member_id = t.member_id AND p.owner_id = lh_user_id() AND p.visibility = 'private' AND p.kind = 'bank'
			AND NOT p.rejected AND s.visibility = 'household')`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO subscription_pool_private_totals (owner_id, household_id, subscription_id, member_id, amount)
		SELECT $1, $2, p.subscription_id, p.member_id, sum(p.amount)
		FROM subscription_pool_payments p JOIN subscriptions s ON s.id = p.subscription_id
		WHERE p.owner_id = lh_user_id() AND p.visibility = 'private' AND p.kind = 'bank' AND NOT p.rejected
			AND p.member_id IS NOT NULL AND s.visibility = 'household'
		GROUP BY p.subscription_id, p.member_id
		ON CONFLICT (owner_id, member_id) DO UPDATE SET amount = EXCLUDED.amount
			WHERE subscription_pool_private_totals.amount IS DISTINCT FROM EXCLUDED.amount`, sc.UserID, sc.HouseholdID)
	return err
}

// poolMembers lists the visible participants of the subscriptions (nil: of every visible one).
func poolMembers(ctx context.Context, tx pgx.Tx, subIDs []uuid.UUID) ([]PoolMember, error) {
	rows, err := tx.Query(ctx, `SELECT `+poolMemberColumns+` FROM subscription_pool_members
		WHERE $1::uuid[] IS NULL OR subscription_id = ANY($1) ORDER BY subscription_id, position, created_at, id`, subIDs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanPoolMember)
}

const poolPaymentColumns = `id, subscription_id, owner_id, visibility, member_id, kind, direction, transaction_id, paid_on,
	amount::text, currency, note, manual, rejected`

func scanPoolPayment(r pgx.CollectableRow) (PoolPayment, error) {
	var p PoolPayment
	var vis, amount string
	if err := r.Scan(&p.ID, &p.SubscriptionID, &p.OwnerID, &vis, &p.MemberID, &p.Kind, &p.Direction, &p.TransactionID,
		&p.PaidOn, &amount, &p.Currency, &p.Note, &p.Manual, &p.Rejected); err != nil {
		return p, err
	}
	p.Visibility = scope.Visibility(vis)
	p.PaidOn = day(p.PaidOn)
	var err error
	p.Amount, err = decimal.NewFromString(amount)
	return p, err
}

// poolPayments lists the visible payments (rejected credits too) of the subscriptions (nil: all).
func poolPayments(ctx context.Context, tx pgx.Tx, subIDs []uuid.UUID) ([]PoolPayment, error) {
	rows, err := tx.Query(ctx, `SELECT `+poolPaymentColumns+` FROM subscription_pool_payments
		WHERE $1::uuid[] IS NULL OR subscription_id = ANY($1) ORDER BY paid_on, created_at, id`, subIDs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanPoolPayment)
}

// settledElsewhere lists the credits a visible receivable settles (evidence_links receivable →
// transaction, role settles): never a pool payment.
func settledElsewhere(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT to_id FROM evidence_links WHERE from_kind = 'receivable'
		AND to_kind = 'transaction' AND role = 'settles'`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	out := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// errPoolCreditTaken: another row (the other member's, possibly one the caller does not see) pays
// a participant of the pool with this credit already.
var errPoolCreditTaken = errors.New("subscriptions: the credit pays this pool already")

// insertPoolPayment stores p for the caller with its settles link (a bank payment that is not
// rejected); an existing row of the caller for the same credit and subscription is replaced.
func insertPoolPayment(ctx context.Context, tx pgx.Tx, sc scope.Scope, p PoolPayment) (uuid.UUID, error) {
	if p.TransactionID != nil {
		if err := deletePoolCredit(ctx, tx, p.SubscriptionID, *p.TransactionID); err != nil {
			return uuid.Nil, err
		}
	}
	if p.Direction == "" {
		p.Direction = DirIn
	}
	if p.Currency == "" {
		p.Currency = "EUR"
	}
	var id uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO subscription_pool_payments (owner_id, household_id, visibility, subscription_id,
			member_id, kind, direction, transaction_id, paid_on, amount, currency, note, manual, rejected)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::numeric, $11, $12, $13, $14) ON CONFLICT DO NOTHING RETURNING id`,
		sc.UserID, sc.HouseholdID, string(p.Visibility), p.SubscriptionID, p.MemberID, p.Kind, p.Direction, p.TransactionID,
		p.PaidOn.Format(time.DateOnly), p.Amount.StringFixed(2), p.Currency, p.Note, p.Manual, p.Rejected).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, errPoolCreditTaken
		}
		return uuid.Nil, err
	}
	if p.TransactionID != nil && !p.Rejected {
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
				to_id, role, confidence, manual) VALUES ($1, $2, $3, $4, $5, 'transaction', $6, 'settles', 1, $7)
			ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO NOTHING`,
			sc.UserID, sc.HouseholdID, string(p.Visibility), poolLinkKind, id, *p.TransactionID, p.Manual); err != nil {
			return uuid.Nil, err
		}
	}
	return id, nil
}

// deletePoolCredit removes the caller's row (and link) for credit txID in subscription subID.
func deletePoolCredit(ctx context.Context, tx pgx.Tx, subID, txID uuid.UUID) error {
	rows, err := tx.Query(ctx, `DELETE FROM subscription_pool_payments WHERE owner_id = lh_user_id() AND subscription_id = $1
		AND transaction_id = $2 RETURNING id`, subID, txID)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	return deletePoolLinks(ctx, tx, ids)
}

// deletePoolLinks removes the settles links of pool payments, before the payments themselves go.
// The caller's own links go by the owner policy, the other member's household link of a household
// payment by evidence_links_delete_subscription_pool, which needs the payment row still there: so a
// shared payment the other member deletes or reassigns takes the recorder's link with it.
func deletePoolLinks(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE from_kind = $1 AND from_id = ANY($2)`, poolLinkKind, ids)
	return err
}

// followPoolVisibility gives the caller's pool rows of subscription id their visibility
// (setPoolVisibility) and brings the caller's private totals up to date. When the participants'
// visibility changed (the subscription shared or made private), every member's pool run is queued:
// the other member's private totals and payments settle at once, not on their next daily run.
func (s *Service) followPoolVisibility(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, sharedTx func(uuid.UUID) bool) error {
	changed, err := setPoolVisibility(ctx, tx, sc.UserID, id, sharedTx)
	if err != nil {
		return err
	}
	if err := syncPoolPrivateTotals(ctx, tx, sc); err != nil {
		return err
	}
	if !changed || s.jobs == nil {
		return nil
	}
	return queuePoolHousehold(ctx, s.jobs, tx, s.clock.Now())
}

// setPoolVisibility gives the caller's (me) pool rows of subscription id the visibility they should
// have: participants and cash the subscription's, bank payments household only when the
// subscription and the booking both are (sharedTx; nil: the booking's sharing is not known here, so
// a bank payment of a shared subscription keeps its visibility until the run decides); the links
// follow their payment. It reports whether the participants' visibility changed.
func setPoolVisibility(ctx context.Context, tx pgx.Tx, me, id uuid.UUID, sharedTx func(uuid.UUID) bool) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE subscription_pool_members m SET visibility = s.visibility FROM subscriptions s
		WHERE s.id = m.subscription_id AND m.subscription_id = $1 AND m.owner_id = lh_user_id() AND m.visibility <> s.visibility`,
		id)
	if err != nil {
		return false, err
	}
	changed := tag.RowsAffected() > 0
	var vis string
	if err := tx.QueryRow(ctx, `SELECT visibility FROM subscriptions WHERE id = $1`, id).Scan(&vis); err != nil {
		return changed, err
	}
	ps, err := poolPayments(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return changed, err
	}
	for _, p := range ps {
		if p.OwnerID != me {
			continue
		}
		want := scope.Visibility(vis)
		if p.Kind == PayBank && want == scope.Household {
			switch {
			case sharedTx == nil:
				want = p.Visibility
			case !sharedTx(*p.TransactionID):
				want = scope.Private
			}
		}
		if p.Visibility == want {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE subscription_pool_payments SET visibility = $2 WHERE id = $1`, p.ID, string(want)); err != nil {
			return changed, err
		}
		if _, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = $2 WHERE from_kind = $3 AND from_id = $1
			AND owner_id = lh_user_id()`, p.ID, string(want), poolLinkKind); err != nil {
			return changed, err
		}
	}
	return changed, nil
}
