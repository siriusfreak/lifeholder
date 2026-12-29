package finance

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over scoped transactions. RLS decides visibility everywhere; owner predicates appear only
// where the intent is "mine". Amounts travel as text (numeric ⇄ decimal.Decimal, never floats).

func parseDecimal(s string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("finance: numeric %q: %w", s, err)
	}
	return d, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ---- accounts ----

const accountColumns = `a.id, a.owner_id, a.household_id, a.visibility, a.source, a.connection_id, a.provider_uid, a.iban,
	a.name, a.bank_name, a.currency, a.balance::text, a.balance_at, a.last_synced_at, a.last_sync_error, a.synced_through,
	a.created_at, a.updated_at, c.status, c.valid_until,
	(SELECT count(*) FROM transactions t WHERE t.account_id = a.id), a.kind, a.kind_manual, COALESCE(a.provider_type, ''),
	(SELECT count(*) FROM transactions t WHERE t.account_id = a.id
		AND EXISTS (SELECT 1 FROM finance_tx_pairs p WHERE p.a_tx_id = t.id OR p.b_tx_id = t.id))`

// The connection join runs under RLS too: the spouse sees a shared account without its owner's
// (private) connection.
const accountFrom = ` FROM accounts a LEFT JOIN bank_connections c ON c.id = a.connection_id`

func scanAccount(row pgx.Row) (Account, error) {
	var a Account
	var vis, source string
	var uid, iban, bank, balance, syncErr, connStatus *string
	var kind string
	err := row.Scan(&a.ID, &a.OwnerID, &a.HouseholdID, &vis, &source, &a.ConnectionID, &uid, &iban, &a.Name, &bank,
		&a.Currency, &balance, &a.BalanceAt, &a.LastSyncedAt, &syncErr, &a.SyncedThrough, &a.CreatedAt, &a.UpdatedAt,
		&connStatus, &a.ConsentUntil, &a.TxCount, &kind, &a.KindManual, &a.ProviderType, &a.LinkedCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	a.Visibility, a.Source, a.Kind = scope.Visibility(vis), AccountSource(source), AccountKind(kind)
	a.ProviderUID, a.IBAN, a.BankName, a.LastSyncError = deref(uid), deref(iban), deref(bank), deref(syncErr)
	a.ConnectionStatus = ConnectionStatus(deref(connStatus))
	if balance != nil {
		d, err := parseDecimal(*balance)
		if err != nil {
			return Account{}, err
		}
		a.Balance = &d
	}
	return a, nil
}

func listAccounts(ctx context.Context, tx pgx.Tx, ls ListScope) ([]Account, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountColumns+accountFrom+`
		WHERE ($1 = 'all' OR ($1 = 'mine' AND a.owner_id = lh_user_id()) OR ($1 = 'household' AND a.visibility = 'household'))
		ORDER BY a.visibility DESC, a.name, a.id`, string(ls.orAll()))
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

func getAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Account, error) {
	q := `SELECT ` + accountColumns + accountFrom + ` WHERE a.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF a`
	}
	return scanAccount(tx.QueryRow(ctx, q, id))
}

// ownAccountByKey finds the caller's account by provider uid or IBAN.
func ownAccountByKey(ctx context.Context, tx pgx.Tx, uid, iban string) (Account, error) {
	return scanAccount(tx.QueryRow(ctx, `SELECT `+accountColumns+accountFrom+`
		WHERE a.owner_id = lh_user_id() AND ((a.provider_uid = $1 AND $1 <> '') OR (a.iban = $2 AND $2 <> ''))
		ORDER BY (a.provider_uid = $1) DESC LIMIT 1`, uid, iban))
}

