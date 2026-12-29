package finance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Cash wallets («Наличные», ARCHITECTURE.md §9.48). A wallet is an account of kind and source
// cash; every cash movement is a transaction on it, so every reader of bookings (budgets, the
// review, the tax purchase register, the receipt matcher, the agent) sees cash like any booking.
// What a booking is follows from its source_tx_id:
//
//	cash:<client id>  a spending entry of the quick form (positive: money received in cash)
//	atm:<bank tx id>  an ATM withdrawal feeding the wallet, paired (manual transfer) with the debit
//	adj:<count id>    the difference a count («сверить наличные») booked
//	open:<uuid>       what was in the wallet when it was created (a transfer, never spending)

// Cash wallet kind, account source and transaction source.
const (
	KindCash    AccountKind   = "cash"
	AccountCash AccountSource = "cash"
	TxCash      TxSource      = "cash"
)

// KindCashUpdated is published on a wallet whenever its entries or counts change (UI refresh).
const KindCashUpdated = "finance.cash_updated"

// Prefixes of a cash booking's source_tx_id.
const (
	cashSpendPrefix   = "cash:"
	cashATMPrefix     = "atm:"
	cashAdjustPrefix  = "adj:"
	cashOpeningPrefix = "open:"
)

// cashCategory is the category of a count's difference: cash spent without an entry (or found).
const cashCategory = "cash"

// Bounds of the quick form.
var (
	maxCashAmount = decimal.NewFromInt(100000)
	clientIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
)

const maxCashWallets = 10

func cashKindOf(sourceTxID string) string {
	switch {
	case strings.HasPrefix(sourceTxID, cashATMPrefix):
		return port.CashKindWithdrawal
	case strings.HasPrefix(sourceTxID, cashAdjustPrefix):
		return port.CashKindAdjustment
	case strings.HasPrefix(sourceTxID, cashOpeningPrefix):
		return port.CashKindOpening
	}
	return port.CashKindSpend
}

// cashErr maps the finance errors to the port's (the cash module imports the port only).
func cashErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound):
		return fmt.Errorf("%w: %w", port.ErrCashNotFound, err)
	case errors.Is(err, ErrForbidden):
		return fmt.Errorf("%w: %w", port.ErrCashForbidden, err)
	case errors.Is(err, ErrInvalid):
		return fmt.Errorf("%w: %w", port.ErrCashInvalid, err)
	}
	return err
}

func cashInvalid(what string) error { return fmt.Errorf("%w: %s", port.ErrCashInvalid, what) }

// CashBook implements port.CashBook over the finance service and the receipt matcher.
type CashBook struct {
	svc  *Service
	rcpt *ReceiptService
}

var _ port.CashBook = CashBook{}

// NewCashBook builds the cash book (rcpt may be nil: no mail receipts then).
func NewCashBook(svc *Service, rcpt *ReceiptService) CashBook { return CashBook{svc: svc, rcpt: rcpt} }

// cashWallet is a wallet row as the cash code reads it.
type cashWallet struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Household  uuid.UUID
	Visibility scope.Visibility
	Name       string
	Currency   string
}

func loadCashWallet(ctx context.Context, tx pgx.Tx, id uuid.UUID) (cashWallet, error) {
	var w cashWallet
	var vis string
	err := tx.QueryRow(ctx, `SELECT id, owner_id, household_id, visibility, name, currency FROM accounts
		WHERE id = $1 AND kind = 'cash'`, id).Scan(&w.ID, &w.OwnerID, &w.Household, &vis, &w.Name, &w.Currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, port.ErrCashNotFound
	}
	w.Visibility = scope.Visibility(vis)
	return w, err
}

// cashHash is the dedupe hash of a cash booking: the wallet and its source id.
func cashHash(wallet uuid.UUID, sourceID string) string {
	sum := sha256.Sum256([]byte(wallet.String() + "|cash|" + sourceID))
	return hex.EncodeToString(sum[:])
}

// cashTx is a booking to store on a wallet.
type cashTx struct {
	sourceID string
	date     time.Time
	amount   decimal.Decimal
	category string
	note     string
	// transfer: an opening balance or a withdrawal's credit (counted nowhere).
	transfer bool
	// paired: the credit of a withdrawal (category set by the pairing, pre_pair kept).
	paired bool
}

// insertCashTx stores one booking of the caller on w; ok is false when it exists already (same
// source id), id is then the stored one.
func insertCashTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, w cashWallet, c cashTx, at time.Time) (uuid.UUID, bool, error) {
	hash := cashHash(w.ID, c.sourceID)
	source := string(SourceUser)
	var prePair any
	switch {
	case c.paired:
		source = string(SourcePair)
		prePair = `{"category": "cash", "source": "user", "confidence": 1, "tax_tag": null, "tax_manual": false,
			"review": false, "suggested": null, "transfer": false}`
	}
	var tag any
	if t := DefaultTaxTag(c.category); t != "" && !c.transfer {
		tag = string(t)
	}
	note := truncate(clean(c.note), 200)
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO transactions (owner_id, household_id, visibility, account_id, booking_date,
			amount, currency, counterparty, purpose, source, source_tx_id, dedupe_hash, display_name, display_name_source,
			category_key, category_source, category_confidence, tax_tag, is_transfer, categorized_at, pre_pair)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7, $8, $8, 'cash', $9, $10, $8, CASE WHEN $8 <> '' THEN 'counterparty' END,
			$11, $12, 1, $13, $14, $15, $16::jsonb)
		ON CONFLICT (account_id, dedupe_hash) DO NOTHING RETURNING id`,
		sc.UserID, sc.HouseholdID, string(w.Visibility), w.ID, c.date, c.amount.StringFixed(2), w.Currency, note,
		c.sourceID, hash, c.category, source, tag, c.transfer, at, prePair).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM transactions WHERE account_id = $1 AND dedupe_hash = $2`, w.ID, hash).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			// Someone else's booking with that id (not visible): a client id is never reused.
			return uuid.Nil, false, cashInvalid("client_id")
		}
		return id, false, err
	}
	return id, err == nil, err
}

