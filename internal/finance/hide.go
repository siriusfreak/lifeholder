package finance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Hiding bookings of a shared account from the other member («Скрыть от …», ARCHITECTURE.md §9.99;
// migration 20270203180000_finance_hidden_bookings.sql).
//
// The decision is made at the data level, not in the UI: a hidden booking is a PRIVATE booking
// (transactions.visibility = 'private') on a household account, with hidden_by saying why. The
// standard RLS predicate then keeps it, and everything derived from it, from the other member in
// every reader — the web app, RPC and REST, the assistant and MCP tools, exports, search, every
// module reading through finance's ports and every job running in their scope. The rows derived from
// the booking go private in the same transaction (setTxHidden), as when a whole account is unshared:
// splits, the owner's pairs, stories, links and rejections, the debit watchdog's alert, unlocks,
// derived names and the other modules' rows (Derived: the search index, tasks, cases, tax). Rows the
// other member owns (a pair or a link their own run made between two shared bookings) cannot be
// written from the owner's scope: the household event queues their runs, which drop them.
//
// Who: only the booking's owner (the account owner), only on a shared account that is not a cash
// wallet (a wallet's balance is the sum of its entries, so a hidden entry would change the other
// member's balance). «Показать снова» gives the booking the account's visibility back.
//
// Rules (finance_hide_rules) are the owner's own and always private: no approval of the other
// member, never in their decisions, invisible to them. A new booking of a shared account that matches
// one is stored private from the start (insertTransaction), so there is no moment in which the other
// member could see it; existing bookings are hidden when the rule is made. A booking the owner shows
// again stays shown: rules are applied when a booking arrives and when the rule is made, never
// again later. Removing a rule shows the bookings it hid.
//
// Balance: the account's balance comes from the bank and stays as it is for both. Where the other
// member's figures are checked against that balance — a reconciliation of the shared account they
// makes or reads (bookingsBetween) and net worth walked back from the reported balance — the hidden
// bookings count as an undisclosed private amount: finance_undisclosed_days holds only their sum and
// count per account, day and currency (no ids, names or categories), so their reconciliation agrees
// with the bank and shows no false drift. The bank feed guard (health.go) runs in the owner's scope
// and sees every booking anyway.
//
// Totals: «household» lists and totals are what both members see, so a hidden booking leaves the
// owner's household view too; the owner's «mine» and «all» views are unchanged. Other modules see
// the owner's hidden booking as the owner's private one (port Shared = false, Hidden = true); settle
// counts it as joint money like the rest of the joint account.
//
// From some members only (ADR 0008 §3; migration 20270204150000_finance_hidden_from.sql). In a
// household of more than two the owner may hide a booking from some members and leave it to the
// others: it keeps visibility = 'household' and lists those members in transactions.hidden_from, and
// a RESTRICTIVE policy takes the row away from them in every reader, the previous release's included.
// Hiding from every other member is the private booking above, also when the list names all of them
// (a member who joins later does not see it either); in a household of two a list never exists.
// Everything derived from a booking hidden from some members is private, as for any hidden booking:
// finance reads it as private (scanTransaction; the SQL readers test hidden_by next to visibility:
// "shared" means visibility = 'household' AND hidden_by IS NULL), so its splits, pairs, links,
// stories, search chunks, events, names and the other modules' rows hide it from more members than
// needed, never from fewer. The members who still see it read it as the owner's private booking,
// without the mark; the undisclosed sums are kept per hidden-from member (finance_undisclosed_days.
// member_id, read through a RESTRICTIVE policy), and its history is private (20270204150100).

// HiddenBy says why a booking of a shared account is private.
type HiddenBy string

// Reasons a booking is hidden.
const (
	HiddenByUser HiddenBy = "user"
	HiddenByRule HiddenBy = "rule"
)

// HideRuleField is what a hiding rule compares.
type HideRuleField string

// Hiding rule fields.
const (
	HideMerchant     HideRuleField = "merchant"
	HideCounterparty HideRuleField = "counterparty"
	HideIBAN         HideRuleField = "iban"
)

// HideRuleOp is how a hiding rule compares.
type HideRuleOp string

// Hiding rule comparisons.
const (
	HideEquals   HideRuleOp = "equals"
	HideContains HideRuleOp = "contains"
)

// HideRule is one of the caller's hiding rules.
type HideRule struct {
	ID    uuid.UUID
	Field HideRuleField
	Op    HideRuleOp
	Value string
	Label string
	// HiddenFrom are the members it hides from (empty: everyone else).
	HiddenFrom []uuid.UUID
	Hidden     int // bookings it hides now
	CreatedAt  time.Time
}

// HideRuleInput makes a hiding rule: from one of the caller's bookings (FromTransaction), or from a
// field and value. HiddenFrom are the members to hide from (empty: everyone else).
type HideRuleInput struct {
	FromTransaction *uuid.UUID
	Field           HideRuleField
	Op              HideRuleOp
	Value           string
	Label           string
	HiddenFrom      []uuid.UUID
}

// HideUseCases are what the RPC adapter needs for hiding (Service implements them).
type HideUseCases interface {
	SetTransactionHidden(ctx context.Context, sc scope.Scope, id uuid.UUID, hidden bool) (Transaction, error)
	SetTransactionHiddenFrom(ctx context.Context, sc scope.Scope, id uuid.UUID, from []uuid.UUID) (Transaction, error)
	ListHideRules(ctx context.Context, sc scope.Scope) ([]HideRule, error)
	CreateHideRule(ctx context.Context, sc scope.Scope, in HideRuleInput) (HideRule, int, error)
	DeleteHideRule(ctx context.Context, sc scope.Scope, id uuid.UUID) (int, error)
}

var _ HideUseCases = (*Service)(nil)

// Errors of hiding.
var (
	// ErrHideNotShared: only a booking of a shared account (not a cash wallet) can be hidden.
	ErrHideNotShared = fmt.Errorf("%w: only a booking of a shared account can be hidden", ErrInvalid)
	// ErrHideIntermediary: a rule from a booking paid through PayPal, Klarna & co. without a shop
	// would hide every payment through them.
	ErrHideIntermediary = fmt.Errorf("%w: the booking names only a payment intermediary", ErrInvalid)
	// ErrHideMembers: a booking is hidden from other members of the household only.
	ErrHideMembers = fmt.Errorf("%w: hide from other members of the household only", ErrInvalid)
)

// hiddenAudience normalises the members one of the caller's bookings is to be hidden from: sorted,
// without duplicates, each another member of the household. nil means every other member, which is
// the private booking: an empty list, or one naming all of them (so a household of two never gets a
// list, and a member who joins later does not see the booking either). A member who is not in the
// household is ErrHideMembers, unless lenient (a rule's stored list at import), which leaves them out
// and hides from everyone when nobody is left.
func hiddenAudience(ctx context.Context, tx pgx.Tx, from []uuid.UUID, lenient bool) ([]uuid.UUID, error) {
	if len(from) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE id IS DISTINCT FROM lh_user_id() ORDER BY id`)
	if err != nil {
		return nil, err
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	var out []uuid.UUID
	for _, id := range from {
		if !slices.Contains(others, id) {
			if lenient {
				continue
			}
			return nil, ErrHideMembers
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 || len(out) == len(others) {
		return nil, nil
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}

// uuidList is a list for a uuid[] parameter: never NULL.
func uuidList(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// hideMatch is the SQL predicate of a hiding rule r against a booking t (columns merchant_key,
// merchant_name, counterparty, display_name, counterparty_iban). Rule values are stored lower case
// (iban upper case without spaces).
const hideMatch = `(
	(r.field = 'merchant' AND t.merchant_key <> '' AND (
		(r.op = 'equals' AND t.merchant_key = r.value) OR (r.op = 'contains' AND strpos(t.merchant_key, r.value) > 0)))
	OR (r.field = 'counterparty' AND (
		(r.op = 'equals' AND (lower(t.counterparty) = r.value OR lower(t.display_name) = r.value OR lower(t.merchant_name) = r.value))
		OR (r.op = 'contains' AND (strpos(lower(t.counterparty), r.value) > 0 OR strpos(lower(t.display_name), r.value) > 0
			OR strpos(lower(t.merchant_name), r.value) > 0))))
	OR (r.field = 'iban' AND upper(replace(COALESCE(t.counterparty_iban, ''), ' ', '')) = r.value))`

func normHideValue(f HideRuleField, v string) string {
	v = strings.TrimSpace(strings.ToValidUTF8(v, ""))
	switch f {
	case HideIBAN:
		return strings.ToUpper(strings.ReplaceAll(v, " ", ""))
	case HideMerchant:
		return strings.ToLower(v)
	}
	return strings.ToLower(clean(v))
}

func (f HideRuleField) valid() bool {
	return f == HideMerchant || f == HideCounterparty || f == HideIBAN
}

func (o HideRuleOp) valid() bool { return o == HideEquals || o == HideContains }

// hasHideRules reports whether the caller has any hiding rule.
func hasHideRules(ctx context.Context, tx pgx.Tx) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM finance_hide_rules WHERE owner_id = lh_user_id())`).Scan(&ok)
	return ok, err
}

