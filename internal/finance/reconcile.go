package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Reconciliation checkpoint and lock («Сверка», ARCHITECTURE.md §9.56). A person compares an
// account's balance on a day with the bank statement; when they agree, every booking of the account
// dated on or before that day is locked: its amount, day and account stay (a trigger refuses the
// change, SQLSTATE LH409) and a person's category, tax tag, split or pairing change is refused with
// ErrLocked (409) until the booking is unlocked with a reason. A mismatch is stored too (it locks
// nothing) and gets a to-do.

// ErrLocked is a change to a booking a reconciliation locked.
var ErrLocked = errors.New("finance: the booking is locked by a reconciliation")

// lockViolation is the SQLSTATE of finance_tx_lock_guard.
const lockViolation = "LH409"

// isLockViolation reports whether err is the lock trigger's refusal.
func isLockViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == lockViolation
}

// Event kinds of the reconciliation (registered through reconcileKindSpecs).
const (
	KindReconciled    = "finance.reconciled"
	KindTxLockChanged = "finance.transaction_lock_changed"
)

func reconcileKindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindReconciled, SubjectKind: SubjectAccount, Description: "an account was reconciled with a bank statement, or a checkpoint was unlocked (§9.56); payload: status"},
		{Kind: KindTxLockChanged, SubjectKind: SubjectTransaction, Description: "a locked booking was unlocked with a reason, or locked again (§9.56); payload: locked"},
	}
}

// ReconcileStatus is a checkpoint's state.
type ReconcileStatus string

// Checkpoint states.
const (
	ReconcileMatched  ReconcileStatus = "matched"
	ReconcileMismatch ReconcileStatus = "mismatch"
	ReconcileUnlocked ReconcileStatus = "unlocked"
)

// Bases of a computed balance.
const (
	BasisCheckpoint = "checkpoint"
	BasisOpening    = "opening"
	BasisZero       = "zero"
)

// Reconciliation is one checkpoint as the caller sees it.
type Reconciliation struct {
	ID          uuid.UUID
	AccountID   uuid.UUID
	AccountName string
	ByMe        bool
	Shared      bool
	ImportID    *uuid.UUID
	AsOf        time.Time
	Currency    string
	Statement   decimal.Decimal
	Computed    decimal.Decimal
	Basis       string
	Bookings    int
	Total       decimal.Decimal
	Status      ReconcileStatus
	Source      string
	Note        string
	// Drift is what the bookings dated on or before AsOf give now minus what they gave when it was
	// reconciled (booked late, changed or removed since); DriftCount the change in their number.
	Drift        decimal.Decimal
	DriftCount   int
	UnlockReason string
	UnlockedAt   *time.Time
	CreatedAt    time.Time
}

// Difference is statement minus computed.
func (r Reconciliation) Difference() decimal.Decimal { return r.Statement.Sub(r.Computed) }

// ReconcileInput asks for a checkpoint.
type ReconcileInput struct {
	AccountID uuid.UUID
	AsOf      time.Time
	Statement decimal.Decimal
	// ImportID: the statement file the balance came from (a CAMT.053 closing balance).
	ImportID *uuid.UUID
	Note     string
}

// ReconcileSuggestion pre-fills the form: the last statement file's closing balance (CAMT.053) or
// the bank's balance, and what the bookings give on that day.
type ReconcileSuggestion struct {
	AccountID uuid.UUID
	Currency  string
	AsOf      time.Time
	Statement *decimal.Decimal
	Source    string // camt | bank | ""
	ImportID  *uuid.UUID
	Computed  decimal.Decimal
	Basis     string
	Bookings  int
	// LockedThrough is the latest matched checkpoint's day (nil: nothing locked).
	LockedThrough *time.Time
	Last          *Reconciliation
}