// refreshCashBalances writes the caller's own wallets' balances (every booking on them) to the
// account rows, so net worth and the forecast see the cash like any balance.
func refreshCashBalances(ctx context.Context, tx pgx.Tx, day time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE accounts a SET balance = s.total, balance_at = $1
		FROM (SELECT a2.id, COALESCE((SELECT sum(t.amount) FROM transactions t WHERE t.account_id = a2.id), 0) AS total
			FROM accounts a2 WHERE a2.owner_id = lh_user_id() AND a2.kind = 'cash') s
		WHERE a.id = s.id AND (a.balance IS DISTINCT FROM s.total OR a.balance_at IS DISTINCT FROM $1)`, day)
	return err
}

func dayOf(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// afterCashChange refreshes the balance (the caller's own wallet) or queues the wallet owner's
// run (a household wallet of the other member: only its owner may write the account row), and
// tells the UI.
func (s *Service) afterCashChange(ctx context.Context, tx pgx.Tx, sc scope.Scope, w cashWallet) error {
	now := s.clock.Now()
	if w.OwnerID == sc.UserID {
		if err := refreshCashBalances(ctx, tx, dayOf(now)); err != nil {
			return err
		}
	} else if err := s.queueWalletOwner(ctx, tx, sc, w, now); err != nil {
		return err
	}
	return s.publish(ctx, tx, cashSubject(sc, w), KindCashUpdated, "user", nil)
}

// queueWalletOwner queues the pairing run of the owner of the other member's household wallet the
// caller changed: only the owner writes its account row (the balance net worth and the forecast
// read). Nothing for the caller's own wallet.
func (s *Service) queueWalletOwner(ctx context.Context, tx pgx.Tx, sc scope.Scope, w cashWallet, now time.Time) error {
	if w.OwnerID == sc.UserID {
		return nil
	}
	return queuePair(ctx, s.jobs, tx, scope.Scope{UserID: w.OwnerID, HouseholdID: w.Household}, pairOpts(now))
}

// cashSubject is a wallet as an event subject published by the caller (the events row is the
// publisher's; a member other than the owner only sees, and writes to, a household wallet).
func cashSubject(sc scope.Scope, w cashWallet) subject {
	return subject{kind: SubjectAccount, id: w.ID, owner: sc.UserID, hh: w.Household, vis: w.Visibility}
}

// ---- wallets ----

// CashWallets implements port.CashBook.
func (b CashBook) CashWallets(ctx context.Context, sc scope.Scope) ([]port.CashWallet, error) {
	var out []port.CashWallet
	err := b.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = b.svc.cashWallets(ctx, tx, sc)
		return err
	})
	return out, err
}

func (s *Service) cashWallets(ctx context.Context, tx pgx.Tx, sc scope.Scope) ([]port.CashWallet, error) {
	now := s.clock.Now()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	rows, err := tx.Query(ctx, `SELECT a.id, a.owner_id, a.visibility = 'household', a.name, a.currency,
			COALESCE((SELECT sum(t.amount) FROM transactions t WHERE t.account_id = a.id), 0)::text,
			COALESCE((SELECT sum(t.amount) FROM transactions t WHERE t.account_id = a.id AND t.amount > 0
				AND t.booking_date >= $1 AND t.source_tx_id LIKE 'atm:%'), 0)::text,
			COALESCE((SELECT -sum(t.amount) FROM transactions t WHERE t.account_id = a.id AND t.amount < 0
				AND t.booking_date >= $1), 0)::text,
			(SELECT count(*) FROM transactions t WHERE t.account_id = a.id),
			EXISTS (SELECT 1 FROM transactions t WHERE t.account_id = a.id AND t.owner_id <> a.owner_id)
				OR EXISTS (SELECT 1 FROM finance_cash_counts c WHERE c.account_id = a.id AND c.owner_id <> a.owner_id)
		FROM accounts a WHERE a.kind = 'cash' ORDER BY a.visibility, a.name, a.id`, month)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.CashWallet, error) {
		var w port.CashWallet
		var bal, in, spent string
		if err := r.Scan(&w.ID, &w.OwnerID, &w.Shared, &w.Name, &w.Currency, &bal, &in, &spent, &w.Entries,
			&w.OtherEntries); err != nil {
			return w, err
		}
		var err error
		if w.Balance, err = parseDecimal(bal); err != nil {
			return w, err
		}
		if w.MonthIn, err = parseDecimal(in); err != nil {
			return w, err
		}
		w.MonthOut, err = parseDecimal(spent)
		return w, err
	})
	if err != nil {
		return nil, err
	}
	feed, since, err := cashPrefs(ctx, tx)
	if err != nil {
		return nil, err
	}
	counts, err := lastCashCounts(ctx, tx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if feed != nil && *feed == out[i].ID {
			out[i].Feeds, out[i].FeedSince = true, since
		}
		if c, ok := counts[out[i].ID]; ok {
			out[i].LastCount = &c
		}
	}
	return out, nil
}

// cashPrefs is the caller's feed wallet and day (nil: none).
func cashPrefs(ctx context.Context, tx pgx.Tx) (*uuid.UUID, *time.Time, error) {
	var wallet *uuid.UUID
	var since time.Time
	err := tx.QueryRow(ctx, `SELECT feed_wallet_id, feed_since FROM finance_cash_prefs WHERE owner_id = lh_user_id()`).
		Scan(&wallet, &since)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil || wallet == nil {
		return nil, nil, err
	}
	return wallet, &since, nil
}

func setCashPrefs(ctx context.Context, tx pgx.Tx, sc scope.Scope, wallet *uuid.UUID, since time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO finance_cash_prefs (owner_id, household_id, feed_wallet_id, feed_since)
		VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id) DO UPDATE SET feed_wallet_id = EXCLUDED.feed_wallet_id,
		feed_since = EXCLUDED.feed_since`, sc.UserID, sc.HouseholdID, wallet, since)
	return err
}

func scanCashCount(r pgx.Row, accountID *uuid.UUID) (port.CashCount, error) {
	var c port.CashCount
	var counted, expected string
	dest := []any{&c.ID, &c.OwnerID, &c.CountedOn, &counted, &expected, &c.Adjustment}
	if accountID != nil {
		dest = append(dest, accountID)
	}
	if err := r.Scan(dest...); err != nil {
		return c, err
	}
	var err error
	if c.Counted, err = parseDecimal(counted); err != nil {
		return c, err
	}
	if c.Expected, err = parseDecimal(expected); err != nil {
		return c, err
	}
	c.Difference = c.Counted.Sub(c.Expected)
	return c, nil
}

func lastCashCounts(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]port.CashCount, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (account_id) id, owner_id, counted_on, counted::text, expected::text,
			adjustment_tx_id, account_id
		FROM finance_cash_counts ORDER BY account_id, created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]port.CashCount{}
	for rows.Next() {
		var acct uuid.UUID
		c, err := scanCashCount(rows, &acct)
		if err != nil {
			return nil, err
		}
		out[acct] = c
	}
	return out, rows.Err()
}

func (b CashBook) wallet(ctx context.Context, sc scope.Scope, id uuid.UUID) (port.CashWallet, error) {
	ws, err := b.CashWallets(ctx, sc)
	if err != nil {
		return port.CashWallet{}, err
	}
	for _, w := range ws {
		if w.ID == id {
			return w, nil
		}
	}
	return port.CashWallet{}, port.ErrCashNotFound
}