// sharedBySpouse reports whether the other member already shares an account with this IBAN.
func sharedBySpouse(ctx context.Context, tx pgx.Tx, iban string) (bool, error) {
	if iban == "" {
		return false, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE iban = $1 AND owner_id <> lh_user_id()
		AND visibility = 'household')`, iban).Scan(&ok)
	return ok, err
}

type newAccount struct {
	source       AccountSource
	visibility   scope.Visibility
	connectionID *uuid.UUID
	providerUID  string
	iban         string
	name         string
	bankName     string
	currency     string
	kind         AccountKind
	providerType string
}

func insertAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, n newAccount) (uuid.UUID, error) {
	if err := checkSource(SetAccountSrc, string(n.source)); err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	if n.kind == "" {
		n.kind = KindChecking
	}
	err := tx.QueryRow(ctx, `INSERT INTO accounts (owner_id, household_id, visibility, source, connection_id, provider_uid,
		iban, name, bank_name, currency, kind, provider_type) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id`,
		sc.UserID, sc.HouseholdID, string(n.visibility), string(n.source), n.connectionID, nullable(n.providerUID),
		nullable(n.iban), n.name, nullable(n.bankName), n.currency, string(n.kind), nullable(n.providerType)).Scan(&id)
	return id, err
}

// linkAccount attaches an existing account (e.g. one imported from files) to a bank connection.
func linkAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, connID uuid.UUID, uid, bankName, providerType string,
	kind AccountKind) error {
	_, err := tx.Exec(ctx, `UPDATE accounts SET source = 'enablebanking', connection_id = $2, provider_uid = $3,
		bank_name = COALESCE(bank_name, $4), last_sync_error = NULL, provider_type = COALESCE($5, provider_type),
		kind = CASE WHEN kind_manual THEN kind ELSE $6 END WHERE id = $1`,
		id, connID, uid, nullable(bankName), nullable(providerType), string(kind))
	return err
}

// setAccountKind sets the kind (manual = a person chose it).
func setAccountKind(ctx context.Context, tx pgx.Tx, id uuid.UUID, k AccountKind, manual bool) error {
	_, err := tx.Exec(ctx, `UPDATE accounts SET kind = $2, kind_manual = $3 WHERE id = $1`, id, string(k), manual)
	return err
}

// guessAccountKinds refreshes the guessed kind of the caller's accounts nobody set by hand; it
// returns how many changed.
func guessAccountKinds(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id, kind, COALESCE(bank_name, ''), name, COALESCE(provider_type, '') FROM accounts
		WHERE owner_id = lh_user_id() AND NOT kind_manual`)
	if err != nil {
		return 0, err
	}
	type acc struct {
		id                         uuid.UUID
		kind, bank, name, provider string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (acc, error) {
		var a acc
		err := r.Scan(&a.id, &a.kind, &a.bank, &a.name, &a.provider)
		return a, err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range list {
		k := guessKind(a.bank, a.name, "", a.provider)
		if string(k) == a.kind {
			continue
		}
		if err := setAccountKind(ctx, tx, a.id, k, false); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func renameAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, name string) error {
	_, err := tx.Exec(ctx, `UPDATE accounts SET name = $2 WHERE id = $1`, id, name)
	return err
}

// setAccountVisibility shares or unshares an account with its transactions (§9.1: derived rows
// change in the same transaction). It returns the ids of all the account's transactions, so the
// caller can carry their derived rows along.
func setAccountVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) ([]uuid.UUID, error) {
	if _, err := tx.Exec(ctx, `UPDATE accounts SET visibility = $2 WHERE id = $1`, id, string(v)); err != nil {
		return nil, err
	}
	// A booking the owner hid from the other member (hidden_by, hide.go) stays private when the
	// account is shared again; unsharing makes a booking hidden from some members private too (the
	// accounts_hidden_follow trigger, 20270204150000_finance_hidden_from.sql).
	if _, err := tx.Exec(ctx, `UPDATE transactions SET visibility = $2 WHERE account_id = $1 AND visibility <> $2
			AND hidden_by IS NULL`, id, string(v)); err != nil {
		return nil, err
	}
	if err := syncUndisclosed(ctx, tx, id); err != nil {
		return nil, err
	}
	if err := setHealthVisibility(ctx, tx, id, v); err != nil {
		return nil, err
	}
	// A cash wallet's counts have its visibility (§9.48); a shared wallet's ATM credits do not name
	// the private account they came from.
	if _, err := tx.Exec(ctx, `UPDATE finance_cash_counts SET visibility = $2 WHERE account_id = $1 AND visibility <> $2`,
		id, string(v)); err != nil {
		return nil, err
	}
	// An entered or statement value has the visibility of its account (balance_statements, ADR 0006
	// §5). RLS changes the owner's values only: a value another member entered while the account was
	// shared stays theirs, and BalanceAt no longer applies it once the account is private.
	if _, err := tx.Exec(ctx, `UPDATE balance_statements SET visibility = $2 WHERE subject_kind = 'account'
			AND subject_id = $1 AND visibility <> $2`, id, string(v)); err != nil {
		return nil, err
	}
	if v == scope.Household {
		if _, err := tx.Exec(ctx, `UPDATE transactions c SET counterparty = '', purpose = '', display_name = '',
				display_name_source = NULL
			WHERE c.account_id = $1 AND c.source_tx_id LIKE 'atm:%' AND c.counterparty <> ''
			  AND NOT EXISTS (SELECT 1 FROM transactions d WHERE d.id::text = substr(c.source_tx_id, 5)
			                  AND d.visibility = 'household' AND d.hidden_by IS NULL)`, id); err != nil {
			return nil, err
		}
	}
	// The bookings that now have v: all of them for private, all but the hidden ones for household,
	// so the caller's derived rows never make a hidden booking's rows household-visible.
	rows, err := tx.Query(ctx, `SELECT id FROM transactions WHERE account_id = $1 AND visibility = $2
			AND ($2 = 'private' OR hidden_by IS NULL)`, id, string(v))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// deleteAccount deletes an account (its transactions cascade) and returns the deleted
// transactions' ids. The owner's entered and statement values of it go with it (balance_statements
// has no foreign key: its subject may be another module's account).
func deleteAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]uuid.UUID, error) {
	ids, err := accountTxIDs(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM balance_statements WHERE subject_kind = 'account' AND subject_id = $1`, id); err != nil {
		return nil, err
	}
	return ids, nil
}

func accountTxIDs(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM transactions WHERE account_id = $1`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

type syncUpdate struct {
	at            time.Time
	syncedThrough *time.Time
	balance       *decimal.Decimal
	balanceAt     *time.Time
}

func storeSync(ctx context.Context, tx pgx.Tx, id uuid.UUID, u syncUpdate) error {
	var balance any
	if u.balance != nil {
		balance = u.balance.StringFixed(2)
	}
	_, err := tx.Exec(ctx, `UPDATE accounts SET last_synced_at = $2, last_sync_error = NULL,
		synced_through = GREATEST(synced_through, $3::date),
		balance = COALESCE($4::numeric, balance), balance_at = COALESCE($5::date, balance_at) WHERE id = $1`,
		id, u.at, u.syncedThrough, balance, u.balanceAt)
	return err
}

func storeSyncError(ctx context.Context, tx pgx.Tx, id uuid.UUID, code string) error {
	_, err := tx.Exec(ctx, `UPDATE accounts SET last_sync_error = $2 WHERE id = $1`, id, code)
	return err
}

// takeScheduledSync counts a scheduled (PSU not present) sync of today; false when the account
// already had its two (§9.6).
func takeScheduledSync(ctx context.Context, tx pgx.Tx, id uuid.UUID, day time.Time, limit int) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE accounts SET
		sched_syncs = CASE WHEN sched_sync_day = $2::date THEN sched_syncs + 1 ELSE 1 END, sched_sync_day = $2::date
		WHERE id = $1 AND (sched_sync_day IS DISTINCT FROM $2::date OR sched_syncs < $3)`, id, day, limit)
	return tag.RowsAffected() == 1, err
}

// visibleIBANs are the IBANs of every account the caller sees: payments between them are transfers.
func visibleIBANs(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT iban FROM accounts WHERE iban IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	ibans, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ibans))
	for _, i := range ibans {
		out[i] = true
	}
	return out, nil
}

// ---- transactions ----

const txColumns = `t.id, t.owner_id, t.household_id, t.visibility, t.account_id, a.name, t.booking_date, t.value_date,
	t.amount::text, t.currency, t.counterparty, t.counterparty_iban, t.creditor_id, t.mandate_ref, t.purpose, t.bank_tx_code,
	t.source, t.merchant_key, t.merchant_name, t.category_key, t.category_source, t.category_confidence::float8,
	t.suggested_category, t.tax_tag, t.needs_review, t.is_transfer, t.created_at, t.display_name,
	COALESCE(t.display_name_source, ''),
	(SELECT count(*) FROM evidence_links l WHERE l.to_kind = 'transaction' AND l.to_id = t.id
		AND l.from_kind IN ('mail_extraction', 'document') AND l.role IN ('payment', 'refund')),
	COALESCE(t.pair_override, ''), pp.id, pp.kind, pp.role, pp.other_id, pp.other_account_id, pp.other_account_name,
	pp.other_account_kind, pp.other_bank, pp.other_date, pp.other_amount, pp.other_currency, pp.other_name,
	COALESCE(pp.manual, false), bl.id, bl.to_id, COALESCE(bl.manual, false), COALESCE(t.hidden_by, ''), t.hidden_rule_id,
	t.hidden_from, COALESCE(t.owner_id = lh_user_id(), false)`

// txFrom joins the account, the visible pair (RLS: a pair is visible only with both its bookings;
// the copy a duplicate points to shows its own movement first) and the visible broker link.
const txFrom = ` FROM transactions t JOIN accounts a ON a.id = t.account_id
	LEFT JOIN LATERAL (SELECT p.id, p.kind, p.manual, CASE WHEN p.a_tx_id = t.id THEN 'a' ELSE 'b' END AS role, o.id AS other_id,
			o.account_id AS other_account_id, oa.name AS other_account_name, oa.kind AS other_account_kind,
			COALESCE(oa.bank_name, '') AS other_bank, o.booking_date AS other_date, o.amount::text AS other_amount,
			o.currency AS other_currency,
			COALESCE(NULLIF(o.merchant_name, ''), NULLIF(o.display_name, ''), o.counterparty) AS other_name
		FROM finance_tx_pairs p
		JOIN transactions o ON o.id = CASE WHEN p.a_tx_id = t.id THEN p.b_tx_id ELSE p.a_tx_id END
		JOIN accounts oa ON oa.id = o.account_id
		WHERE p.a_tx_id = t.id OR p.b_tx_id = t.id
		ORDER BY (p.kind = 'duplicate' AND p.b_tx_id = t.id), p.created_at, p.id LIMIT 1) pp ON true
	LEFT JOIN LATERAL (SELECT l.id, l.to_id, l.manual FROM evidence_links l
		WHERE l.from_kind = 'transaction' AND l.from_id = t.id AND l.to_kind = 'broker_event' AND l.role = 'transfer_pair'
		ORDER BY l.created_at, l.id LIMIT 1) bl ON true`

func scanTransaction(row pgx.Row) (Transaction, error) {
	var t Transaction
	var vis, amount, source string
	var iban, cred, mandate, code, cat, catSource, suggested, tag *string
	var nameSource, override string
	var pairID, otherID, otherAccount *uuid.UUID
	var pairKind, pairRole, otherAccountName, otherKind, otherBank, otherAmount, otherCurrency, otherName *string
	var otherDate *time.Time
	var pairManual, brokerManual bool
	var brokerLink, brokerEvent *uuid.UUID
	var hiddenBy string
	var hiddenFrom []uuid.UUID
	var mine bool
	err := row.Scan(&t.ID, &t.OwnerID, &t.HouseholdID, &vis, &t.AccountID, &t.AccountName, &t.BookingDate, &t.ValueDate,
		&amount, &t.Currency, &t.Counterparty, &iban, &cred, &mandate, &t.Purpose, &code, &source, &t.MerchantKey,
		&t.MerchantName, &cat, &catSource, &t.CategoryConfidence, &suggested, &tag, &t.NeedsReview, &t.IsTransfer, &t.CreatedAt,
		&t.DisplayName, &nameSource, &t.ReceiptCount, &override, &pairID, &pairKind, &pairRole, &otherID, &otherAccount,
		&otherAccountName, &otherKind, &otherBank, &otherDate, &otherAmount, &otherCurrency, &otherName, &pairManual,
		&brokerLink, &brokerEvent, &brokerManual, &hiddenBy, &t.HiddenRuleID, &hiddenFrom, &mine)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transaction{}, ErrNotFound
	}
	if err != nil {
		return Transaction{}, err
	}
	if t.Amount, err = parseDecimal(amount); err != nil {
		return Transaction{}, err
	}
	t.Visibility, t.Source = scope.Visibility(vis), TxSource(source)
	t.CounterpartyIBAN, t.CreditorID, t.MandateRef, t.BankTxCode = deref(iban), deref(cred), deref(mandate), deref(code)
	t.CategoryKey, t.CategorySource, t.SuggestedCategory = deref(cat), CategorySource(deref(catSource)), deref(suggested)
	t.TaxTag = TaxTag(deref(tag))
	t.NameSource = NameSource(nameSource)
	if t.DisplayName == "" {
		t.DisplayName = t.Counterparty
	}
	t.PairOverride = PairOverride(override)
	// A hidden booking reads as private, also one hidden from only some members: the others still
	// read its row (RLS), but nothing they or its owner derive from it may be shared (hide.go). Only
	// the owner reads why and from whom.
	if hiddenBy != "" {
		t.Visibility = scope.Private
		if mine {
			t.HiddenBy = HiddenBy(hiddenBy)
			if len(hiddenFrom) > 0 {
				t.HiddenFrom = hiddenFrom
			}
		} else {
			t.HiddenRuleID = nil
		}
	}
	if pairID != nil && otherID != nil && otherAccount != nil && otherDate != nil {
		p := &TxPair{ID: *pairID, Kind: PairKind(deref(pairKind)), Role: deref(pairRole), OtherID: *otherID,
			OtherAccountID: *otherAccount, OtherAccountName: deref(otherAccountName), OtherAccountKind: AccountKind(deref(otherKind)),
			OtherBankName: deref(otherBank), OtherDate: *otherDate, OtherCurrency: deref(otherCurrency), OtherName: deref(otherName),
			Manual: pairManual}
		if p.OtherAmount, err = parseDecimal(deref(otherAmount)); err != nil {
			return Transaction{}, err
		}
		t.Pair = p
	}
	if brokerLink != nil && brokerEvent != nil {
		t.BrokerLink = &TxBrokerLink{ID: *brokerLink, EventID: *brokerEvent, Manual: brokerManual}
	}
	return t, nil
}

// TxFilter narrows a transaction list.
type TxFilter struct {
	Scope     ListScope
	From, To  *time.Time
	AccountID *uuid.UUID
	Category  string // a parent key includes its children
	TaxTag    TaxTag
	Review    bool
	// Uncategorized: only the bookings waiting for a category, as «Без категории» counts them
	// (awaitingCategory).
	Uncategorized bool
	Query         string
	Cursor        string
	Limit         int
}

// TxPage is one page of transactions.
type TxPage struct {
	Items      []Transaction
	NextCursor string
}

type txCursor struct {
	Date time.Time `json:"d"`
	ID   uuid.UUID `json:"i"`
}

func (c txCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (*txCursor, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var c txCursor
	if err := json.Unmarshal(b, &c); err != nil || c.ID == uuid.Nil {
		return nil, ErrBadCursor
	}
	return &c, nil
}

// likePattern escapes a user search term for ILIKE.
func likePattern(q string) string {
	q = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(q))
	if q == "" {
		return ""
	}
	return "%" + q + "%"
}

// txFilterWhere is TxFilter's conditions over transactions t, with the arguments txFilterArgs
// gives ($1..$9).
const txFilterWhere = `($1 = 'all' OR ($1 = 'mine' AND t.owner_id = lh_user_id())
		       OR ($1 = 'household' AND t.visibility = 'household' AND t.hidden_by IS NULL))
		  AND ($2::date IS NULL OR t.booking_date >= $2)
		  AND ($3::date IS NULL OR t.booking_date <= $3)
		  AND ($4::uuid IS NULL OR t.account_id = $4)
		  AND ($5 = '' OR t.category_key = $5 OR t.category_key LIKE $5 || '.%'
		       OR EXISTS (SELECT 1 FROM finance_tx_split_parts sp WHERE sp.tx_id = t.id
		           AND (sp.category_key = $5 OR sp.category_key LIKE $5 || '.%')))
		  AND ($6 = '' OR t.tax_tag = $6 OR EXISTS (SELECT 1 FROM finance_tx_split_parts sp WHERE sp.tx_id = t.id AND sp.tax_tag = $6))
		  AND (NOT $7 OR t.needs_review)
		  AND ($8 = '' OR t.counterparty ILIKE $8 OR t.purpose ILIKE $8 OR t.merchant_name ILIKE $8 OR t.display_name ILIKE $8)
		  AND (NOT $9 OR ` + awaitingCategory + `)`

func txFilterArgs(f TxFilter) []any {
	return []any{string(f.Scope.orAll()), f.From, f.To, f.AccountID, f.Category, string(f.TaxTag), f.Review,
		likePattern(f.Query), f.Uncategorized}
}

func listTransactions(ctx context.Context, tx pgx.Tx, f TxFilter, after *txCursor) ([]Transaction, error) {
	var afterDate *time.Time
	var afterID *uuid.UUID
	if after != nil {
		afterDate, afterID = &after.Date, &after.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+txColumns+txFrom+`
		WHERE `+txFilterWhere+`
		  AND ($10::date IS NULL OR (t.booking_date, t.id) < ($10, $11::uuid))
		ORDER BY t.booking_date DESC, t.id DESC
		LIMIT $12`, append(txFilterArgs(f), afterDate, afterID, f.Limit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transaction
	for rows.Next() {
		t, err := scanTransaction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func getTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Transaction, error) {
	return scanTransaction(tx.QueryRow(ctx, `SELECT `+txColumns+txFrom+` WHERE t.id = $1`, id))
}

func getTransactionForUpdate(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Transaction, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM transactions WHERE id = $1 FOR UPDATE`, id); err != nil {
		return Transaction{}, err
	}
	return getTransaction(ctx, tx, id)
}

