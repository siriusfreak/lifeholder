package finance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Bank feed guard (ARCHITECTURE.md §9.24): is what the bank sync delivered complete and fresh?
//
//   - drift: the balance the bank reports against the anchor (the first reported balance after the
//     guard started, as the close of a day: settleAnchor) plus the bookings dated after the anchor's
//     day up to the reported balance's day; a difference on two syncs in a row means a
//     booking went missing (or was stored twice) and raises finance.balance_drift once per episode;
//   - stale: a linked account with an active consent that has not synced for 72 hours raises
//     finance.sync_stale once per episode;
//   - gap: no booking for longer than three times the account's median gap between booking days
//     (at least a week) raises finance.sync_gap once per episode;
//   - duplicates: the review queue's «possible duplicate» bookings on the account (a pending row and
//     its booked row, a statement file and the bank sync); a growing count raises
//     finance.duplicate_suspected, the queue itself is unchanged.
//
// The checks run in the account owner's scope (after each bank sync, in the sync's transaction,
// and in the daily upkeep); the row and its events have the account's visibility, so the alerts
// about a private account reach only its owner and those about a joint account both members.

// HealthStatus is an account's feed status, worst first: stale, drift, gap, ok.
type HealthStatus string

// Health statuses.
const (
	HealthOK    HealthStatus = "ok"
	HealthDrift HealthStatus = "drift"
	HealthStale HealthStatus = "stale"
	HealthGap   HealthStatus = "gap"
)

// Event kinds of the feed guard.
const (
	KindBalanceDrift       = "finance.balance_drift"
	KindSyncStale          = "finance.sync_stale"
	KindSyncGap            = "finance.sync_gap"
	KindDuplicateSuspected = "finance.duplicate_suspected"
	KindDebitAlert         = "finance.debit_alert"
)

// Thresholds of the checks.
const (
	staleAfter = 72 * time.Hour
	// driftStreak syncs in a row with a drift make it an alert (a booking may land between the
	// transactions and the balance call of one sync).
	driftStreak = 2
	gapFactor   = 3
	gapMinDays  = 7
	// gapMinDays of history: the median needs at least this many booking days in the last year.
	gapMinBookingDays = 10
)

// minDrift is the smallest difference that counts.
var minDrift = decimal.New(1, -2)

// AccountHealth is the feed state of one account as its viewers see it.
type AccountHealth struct {
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	Shared    bool
	Status    HealthStatus
	CheckedAt time.Time
	Currency  string
	// Reported is the bank's last balance (at ReportedAt), Computed what the stored bookings give;
	// Drift = Reported − Computed (nil before the anchor).
	Reported   *decimal.Decimal
	ReportedAt *time.Time
	Computed   *decimal.Decimal
	Drift      *decimal.Decimal
	DriftSince *time.Time
	// LastSyncedAt is the account's last successful sync; StaleSince is set while it is stale.
	LastSyncedAt *time.Time
	StaleSince   *time.Time
	GapSince     *time.Time
	GapDays      int
	Duplicates   int
	// Monitored: the account has a live bank feed (linked, consent active), so its status speaks
	// for a feed; otherwise only the duplicates count means something.
	Monitored bool
}

// healthRow is the stored state the checks carry from one run to the next.
type healthRow struct {
	exists        bool
	anchorBalance *decimal.Decimal
	anchorAt      *time.Time
	anchorMark    *time.Time
	reported      *decimal.Decimal
	reportedAt    *time.Time
	computed      *decimal.Decimal
	drift         *decimal.Decimal
	streak        int
	driftSince    *time.Time
	driftAlerted  bool
	lastSyncSeen  *time.Time
	staleSince    *time.Time
	gapSince      *time.Time
	gapDays       *int
	medianGap     *decimal.Decimal
	duplicates    int
}