// CreateCashWallet implements port.CashBook.
func (b CashBook) CreateCashWallet(ctx context.Context, sc scope.Scope, in port.CashWalletInput) (port.CashWallet, error) {
	name := clean(in.Name)
	if name == "" || len([]rune(name)) > 120 {
		return port.CashWallet{}, cashInvalid("name")
	}
	if in.Opening.IsNegative() || in.Opening.GreaterThan(maxCashAmount) {
		return port.CashWallet{}, cashInvalid("opening")
	}
	s := b.svc
	now := s.clock.Now()
	vis := scope.Private
	if in.Shared {
		vis = scope.Household
	}
	var id uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM accounts WHERE owner_id = lh_user_id() AND kind = 'cash'`).
			Scan(&n); err != nil {
			return err
		}
		if n >= maxCashWallets {
			return cashInvalid("too many wallets")
		}
		var err error
		if id, err = insertAccount(ctx, tx, sc, newAccount{source: AccountCash, visibility: vis, name: name,
			currency: "EUR", kind: KindCash}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE accounts SET kind_manual = true WHERE id = $1`, id); err != nil {
			return err
		}
		w := cashWallet{ID: id, OwnerID: sc.UserID, Household: sc.HouseholdID, Visibility: vis, Name: name, Currency: "EUR"}
		if in.Opening.IsPositive() {
			if _, _, err := insertCashTx(ctx, tx, sc, w, cashTx{sourceID: cashOpeningPrefix + uuid.NewString(),
				date: dayOf(now), amount: in.Opening, category: catInternal, transfer: true}, now); err != nil {
				return err
			}
		}
		if in.Feed {
			since := dayOf(now)
			if in.FeedSince != nil {
				if since, err = checkFeedSince(*in.FeedSince, now); err != nil {
					return err
				}
			}
			if err := setCashPrefs(ctx, tx, sc, &id, since); err != nil {
				return err
			}
			if err := s.cashFeed(ctx, tx, sc, true); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, subject{kind: SubjectAccount, id: id, owner: sc.UserID, hh: sc.HouseholdID, vis: vis},
			KindAccountCreated, "user", nil); err != nil {
			return err
		}
		return s.afterCashChange(ctx, tx, sc, w)
	})
	if err != nil {
		return port.CashWallet{}, cashErr(err)
	}
	return b.wallet(ctx, sc, id)
}

func checkFeedSince(d, now time.Time) (time.Time, error) {
	d = dayOf(d)
	if d.After(dayOf(now)) || d.Before(dayOf(now).AddDate(-2, 0, 0)) {
		return d, cashInvalid("feed_since")
	}
	return d, nil
}

// UpdateCashWallet implements port.CashBook.
func (b CashBook) UpdateCashWallet(ctx context.Context, sc scope.Scope, id uuid.UUID, p port.CashWalletPatch) (port.CashWallet, error) {
	s := b.svc
	if p.Name != nil || p.Shared != nil {
		var vis *scope.Visibility
		if p.Shared != nil {
			v := scope.Private
			if *p.Shared {
				v = scope.Household
			}
			vis = &v
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := loadCashWallet(ctx, tx, id)
			return err
		}); err != nil {
			return port.CashWallet{}, cashErr(err)
		}
		if _, err := s.UpdateAccount(ctx, sc, id, AccountPatch{Name: p.Name, Visibility: vis}); err != nil {
			return port.CashWallet{}, cashErr(err)
		}
	}
	if p.Feed != nil || p.FeedSince != nil {
		now := s.clock.Now()
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			if _, err := loadCashWallet(ctx, tx, id); err != nil {
				return err
			}
			cur, since, err := cashPrefs(ctx, tx)
			if err != nil {
				return err
			}
			day := dayOf(now)
			if since != nil {
				day = *since
			}
			if p.FeedSince != nil {
				if day, err = checkFeedSince(*p.FeedSince, now); err != nil {
					return err
				}
			}
			wallet := cur
			switch {
			case p.Feed != nil && *p.Feed:
				wallet = &id
			case p.Feed != nil && cur != nil && *cur == id:
				wallet = nil
			}
			if err := setCashPrefs(ctx, tx, sc, wallet, day); err != nil {
				return err
			}
			return s.cashFeed(ctx, tx, sc, true)
		})
		if err != nil {
			return port.CashWallet{}, cashErr(err)
		}
	}
	return b.wallet(ctx, sc, id)
}

// DeleteCashWallet implements port.CashBook (the owner, while the other member has no entries in
// it). The bank debits it was fed by become withdrawals again in the next pairing run.
func (b CashBook) DeleteCashWallet(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	s := b.svc
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := loadCashWallet(ctx, tx, id)
		return err
	}); err != nil {
		return cashErr(err)
	}
	if err := s.DeleteAccount(ctx, sc, id); err != nil {
		return cashErr(err)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return queuePair(ctx, s.jobs, tx, sc, pairOpts(s.clock.Now()))
	})
}