// hideRuleMatch is the caller's hiding rule matching a booking about to be stored, with the members
// it hides from now (nil: everyone else).
type hideRuleMatch struct {
	ID   uuid.UUID
	From []uuid.UUID
}

// matchHideRule returns the caller's oldest hiding rule matching a booking about to be stored (nil:
// none). The merchant is what the categoriser will derive from the same fields.
func matchHideRule(ctx context.Context, tx pgx.Tx, r RawTransaction) (*hideRuleMatch, error) {
	m, _ := normalizeMerchant(r.Counterparty, r.Purpose)
	var out hideRuleMatch
	var from []uuid.UUID
	err := tx.QueryRow(ctx, `SELECT r.id, r.hidden_from FROM finance_hide_rules r,
			(SELECT $1::text AS merchant_key, $2::text AS merchant_name, $3::text AS counterparty, $3::text AS display_name,
				$4::text AS counterparty_iban) t
		WHERE r.owner_id = lh_user_id() AND `+hideMatch+` ORDER BY r.created_at, r.id LIMIT 1`,
		m.Key, m.Name, truncate(r.Counterparty, 200), r.CounterpartyIBAN).Scan(&out.ID, &from)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if out.From, err = hiddenAudience(ctx, tx, from, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// hiddenRow is a booking setTxHidden changed.
type hiddenRow struct {
	id      uuid.UUID
	account uuid.UUID
	vis     scope.Visibility // what its derived rows have now
}

// derivedTxVis is the SQL visibility of the rows derived from booking t: private while it is hidden,
// also from only some members (ADR 0008 §3).
const derivedTxVis = `CASE WHEN t.hidden_by IS NOT NULL THEN 'private' ELSE t.visibility END`

// setTxHidden hides the caller's bookings ids from the members from (hidden; nil: from everyone else,
// the private booking) or shows them again, with everything derived from them, inside tx. Only the
// caller's own bookings of shared accounts that are not cash wallets change; hiding one already
// hidden from the same members, or showing one not hidden, changes nothing. Hiding one already hidden
// from others changes its members and takes by and rule. It returns the bookings changed. The caller
// publishes (publishHidden).
func (s *Service) setTxHidden(ctx context.Context, tx pgx.Tx, sc scope.Scope, ids []uuid.UUID, hidden bool, by HiddenBy,
	rule *uuid.UUID, from []uuid.UUID) ([]hiddenRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var q string
	if hidden {
		q = `UPDATE transactions t SET visibility = CASE WHEN cardinality($4::uuid[]) = 0 THEN 'private' ELSE 'household' END,
				hidden_by = $2, hidden_rule_id = $3, hidden_from = $4::uuid[]
			FROM accounts a WHERE a.id = t.account_id AND t.id = ANY($1) AND t.owner_id = lh_user_id()
				AND a.visibility = 'household' AND a.kind <> 'cash'
				AND (t.hidden_by IS NULL OR t.hidden_from <> $4::uuid[]
				     OR t.visibility <> CASE WHEN cardinality($4::uuid[]) = 0 THEN 'private' ELSE 'household' END)
			RETURNING t.id, t.account_id`
	} else {
		q = `UPDATE transactions t SET visibility = a.visibility, hidden_by = NULL, hidden_rule_id = NULL, hidden_from = '{}'
			FROM accounts a WHERE a.id = t.account_id AND t.id = ANY($1) AND t.owner_id = lh_user_id()
				AND t.hidden_by IS NOT NULL
			RETURNING t.id, t.account_id`
	}
	args := []any{ids}
	if hidden {
		args = append(args, string(by), rule, uuidList(from))
	}
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	changed, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (hiddenRow, error) {
		var h hiddenRow
		err := r.Scan(&h.id, &h.account)
		return h, err
	})
	if err != nil || len(changed) == 0 {
		return nil, err
	}
	var all []uuid.UUID
	for _, h := range changed {
		all = append(all, h.id)
	}
	// What the derived rows get: private while hidden (from everyone or from some), else the account's.
	rows, err = tx.Query(ctx, `SELECT t.id, `+derivedTxVis+` FROM transactions t WHERE t.id = ANY($1)`, all)
	if err != nil {
		return nil, err
	}
	vis := map[uuid.UUID]scope.Visibility{}
	for rows.Next() {
		var id uuid.UUID
		var v string
		if err := rows.Scan(&id, &v); err != nil {
			rows.Close()
			return nil, err
		}
		vis[id] = scope.Visibility(v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	byVis := map[scope.Visibility][]uuid.UUID{}
	for i := range changed {
		changed[i].vis = vis[changed[i].id]
		byVis[changed[i].vis] = append(byVis[changed[i].vis], changed[i].id)
	}
	// Rows that simply follow their booking.
	for _, q := range []string{
		`UPDATE finance_tx_splits x SET visibility = ` + derivedTxVis + ` FROM transactions t
			WHERE t.id = x.tx_id AND t.id = ANY($1) AND x.visibility <> ` + derivedTxVis,
		`UPDATE finance_tx_split_parts x SET visibility = ` + derivedTxVis + ` FROM transactions t
			WHERE t.id = x.tx_id AND t.id = ANY($1) AND x.visibility <> ` + derivedTxVis,
		`UPDATE finance_debit_alerts x SET visibility = ` + derivedTxVis + ` FROM transactions t
			WHERE t.id = x.transaction_id AND t.id = ANY($1) AND x.visibility <> ` + derivedTxVis,
		`UPDATE finance_tx_unlocks x SET visibility = ` + derivedTxVis + ` FROM transactions t
			WHERE t.id = x.tx_id AND t.id = ANY($1) AND x.owner_id = lh_user_id() AND x.visibility <> ` + derivedTxVis,
	} {
		if _, err := tx.Exec(ctx, q, all); err != nil {
			return nil, err
		}
	}
	if hidden {
		// What links a hidden booking to anything goes private at once (the caller's own rows; the
		// other member's are dropped by their runs, which the household event queues). Showing it
		// again leaves these to the runs, which make them household where both ends are.
		for _, q := range []string{
			`UPDATE finance_tx_split_labels SET visibility = 'private'
				WHERE tx_id = ANY($1) AND owner_id = lh_user_id() AND visibility <> 'private'`,
			`UPDATE finance_tx_pairs SET visibility = 'private'
				WHERE (a_tx_id = ANY($1) OR b_tx_id = ANY($1)) AND owner_id = lh_user_id() AND visibility <> 'private'`,
			`UPDATE finance_story_members SET visibility = 'private'
				WHERE owner_id = lh_user_id() AND visibility <> 'private'
				  AND (tx_id = ANY($1) OR anchor_tx_id = ANY($1) OR story_id IN (
				      SELECT story_id FROM finance_story_members WHERE tx_id = ANY($1)))`,
			`UPDATE evidence_links SET visibility = 'private'
				WHERE owner_id = lh_user_id() AND visibility <> 'private'
				  AND ((to_kind = 'transaction' AND to_id = ANY($1)) OR (from_kind = 'transaction' AND from_id = ANY($1)))`,
			`UPDATE finance_link_rejections SET visibility = 'private'
				WHERE owner_id = lh_user_id() AND visibility <> 'private' AND (a_id = ANY($1) OR b_id = ANY($1))`,
		} {
			if _, err := tx.Exec(ctx, q, all); err != nil {
				return nil, err
			}
		}
	}
	// Derived names depend on visibility (a shared booking is named only from shared ones).
	if _, err := refreshNames(ctx, tx, s.publisher, sc); err != nil {
		return nil, err
	}
	for vis, ids := range byVis {
		for _, d := range s.cfg.Derived {
			if err := d.SetSubjectsVisibility(ctx, tx, SubjectTransaction, ids, vis); err != nil {
				return nil, err
			}
		}
	}
	return changed, nil
}

// publishHidden tells the household that the accounts of the changed bookings changed, as
// unsharing does: the other member's lists and totals refresh, and every module re-derives what it
// keeps from bookings (each member's pairing run, which drops what the other member's own rows
// still say about a hidden booking; subscriptions, fees, settle, budgets, net worth, …). The event
// names the account only.
func (s *Service) publishHidden(ctx context.Context, tx pgx.Tx, changed []hiddenRow) error {
	seen := map[uuid.UUID]bool{}
	for _, h := range changed {
		if seen[h.account] {
			continue
		}
		seen[h.account] = true
		a, err := getAccount(ctx, tx, h.account, false)
		if err != nil {
			return err
		}
		if err := s.publish(ctx, tx, accountSubject(a), KindAccountUpdated, "user", map[string]any{"change": "hidden"}); err != nil {
			return err
		}
	}
	return nil
}

// SetTransactionHidden hides one of the caller's bookings of a shared account from every other
// member, or shows it again.
func (s *Service) SetTransactionHidden(ctx context.Context, sc scope.Scope, id uuid.UUID, hidden bool) (Transaction, error) {
	return s.setTransactionHidden(ctx, sc, id, hidden, nil)
}

// SetTransactionHiddenFrom hides one of the caller's bookings of a shared account from the members
// from (empty, or all of them: from everyone else), or changes whom a hidden one is hidden from.
func (s *Service) SetTransactionHiddenFrom(ctx context.Context, sc scope.Scope, id uuid.UUID, from []uuid.UUID) (Transaction, error) {
	return s.setTransactionHidden(ctx, sc, id, true, from)
}

func (s *Service) setTransactionHidden(ctx context.Context, sc scope.Scope, id uuid.UUID, hidden bool, from []uuid.UUID) (Transaction, error) {
	var out Transaction
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := getTransactionForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if t.OwnerID != sc.UserID {
			return ErrForbidden
		}
		var audience []uuid.UUID
		if hidden {
			if audience, err = hiddenAudience(ctx, tx, from, false); err != nil {
				return err
			}
		}
		if hidden && (t.HiddenBy == "" || !slices.Equal(t.HiddenFrom, audience)) {
			a, err := getAccount(ctx, tx, t.AccountID, false)
			if err != nil {
				return err
			}
			if a.Visibility != scope.Household || a.Kind == KindCash {
				return ErrHideNotShared
			}
		}
		changed, err := s.setTxHidden(ctx, tx, sc, []uuid.UUID{id}, hidden, HiddenByUser, nil, audience)
		if err != nil {
			return err
		}
		if err := s.publishHidden(ctx, tx, changed); err != nil {
			return err
		}
		out, err = getTransaction(ctx, tx, id)
		return err
	})
	return out, err
}

const hideRuleColumns = `r.id, r.field, r.op, r.value, r.label, r.created_at,
	(SELECT count(*) FROM transactions t WHERE t.hidden_rule_id = r.id), r.hidden_from`

func scanHideRule(row pgx.Row) (HideRule, error) {
	var r HideRule
	var field, op string
	err := row.Scan(&r.ID, &field, &op, &r.Value, &r.Label, &r.CreatedAt, &r.Hidden, &r.HiddenFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	r.Field, r.Op = HideRuleField(field), HideRuleOp(op)
	return r, err
}

// ListHideRules returns the caller's hiding rules, newest first.
func (s *Service) ListHideRules(ctx context.Context, sc scope.Scope) ([]HideRule, error) {
	var out []HideRule
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+hideRuleColumns+` FROM finance_hide_rules r
			WHERE r.owner_id = lh_user_id() ORDER BY r.created_at DESC, r.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanHideRule(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// hideRuleFromTx is the rule «hide everything paid to this one» of a booking: its merchant, else
// its counterparty IBAN, else its name.
func hideRuleFromTx(t Transaction) (HideRuleInput, error) {
	name := t.DisplayName
	if t.MerchantName != "" {
		name = t.MerchantName
	}
	switch {
	case t.MerchantKey != "" && !intermediaryKey(t.MerchantKey):
		return HideRuleInput{Field: HideMerchant, Op: HideEquals, Value: t.MerchantKey, Label: name}, nil
	case t.MerchantKey != "" && intermediaryKey(t.MerchantKey):
		return HideRuleInput{}, ErrHideIntermediary
	case strings.TrimSpace(t.CounterpartyIBAN) != "":
		return HideRuleInput{Field: HideIBAN, Op: HideEquals, Value: t.CounterpartyIBAN, Label: name}, nil
	case strings.TrimSpace(t.Counterparty) != "":
		return HideRuleInput{Field: HideCounterparty, Op: HideEquals, Value: t.Counterparty, Label: name}, nil
	}
	return HideRuleInput{}, fmt.Errorf("%w: the booking names no one to hide", ErrInvalid)
}

// CreateHideRule makes one of the caller's hiding rules (or finds the same one, which takes the new
// members) and hides the caller's matching bookings of shared accounts from its members (empty: from
// everyone else); the bookings the rule hid before take its members too. hidden is how many bookings
// it hid or re-hid now.
func (s *Service) CreateHideRule(ctx context.Context, sc scope.Scope, in HideRuleInput) (rule HideRule, hidden int, err error) {
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if in.FromTransaction != nil {
			t, err := getTransaction(ctx, tx, *in.FromTransaction)
			if err != nil {
				return err
			}
			if t.OwnerID != sc.UserID {
				return ErrForbidden
			}
			label, from := in.Label, in.HiddenFrom
			if in, err = hideRuleFromTx(t); err != nil {
				return err
			}
			if strings.TrimSpace(label) != "" {
				in.Label = label
			}
			in.HiddenFrom = from
		}
		audience, err := hiddenAudience(ctx, tx, in.HiddenFrom, false)
		if err != nil {
			return err
		}
		if in.Op == "" {
			in.Op = HideEquals
		}
		if !in.Field.valid() || !in.Op.valid() {
			return fmt.Errorf("%w: field or op", ErrInvalid)
		}
		value := normHideValue(in.Field, in.Value)
		if value == "" || len([]rune(value)) > 120 {
			return fmt.Errorf("%w: value", ErrInvalid)
		}
		if in.Field == HideMerchant && intermediaryKey(value) {
			return ErrHideIntermediary
		}
		if in.Field == HideCounterparty && in.Op == HideContains && len([]rune(value)) < 3 {
			return fmt.Errorf("%w: value too short", ErrInvalid)
		}
		label := truncate(strings.TrimSpace(in.Label), 120)
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO finance_hide_rules (owner_id, household_id, field, op, value, label, hidden_from)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
				ON CONFLICT (owner_id, field, op, value) DO UPDATE SET label = CASE WHEN EXCLUDED.label <> '' THEN EXCLUDED.label
					ELSE finance_hide_rules.label END, hidden_from = EXCLUDED.hidden_from
				RETURNING id`, sc.UserID, sc.HouseholdID, string(in.Field), string(in.Op), value, label,
			uuidList(audience)).Scan(&id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT t.id FROM transactions t JOIN accounts a ON a.id = t.account_id
			JOIN finance_hide_rules r ON r.id = $1
			WHERE t.owner_id = lh_user_id() AND a.visibility = 'household' AND a.kind <> 'cash'
			  AND (t.hidden_rule_id = r.id OR (t.hidden_by IS NULL AND `+hideMatch+`))`, id)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		changed, err := s.setTxHidden(ctx, tx, sc, ids, true, HiddenByRule, &id, audience)
		if err != nil {
			return err
		}
		hidden = len(changed)
		if err := s.publishHidden(ctx, tx, changed); err != nil {
			return err
		}
		rule, err = scanHideRule(tx.QueryRow(ctx, `SELECT `+hideRuleColumns+` FROM finance_hide_rules r WHERE r.id = $1`, id))
		return err
	})
	return rule, hidden, err
}

// DeleteHideRule removes one of the caller's hiding rules and shows the bookings it hid. shown is
// how many.
func (s *Service) DeleteHideRule(ctx context.Context, sc scope.Scope, id uuid.UUID) (shown int, err error) {
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT owner_id FROM finance_hide_rules WHERE id = $1 FOR UPDATE`, id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM transactions WHERE hidden_rule_id = $1 AND owner_id = lh_user_id()`, id)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		changed, err := s.setTxHidden(ctx, tx, sc, ids, false, "", nil, nil)
		if err != nil {
			return err
		}
		shown = len(changed)
		if err := s.publishHidden(ctx, tx, changed); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM finance_hide_rules WHERE id = $1`, id)
		return err
	})
	return shown, err
}