func scanDecimal(s *string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	d, err := parseDecimal(*s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func decimalText(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.StringFixed(2)
}

func loadHealth(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) (healthRow, error) {
	var h healthRow
	var anchor, reported, computed, drift, median *string
	err := tx.QueryRow(ctx, `SELECT anchor_balance::text, anchor_at, anchor_mark, reported_balance::text, reported_at,
			computed_balance::text, drift::text, drift_streak, drift_since, drift_alerted, last_sync_seen, stale_since,
			gap_since, gap_days, median_gap_days::text, duplicates
		FROM finance_account_health WHERE account_id = $1 FOR UPDATE`, accountID).Scan(&anchor, &h.anchorAt, &h.anchorMark,
		&reported, &h.reportedAt, &computed, &drift, &h.streak, &h.driftSince, &h.driftAlerted, &h.lastSyncSeen,
		&h.staleSince, &h.gapSince, &h.gapDays, &median, &h.duplicates)
	if errors.Is(err, pgx.ErrNoRows) {
		return healthRow{}, nil
	}
	if err != nil {
		return h, err
	}
	h.exists = true
	for _, p := range []struct {
		src *string
		dst **decimal.Decimal
	}{{anchor, &h.anchorBalance}, {reported, &h.reported}, {computed, &h.computed}, {drift, &h.drift}, {median, &h.medianGap}} {
		if *p.dst, err = scanDecimal(p.src); err != nil {
			return h, err
		}
	}
	return h, nil
}

// healthInput is what one check knows besides the stored row.
type healthInput struct {
	acct Account
	now  time.Time
	// synced: the check runs right after a successful sync of the account (a new balance
	// observation); otherwise it re-evaluates what is stored.
	synced     bool
	duplicates int
	// bookingDays are the account's distinct booking days of the last year, ascending (gap check).
	bookingDays []time.Time
}

// healthAlert is an event the check raises.
type healthAlert struct {
	kind    string
	payload map[string]any
}

// evaluateHealth is the pure part of a check: the new state, its status and the alerts to raise.
// computed is the anchor plus the bookings since (nil without an anchor).
func evaluateHealth(h healthRow, in healthInput, computed *decimal.Decimal) (healthRow, HealthStatus, []healthAlert) {
	var alerts []healthAlert
	acct := in.acct
	linked := acct.Source == AccountEnableBanking && acct.ConnectionID != nil

	// Drift.
	h.reported, h.reportedAt, h.computed, h.drift = acct.Balance, acct.BalanceAt, computed, nil
	if linked && computed != nil && acct.Balance != nil {
		d := acct.Balance.Sub(*computed)
		h.drift = &d
	}
	drifting := h.drift != nil && h.drift.Abs().GreaterThanOrEqual(minDrift)
	switch {
	case !drifting:
		h.streak, h.driftSince, h.driftAlerted = 0, nil, false
	case in.synced:
		h.streak++
		if h.driftSince == nil {
			at := in.now
			h.driftSince = &at
		}
	}
	if drifting && h.streak >= driftStreak && !h.driftAlerted {
		h.driftAlerted = true
		alerts = append(alerts, healthAlert{KindBalanceDrift, map[string]any{"drift": h.drift.StringFixed(2),
			"currency": acct.Currency, "since": h.driftSince.UTC().Format(time.RFC3339)}})
	}
	if in.synced {
		h.lastSyncSeen = acct.LastSyncedAt
	}

	// Stale and gap need a live feed: a linked account whose consent is active and unexpired (an
	// expired or revoked link keeps its connection id but delivers nothing, which is no news).
	live := feedLive(acct, in.now)
	stale := false
	if live {
		last := acct.CreatedAt
		if acct.LastSyncedAt != nil {
			last = *acct.LastSyncedAt
		}
		if in.now.Sub(last) > staleAfter {
			stale = true
			if h.staleSince == nil || !h.staleSince.Equal(last) {
				since := last
				h.staleSince = &since
				alerts = append(alerts, healthAlert{KindSyncStale, map[string]any{"since": last.UTC().Format(time.RFC3339)}})
			}
		}
	}
	if !stale {
		h.staleSince = nil
	}

	// Gap: only for live linked accounts (a file account has the gaps of its uploads).
	gap := false
	h.medianGap = nil
	if live {
		if median, ok := medianGapDays(in.bookingDays); ok {
			m := decimal.NewFromFloat(median).Round(2)
			h.medianGap = &m
			last := in.bookingDays[len(in.bookingDays)-1]
			today := time.Date(in.now.Year(), in.now.Month(), in.now.Day(), 0, 0, 0, 0, time.UTC)
			days := daysBetween(last, today)
			limit := max(float64(gapMinDays), gapFactor*median)
			if float64(days) > limit {
				gap = true
				h.gapDays = &days
				if h.gapSince == nil || !h.gapSince.Equal(last) {
					l := last
					h.gapSince = &l
					if !stale {
						alerts = append(alerts, healthAlert{KindSyncGap, map[string]any{"since": last.Format(time.DateOnly),
							"days": days}})
					}
				}
			}
		}
	}
	if !gap {
		h.gapSince, h.gapDays = nil, nil
	}

	// Duplicates: a growing count is news.
	if in.duplicates > h.duplicates {
		alerts = append(alerts, healthAlert{KindDuplicateSuspected, map[string]any{"count": in.duplicates}})
	}
	h.duplicates = in.duplicates

	status := HealthOK
	switch {
	case stale:
		status = HealthStale
	case drifting && h.streak >= driftStreak:
		status = HealthDrift
	case gap:
		status = HealthGap
	}
	return h, status, alerts
}

// feedLive: the account has a bank feed that should deliver (linked, consent active and unexpired).
func feedLive(acct Account, now time.Time) bool {
	return acct.Source == AccountEnableBanking && acct.ConnectionID != nil && acct.ConnectionStatus == ConnActive &&
		(acct.ConsentUntil == nil || acct.ConsentUntil.After(now))
}

// medianGapDays is the median of the day gaps between consecutive booking days; ok is false with
// too little history.
func medianGapDays(days []time.Time) (float64, bool) {
	if len(days) < gapMinBookingDays {
		return 0, false
	}
	gaps := make([]int, 0, len(days)-1)
	for i := 1; i < len(days); i++ {
		gaps = append(gaps, daysBetween(days[i-1], days[i]))
	}
	slices.Sort(gaps)
	n := len(gaps)
	if n%2 == 1 {
		return float64(gaps[n/2]), true
	}
	return float64(gaps[n/2-1]+gaps[n/2]) / 2, true
}

// computedBalance is the anchor plus the bookings dated after the anchor's day up to the day of the
// reported balance (confirmed duplicates excluded): the balance the stored bookings give at the
// reported balance's date. Both balances are by date (CLBD is usually yesterday's closing), so a
// booking dated after the reported balance is not in it yet, and a booking dated on or before the
// anchor's day is already in the anchor, whenever it was stored. nil without an anchor or when the
// bank reports a balance older than the anchor.
func computedBalance(ctx context.Context, tx pgx.Tx, acct Account, h healthRow) (*decimal.Decimal, error) {
	if h.anchorBalance == nil || h.anchorAt == nil || acct.BalanceAt == nil || acct.BalanceAt.Before(*h.anchorAt) {
		return nil, nil
	}
	var sum string
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(t.amount), 0)::text FROM transactions t
		WHERE t.account_id = $1 AND t.currency = $2 AND t.booking_date > $3::date AND t.booking_date <= $4::date
			AND NOT EXISTS (SELECT 1 FROM finance_tx_pairs p WHERE p.kind = 'duplicate' AND p.a_tx_id = t.id)`,
		acct.ID, acct.Currency, *h.anchorAt, *acct.BalanceAt).Scan(&sum)
	if err != nil {
		return nil, err
	}
	d, err := parseDecimal(sum)
	if err != nil {
		return nil, err
	}
	c := h.anchorBalance.Add(d)
	return &c, nil
}

// settleAnchor makes an intraday anchor the close of the day before. computedBalance takes the
// anchor as the close of anchor_at: a booking dated on that day is in it, whenever it was stored.
// That holds for a closing balance (CLBD of yesterday), but a balance dated the day it was taken
// (an interim or current one, or one without a reference date) holds only the bookings of that day
// made so far: the ones booked later the same day would never count, and the drift would stay at
// their sum for good. So an anchor dated on or after its sync's day (anchor_mark, in the household's
// zone) becomes the close of the day before: minus the bookings dated after that day, up to the
// anchor's own date, which were stored by the anchor's sync (they are in the balance; the rest is
// not and counts as it comes). A booking dated after the anchor (a bank books Monday's debit on
// Saturday) is not in its balance: computedBalance adds it once the reported balance reaches it.
// A settled anchor is dated before its mark's day, so this runs once, also for the anchors stored
// before the rule (on the next check) and those «accept balance» sets.
func (s *Service) settleAnchor(ctx context.Context, tx pgx.Tx, acct Account, h *healthRow) error {
	if h.anchorBalance == nil || h.anchorAt == nil || h.anchorMark == nil {
		return nil
	}
	m := h.anchorMark.In(s.location())
	closing := time.Date(m.Year(), m.Month(), m.Day()-1, 0, 0, 0, 0, time.UTC)
	if !h.anchorAt.After(closing) {
		return nil
	}
	var sum string
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(t.amount), 0)::text FROM transactions t
		WHERE t.account_id = $1 AND t.currency = $2 AND t.booking_date > $3::date AND t.booking_date <= $5::date
			AND t.created_at <= $4
			AND NOT EXISTS (SELECT 1 FROM finance_tx_pairs p WHERE p.kind = 'duplicate' AND p.a_tx_id = t.id)`,
		acct.ID, acct.Currency, closing, *h.anchorMark, *h.anchorAt).Scan(&sum)
	if err != nil {
		return err
	}
	d, err := parseDecimal(sum)
	if err != nil {
		return err
	}
	b := h.anchorBalance.Sub(d)
	h.anchorBalance, h.anchorAt = &b, &closing
	return nil
}