// cashGuard refuses to unshare or delete a household wallet another member booked or counted in:
// their entries would become invisible to them (or vanish).
func cashGuard(ctx context.Context, tx pgx.Tx, a Account) error {
	if a.Kind != KindCash || a.Visibility != scope.Household {
		return nil
	}
	var other bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transactions WHERE account_id = $1 AND owner_id <> $2)
		OR EXISTS (SELECT 1 FROM finance_cash_counts WHERE account_id = $1 AND owner_id <> $2)`, a.ID, a.OwnerID).
		Scan(&other); err != nil {
		return err
	}
	if other {
		return port.ErrCashSpouseEntries
	}
	return nil
}

// ---- entries ----

const cashEntryColumns = `t.id, t.account_id, a.name, t.owner_id, t.visibility = 'household', COALESCE(t.source_tx_id, ''),
	t.booking_date, t.amount::text, t.currency, COALESCE(t.category_key, ''), COALESCE(t.tax_tag, ''), t.counterparty,
	t.created_at, bp.bank_id, COALESCE(bp.bank_account, ''),
	ARRAY(SELECT l.from_id FROM evidence_links l WHERE l.to_kind = 'transaction' AND l.to_id = t.id
		AND l.from_kind = 'document' AND l.role IN ('payment', 'refund')
		UNION SELECT r.document_id FROM finance_cash_receipts r WHERE r.tx_id = t.id),
	EXISTS (SELECT 1 FROM finance_cash_receipts r WHERE r.tx_id = t.id AND r.applied_at IS NULL)`

const cashEntryFrom = ` FROM transactions t JOIN accounts a ON a.id = t.account_id
	LEFT JOIN LATERAL (SELECT o.id AS bank_id, oa.name AS bank_account FROM finance_tx_pairs p
		JOIN transactions o ON o.id = p.a_tx_id JOIN accounts oa ON oa.id = o.account_id
		WHERE p.b_tx_id = t.id ORDER BY p.created_at LIMIT 1) bp ON true`

func scanCashEntry(r pgx.Row) (port.CashEntry, error) {
	var e port.CashEntry
	var src, amount string
	err := r.Scan(&e.ID, &e.WalletID, &e.WalletName, &e.OwnerID, &e.Shared, &src, &e.Date, &amount, &e.Currency,
		&e.CategoryKey, &e.TaxTag, &e.Note, &e.CreatedAt, &e.BankTxID, &e.BankAccount, &e.ReceiptDocs, &e.ReceiptPending)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, port.ErrCashNotFound
	}
	if err != nil {
		return e, err
	}
	e.Kind = cashKindOf(src)
	if e.Amount, err = parseDecimal(amount); err != nil {
		return e, err
	}
	if e.Kind == port.CashKindWithdrawal && e.BankTxID == nil {
		e.Note = "" // the bank side is not visible to the caller (the other member's private account)
	}
	e.Cash35a = e.TaxTag == string(TagHaushaltsnah35a) || e.TaxTag == string(TagHandwerker35a)
	if e.ReceiptDocs == nil {
		e.ReceiptDocs = []uuid.UUID{}
	}
	return e, nil
}

func loadCashEntry(ctx context.Context, tx pgx.Tx, id uuid.UUID) (port.CashEntry, error) {
	return scanCashEntry(tx.QueryRow(ctx, `SELECT `+cashEntryColumns+cashEntryFrom+` WHERE t.id = $1 AND a.kind = 'cash'`, id))
}

// CashEntries implements port.CashBook: newest first.
func (b CashBook) CashEntries(ctx context.Context, sc scope.Scope, f port.CashEntryFilter) ([]port.CashEntry, error) {
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var wallet, from, to any
	if f.WalletID != uuid.Nil {
		wallet = f.WalletID
	}
	if !f.From.IsZero() {
		from = f.From
	}
	if !f.To.IsZero() {
		to = f.To
	}
	var out []port.CashEntry
	err := b.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+cashEntryColumns+cashEntryFrom+`
			WHERE a.kind = 'cash' AND ($1::uuid IS NULL OR t.account_id = $1)
			  AND ($2::date IS NULL OR t.booking_date >= $2) AND ($3::date IS NULL OR t.booking_date <= $3)
			ORDER BY t.booking_date DESC, t.created_at DESC, t.id LIMIT $4`, wallet, from, to, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.CashEntry, error) { return scanCashEntry(r) })
		return err
	})
	return out, err
}

func checkCashCategory(key string) error {
	cat, ok := LookupCategory(key)
	if !ok || cat.Kind == KindTransfer || key == "cash.withdrawal" {
		return cashInvalid("category")
	}
	return nil
}

func (s *Service) checkCashDate(d time.Time) (time.Time, error) {
	d = dayOf(d)
	today := dayOf(s.clock.Now())
	if d.After(today.AddDate(0, 0, 1)) || d.Before(today.AddDate(-5, 0, 0)) {
		return d, cashInvalid("date")
	}
	return d, nil
}

// AddCashEntry implements port.CashBook. created is false when the client id was stored before
// (an offline retry): the stored entry is returned unchanged.
func (b CashBook) AddCashEntry(ctx context.Context, sc scope.Scope, in port.CashEntryInput) (port.CashEntry, bool, error) {
	s := b.svc
	if in.ClientID == "" {
		in.ClientID = uuid.NewString()
	}
	if !clientIDRe.MatchString(in.ClientID) {
		return port.CashEntry{}, false, cashInvalid("client_id")
	}
	if !in.Amount.IsPositive() || in.Amount.GreaterThan(maxCashAmount) || !in.Amount.Equal(in.Amount.Round(2)) {
		return port.CashEntry{}, false, cashInvalid("amount")
	}
	if err := checkCashCategory(in.CategoryKey); err != nil {
		return port.CashEntry{}, false, err
	}
	if len([]rune(strings.TrimSpace(in.Note))) > 200 {
		return port.CashEntry{}, false, cashInvalid("note")
	}
	day, err := s.checkCashDate(in.Date)
	if err != nil {
		return port.CashEntry{}, false, err
	}
	amount := in.Amount.Neg()
	if in.Inflow {
		amount = in.Amount
	}
	now := s.clock.Now()
	var out port.CashEntry
	created := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		w, err := loadCashWallet(ctx, tx, in.WalletID)
		if err != nil {
			return err
		}
		id, ok, err := insertCashTx(ctx, tx, sc, w, cashTx{sourceID: cashSpendPrefix + in.ClientID, date: day, amount: amount,
			category: in.CategoryKey, note: in.Note}, now)
		if err != nil {
			return err
		}
		created = ok
		if ok {
			if in.ReceiptDocID != nil {
				if _, err := tx.Exec(ctx, `INSERT INTO finance_cash_receipts (owner_id, household_id, document_id, tx_id)
					VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, document_id) DO UPDATE SET tx_id = EXCLUDED.tx_id,
					applied_at = NULL`, sc.UserID, sc.HouseholdID, *in.ReceiptDocID, id); err != nil {
					return err
				}
				if _, err := s.jobs.InsertTx(ctx, tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(sc)}, debounced(now)); err != nil {
					return err
				}
			}
			if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID,
				vis: w.Visibility}, KindTxImported, "user", map[string]any{"account_id": w.ID.String(),
				"source": string(TxCash)}); err != nil {
				return err
			}
			if err := s.afterCashChange(ctx, tx, sc, w); err != nil {
				return err
			}
		}
		out, err = loadCashEntry(ctx, tx, id)
		return err
	})
	if err != nil {
		return port.CashEntry{}, false, cashErr(err)
	}
	if created && in.ReceiptMailID != nil && b.rcpt != nil {
		// A mail receipt the entry pays (picked from the unrecorded cash receipts): matched by hand.
		if _, err := b.rcpt.MatchManually(ctx, sc, *in.ReceiptMailID, []uuid.UUID{out.ID}); err != nil {
			s.logger.WarnContext(ctx, "cash: could not match the receipt to the entry", "error", err)
		}
	}
	return out, created, nil
}

// ownSpendEntry reads one of the caller's entries for a change; withdrawals' credits change only
// through UnlinkCashWithdrawal.
func ownCashEntry(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, kinds ...string) (port.CashEntry, cashWallet, error) {
	e, err := loadCashEntry(ctx, tx, id)
	if err != nil {
		return e, cashWallet{}, err
	}
	if e.OwnerID != sc.UserID {
		return e, cashWallet{}, port.ErrCashForbidden
	}
	if !slices.Contains(kinds, e.Kind) {
		return e, cashWallet{}, cashInvalid("entry kind")
	}
	w, err := loadCashWallet(ctx, tx, e.WalletID)
	return e, w, err
}

// UpdateCashEntry implements port.CashBook (own spending entries only).
func (b CashBook) UpdateCashEntry(ctx context.Context, sc scope.Scope, id uuid.UUID, p port.CashEntryPatch) (port.CashEntry, error) {
	s := b.svc
	if p.CategoryKey != nil {
		if err := checkCashCategory(*p.CategoryKey); err != nil {
			return port.CashEntry{}, err
		}
	}
	if p.Amount != nil && (!p.Amount.IsPositive() || p.Amount.GreaterThan(maxCashAmount) || !p.Amount.Equal(p.Amount.Round(2))) {
		return port.CashEntry{}, cashInvalid("amount")
	}
	if p.Note != nil && len([]rune(strings.TrimSpace(*p.Note))) > 200 {
		return port.CashEntry{}, cashInvalid("note")
	}
	var day *time.Time
	if p.Date != nil {
		d, err := s.checkCashDate(*p.Date)
		if err != nil {
			return port.CashEntry{}, err
		}
		day = &d
	}
	now := s.clock.Now()
	var out port.CashEntry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, w, err := ownCashEntry(ctx, tx, sc, id, port.CashKindSpend)
		if err != nil {
			return err
		}
		if err := cashUnlocked(ctx, tx, id); err != nil { // §9.56
			return err
		}
		abs := e.Amount.Abs()
		if p.Amount != nil {
			abs = *p.Amount
		}
		inflow := e.Amount.IsPositive()
		if p.Inflow != nil {
			inflow = *p.Inflow
		}
		amount := abs.Neg()
		if inflow {
			amount = abs
		}
		date := e.Date
		if day != nil {
			date = *day
		}
		note := e.Note
		if p.Note != nil {
			note = truncate(clean(*p.Note), 200)
		}
		cat := e.CategoryKey
		if p.CategoryKey != nil {
			cat = *p.CategoryKey
		}
		// A split entry (§9.47) keeps its parts while only the date or the note change; a new amount,
		// direction or category replaces the parts, as a category set by hand does. Without a new
		// category the entry gets back the one it had before the split (not the largest part's).
		h, err := loadSplitHead(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if h != nil && amount.Equal(e.Amount) && p.CategoryKey == nil {
			if _, err := tx.Exec(ctx, `UPDATE transactions SET booking_date = $2, counterparty = $3, purpose = $3,
					display_name = $3, display_name_source = CASE WHEN $3 <> '' THEN 'counterparty' END
				WHERE id = $1`, id, date, note); err != nil {
				return err
			}
			if err := s.afterCashChange(ctx, tx, sc, w); err != nil {
				return err
			}
			out, err = loadCashEntry(ctx, tx, id)
			return err
		}
		if h != nil {
			if p.CategoryKey == nil && h.PrevCat != nil && checkCashCategory(*h.PrevCat) == nil {
				cat = *h.PrevCat
			}
			if err := dropSplit(ctx, tx, h.ID); err != nil {
				return err
			}
		}
		var tag any
		if t := DefaultTaxTag(cat); t != "" {
			tag = string(t)
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET booking_date = $2, amount = $3::numeric, counterparty = $4,
				purpose = $4, display_name = $4, display_name_source = CASE WHEN $4 <> '' THEN 'counterparty' END,
				category_key = $5, category_source = 'user', category_confidence = 1, category_rule_id = NULL,
				category_model = NULL, suggested_category = NULL, needs_review = false,
				tax_tag = CASE WHEN tax_tag_manual THEN tax_tag ELSE $6 END, categorized_at = $7
			WHERE id = $1`, id, date, amount.StringFixed(2), note, cat, tag, now); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID,
			vis: w.Visibility}, KindTxCategorized, "user", map[string]any{"category": cat, "source": string(SourceUser)}); err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(sc)}, debounced(now)); err != nil {
			return err
		}
		if err := s.afterCashChange(ctx, tx, sc, w); err != nil {
			return err
		}
		out, err = loadCashEntry(ctx, tx, id)
		return err
	})
	return out, cashErr(err)
}