// bookingKey is a booking's day and amount, what two sources of one account always agree on.
func bookingKey(day time.Time, amount decimal.Decimal) string {
	return day.Format(time.DateOnly) + "|" + amount.StringFixed(2)
}

// otherSourceBookings counts the account's stored bookings from sources other than src by
// bookingKey, over the days the batch covers.
func otherSourceBookings(ctx context.Context, tx pgx.Tx, account uuid.UUID, src TxSource, raws []RawTransaction) (map[string]int, error) {
	out := map[string]int{}
	if len(raws) == 0 {
		return out, nil
	}
	days := make([]time.Time, len(raws))
	for i, r := range raws {
		days[i] = r.BookingDate
	}
	rows, err := tx.Query(ctx, `SELECT booking_date, amount::text, count(*) FROM transactions
		WHERE account_id = $1 AND source <> $2 AND booking_date = ANY($3::date[])
		GROUP BY booking_date, amount`, account, string(src), days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var day time.Time
		var amount string
		var n int
		if err := rows.Scan(&day, &amount, &n); err != nil {
			return nil, err
		}
		a, err := decimal.NewFromString(amount)
		if err != nil {
			return nil, err
		}
		out[bookingKey(day, a)] = n
	}
	return out, rows.Err()
}

// insertTransaction stores one booking unless the account already has it (same bank id or same
// dedupe hash); ok is false then. A creditor id or mandate the source had no field for is read
// from the purpose.
//
// hide is the owner's hiding rule matching the booking (hide.go): the booking is then stored hidden
// from the start, private or, from only some members, household-visible with their list.
func insertTransaction(ctx context.Context, tx pgx.Tx, acct Account, importID *uuid.UUID, src TxSource, r RawTransaction,
	hash string, hide *hideRuleMatch) (uuid.UUID, bool, error) {
	if err := checkSource(SetTxSource, string(src)); err != nil {
		return uuid.Nil, false, err
	}
	r = withSEPARefs(r)
	raw, err := json.Marshal(r.Raw)
	if err != nil {
		return uuid.Nil, false, err
	}
	if r.Raw == nil {
		raw = []byte(`{}`)
	}
	var mcc any
	if len(r.MCC) == 4 && digits(r.MCC) {
		mcc = r.MCC
	}
	vis, from := acct.Visibility, []uuid.UUID{}
	var hideRule *uuid.UUID
	if hide != nil {
		hideRule = &hide.ID
		if len(hide.From) == 0 {
			vis = scope.Private
		} else {
			from = hide.From
		}
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO transactions (owner_id, household_id, visibility, account_id, import_id,
		booking_date, value_date, amount, currency, counterparty, counterparty_iban, creditor_id, mandate_ref, end_to_end_id,
		purpose, bank_tx_code, mcc, source, source_tx_id, dedupe_hash, raw, display_name, display_name_source,
		hidden_by, hidden_rule_id, hidden_from)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21,
			$10, CASE WHEN $10 <> '' THEN 'counterparty' END, CASE WHEN $22::uuid IS NOT NULL THEN 'rule' END, $22, $23)
		ON CONFLICT DO NOTHING RETURNING id`,
		acct.OwnerID, acct.HouseholdID, string(vis), acct.ID, importID, r.BookingDate, r.ValueDate,
		r.Amount.StringFixed(2), r.Currency, truncate(r.Counterparty, 200), nullable(truncate(r.CounterpartyIBAN, 40)),
		nullable(truncate(r.CreditorID, 40)), nullable(truncate(r.MandateRef, 40)), nullable(truncate(r.EndToEndID, 64)),
		truncate(r.Purpose, 1000), nullable(truncate(r.BankTxCode, 40)), mcc, string(src),
		nullable(truncate(r.SourceTxID, 200)), hash, raw, hideRule, from).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

func setMerchant(ctx context.Context, tx pgx.Tx, id uuid.UUID, m Merchant) error {
	_, err := tx.Exec(ctx, `UPDATE transactions SET merchant_key = $2, merchant_name = $3 WHERE id = $1`, id, m.Key, m.Name)
	return err
}

// applyDecision stores an automatic category. A tax tag set by hand survives.
func applyDecision(ctx context.Context, tx pgx.Tx, id uuid.UUID, d decision, at time.Time) error {
	tag := d.TaxTag
	if tag == "" {
		tag = DefaultTaxTag(d.Category)
	}
	_, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = $3, category_confidence = $4,
		category_rule_id = $5, category_model = $6, is_transfer = $7, suggested_category = NULL, needs_review = false,
		tax_tag = CASE WHEN tax_tag_manual THEN tax_tag ELSE $8 END, categorized_at = $9 WHERE id = $1`,
		id, d.Category, string(d.Source), d.Confidence, d.RuleID, nullable(d.Model), d.Transfer, nullable(string(tag)), at)
	return err
}