// TxLock is a booking's lock state.
type TxLock struct {
	Locked           bool
	ReconciliationID *uuid.UUID
	AsOf             *time.Time
	// Unlocked is the active unlock (the booking is covered by a checkpoint but open for changes).
	Unlocked *TxUnlock
	CanEdit  bool
}

// TxUnlock is an unlock with its reason.
type TxUnlock struct {
	Reason string
	At     time.Time
	ByMe   bool
}

// ReconcileService holds the reconciliation use cases.
type ReconcileService struct {
	svc   *Service
	tasks TaskCreator
}

// NewReconcileService builds the use cases; tasks (may be nil) gets the «statement does not match»
// to-dos.
func NewReconcileService(svc *Service, tasks TaskCreator) *ReconcileService {
	return &ReconcileService{svc: svc, tasks: tasks}
}

// ensureUnlocked refuses a person's change of a locked booking.
func ensureUnlocked(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var locked bool
	err := tx.QueryRow(ctx, `SELECT finance_tx_locked(t.id, t.account_id, t.booking_date) FROM transactions t WHERE t.id = $1`,
		id).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if locked {
		return ErrLocked
	}
	return nil
}

// lockedSet returns the locked ones among ids.
func lockedSet(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT t.id FROM transactions t WHERE t.id = ANY($1)
		AND finance_tx_locked(t.id, t.account_id, t.booking_date)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// bookingsThrough sums the account's bookings dated on or before day (confirmed duplicates
// excluded, the account's currency only).
func bookingsThrough(ctx context.Context, tx pgx.Tx, acct Account, day time.Time) (decimal.Decimal, int, error) {
	return bookingsBetween(ctx, tx, acct, nil, day)
}

// bookingsBetween sums the bookings dated after from (nil: from the first) up to to inclusive.
//
// The bookings of a shared account its owner hid from the caller (hide.go) count as an undisclosed
// amount (their sum and count only): both members get the same computed balance, so the other
// member's reconciliation agrees with the bank's statement and shows no drift when bookings are
// hidden or shown, without learning which bookings make up the difference.
func bookingsBetween(ctx context.Context, tx pgx.Tx, acct Account, from *time.Time, to time.Time) (decimal.Decimal, int, error) {
	sum, n, err := visibleBookingsBetween(ctx, tx, acct, from, to)
	if err != nil {
		return sum, n, err
	}
	hidden, hn, err := undisclosedBetween(ctx, tx, acct, from, to)
	if err != nil {
		return sum, n, err
	}
	return sum.Add(hidden), n + hn, nil
}

func visibleBookingsBetween(ctx context.Context, tx pgx.Tx, acct Account, from *time.Time, to time.Time) (decimal.Decimal, int, error) {
	var sum string
	var n int
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(t.amount), 0)::text, count(*) FROM transactions t
		WHERE t.account_id = $1 AND t.currency = $2 AND ($3::date IS NULL OR t.booking_date > $3::date)
			AND t.booking_date <= $4::date
			AND NOT EXISTS (SELECT 1 FROM finance_tx_pairs p WHERE p.kind = 'duplicate' AND p.a_tx_id = t.id)`,
		acct.ID, acct.Currency, from, to).Scan(&sum, &n)
	if err != nil {
		return decimal.Decimal{}, 0, err
	}
	d, err := parseDecimal(sum)
	return d, n, err
}

// computedAt is what the stored bookings give as the balance at the end of day: the latest matched
// checkpoint on or before it plus the bookings since; else the opening balance of the account's
// earliest statement file (CAMT OPBD/PRCD) plus the bookings from its first day; else the sum of all
// bookings. Never the bank's or a file's closing balance: that is what a statement is checked
// against, so starting from it would always «match» and lock bookings nobody compared.
func computedAt(ctx context.Context, tx pgx.Tx, acct Account, day time.Time) (decimal.Decimal, string, error) {
	var prevDay time.Time
	var prevBal string
	err := tx.QueryRow(ctx, `SELECT as_of, statement_balance::text FROM finance_reconciliations
		WHERE account_id = $1 AND status = 'matched' AND as_of <= $2::date ORDER BY as_of DESC, created_at DESC LIMIT 1`,
		acct.ID, day).Scan(&prevDay, &prevBal)
	switch {
	case err == nil:
		base, err := parseDecimal(prevBal)
		if err != nil {
			return decimal.Decimal{}, "", err
		}
		d, _, err := bookingsBetween(ctx, tx, acct, &prevDay, day)
		return base.Add(d), BasisCheckpoint, err
	case !errors.Is(err, pgx.ErrNoRows):
		return decimal.Decimal{}, "", err
	}
	var from time.Time
	var opening string
	err = tx.QueryRow(ctx, `SELECT opening_from, opening_balance::text FROM finance_imports
		WHERE account_id = $1 AND opening_balance IS NOT NULL AND opening_from <= $2::date
		ORDER BY opening_from, created_at LIMIT 1`, acct.ID, day).Scan(&from, &opening)
	switch {
	case err == nil:
		base, err := parseDecimal(opening)
		if err != nil {
			return decimal.Decimal{}, "", err
		}
		before := from.AddDate(0, 0, -1)
		d, _, err := bookingsBetween(ctx, tx, acct, &before, day)
		return base.Add(d), BasisOpening, err
	case !errors.Is(err, pgx.ErrNoRows):
		return decimal.Decimal{}, "", err
	}
	d, _, err := bookingsThrough(ctx, tx, acct, day)
	return d, BasisZero, err
}

// lockAccount serialises reconciliations of one account (either member; FOR UPDATE would need the
// owner's UPDATE policy).
func lockAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('finance.reconcile:' || $1::text, 0))`, id)
	return err
}