// DeleteCashEntry implements port.CashBook (own spending, adjustment or opening entries; a
// withdrawal leaves the wallet through UnlinkCashWithdrawal).
func (b CashBook) DeleteCashEntry(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	s := b.svc
	now := s.clock.Now()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, w, err := ownCashEntry(ctx, tx, sc, id, port.CashKindSpend, port.CashKindAdjustment, port.CashKindOpening)
		if err != nil {
			return err
		}
		if err := cashUnlocked(ctx, tx, id); err != nil { // §9.56
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, id); err != nil {
			return err
		}
		for _, d := range s.cfg.Derived {
			if err := d.DeleteSubjects(ctx, tx, SubjectTransaction, []uuid.UUID{id}); err != nil {
				return err
			}
		}
		// A receipt matched to it is reopened by the matcher.
		if _, err := s.jobs.InsertTx(ctx, tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(sc)}, debounced(now)); err != nil {
			return err
		}
		return s.afterCashChange(ctx, tx, sc, w)
	})
	return cashErr(err)
}

// RecentCashCategories implements port.CashBook: the categories of the caller's last cash entries
// (the last half year), most recently used first.
func (b CashBook) RecentCashCategories(ctx context.Context, sc scope.Scope, n int) ([]string, error) {
	if n <= 0 || n > 20 {
		n = 6
	}
	since := dayOf(b.svc.clock.Now()).AddDate(0, -6, 0)
	var out []string
	err := b.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.category_key FROM transactions t JOIN accounts a ON a.id = t.account_id
			WHERE a.kind = 'cash' AND t.owner_id = lh_user_id() AND t.source_tx_id LIKE 'cash:%'
			  AND t.category_key IS NOT NULL AND t.created_at >= $1
			GROUP BY t.category_key ORDER BY max(t.created_at) DESC, count(*) DESC LIMIT $2`, since, n)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return out, err
}

// ---- withdrawals ----

// CashWithdrawals implements port.CashBook: the visible bank debits categorised as cash
// withdrawals since the day, newest first, with the wallet each feeds.
func (b CashBook) CashWithdrawals(ctx context.Context, sc scope.Scope, since time.Time) ([]port.CashWithdrawal, error) {
	var out []port.CashWithdrawal
	err := b.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id, t.owner_id, t.account_id, a.name, t.visibility = 'household' AND t.hidden_by IS NULL,
				t.booking_date, (-t.amount)::text, t.currency, COALESCE(NULLIF(t.display_name, ''), t.counterparty), w.id, COALESCE(w.name, ''),
				EXISTS (SELECT 1 FROM finance_cash_skips k WHERE k.tx_id = t.id),
				EXISTS (SELECT 1 FROM finance_tx_splits sp WHERE sp.tx_id = t.id)
			FROM transactions t JOIN accounts a ON a.id = t.account_id
			LEFT JOIN LATERAL (SELECT wa.id, wa.name FROM finance_tx_pairs p JOIN transactions c ON c.id = p.b_tx_id
				JOIN accounts wa ON wa.id = c.account_id WHERE p.a_tx_id = t.id AND wa.kind = 'cash' LIMIT 1) w ON true
			WHERE a.kind <> 'cash' AND t.amount < 0 AND t.booking_date >= $1
			  AND (t.category_key = 'cash.withdrawal' OR t.pre_pair->>'category' = 'cash.withdrawal')
			ORDER BY t.booking_date DESC, t.id LIMIT 200`, dayOf(since))
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.CashWithdrawal, error) {
			var w port.CashWithdrawal
			var amount string
			var split bool
			if err := r.Scan(&w.TxID, &w.OwnerID, &w.AccountID, &w.AccountName, &w.Shared, &w.Date, &amount, &w.Currency,
				&w.Name, &w.WalletID, &w.WalletName, &w.Skipped, &split); err != nil {
				return w, err
			}
			// A split booking (§9.47) cannot go into a wallet whole (feedNew).
			w.Linkable = w.OwnerID == sc.UserID && !split
			var err error
			w.Amount, err = parseDecimal(amount)
			return w, err
		})
		return err
	})
	return out, err
}