// applyPending stores the categoriser's decision for a booking that is still pending. The
// categoriser reads its batch, then waits for the embedder and the LLM: a person or the pairing
// may have categorised the booking meanwhile, and their category wins. applied reports whether
// the booking was still pending.
func applyPending(ctx context.Context, tx pgx.Tx, id uuid.UUID, d decision, at time.Time) (applied bool, err error) {
	tag := d.TaxTag
	if tag == "" {
		tag = DefaultTaxTag(d.Category)
	}
	ct, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = $3, category_confidence = $4,
		category_rule_id = $5, category_model = $6, is_transfer = $7, suggested_category = NULL, needs_review = false,
		tax_tag = CASE WHEN tax_tag_manual THEN tax_tag ELSE $8 END, categorized_at = $9
		WHERE id = $1 AND category_source IS NULL AND NOT needs_review AND pre_pair IS NULL`,
		id, d.Category, string(d.Source), d.Confidence, d.RuleID, nullable(d.Model), d.Transfer, nullable(string(tag)), at)
	return ct.RowsAffected() == 1, err
}

// markReview puts a still pending transaction into the review queue, keeping the pipeline's best
// guess (see applyPending).
// The guess's confidence and model are kept with it, so a near miss can be audited.
func markReview(ctx context.Context, tx pgx.Tx, id uuid.UUID, guess decision, at time.Time) error {
	var conf any
	if guess.Category != "" {
		conf = guess.Confidence
	}
	_, err := tx.Exec(ctx, `UPDATE transactions SET needs_review = true, suggested_category = $2, categorized_at = $3,
			category_confidence = $4, category_model = $5
		WHERE id = $1 AND category_source IS NULL AND NOT needs_review AND pre_pair IS NULL`,
		id, nullable(guess.Category), at, conf, nullable(guess.Model))
	return err
}

// applyQueued stores a deterministic decision for a booking waiting in the review queue that no one
// decided meanwhile (see requeue).
func applyQueued(ctx context.Context, tx pgx.Tx, id uuid.UUID, d decision, at time.Time) (bool, error) {
	tag := d.TaxTag
	if tag == "" {
		tag = DefaultTaxTag(d.Category)
	}
	ct, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = $3, category_confidence = $4,
		category_rule_id = $5, category_model = $6, is_transfer = $7, suggested_category = NULL, needs_review = false,
		tax_tag = CASE WHEN tax_tag_manual THEN tax_tag ELSE $8 END, categorized_at = $9
		WHERE id = $1 AND category_source IS NULL AND needs_review AND pre_pair IS NULL`,
		id, d.Category, string(d.Source), d.Confidence, d.RuleID, nullable(d.Model), d.Transfer, nullable(string(tag)), at)
	return ct.RowsAffected() == 1, err
}