const reconColumns = `r.id, r.account_id, a.name, r.owner_id = lh_user_id(), r.visibility = 'household', r.import_id, r.as_of,
	r.currency, r.statement_balance::text, r.computed_balance::text, r.basis, r.bookings, r.bookings_total::text, r.status,
	r.source, COALESCE(r.note, ''), COALESCE(r.unlock_reason, ''), r.unlocked_at, r.created_at`

const reconFrom = ` FROM finance_reconciliations r JOIN accounts a ON a.id = r.account_id`

func scanReconciliation(row pgx.Row) (Reconciliation, error) {
	var r Reconciliation
	var st, comp, total, status string
	err := row.Scan(&r.ID, &r.AccountID, &r.AccountName, &r.ByMe, &r.Shared, &r.ImportID, &r.AsOf, &r.Currency, &st, &comp,
		&r.Basis, &r.Bookings, &total, &status, &r.Source, &r.Note, &r.UnlockReason, &r.UnlockedAt, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.Status = ReconcileStatus(status)
	for _, p := range []struct {
		s string
		d *decimal.Decimal
	}{{st, &r.Statement}, {comp, &r.Computed}, {total, &r.Total}} {
		if *p.d, err = parseDecimal(p.s); err != nil {
			return r, err
		}
	}
	return r, nil
}

// withDrift fills Drift for a matched checkpoint: the bookings through its day now against then.
func withDrift(ctx context.Context, tx pgx.Tx, r *Reconciliation) error {
	if r.Status != ReconcileMatched {
		return nil
	}
	acct, err := getAccount(ctx, tx, r.AccountID, false)
	if err != nil {
		return err
	}
	sum, n, err := bookingsThrough(ctx, tx, acct, r.AsOf)
	if err != nil {
		return err
	}
	r.Drift, r.DriftCount = sum.Sub(r.Total), n-r.Bookings
	return nil
}

func cleanNote(s string) (string, error) {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if utf8.RuneCountInString(s) > 300 {
		return "", fmt.Errorf("%w: note too long", ErrInvalid)
	}
	return s, nil
}

func cleanReason(s string) (string, error) {
	s, err := cleanNote(s)
	if err != nil {
		return "", err
	}
	if s == "" {
		return "", fmt.Errorf("%w: a reason is required", ErrInvalid)
	}
	return s, nil
}

// Suggest pre-fills the form for an account: the last statement file's closing balance and day
// when the latest import was a CAMT.053 (only its owner sees the import), else the bank's balance.
func (r *ReconcileService) Suggest(ctx context.Context, sc scope.Scope, accountID uuid.UUID) (ReconcileSuggestion, error) {
	var out ReconcileSuggestion
	err := r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		acct, err := getAccount(ctx, tx, accountID, false)
		if err != nil {
			return err
		}
		out.AccountID, out.Currency = acct.ID, acct.Currency
		out.AsOf = dayOf(r.svc.clock.Now())
		if acct.Balance != nil && acct.BalanceAt != nil {
			b := *acct.Balance
			out.Statement, out.AsOf, out.Source = &b, dayOf(*acct.BalanceAt), "bank"
			var imp uuid.UUID
			var format string
			err := tx.QueryRow(ctx, `SELECT id, format FROM finance_imports WHERE account_id = $1
				ORDER BY created_at DESC, id DESC LIMIT 1`, acct.ID).Scan(&imp, &format)
			switch {
			case err == nil && format == "camt053" && acct.Source == AccountFile:
				out.Source, out.ImportID = "camt", &imp
			case err != nil && !errors.Is(err, pgx.ErrNoRows):
				return err
			}
		}
		if out.Computed, out.Basis, err = computedAt(ctx, tx, acct, out.AsOf); err != nil {
			return err
		}
		if _, out.Bookings, err = bookingsThrough(ctx, tx, acct, out.AsOf); err != nil {
			return err
		}
		var through time.Time
		err = tx.QueryRow(ctx, `SELECT max(as_of) FROM finance_reconciliations WHERE account_id = $1 AND status = 'matched'
			HAVING max(as_of) IS NOT NULL`, acct.ID).Scan(&through)
		switch {
		case err == nil:
			out.LockedThrough = &through
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		last, err := scanReconciliation(tx.QueryRow(ctx, `SELECT `+reconColumns+reconFrom+`
			WHERE r.account_id = $1 ORDER BY r.created_at DESC, r.id DESC LIMIT 1`, acct.ID))
		switch {
		case err == nil:
			if err := withDrift(ctx, tx, &last); err != nil {
				return err
			}
			out.Last = &last
		case !errors.Is(err, ErrNotFound):
			return err
		}
		return nil
	})
	return out, err
}