// bankDebit is a withdrawal's bank side.
type bankDebit struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Shared   bool
	Date     time.Time
	Amount   decimal.Decimal
	Currency string
	Account  string
	Cash     bool
}

func loadBankDebit(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bankDebit, error) {
	var d bankDebit
	var amount string
	err := tx.QueryRow(ctx, `SELECT t.id, t.owner_id, t.visibility = 'household' AND t.hidden_by IS NULL, t.booking_date,
			t.amount::text, t.currency, a.name, a.kind = 'cash'
		FROM transactions t JOIN accounts a ON a.id = t.account_id WHERE t.id = $1`, id).
		Scan(&d.ID, &d.OwnerID, &d.Shared, &d.Date, &amount, &d.Currency, &d.Account, &d.Cash)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, port.ErrCashNotFound
	}
	if err != nil {
		return d, err
	}
	d.Amount, err = parseDecimal(amount)
	return d, err
}

// feedWithdrawal books debit d (the caller's own) into wallet w: the wallet's credit, the manual
// transfer pair (a = the debit, b = the credit) and the debit flagged as a transfer (the pairing
// run keeps both, §9.14).
func (s *Service) feedWithdrawal(ctx context.Context, tx pgx.Tx, sc scope.Scope, w cashWallet, d bankDebit, at time.Time) error {
	// The credit names the bank account only where everyone who sees the credit sees the account:
	// a private account's name never reaches the spouse through a household wallet.
	note := d.Account
	if !d.Shared && w.Visibility == scope.Household {
		note = ""
	}
	credit, ok, err := insertCashTx(ctx, tx, sc, w, cashTx{sourceID: cashATMPrefix + d.ID.String(), date: d.Date,
		amount: d.Amount.Neg(), category: catInternal, note: note, transfer: true, paired: true}, at)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	vis := visOf(d.Shared && w.Visibility == scope.Household)
	if _, err := tx.Exec(ctx, `INSERT INTO finance_tx_pairs (owner_id, household_id, visibility, kind, a_tx_id, b_tx_id,
			confidence, manual) VALUES ($1, $2, $3, 'transfer', $4, $5, 1, true)`,
		sc.UserID, sc.HouseholdID, string(vis), d.ID, credit); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM finance_cash_skips WHERE owner_id = lh_user_id() AND tx_id = $1`, d.ID); err != nil {
		return err
	}
	if err := flagInternal(ctx, tx, d.ID, string(SourcePair), catInternal, at); err != nil {
		return err
	}
	for id, vis := range map[uuid.UUID]scope.Visibility{d.ID: visOf(d.Shared), credit: w.Visibility} {
		if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID,
			vis: vis}, KindTxCategorized, "system", map[string]any{"source": string(SourcePair)}); err != nil {
			return err
		}
	}
	return nil
}

// dropWithdrawalCredit removes the wallet's credit of the caller's bank debit (the pair goes with
// it), restores the debit and remembers that it is not wallet cash.
func (s *Service) dropWithdrawalCredit(ctx context.Context, tx pgx.Tx, sc scope.Scope, creditID uuid.UUID, debit *uuid.UUID,
	at time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1 AND owner_id = lh_user_id()`, creditID); err != nil {
		return err
	}
	for _, d := range s.cfg.Derived {
		if err := d.DeleteSubjects(ctx, tx, SubjectTransaction, []uuid.UUID{creditID}); err != nil {
			return err
		}
	}
	if debit == nil {
		return nil
	}
	var own, paired bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transactions WHERE id = $1 AND owner_id = lh_user_id()),
		EXISTS (SELECT 1 FROM finance_tx_pairs WHERE a_tx_id = $1 OR b_tx_id = $1)`, *debit).Scan(&own, &paired); err != nil {
		return err
	}
	if !own {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO finance_cash_skips (owner_id, household_id, tx_id) VALUES ($1, $2, $3)
		ON CONFLICT (owner_id, tx_id) DO NOTHING`, sc.UserID, sc.HouseholdID, *debit); err != nil {
		return err
	}
	if !paired {
		if _, err := restorePrePair(ctx, tx, *debit, at); err != nil {
			return err
		}
	}
	return nil
}