func setEmbedding(ctx context.Context, tx pgx.Tx, id uuid.UUID, vec string) error {
	_, err := tx.Exec(ctx, `UPDATE transactions SET embedding = $2::vector WHERE id = $1`, id, vec)
	return err
}

type neighbour struct {
	Category   string
	Similarity float64
}

// nearestLabelled returns the transactions the caller sees that are most similar to id (by its
// stored embedding) and whose category a person or a deterministic rule set: model guesses are no
// evidence.
func nearestLabelled(ctx context.Context, tx pgx.Tx, id uuid.UUID, k int) ([]neighbour, error) {
	rows, err := tx.Query(ctx, `WITH me AS (SELECT embedding FROM transactions WHERE id = $1 AND embedding IS NOT NULL)
		SELECT t.category_key, 1 - (t.embedding <=> me.embedding)
		FROM transactions t, me
		WHERE t.id <> $1 AND t.embedding IS NOT NULL AND vector_dims(t.embedding) = vector_dims(me.embedding)
		  AND t.category_key IS NOT NULL AND t.category_source IN ('user', 'user_rule', 'rule', 'merchant')
		ORDER BY t.embedding <=> me.embedding LIMIT $2`, id, k)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (neighbour, error) {
		var n neighbour
		err := r.Scan(&n.Category, &n.Similarity)
		return n, err
	})
}