// syncUndisclosed rebuilds the undisclosed sums of one of the caller's accounts after its sharing
// changed: none while it is private, the hidden bookings' per day while it is shared.
func syncUndisclosed(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM finance_undisclosed_days WHERE account_id = $1 AND owner_id = lh_user_id()`,
		accountID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `SELECT finance_undisclosed_refresh(x.account_id, x.booking_date, x.currency)
		FROM (SELECT DISTINCT account_id, booking_date, currency::text AS currency FROM transactions
			WHERE account_id = $1 AND hidden_by IS NOT NULL AND owner_id = lh_user_id()) x`, accountID)
	return err
}

// undisclosedBetween is the sum and count of the bookings of a shared account that its owner hid
// from the caller, dated after from (nil: from the first) up to to inclusive, in the account's
// currency. Zero for the owner, who sees those bookings themselves. The cells of bookings hidden from
// other members only are not visible to the caller (finance_undisclosed_days_member): the caller
// sees those bookings.
func undisclosedBetween(ctx context.Context, tx pgx.Tx, acct Account, from *time.Time, to time.Time) (decimal.Decimal, int, error) {
	var sum string
	var n int
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(amount), 0)::text, COALESCE(sum(bookings), 0)::int FROM finance_undisclosed_days
		WHERE account_id = $1 AND currency = $2 AND ($3::date IS NULL OR day > $3::date) AND day <= $4::date
		  AND owner_id <> lh_user_id()`, acct.ID, acct.Currency, from, to).Scan(&sum, &n)
	if err != nil {
		return decimal.Decimal{}, 0, err
	}
	d, err := parseDecimal(sum)
	return d, n, err
}