// LinkCashWithdrawal implements port.CashBook: the caller's own bank debit feeds the wallet (out of
// another wallet first; a skip is forgotten).
func (b CashBook) LinkCashWithdrawal(ctx context.Context, sc scope.Scope, txID, walletID uuid.UUID) error {
	s := b.svc
	now := s.clock.Now()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := loadBankDebit(ctx, tx, txID)
		if err != nil {
			return err
		}
		if d.OwnerID != sc.UserID {
			return port.ErrCashForbidden
		}
		if d.Cash || !d.Amount.IsNegative() {
			return cashInvalid("not a bank debit")
		}
		// A split booking would go into the wallet whole, its other parts no longer spending (feedNew).
		var split bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM finance_tx_splits WHERE tx_id = $1)`, d.ID).Scan(&split); err != nil {
			return err
		}
		if split {
			return cashInvalid("the booking is split")
		}
		w, err := loadCashWallet(ctx, tx, walletID)
		if err != nil {
			return err
		}
		if w.Currency != d.Currency {
			return cashInvalid("currency")
		}
		// Already in this wallet: nothing to do; in another: out of it first.
		var credit uuid.UUID
		var creditWallet uuid.UUID
		err = tx.QueryRow(ctx, `SELECT c.id, c.account_id FROM transactions c WHERE c.source_tx_id = $1 AND c.owner_id = lh_user_id()`,
			cashATMPrefix+d.ID.String()).Scan(&credit, &creditWallet)
		switch {
		case err == nil && creditWallet == w.ID:
			return nil
		case err == nil:
			if _, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, credit); err != nil {
				return err
			}
			for _, dv := range s.cfg.Derived {
				if err := dv.DeleteSubjects(ctx, tx, SubjectTransaction, []uuid.UUID{credit}); err != nil {
					return err
				}
			}
			if old, err := loadCashWallet(ctx, tx, creditWallet); err == nil {
				if err := s.afterCashChange(ctx, tx, sc, old); err != nil {
					return err
				}
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		var other bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM finance_tx_pairs WHERE a_tx_id = $1 OR b_tx_id = $1)`, d.ID).
			Scan(&other); err != nil {
			return err
		}
		if other {
			return cashInvalid("the booking is paired with another one")
		}
		// Linking by hand overrides an earlier «this is spending»: left in place, the pairing run
		// queued below would take the new pair (and the wallet credit) apart again.
		if _, err := tx.Exec(ctx, `UPDATE transactions SET pair_override = NULL
			WHERE id = $1 AND owner_id = lh_user_id() AND pair_override = 'spending'`, d.ID); err != nil {
			return err
		}
		if err := s.feedWithdrawal(ctx, tx, sc, w, d, now); err != nil {
			return err
		}
		if err := queuePair(ctx, s.jobs, tx, sc, pairOpts(now)); err != nil {
			return err
		}
		return s.afterCashChange(ctx, tx, sc, w)
	})
	return cashErr(err)
}

// UnlinkCashWithdrawal implements port.CashBook: the caller's bank debit is not wallet cash (it
// becomes a withdrawal again and is never fed automatically).
func (b CashBook) UnlinkCashWithdrawal(ctx context.Context, sc scope.Scope, txID uuid.UUID) error {
	s := b.svc
	now := s.clock.Now()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := loadBankDebit(ctx, tx, txID)
		if err != nil {
			return err
		}
		if d.OwnerID != sc.UserID {
			return port.ErrCashForbidden
		}
		var credit, walletID uuid.UUID
		err = tx.QueryRow(ctx, `SELECT c.id, c.account_id FROM transactions c WHERE c.source_tx_id = $1 AND c.owner_id = lh_user_id()`,
			cashATMPrefix+d.ID.String()).Scan(&credit, &walletID)
		if errors.Is(err, pgx.ErrNoRows) {
			// Not in a wallet: only remember that it is not wallet cash.
			_, err := tx.Exec(ctx, `INSERT INTO finance_cash_skips (owner_id, household_id, tx_id) VALUES ($1, $2, $3)
				ON CONFLICT (owner_id, tx_id) DO NOTHING`, sc.UserID, sc.HouseholdID, d.ID)
			return err
		}
		if err != nil {
			return err
		}
		if err := s.dropWithdrawalCredit(ctx, tx, sc, credit, &d.ID, now); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: d.ID, owner: sc.UserID, hh: sc.HouseholdID,
			vis: visOf(d.Shared)}, KindTxCategorized, "user", map[string]any{"source": string(SourcePair)}); err != nil {
			return err
		}
		if err := queuePair(ctx, s.jobs, tx, sc, pairOpts(now)); err != nil {
			return err
		}
		w, err := loadCashWallet(ctx, tx, walletID)
		if err != nil {
			return err
		}
		return s.afterCashChange(ctx, tx, sc, w)
	})
	return cashErr(err)
}

// cashFeed runs in the caller's pairing run (and after a wallet or feed change): credits whose
// pair is gone (unpaired, rejected, «this is spending») leave the wallet and their debit is
// remembered as not wallet cash; with feed, the caller's new withdrawals since the feed day go
// into the feed wallet; the caller's wallets' balances are refreshed.
func (s *Service) cashFeed(ctx context.Context, tx pgx.Tx, sc scope.Scope, feed bool) error {
	now := s.clock.Now()
	rows, err := tx.Query(ctx, `SELECT c.id, substr(c.source_tx_id, 5), c.account_id FROM transactions c JOIN accounts a ON a.id = c.account_id
		WHERE a.kind = 'cash' AND c.owner_id = lh_user_id() AND c.source_tx_id LIKE 'atm:%'
		  AND NOT EXISTS (SELECT 1 FROM finance_tx_pairs p WHERE p.b_tx_id = c.id)`)
	if err != nil {
		return err
	}
	type orphan struct {
		id     uuid.UUID
		debit  string
		wallet uuid.UUID
	}
	orphans, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (orphan, error) {
		var o orphan
		err := r.Scan(&o.id, &o.debit, &o.wallet)
		return o, err
	})
	if err != nil {
		return err
	}
	for _, o := range orphans {
		var debit *uuid.UUID
		if id, err := uuid.Parse(o.debit); err == nil {
			debit = &id
		}
		if err := s.dropWithdrawalCredit(ctx, tx, sc, o.id, debit, now); err != nil {
			return err
		}
		// A credit in the other member's household wallet: its owner's run refreshes the balance.
		if w, err := loadCashWallet(ctx, tx, o.wallet); err == nil {
			if err := s.queueWalletOwner(ctx, tx, sc, w, now); err != nil {
				return err
			}
		} else if !errors.Is(err, port.ErrCashNotFound) {
			return err
		}
	}
	if feed {
		walletID, since, err := cashPrefs(ctx, tx)
		if err != nil {
			return err
		}
		if walletID != nil {
			w, err := loadCashWallet(ctx, tx, *walletID)
			switch {
			case errors.Is(err, port.ErrCashNotFound):
				// The other member unshared or deleted it: no feed.
			case err != nil:
				return err
			default:
				if err := s.feedNew(ctx, tx, sc, w, *since, now); err != nil {
					return err
				}
			}
		}
	}
	return refreshCashBalances(ctx, tx, dayOf(now))
}