// bookingDays are the account's distinct booking days of the last year.
func bookingDays(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, now time.Time) ([]time.Time, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT booking_date FROM transactions
		WHERE account_id = $1 AND booking_date >= $2::date ORDER BY booking_date`, accountID, now.AddDate(-1, 0, 0))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[time.Time])
}

// checkHealth runs the checks of one of the caller's own accounts in tx and publishes what they
// raise. dups are the caller's possible duplicates per account (duplicateCounts).
func (s *Service) checkHealth(ctx context.Context, tx pgx.Tx, acct Account, synced bool, dups map[uuid.UUID]int) error {
	now := s.clock.Now()
	h, err := loadHealth(ctx, tx, acct.ID)
	if err != nil {
		return err
	}
	if !h.exists {
		if _, err := tx.Exec(ctx, `INSERT INTO finance_account_health (owner_id, household_id, visibility, account_id,
				checked_at, watch_since) VALUES ($1, $2, $3, $4, $5, $5)`,
			acct.OwnerID, acct.HouseholdID, string(acct.Visibility), acct.ID, now); err != nil {
			return err
		}
	}
	// The anchor: the first balance a sync reports, at its date; anchor_mark is the database time of
	// the sync's transaction, which the bookings it stored carry too (settleAnchor).
	if synced && h.anchorBalance == nil && acct.Source == AccountEnableBanking && acct.Balance != nil && acct.BalanceAt != nil {
		var mark time.Time
		if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&mark); err != nil {
			return err
		}
		b, at := *acct.Balance, *acct.BalanceAt
		h.anchorBalance, h.anchorAt, h.anchorMark = &b, &at, &mark
	}
	if err := s.settleAnchor(ctx, tx, acct, &h); err != nil {
		return err
	}
	computed, err := computedBalance(ctx, tx, acct, h)
	if err != nil {
		return err
	}
	in := healthInput{acct: acct, now: now, synced: synced, duplicates: dups[acct.ID]}
	if acct.Source == AccountEnableBanking {
		if in.bookingDays, err = bookingDays(ctx, tx, acct.ID, now); err != nil {
			return err
		}
	}
	next, status, alerts := evaluateHealth(h, in, computed)
	if _, err := tx.Exec(ctx, `UPDATE finance_account_health SET visibility = $2, status = $3, checked_at = $4,
			anchor_balance = $5, anchor_at = $6, anchor_mark = $7, reported_balance = $8, reported_at = $9,
			computed_balance = $10, drift = $11, drift_streak = $12, drift_since = $13, drift_alerted = $14,
			last_sync_seen = $15, stale_since = $16, gap_since = $17, gap_days = $18, median_gap_days = $19, duplicates = $20,
			monitored = $21
		WHERE account_id = $1`,
		acct.ID, string(acct.Visibility), string(status), now, decimalText(next.anchorBalance), next.anchorAt, next.anchorMark,
		decimalText(next.reported), next.reportedAt, decimalText(next.computed), decimalText(next.drift), next.streak,
		next.driftSince, next.driftAlerted, next.lastSyncSeen, next.staleSince, next.gapSince, next.gapDays,
		decimalText(next.medianGap), next.duplicates, feedLive(acct, now)); err != nil {
		return err
	}
	for _, a := range alerts {
		if err := s.publish(ctx, tx, accountSubject(acct), a.kind, "system", a.payload); err != nil {
			return err
		}
	}
	return nil
}

// duplicateCounts counts the caller's possible duplicates per account, as the review queue offers
// them (the copy that would be hidden counts on its account).
func duplicateCounts(ctx context.Context, tx pgx.Tx, me uuid.UUID) (map[uuid.UUID]int, error) {
	txs, _, err := pairTxs(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	pairs, err := visiblePairs(ctx, tx)
	if err != nil {
		return nil, err
	}
	rej, err := linkRejections(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	hidden := map[uuid.UUID]bool{}
	foreign := map[uuid.UUID]bool{}
	dupOf := map[pairKey]bool{}
	for _, p := range pairs {
		if p.Kind == PairDuplicate {
			hidden[p.A] = true
			dupOf[keyOf(p.A, p.B)] = true
		}
		if p.OwnerID != me {
			foreign[p.A], foreign[p.B] = true, true
		}
	}
	accountOf := make(map[uuid.UUID]uuid.UUID, len(txs))
	for _, t := range txs {
		accountOf[t.ID] = t.AccountID
	}
	in := pairInput{Me: me, Txs: txs, refs: refIndex(txs)}
	out := map[uuid.UUID]int{}
	for _, d := range findDuplicates(in, hidden, foreign, dupOf, rej.dups) {
		out[accountOf[d.hide]]++
	}
	return out, nil
}

// CheckFeedHealth runs the checks over the caller's own accounts (the daily upkeep).
func (s *Service) CheckFeedHealth(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return s.checkOwnHealth(ctx, tx, sc)
	})
}

func (s *Service) checkOwnHealth(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	accts, err := listAccounts(ctx, tx, ListMine)
	if err != nil {
		return err
	}
	if len(accts) == 0 {
		return nil
	}
	dups, err := duplicateCounts(ctx, tx, sc.UserID)
	if err != nil {
		return err
	}
	for _, a := range accts {
		if a.OwnerID != sc.UserID || a.Kind == KindCash { // a cash wallet has no feed (§9.48)
			continue
		}
		// Locked (and read again) like a sync does, so the two never race on the row.
		cur, err := getAccount(ctx, tx, a.ID, true)
		if err != nil {
			return err
		}
		if err := s.checkHealth(ctx, tx, cur, false, dups); err != nil {
			return err
		}
	}
	return nil
}

// checkSyncedHealth runs the checks of one account right after its sync, in the sync's tx.
func (s *Service) checkSyncedHealth(ctx context.Context, tx pgx.Tx, sc scope.Scope, accountID uuid.UUID) error {
	acct, err := getAccount(ctx, tx, accountID, false)
	if err != nil {
		return err
	}
	dups, err := duplicateCounts(ctx, tx, sc.UserID)
	if err != nil {
		return err
	}
	return s.checkHealth(ctx, tx, acct, true, dups)
}

// FeedHealth lists the feed state of the accounts visible to the caller.
func (s *Service) FeedHealth(ctx context.Context, sc scope.Scope) ([]AccountHealth, error) {
	var out []AccountHealth
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT h.account_id, h.owner_id, h.visibility = 'household', h.status, h.checked_at,
				a.currency, h.reported_balance::text, h.reported_at, h.computed_balance::text,
				h.drift::text, h.drift_since, a.last_synced_at, h.stale_since,
				h.gap_since, COALESCE(h.gap_days, 0), h.duplicates, h.monitored
			FROM finance_account_health h JOIN accounts a ON a.id = h.account_id
			ORDER BY a.visibility DESC, a.name, a.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h AccountHealth
			var status string
			var reported, computed, drift *string
			if err := rows.Scan(&h.AccountID, &h.OwnerID, &h.Shared, &status, &h.CheckedAt, &h.Currency, &reported,
				&h.ReportedAt, &computed, &drift, &h.DriftSince, &h.LastSyncedAt, &h.StaleSince, &h.GapSince, &h.GapDays,
				&h.Duplicates, &h.Monitored); err != nil {
				return err
			}
			h.Status = HealthStatus(status)
			if h.Reported, err = scanDecimal(reported); err != nil {
				return err
			}
			if h.Computed, err = scanDecimal(computed); err != nil {
				return err
			}
			if h.Drift, err = scanDecimal(drift); err != nil {
				return err
			}
			if h.Status != HealthDrift {
				h.DriftSince = nil
			}
			out = append(out, h)
		}
		return rows.Err()
	})
	return out, err
}

// AcceptBalance makes the bank's current balance of one of the caller's accounts the new anchor
// (a booking is really missing at the bank's end, or the person checked the difference): the
// drift ends and the next one is a new episode.
func (s *Service) AcceptBalance(ctx context.Context, sc scope.Scope, accountID uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		acct, err := lockOwnedAccount(ctx, tx, sc, accountID)
		if err != nil {
			return err
		}
		if acct.Balance == nil || acct.BalanceAt == nil {
			return fmt.Errorf("%w: the bank reported no balance yet", ErrInvalid)
		}
		tag, err := tx.Exec(ctx, `UPDATE finance_account_health SET anchor_balance = $2, anchor_at = $3, anchor_mark = now(),
				computed_balance = $2, drift = 0, drift_streak = 0, drift_since = NULL, drift_alerted = false,
				status = CASE WHEN status = 'drift' THEN 'ok' ELSE status END
			WHERE account_id = $1`, acct.ID, acct.Balance.StringFixed(2), *acct.BalanceAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.publish(ctx, tx, accountSubject(acct), KindAccountUpdated, "user", nil)
	})
}

// setHealthVisibility carries the guard's rows along when an account is shared or unshared.
func setHealthVisibility(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, v scope.Visibility) error {
	if _, err := tx.Exec(ctx, `UPDATE finance_account_health SET visibility = $2 WHERE account_id = $1 AND visibility <> $2`,
		accountID, string(v)); err != nil {
		return err
	}
	// An alert follows its booking: one about a booking hidden from other members, also from some
	// only, stays private (setAccountVisibility updates the bookings first).
	_, err := tx.Exec(ctx, `UPDATE finance_debit_alerts d SET visibility = `+derivedTxVis+` FROM transactions t
		WHERE t.id = d.transaction_id AND d.account_id = $1 AND d.visibility <> `+derivedTxVis, accountID)
	return err
}
