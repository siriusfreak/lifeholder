package finance

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- rules ----

const ruleColumns = `r.id, r.owner_id, r.household_id, r.visibility, r.name, r.field, r.op, r.value, r.amount_min::text,
	r.amount_max::text, r.direction, r.account_id, r.category_key, r.tax_tag, r.status, r.priority, r.hits, r.applied_at,
	r.created_at, COALESCE(a.name, '')`

// ruleFrom joins the account a rule names when the caller sees it (RLS hides the other member's
// private one).
const ruleFrom = ` FROM finance_rules r LEFT JOIN accounts a ON a.id = r.account_id`

func scanRule(row pgx.Row) (Rule, error) {
	var r Rule
	var vis, field, op, dir, status string
	var tag, lo, hi *string
	err := row.Scan(&r.ID, &r.OwnerID, &r.HouseholdID, &vis, &r.Name, &field, &op, &r.Value, &lo, &hi, &dir, &r.AccountID,
		&r.CategoryKey, &tag, &status, &r.Priority, &r.Hits, &r.AppliedAt, &r.CreatedAt, &r.AccountName)
	if errors.Is(err, pgx.ErrNoRows) {
		return Rule{}, ErrNotFound
	}
	if err != nil {
		return Rule{}, err
	}
	r.Visibility, r.Field, r.Op, r.Direction, r.Status, r.TaxTag = scope.Visibility(vis), RuleField(field), RuleOp(op),
		RuleDirection(dir), RuleStatus(status), TaxTag(deref(tag))
	if r.AmountMin, err = optDecimal(lo); err != nil {
		return Rule{}, err
	}
	if r.AmountMax, err = optDecimal(hi); err != nil {
		return Rule{}, err
	}
	return r, nil
}

func optDecimal(s *string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func decimalArg(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.StringFixed(2)
}

func collectRules(rows pgx.Rows, err error) ([]Rule, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// listRules returns the visible rules but dismissed suggestions: suggestions first, then by
// owner and priority.
func listRules(ctx context.Context, tx pgx.Tx) ([]Rule, error) {
	return collectRules(tx.Query(ctx, `SELECT `+ruleColumns+ruleFrom+`
		WHERE r.status <> 'dismissed'
		ORDER BY r.status = 'suggested' DESC, r.owner_id = lh_user_id() DESC, r.priority, r.created_at DESC, r.id`))
}

func activeRules(ctx context.Context, tx pgx.Tx) ([]Rule, error) {
	return collectRules(tx.Query(ctx, `SELECT `+ruleColumns+ruleFrom+` WHERE r.status = 'active'`))
}

func getRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Rule, error) {
	return scanRule(tx.QueryRow(ctx, `SELECT `+ruleColumns+ruleFrom+` WHERE r.id = $1`, id))
}

// sameMatch is the rule's identity for duplicates (finance_rules_match_idx).
const sameMatch = `owner_id = $1 AND field = $2 AND op = $3 AND lower(value) = lower($4) AND direction = $5
	AND amount_min IS NOT DISTINCT FROM $6::numeric AND amount_max IS NOT DISTINCT FROM $7::numeric
	AND account_id IS NOT DISTINCT FROM $8::uuid`

// insertRule creates a rule; a rule with the same match already owned by the caller is returned
// instead (created false).
func insertRule(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule) (Rule, bool, error) {
	if r.Direction == "" {
		r.Direction = DirAny
	}
	if r.Priority == 0 {
		r.Priority = defaultPriority
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO finance_rules (owner_id, household_id, visibility, field, op, value, direction,
		amount_min, amount_max, account_id, category_key, tax_tag, status, name, priority)
		VALUES ($1, $9, $10, $2, $3, $4, $5, $6::numeric, $7::numeric, $8::uuid, $11, $12, $13, $14, $15)
		ON CONFLICT DO NOTHING RETURNING id`,
		sc.UserID, string(r.Field), string(r.Op), r.Value, string(r.Direction), decimalArg(r.AmountMin), decimalArg(r.AmountMax),
		r.AccountID, sc.HouseholdID, string(r.Visibility), r.CategoryKey, nullable(string(r.TaxTag)), string(r.Status),
		truncate(r.Name, 80), r.Priority).Scan(&id)
	if err == nil {
		out, err := getRule(ctx, tx, id)
		return out, true, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Rule{}, false, err
	}
	err = tx.QueryRow(ctx, `SELECT id FROM finance_rules WHERE `+sameMatch, sc.UserID, string(r.Field), string(r.Op), r.Value,
		string(r.Direction), decimalArg(r.AmountMin), decimalArg(r.AmountMax), r.AccountID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Rule{}, false, ErrNotFound
	}
	if err != nil {
		return Rule{}, false, err
	}
	out, err := getRule(ctx, tx, id)
	return out, false, err
}

// ErrRuleExists: another rule of the caller has the same conditions.
var ErrRuleExists = errors.New("finance: a rule with these conditions exists")

// updateRuleRow stores every editable column of r (the caller's own rule).
func updateRuleRow(ctx context.Context, tx pgx.Tx, r Rule) error {
	var other uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM finance_rules WHERE `+sameMatch+` AND id <> $9`, r.OwnerID, string(r.Field),
		string(r.Op), r.Value, string(r.Direction), decimalArg(r.AmountMin), decimalArg(r.AmountMax), r.AccountID, r.ID).Scan(&other)
	switch {
	case err == nil:
		return ErrRuleExists
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE finance_rules SET visibility = $2, name = $3, field = $4, op = $5, value = $6, direction = $7,
		amount_min = $8::numeric, amount_max = $9::numeric, account_id = $10::uuid, category_key = $11, tax_tag = $12,
		status = $13, priority = $14 WHERE id = $1 AND owner_id = lh_user_id()`,
		r.ID, string(r.Visibility), truncate(r.Name, 80), string(r.Field), string(r.Op), r.Value, string(r.Direction),
		decimalArg(r.AmountMin), decimalArg(r.AmountMax), r.AccountID, r.CategoryKey, nullable(string(r.TaxTag)),
		string(r.Status), r.Priority)
	return err
}

func setRulePriority(ctx context.Context, tx pgx.Tx, id uuid.UUID, p int) error {
	_, err := tx.Exec(ctx, `UPDATE finance_rules SET priority = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, p)
	return err
}

func markRuleApplied(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE finance_rules SET applied_at = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, at)
	return err
}

func deleteRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM finance_rules WHERE id = $1`, id)
	return err
}

func countRuleHits(ctx context.Context, tx pgx.Tx, hits map[uuid.UUID]int) error {
	for id, n := range hits {
		// Only the owner's own rules: a household rule of the spouse is not ours to update.
		if _, err := tx.Exec(ctx, `UPDATE finance_rules SET hits = hits + $2 WHERE id = $1 AND owner_id = lh_user_id()`,
			id, n); err != nil {
			return err
		}
	}
	return nil
}

// ruleTarget is a booking a rule may be tested against: its match input and what it has now.
type ruleTarget struct {
	candidate
	Vis         scope.Visibility
	Date        time.Time
	Currency    string
	Name        string
	AccountName string
	Category    string
	Source      CategorySource
	Review      bool
	Paired      bool // the pairing set it (pre_pair) or it is a pair's transfer: never overwritten
	RuleID      *uuid.UUID
	Transfer    bool // is_transfer
	// ForeignRule: a rule the caller does not own set the category (the other member's, possibly
	// private and hidden, or a deleted one).
	ForeignRule bool
}

// ownerDecided reports whether the booking of another member (not me) carries its owner's
// decision a household rule of mine must not overwrite: a transfer (only the owner changes that)
// or a category the owner's (or a deleted) rule set — in the import the owner's rules run first.
func (t ruleTarget) ownerDecided(me uuid.UUID) bool {
	return t.OwnerID != me && (t.Transfer || t.ForeignRule)
}

// protected reports whether a rule must leave the booking alone: a person's category, the
// pairing's, the stories run's (a reimbursement, a P2P reversal: §9.17), or a transfer between own
// accounts (own IBAN).
func (t ruleTarget) protected() bool {
	return t.Paired || t.Source == SourceUser || t.Source == SourcePair || t.Source == SourceStory || t.Source == SourceSplit ||
		(t.Source == SourceHardRule && Top(t.Category) == "transfers") || t.Category == "transfers.duplicate"
}

// maxRuleTargets bounds what one preview or application scans.
const maxRuleTargets = 20000

// ruleTargets returns the bookings a rule of visibility vis may categorise for the caller: their
// own, plus (a household rule) the other member's shared ones, which both may categorise.
func ruleTargets(ctx context.Context, tx pgx.Tx, vis scope.Visibility, onlyReview bool) ([]ruleTarget, error) {
	rows, err := tx.Query(ctx, `SELECT t.id, t.owner_id, t.account_id, t.amount::text, t.counterparty,
		COALESCE(t.counterparty_iban, ''), COALESCE(t.creditor_id, ''), t.purpose, COALESCE(t.bank_tx_code, ''), t.merchant_key,
		t.merchant_name, CASE WHEN t.hidden_by IS NOT NULL THEN 'private' ELSE t.visibility END, t.booking_date, t.currency,
		t.display_name, a.name, COALESCE(t.category_key, ''),
		COALESCE(t.category_source, ''), t.needs_review, t.pre_pair IS NOT NULL, t.category_rule_id, t.is_transfer,
		COALESCE(t.category_source = 'user_rule', false) AND NOT EXISTS (SELECT 1 FROM finance_rules fr
			WHERE fr.id = t.category_rule_id AND fr.owner_id = lh_user_id())
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE (t.owner_id = lh_user_id() OR ($1 = 'household' AND t.visibility = 'household' AND t.hidden_by IS NULL))
		  AND (NOT $2 OR t.needs_review)
		ORDER BY t.booking_date DESC, t.id LIMIT $3`, string(vis), onlyReview, maxRuleTargets)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ruleTarget
	for rows.Next() {
		var t ruleTarget
		var amount, v, src string
		if err := rows.Scan(&t.ID, &t.OwnerID, &t.AccountID, &amount, &t.Counterparty, &t.CounterpartyIBAN, &t.CreditorID,
			&t.Purpose, &t.BankTxCode, &t.Merchant.Key, &t.Merchant.Name, &v, &t.Date, &t.Currency, &t.Name, &t.AccountName,
			&t.Category, &src, &t.Review, &t.Paired, &t.RuleID, &t.Transfer, &t.ForeignRule); err != nil {
			return nil, err
		}
		if t.Amount, err = parseDecimal(amount); err != nil {
			return nil, err
		}
		t.HasMerchant = t.Merchant.Key != ""
		t.Vis, t.Source = scope.Visibility(v), CategorySource(src)
		out = append(out, t)
	}
	return out, rows.Err()
}

// applyRuleDecision stores a rule's category on a booking unless a person or the pairing set it
// meanwhile. The other member's shared booking keeps its transfer flag (only its owner changes
// that), and is left alone when it is a transfer or its category came from a rule the caller does
// not own (ruleTarget.ownerDecided). applied reports whether the row changed.
func applyRuleDecision(ctx context.Context, tx pgx.Tx, id uuid.UUID, d decision, at time.Time) (bool, error) {
	tag := d.TaxTag
	if tag == "" {
		tag = DefaultTaxTag(d.Category)
	}
	ct, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = $3, category_confidence = $4,
		category_rule_id = $5, category_model = NULL,
		is_transfer = CASE WHEN owner_id = lh_user_id() THEN $6 ELSE is_transfer END,
		suggested_category = NULL, needs_review = false,
		tax_tag = CASE WHEN tax_tag_manual THEN tax_tag ELSE $7 END, categorized_at = $8
		WHERE id = $1 AND pre_pair IS NULL AND category_source IS DISTINCT FROM 'user'
		  AND category_source IS DISTINCT FROM 'pair' AND category_source IS DISTINCT FROM 'story'
		  AND category_source IS DISTINCT FROM 'split'
		  AND NOT COALESCE(category_source = 'rule' AND category_key LIKE 'transfers.%', false)
		  AND category_key IS DISTINCT FROM 'transfers.duplicate'
		  AND (category_key, category_source, category_rule_id) IS DISTINCT FROM ($2, $3, $5)
		  AND (owner_id = lh_user_id() OR (NOT is_transfer
		       AND NOT (COALESCE(category_source = 'user_rule', false) AND NOT EXISTS (SELECT 1 FROM finance_rules fr
		           WHERE fr.id = transactions.category_rule_id AND fr.owner_id = lh_user_id()))))`,
		id, d.Category, string(d.Source), d.Confidence, d.RuleID, d.Transfer, nullable(string(tag)), at)
	return ct.RowsAffected() == 1, err
}