// feedNew feeds the caller's withdrawals since the day that are in no pair, not skipped and not
// in any wallet yet. A split booking (§9.47) is never fed: its category is its largest part's, so a
// purchase with cash back (groceries and «Bargeld an der Kasse») would go into the wallet whole and
// its other parts would stop counting as spending.
func (s *Service) feedNew(ctx context.Context, tx pgx.Tx, sc scope.Scope, w cashWallet, since, now time.Time) error {
	rows, err := tx.Query(ctx, `SELECT t.id FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE t.owner_id = lh_user_id() AND a.kind <> 'cash' AND t.amount < 0 AND t.category_key = 'cash.withdrawal'
		  AND NOT t.is_transfer AND t.booking_date >= $1 AND t.currency = $2
		  AND COALESCE(t.pair_override, '') <> 'spending'
		  AND NOT EXISTS (SELECT 1 FROM finance_tx_pairs p WHERE p.a_tx_id = t.id OR p.b_tx_id = t.id)
		  AND NOT EXISTS (SELECT 1 FROM finance_cash_skips k WHERE k.tx_id = t.id AND k.owner_id = lh_user_id())
		  AND NOT EXISTS (SELECT 1 FROM transactions c WHERE c.source_tx_id = 'atm:' || t.id::text)
		  AND NOT EXISTS (SELECT 1 FROM finance_tx_splits sp WHERE sp.tx_id = t.id)
		ORDER BY t.booking_date, t.id LIMIT 500`, since, w.Currency)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		d, err := loadBankDebit(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.feedWithdrawal(ctx, tx, sc, w, d, now); err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		return nil
	}
	// The other member's household wallet: its owner's run refreshes the stored balance.
	if err := s.queueWalletOwner(ctx, tx, sc, w, now); err != nil {
		return err
	}
	return s.publish(ctx, tx, cashSubject(sc, w), KindCashUpdated, "system", nil)
}

// ---- counts ----

// CountCash implements port.CashBook.
func (b CashBook) CountCash(ctx context.Context, sc scope.Scope, walletID uuid.UUID, counted decimal.Decimal) (port.CashCount, error) {
	s := b.svc
	if counted.IsNegative() || counted.GreaterThan(maxCashAmount) || !counted.Equal(counted.Round(2)) {
		return port.CashCount{}, cashInvalid("counted")
	}
	now := s.clock.Now()
	day := dayOf(now)
	var out port.CashCount
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		w, err := loadCashWallet(ctx, tx, walletID)
		if err != nil {
			return err
		}
		var bal string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(amount), 0)::text FROM transactions WHERE account_id = $1`, w.ID).
			Scan(&bal); err != nil {
			return err
		}
		expected, err := parseDecimal(bal)
		if err != nil {
			return err
		}
		countID := uuid.New()
		var adj *uuid.UUID
		if diff := counted.Sub(expected); !diff.IsZero() {
			id, _, err := insertCashTx(ctx, tx, sc, w, cashTx{sourceID: cashAdjustPrefix + countID.String(), date: day,
				amount: diff, category: cashCategory}, now)
			if err != nil {
				return err
			}
			adj = &id
			if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID,
				vis: w.Visibility}, KindTxImported, "user", map[string]any{"account_id": w.ID.String(),
				"source": string(TxCash)}); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO finance_cash_counts (id, owner_id, household_id, visibility, account_id,
				counted, expected, adjustment_tx_id, counted_on) VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8, $9)`,
			countID, sc.UserID, sc.HouseholdID, string(w.Visibility), w.ID, counted.StringFixed(2), expected.StringFixed(2),
			adj, day); err != nil {
			return err
		}
		if err := s.afterCashChange(ctx, tx, sc, w); err != nil {
			return err
		}
		out = port.CashCount{ID: countID, OwnerID: sc.UserID, CountedOn: day, Counted: counted, Expected: expected,
			Difference: counted.Sub(expected), Adjustment: adj}
		return nil
	})
	return out, cashErr(err)
}

// CashCounts implements port.CashBook: newest first.
func (b CashBook) CashCounts(ctx context.Context, sc scope.Scope, walletID uuid.UUID, limit int) ([]port.CashCount, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var out []port.CashCount
	err := b.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := loadCashWallet(ctx, tx, walletID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, owner_id, counted_on, counted::text, expected::text, adjustment_tx_id
			FROM finance_cash_counts WHERE account_id = $1 ORDER BY created_at DESC, id LIMIT $2`, walletID, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.CashCount, error) { return scanCashCount(r, nil) })
		return err
	})
	return out, cashErr(err)
}

// ---- receipts ----

// UnrecordedCashReceipts implements port.CashBook: the caller's own receipts the matcher left
// unmatched with reason cash (the receipt says cash and no entry of its amount fits).
func (b CashBook) UnrecordedCashReceipts(ctx context.Context, sc scope.Scope) ([]port.CashReceipt, error) {
	if b.rcpt == nil {
		return nil, nil
	}
	l, err := b.rcpt.List(ctx, sc, ReceiptFilter{Scope: ListMine, Status: ReceiptUnmatched})
	if err != nil {
		return nil, err
	}
	var out []port.CashReceipt
	for _, r := range l.Items {
		if r.Reason != ReasonCash || r.OwnerID != sc.UserID {
			continue
		}
		out = append(out, port.CashReceipt{ID: r.ID, Source: r.Source, Merchant: r.Merchant, Total: r.Total,
			Currency: r.Currency, Date: docDate(r.Payable)})
	}
	return out, nil
}

// applyCashClaims turns the receipt photos taken with cash entries into manual matches once their
// document is a receipt the matcher reads (docs, the caller's own): the person said which entry it
// pays. A document already decided by hand keeps that decision. It returns the receipts changed.
func applyCashClaims(ctx context.Context, tx pgx.Tx, sc scope.Scope, docs map[uuid.UUID]rcItem, existing map[uuid.UUID]matchRow,
	shared map[uuid.UUID]bool, at time.Time) ([]rcItem, error) {
	rows, err := tx.Query(ctx, `SELECT id, document_id, tx_id FROM finance_cash_receipts
		WHERE owner_id = lh_user_id() AND applied_at IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	type claim struct{ id, doc, tx uuid.UUID }
	claims, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (claim, error) {
		var c claim
		err := r.Scan(&c.id, &c.doc, &c.tx)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	var changed []rcItem
	for _, c := range claims {
		p, ok := docs[c.doc]
		if !ok {
			continue // not extracted yet, or not a receipt
		}
		if _, visible := shared[c.tx]; !visible {
			continue
		}
		if m, had := existing[c.doc]; !had || !m.Manual {
			one := 1.0
			row := matchRow{ExtractionID: p.ID, Source: p.Source, Kind: p.Kind, Visibility: p.Visibility,
				Status: ReceiptMatched, Manual: true, Confidence: &one, DueOn: p.DueOn}
			if err := upsertMatchRow(ctx, tx, sc, row, at); err != nil {
				return nil, err
			}
			links := withVisibility([]matchLink{{TxID: c.tx, Role: RolePayment, Confidence: 1}}, p.Visibility, shared)
			if err := replaceLinks(ctx, tx, sc, fromKind(p.Source), p.ID, links); err != nil {
				return nil, err
			}
			existing[c.doc] = row
			changed = append(changed, p)
		}
		if _, err := tx.Exec(ctx, `UPDATE finance_cash_receipts SET applied_at = $2 WHERE id = $1`, c.id, at); err != nil {
			return nil, err
		}
	}
	return changed, nil
}