// ---- merchants ----

func learnedMerchants(ctx context.Context, tx pgx.Tx) (map[string]learnedMerchant, error) {
	rows, err := tx.Query(ctx, `SELECT key, category_key, source, confidence::float8 FROM finance_merchants
		WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]learnedMerchant{}
	for rows.Next() {
		var key string
		var l learnedMerchant
		if err := rows.Scan(&key, &l.Category, &l.Source, &l.Confidence); err != nil {
			return nil, err
		}
		out[key] = l
	}
	return out, rows.Err()
}

// learnMerchant records what a merchant is. A user's answer replaces anything; a model's answer
// never replaces a user's.
func learnMerchant(ctx context.Context, tx pgx.Tx, sc scope.Scope, m Merchant, category, source string, conf float64) error {
	if intermediaryKey(m.Key) {
		return nil // a wallet's bookings are every kind of purchase: one answer teaches nothing
	}
	_, err := tx.Exec(ctx, `INSERT INTO finance_merchants (owner_id, household_id, key, name, category_key, source, confidence)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (owner_id, key) DO UPDATE SET category_key = EXCLUDED.category_key, source = EXCLUDED.source,
			confidence = EXCLUDED.confidence, name = EXCLUDED.name
		WHERE finance_merchants.source <> 'user' OR EXCLUDED.source = 'user'`,
		sc.UserID, sc.HouseholdID, m.Key, truncate(m.Name, 120), category, source, conf)
	return err
}

// ---- imports ----

func findImport(ctx context.Context, tx pgx.Tx, sum []byte) (Import, error) {
	var im Import
	var skipped []int32
	err := tx.QueryRow(ctx, `SELECT i.id, i.account_id, a.name, i.format, i.filename, i.imported, i.duplicates, i.skipped_old,
		i.skipped_rows, i.created_at
		FROM finance_imports i JOIN accounts a ON a.id = i.account_id WHERE i.owner_id = lh_user_id() AND i.sha256 = $1`, sum).
		Scan(&im.ID, &im.AccountID, &im.AccountName, &im.Format, &im.Filename, &im.Imported, &im.Duplicates, &im.SkippedOld,
			&skipped, &im.CreatedAt)
	for _, x := range skipped {
		im.SkippedRows = append(im.SkippedRows, int(x))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Import{}, ErrNotFound
	}
	return im, err
}

func insertImport(ctx context.Context, tx pgx.Tx, sc scope.Scope, accountID uuid.UUID, format, filename string, sum []byte) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO finance_imports (owner_id, household_id, account_id, format, filename, sha256,
		imported, duplicates) VALUES ($1, $2, $3, $4, $5, $6, 0, 0) RETURNING id`,
		sc.UserID, sc.HouseholdID, accountID, format, truncate(filename, 255), sum).Scan(&id)
	return id, err
}