// Reconcile stores a checkpoint. When the statement and the computed balance agree to the cent, the
// account's bookings through AsOf are locked (and unlocked ones among them locked again); a mismatch
// gets a to-do «Сверка не сходится» for the caller.
func (r *ReconcileService) Reconcile(ctx context.Context, sc scope.Scope, in ReconcileInput) (Reconciliation, error) {
	if in.AccountID == uuid.Nil || in.AsOf.IsZero() {
		return Reconciliation{}, fmt.Errorf("%w: account and day", ErrInvalid)
	}
	in.AsOf = dayOf(in.AsOf)
	if in.AsOf.After(dayOf(r.svc.clock.Now()).AddDate(0, 0, 1)) {
		return Reconciliation{}, fmt.Errorf("%w: the day is in the future", ErrInvalid)
	}
	if !in.Statement.Equal(in.Statement.Round(2)) {
		return Reconciliation{}, fmt.Errorf("%w: the balance has more than two decimals", ErrInvalid)
	}
	note, err := cleanNote(in.Note)
	if err != nil {
		return Reconciliation{}, err
	}
	var out Reconciliation
	var acct Account
	var closeKeys []string
	err = r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if acct, err = getAccount(ctx, tx, in.AccountID, false); err != nil {
			return err
		}
		if err := lockAccount(ctx, tx, acct.ID); err != nil {
			return err
		}
		source := "manual"
		if in.ImportID != nil {
			var format string
			err := tx.QueryRow(ctx, `SELECT format FROM finance_imports WHERE id = $1 AND account_id = $2`, *in.ImportID,
				acct.ID).Scan(&format)
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("%w: unknown import", ErrInvalid)
			}
			if err != nil {
				return err
			}
			if format == "camt053" {
				source = "camt"
			}
		}
		computed, basis, err := computedAt(ctx, tx, acct, in.AsOf)
		if err != nil {
			return err
		}
		total, n, err := bookingsThrough(ctx, tx, acct, in.AsOf)
		if err != nil {
			return err
		}
		status := ReconcileMismatch
		if computed.Round(2).Equal(in.Statement.Round(2)) {
			status = ReconcileMatched
		}
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO finance_reconciliations (owner_id, household_id, visibility, account_id,
			import_id, as_of, currency, statement_balance, computed_balance, basis, bookings, bookings_total, status, source, note)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9::numeric, $10, $11, $12::numeric, $13, $14, $15) RETURNING id`,
			sc.UserID, sc.HouseholdID, string(acct.Visibility), acct.ID, in.ImportID, in.AsOf, acct.Currency,
			in.Statement.StringFixed(2), computed.StringFixed(2), basis, n, total.StringFixed(2), string(status), source,
			nullable(note)).Scan(&id); err != nil {
			return err
		}
		if status == ReconcileMatched {
			// Unlocked bookings the new checkpoint covers are locked again.
			if _, err := tx.Exec(ctx, `UPDATE finance_tx_unlocks u SET relocked_at = now(), relocked_by = lh_user_id(), relock_run_id = $3
				FROM transactions t WHERE t.id = u.tx_id AND t.account_id = $1 AND t.booking_date <= $2::date
					AND u.relocked_at IS NULL`, acct.ID, in.AsOf, historyRun(ctx)); err != nil {
				return err
			}
			// The caller's to-dos of earlier mismatches of this account are done.
			rows, err := tx.Query(ctx, `SELECT id FROM finance_reconciliations WHERE account_id = $1 AND status = 'mismatch'
				AND owner_id = lh_user_id() AND as_of <= $2::date`, acct.ID, in.AsOf)
			if err != nil {
				return err
			}
			for rows.Next() {
				var mid uuid.UUID
				if err := rows.Scan(&mid); err != nil {
					rows.Close()
					return err
				}
				closeKeys = append(closeKeys, reconcileTaskKey(mid))
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		if out, err = scanReconciliation(tx.QueryRow(ctx, `SELECT `+reconColumns+reconFrom+` WHERE r.id = $1`, id)); err != nil {
			return err
		}
		return r.svc.publish(ctx, tx, subject{kind: SubjectAccount, id: acct.ID, owner: sc.UserID, hh: sc.HouseholdID,
			vis: acct.Visibility}, KindReconciled, "user", map[string]any{"status": string(status)})
	})
	if err != nil {
		return Reconciliation{}, err
	}
	r.followUp(ctx, sc, out, acct, closeKeys)
	return out, nil
}

// followUp creates the mismatch to-do or closes earlier ones; a failure there never fails the
// checkpoint (logged).
func (r *ReconcileService) followUp(ctx context.Context, sc scope.Scope, rec Reconciliation, acct Account, closeKeys []string) {
	if r.tasks == nil {
		return
	}
	for _, k := range closeKeys {
		if _, err := r.tasks.CloseTask(ctx, sc, k); err != nil {
			r.svc.logger.WarnContext(ctx, "finance: closing a reconciliation to-do failed", "error", err)
		}
	}
	if rec.Status != ReconcileMismatch {
		return
	}
	var locale string
	if err := r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale)
	}); err != nil {
		r.svc.logger.WarnContext(ctx, "finance: reading the locale failed", "error", err)
	}
	title, notes := reconcileTaskText(locale, acct.Name, rec)
	// The to-do names the account and amounts: private, as the account may be.
	if _, _, err := r.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, SourceKind: SubjectAccount,
		SourceID: acct.ID, DedupeKey: reconcileTaskKey(rec.ID), Visibility: scope.Private}); err != nil {
		r.svc.logger.WarnContext(ctx, "finance: creating the reconciliation to-do failed", "error", err)
	}
}

func reconcileTaskKey(id uuid.UUID) string { return "finance.reconcile:" + id.String() }

func reconcileTaskText(locale, account string, rec Reconciliation) (string, string) {
	diff := rec.Difference().StringFixed(2)
	day := rec.AsOf.Format("02.01.2006")
	if locale != "ru" {
		return fmt.Sprintf("Reconciliation of %s does not match (%s %s)", account, diff, rec.Currency),
			fmt.Sprintf("Statement balance on %s: %s %s; the stored bookings give %s %s. Look for a missing or doubled booking, then reconcile again.",
				day, rec.Statement.StringFixed(2), rec.Currency, rec.Computed.StringFixed(2), rec.Currency)
	}
	return fmt.Sprintf("Сверка %s не сходится (%s %s)", account, diff, rec.Currency),
		fmt.Sprintf("Остаток по выписке на %s: %s %s; по сохранённым операциям %s %s. Найдите пропущенную или задвоенную операцию и сверьте снова.",
			day, rec.Statement.StringFixed(2), rec.Currency, rec.Computed.StringFixed(2), rec.Currency)
}

// List returns the checkpoints the caller sees, newest first (one account when accountID is set).
func (r *ReconcileService) List(ctx context.Context, sc scope.Scope, accountID *uuid.UUID, limit int) ([]Reconciliation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Reconciliation
	err := r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+reconColumns+reconFrom+`
			WHERE ($1::uuid IS NULL OR r.account_id = $1) ORDER BY r.as_of DESC, r.created_at DESC LIMIT $2`, accountID, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			rec, err := scanReconciliation(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, rec)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if err := withDrift(ctx, tx, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Unlock takes a matched checkpoint back (its bookings are no longer locked by it), with a reason.
// Either member unlocks a shared account's checkpoint.
func (r *ReconcileService) Unlock(ctx context.Context, sc scope.Scope, id uuid.UUID, reason string) (Reconciliation, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return Reconciliation{}, err
	}
	var out Reconciliation
	err = r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := scanReconciliation(tx.QueryRow(ctx, `SELECT `+reconColumns+reconFrom+` WHERE r.id = $1`, id))
		if err != nil {
			return err
		}
		if !cur.ByMe && !cur.Shared {
			return ErrNotFound
		}
		if cur.Status != ReconcileMatched {
			return fmt.Errorf("%w: only a matched checkpoint can be unlocked", ErrInvalid)
		}
		tag, err := tx.Exec(ctx, `UPDATE finance_reconciliations SET status = 'unlocked', unlock_reason = $2, unlocked_at = now(),
			unlocked_by = lh_user_id(), unlock_run_id = $3 WHERE id = $1 AND status = 'matched'`, id, reason, historyRun(ctx))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrForbidden
		}
		if out, err = scanReconciliation(tx.QueryRow(ctx, `SELECT `+reconColumns+reconFrom+` WHERE r.id = $1`, id)); err != nil {
			return err
		}
		vis := scope.Private
		if out.Shared {
			vis = scope.Household
		}
		return r.svc.publish(ctx, tx, subject{kind: SubjectAccount, id: out.AccountID, owner: sc.UserID, hh: sc.HouseholdID,
			vis: vis}, KindReconciled, "user", map[string]any{"status": string(ReconcileUnlocked)})
	})
	return out, err
}

// txLock reads a booking's lock state in tx.
func txLock(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (TxLock, Transaction, error) {
	t, err := getTransaction(ctx, tx, id)
	if err != nil {
		return TxLock{}, t, err
	}
	var out TxLock
	out.CanEdit = t.OwnerID == sc.UserID || t.Visibility == scope.Household
	var rid uuid.UUID
	var asOf time.Time
	err = tx.QueryRow(ctx, `SELECT id, as_of FROM finance_reconciliations WHERE account_id = $1 AND status = 'matched'
		AND as_of >= $2::date ORDER BY as_of, created_at LIMIT 1`, t.AccountID, t.BookingDate).Scan(&rid, &asOf)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return out, t, nil
	case err != nil:
		return out, t, err
	}
	out.ReconciliationID, out.AsOf = &rid, &asOf
	var u TxUnlock
	err = tx.QueryRow(ctx, `SELECT reason, created_at, owner_id = lh_user_id() FROM finance_tx_unlocks
		WHERE tx_id = $1 AND relocked_at IS NULL ORDER BY created_at DESC LIMIT 1`, id).Scan(&u.Reason, &u.At, &u.ByMe)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		out.Locked = true
	case err != nil:
		return out, t, err
	default:
		out.Unlocked = &u
	}
	return out, t, nil
}

// TransactionLock returns a booking's lock state.
func (r *ReconcileService) TransactionLock(ctx context.Context, sc scope.Scope, id uuid.UUID) (TxLock, error) {
	var out TxLock
	err := r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, _, err = txLock(ctx, tx, sc, id)
		return err
	})
	return out, err
}

// UnlockTransaction opens one locked booking for changes, with a reason; it stays open until it is
// locked again (by hand or by the next matched checkpoint that covers it).
func (r *ReconcileService) UnlockTransaction(ctx context.Context, sc scope.Scope, id uuid.UUID, reason string) (TxLock, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return TxLock{}, err
	}
	var out TxLock
	err = r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, t, err := txLock(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if !cur.CanEdit {
			return ErrForbidden
		}
		if !cur.Locked {
			return fmt.Errorf("%w: the booking is not locked", ErrInvalid)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO finance_tx_unlocks (owner_id, household_id, visibility, tx_id, reconciliation_id, reason, run_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, sc.UserID, sc.HouseholdID, string(t.Visibility), id, *cur.ReconciliationID,
			reason, historyRun(ctx)); err != nil {
			return err
		}
		if out, _, err = txLock(ctx, tx, sc, id); err != nil {
			return err
		}
		return r.svc.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID,
			vis: t.Visibility}, KindTxLockChanged, "user", map[string]any{"locked": false})
	})
	return out, err
}

// RelockTransaction locks an unlocked booking again.
func (r *ReconcileService) RelockTransaction(ctx context.Context, sc scope.Scope, id uuid.UUID) (TxLock, error) {
	var out TxLock
	err := r.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, t, err := txLock(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if !cur.CanEdit {
			return ErrForbidden
		}
		if cur.Unlocked == nil {
			return fmt.Errorf("%w: the booking is not unlocked", ErrInvalid)
		}
		if _, err := tx.Exec(ctx, `UPDATE finance_tx_unlocks SET relocked_at = now(), relocked_by = lh_user_id(), relock_run_id = $2
			WHERE tx_id = $1 AND relocked_at IS NULL`, id, historyRun(ctx)); err != nil {
			return err
		}
		if out, _, err = txLock(ctx, tx, sc, id); err != nil {
			return err
		}
		return r.svc.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID,
			vis: t.Visibility}, KindTxLockChanged, "user", map[string]any{"locked": true})
	})
	return out, err
}

// cashUnlocked refuses a change of a locked cash entry in the cash port's terms.
func cashUnlocked(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	err := ensureUnlocked(ctx, tx, id)
	if errors.Is(err, ErrLocked) {
		return fmt.Errorf("%w: a reconciliation locks this entry (unlock it in Money first)", port.ErrCashInvalid)
	}
	return err
}