// storeImportSkips keeps the rows the person left out of a statement file (§9.66).
func storeImportSkips(ctx context.Context, tx pgx.Tx, id uuid.UUID, skip []int) error {
	rows := make([]int32, 0, len(skip))
	for _, x := range skip {
		rows = append(rows, int32(x))
	}
	_, err := tx.Exec(ctx, `UPDATE finance_imports SET skipped_rows = $2 WHERE id = $1`, id, rows)
	return err
}

// storeImportOpening keeps a statement file's opening balance (reconciliation basis «opening»).
func storeImportOpening(ctx context.Context, tx pgx.Tx, id uuid.UUID, st Statement) error {
	if st.Opening == nil || st.OpeningFrom == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE finance_imports SET opening_balance = $2::numeric, opening_from = $3 WHERE id = $1`,
		id, st.Opening.StringFixed(2), *st.OpeningFrom)
	return err
}

func finishImport(ctx context.Context, tx pgx.Tx, id uuid.UUID, imported, dups, skippedOld int) error {
	_, err := tx.Exec(ctx, `UPDATE finance_imports SET imported = $2, duplicates = $3, skipped_old = $4 WHERE id = $1`,
		id, imported, dups, skippedOld)
	return err
}

func listImports(ctx context.Context, tx pgx.Tx, limit int) ([]Import, error) {
	rows, err := tx.Query(ctx, `SELECT i.id, i.account_id, a.name, i.format, i.filename, i.imported, i.duplicates, i.skipped_old, i.created_at
		FROM finance_imports i JOIN accounts a ON a.id = i.account_id WHERE i.owner_id = lh_user_id()
		ORDER BY i.created_at DESC, i.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Import, error) {
		var im Import
		err := r.Scan(&im.ID, &im.AccountID, &im.AccountName, &im.Format, &im.Filename, &im.Imported, &im.Duplicates, &im.SkippedOld, &im.CreatedAt)
		return im, err
	})
}
