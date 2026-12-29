package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// finance_plan_merchant_rule (AGENT-FIRST §3.2, Этап 3): a categorisation rule for a merchant, or
// the merchant on «never guess automatically», as a plan. A rule decides the merchant's future
// bookings, so it is C3: the person applies it in the app, one at a time, and a household rule
// needs the spouse's approval too (the server's class). Applying it is the page's «create rule»
// (the review queue, or with apply_to_existing every booking the rule may categorise); the
// preview is the rule's own preview (what it matches and why a booking keeps its category) plus
// the bookings it changes now. The revert sets those bookings back while the rule's category is
// still theirs and removes the rule (or, when the plan only took over a rule with the same
// conditions, gives that rule its old settings back).

// ActionMerchantRule is the kind of the merchant rule action.
const ActionMerchantRule = "finance.merchant_rule"

// ToolPlanMerchantRule plans it.
const ToolPlanMerchantRule = "finance_plan_merchant_rule"

// Merchant rule kinds.
const (
	MerchantRule   = "rule"
	MerchantNoAuto = "no_auto"
)

// MerchantRuleParams are the action's parameters.
type MerchantRuleParams struct {
	Kind            string        `json:"kind"`
	Field           RuleField     `json:"field"`
	Op              RuleOp        `json:"op,omitempty"`
	Value           string        `json:"value"`
	Category        string        `json:"category,omitempty"`
	TaxTag          TaxTag        `json:"tax_tag,omitempty"`
	Direction       RuleDirection `json:"direction,omitempty"`
	ApplyToExisting bool          `json:"apply_to_existing,omitempty"`
	Shared          bool          `json:"shared,omitempty"`
}

// rule is the rule the params describe, validated.
func (p MerchantRuleParams) rule() (Rule, error) {
	if p.Op == "" {
		p.Op = OpEquals
	}
	if p.Op != OpEquals && p.Op != OpContains {
		return Rule{}, fmt.Errorf("%w: a planned rule matches with equals or contains", ErrInvalid)
	}
	if p.Field == FieldAny {
		return Rule{}, fmt.Errorf("%w: rule field", ErrInvalid)
	}
	vis := scope.Private
	if p.Shared {
		vis = scope.Household
	}
	r, err := validateRule(Rule{Field: p.Field, Op: p.Op, Value: p.Value, Direction: p.Direction, CategoryKey: p.Category,
		TaxTag: p.TaxTag, Visibility: vis, Status: RuleActive})
	if err != nil {
		return Rule{}, err
	}
	if r.Field == FieldMerchant && intermediaryKey(r.Value) {
		return Rule{}, fmt.Errorf("%w: %s books every shop under its own name: categorise its bookings one by one", ErrInvalid, r.Value)
	}
	return r, nil
}

func (p MerchantRuleParams) noAuto() (ScopeKey, error) {
	if p.Field != FieldMerchant && p.Field != FieldCounterparty {
		return ScopeKey{}, fmt.Errorf("%w: never guess takes a merchant or a counterparty", ErrInvalid)
	}
	v := clean(p.Value)
	if p.Field == FieldMerchant {
		v = merchantKey(v)
	}
	if v == "" || len([]rune(v)) > 200 {
		return ScopeKey{}, fmt.Errorf("%w: value", ErrInvalid)
	}
	return ScopeKey{Field: p.Field, Value: v, Label: truncate(clean(p.Value), 200)}, nil
}

func (p MerchantRuleParams) check() error {
	switch p.Kind {
	case MerchantRule:
		_, err := p.rule()
		return err
	case MerchantNoAuto:
		_, err := p.noAuto()
		return err
	}
	return fmt.Errorf("%w: kind is rule or no_auto", ErrInvalid)
}

// RuleChange is one booking the rule categorised.
type RuleChange struct {
	TransactionID  uuid.UUID `json:"transaction_id"`
	BeforeCategory string    `json:"before_category"`
	AfterCategory  string    `json:"after_category"`
	Visibility     string    `json:"visibility"`
}

// RuleDef is the rule (or entry) the plan makes, as the card shows it; Before is the rule with the
// same conditions the plan takes over (category, visibility).
type RuleDef struct {
	Kind       string    `json:"kind"`
	Field      RuleField `json:"field"`
	Op         RuleOp    `json:"op,omitempty"`
	Value      string    `json:"value"`
	Category   string    `json:"category,omitempty"`
	TaxTag     TaxTag    `json:"tax_tag,omitempty"`
	Visibility string    `json:"visibility"`
	// Existed: a rule (or entry) with these conditions was there already.
	Existed        bool   `json:"existed"`
	BeforeCategory string `json:"before_category,omitempty"`
	BeforeStatus   string `json:"before_status,omitempty"`
}

// RulePreviewOut is the rule's preview over the bookings it may categorise (not part of the
// plan's digest: it is what the rule matches, not what it changes).
type RulePreviewOut struct {
	Matches   int             `json:"matches"`
	Change    int             `json:"change"`
	Same      int             `json:"same"`
	Protected int             `json:"protected"`
	Shadowed  int             `json:"shadowed"`
	Sample    []RulePreviewTx `json:"sample"`
}

// RulePreviewTx is one booking of the preview.
type RulePreviewTx struct {
	ID       uuid.UUID `json:"id"`
	Date     string    `json:"date"`
	Amount   string    `json:"amount"`
	Currency string    `json:"currency"`
	Category string    `json:"category,omitempty"`
	Outcome  string    `json:"outcome"`
}

// MerchantRuleResult is the action's result: changes (the digest) are the rule and the bookings it
// categorised; RuleID and Restore are what the revert needs.
type MerchantRuleResult struct {
	Changes struct {
		Rule     RuleDef      `json:"rule"`
		Bookings []RuleChange `json:"bookings"`
	} `json:"changes"`
	Preview RulePreviewOut `json:"preview"`
	RuleID  uuid.UUID      `json:"rule_id,omitempty"`
	// PrevRule is the rule row the plan took over (finance_rules as JSON); empty when it made one.
	PrevRule json.RawMessage `json:"prev_rule,omitempty"`
	// Restore is each changed booking's category columns before.
	Restore map[string]json.RawMessage `json:"restore,omitempty"`
}

// MerchantRuleAction makes the rule in the proposal owner's scope and transaction.
type MerchantRuleAction struct{ svc *Service }

var (
	_ actions.Action      = MerchantRuleAction{}
	_ actions.DryRunner   = MerchantRuleAction{}
	_ actions.Differ      = MerchantRuleAction{}
	_ actions.DiffSpecer  = MerchantRuleAction{}
	_ actions.RiskClasser = MerchantRuleAction{}
)

// Kind implements actions.Action.
func (MerchantRuleAction) Kind() string { return ActionMerchantRule }

// DryRunSafe implements actions.DryRunner: database rows and events only.
func (MerchantRuleAction) DryRunSafe() {}

// BaseRisk implements actions.RiskClasser: a rule decides the future (AGENT-FIRST §1.2, C3).
func (MerchantRuleAction) BaseRisk() actions.Risk { return actions.RiskC3 }

// DiffSpec implements actions.DiffSpecer. The rule's own row has no id yet (the dry run's rule is
// rolled back); Diff marks a household rule shared itself, so an unmarked one is the author's
// private rule, and a «never guess» entry is always private.
func (MerchantRuleAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "finance_rule", Private: true}
}

// ParamsSchema implements actions.Action.
func (MerchantRuleAction) ParamsSchema() json.RawMessage {
	keys := make([]string, len(Categories))
	for i, cat := range Categories {
		keys[i] = cat.Key
	}
	tags := make([]string, len(AllTaxTags))
	for i, t := range AllTaxTags {
		tags[i] = string(t)
	}
	k, _ := json.Marshal(keys)
	t, _ := json.Marshal(tags)
	return json.RawMessage(`{"type":"object","required":["kind","field","value"],"additionalProperties":false,"properties":{
		"kind":{"type":"string","enum":["rule","no_auto"]},
		"field":{"type":"string","enum":["merchant","counterparty","purpose","iban","creditor_id"]},
		"op":{"type":"string","enum":["equals","contains"]},
		"value":{"type":"string","minLength":1,"maxLength":120},
		"category":{"type":"string","enum":` + string(k) + `},"tax_tag":{"type":"string","enum":` + string(t) + `},
		"direction":{"type":"string","enum":["any","debit","credit"]},
		"apply_to_existing":{"type":"boolean"},"shared":{"type":"boolean"}}}`)
}

// Execute implements actions.Action. A second run finds the rule there (taken over, its category
// already the rule's) and the bookings categorised: nothing more changes.
func (a MerchantRuleAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p MerchantRuleParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	var res MerchantRuleResult
	res.Changes.Bookings = []RuleChange{}
	res.Preview.Sample = []RulePreviewTx{}
	if p.Kind == MerchantNoAuto {
		key, _ := p.noAuto()
		had, err := hasNoAuto(ctx, run.Tx, key)
		if err != nil {
			return nil, err
		}
		res.Changes.Rule = RuleDef{Kind: MerchantNoAuto, Field: key.Field, Value: key.Value, Visibility: string(scope.Private), Existed: had}
		if err := noAutoPreview(ctx, run.Tx, key, &res.Preview); err != nil {
			return nil, err
		}
		if !had {
			if err := setNoAuto(ctx, run.Tx, run.Scope, key, true); err != nil {
				return nil, err
			}
		}
		return json.Marshal(res)
	}
	r, _ := p.rule()
	def := RuleDef{Kind: MerchantRule, Field: r.Field, Op: r.Op, Value: r.Value, Category: r.CategoryKey, TaxTag: r.TaxTag,
		Visibility: string(r.Visibility)}
	var prev json.RawMessage
	err := run.Tx.QueryRow(ctx, `SELECT to_jsonb(fr) FROM finance_rules fr WHERE `+sameMatch, run.Scope.UserID, string(r.Field),
		string(r.Op), r.Value, string(r.Direction), decimalArg(nil), decimalArg(nil), nil).Scan(&prev)
	switch {
	case err == nil:
		var old struct {
			Category string `json:"category_key"`
			Status   string `json:"status"`
		}
		_ = json.Unmarshal(prev, &old)
		def.Existed, def.BeforeCategory, def.BeforeStatus = true, old.Category, old.Status
		res.PrevRule = prev
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	// The preview first, over the bookings as they are (an edited rule takes its own id's place).
	probe := r
	probe.ID, probe.OwnerID = uuid.New(), run.Scope.UserID
	if err := rulePreview(ctx, run.Tx, run.Scope, probe, &res.Preview); err != nil {
		return nil, err
	}
	out, _, err := upsertRule(ctx, run.Tx, run.Scope, r)
	if err != nil {
		return nil, err
	}
	res.RuleID, res.Restore = out.ID, map[string]json.RawMessage{}
	vis := map[uuid.UUID]string{}
	changed, err := a.svc.applyRuleIDs(ctx, run.Tx, run.Scope, out, !p.ApplyToExisting, func(ids []uuid.UUID) error {
		rows, err := run.Tx.Query(ctx, `SELECT id, CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END,
			jsonb_build_object('category_key', category_key,
			'category_source', category_source, 'category_confidence', category_confidence, 'category_rule_id', category_rule_id,
			'category_model', category_model, 'is_transfer', is_transfer, 'suggested_category', suggested_category,
			'needs_review', needs_review, 'tax_tag', tax_tag, 'categorized_at', categorized_at)
			FROM transactions WHERE id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var v string
			var st json.RawMessage
			if err := rows.Scan(&id, &v, &st); err != nil {
				return err
			}
			res.Restore[id.String()], vis[id] = st, v
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if p.ApplyToExisting {
		if err := markRuleApplied(ctx, run.Tx, out.ID, a.svc.clock.Now()); err != nil {
			return nil, err
		}
	}
	for _, id := range changed {
		var before struct {
			Category *string `json:"category_key"`
		}
		_ = json.Unmarshal(res.Restore[id.String()], &before)
		c := RuleChange{TransactionID: id, AfterCategory: out.CategoryKey, Visibility: vis[id]}
		if before.Category != nil {
			c.BeforeCategory = *before.Category
		}
		res.Changes.Bookings = append(res.Changes.Bookings, c)
	}
	for id := range res.Restore {
		if !slices.ContainsFunc(changed, func(c uuid.UUID) bool { return c.String() == id }) {
			delete(res.Restore, id)
		}
	}
	slices.SortFunc(res.Changes.Bookings, func(x, y RuleChange) int {
		return strings.Compare(x.TransactionID.String(), y.TransactionID.String())
	})
	res.Changes.Rule = def
	return json.Marshal(res)
}

// rulePreview is PreviewRule's counts and sample in tx.
func rulePreview(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule, out *RulePreviewOut) error {
	targets, err := ruleTargets(ctx, tx, r.Visibility, false)
	if err != nil {
		return err
	}
	active, err := activeRules(ctx, tx)
	if err != nil {
		return err
	}
	pv := previewOf(newRuleJudge(sc.UserID, r, active), targets)
	out.Matches, out.Change, out.Same, out.Protected, out.Shadowed = pv.Matches, pv.Change, pv.Same, pv.Protected, pv.Shadowed
	for _, m := range pv.Sample {
		out.Sample = append(out.Sample, RulePreviewTx{ID: m.ID, Date: m.Date.Format(time.DateOnly), Amount: m.Amount.StringFixed(2),
			Currency: m.Currency, Category: m.Category, Outcome: m.Outcome})
	}
	return nil
}

// noAutoPreview counts the caller's bookings of the merchant (the categoriser stops guessing for
// them and for the next ones) and lists the latest.
func noAutoPreview(ctx context.Context, tx pgx.Tx, key ScopeKey, out *RulePreviewOut) error {
	match := `owner_id = lh_user_id() AND lower(counterparty) = lower($1)`
	if key.Field == FieldMerchant {
		match = `owner_id = lh_user_id() AND merchant_key = $1`
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE `+match, key.Value).Scan(&out.Matches); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id, booking_date, amount::text, currency, COALESCE(category_key, '') FROM transactions
		WHERE `+match+` ORDER BY booking_date DESC, id LIMIT $2`, key.Value, maxPreviewSample)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m RulePreviewTx
		var d time.Time
		if err := rows.Scan(&m.ID, &d, &m.Amount, &m.Currency, &m.Category); err != nil {
			return err
		}
		m.Date, m.Outcome = d.Format(time.DateOnly), "no_auto"
		out.Sample = append(out.Sample, m)
	}
	return rows.Err()
}

// Diff implements actions.Differ: the rule's row (its conditions, written from the agent's text,
// are free text), then a category row per booking it categorised.
func (MerchantRuleAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var res MerchantRuleResult
	if err := json.Unmarshal(preview, &res); err != nil {
		return nil, err
	}
	d := res.Changes.Rule
	shared := d.Visibility == string(scope.Household)
	label := string(d.Field) + " " + string(d.Op) + " " + d.Value
	rows := []actions.DiffRow{}
	if d.Kind == MerchantNoAuto {
		if !d.Existed {
			rows = append(rows, actions.DiffRow{Entity: "finance_rule", Label: string(d.Field) + " " + d.Value, Field: "no_auto",
				Before: "off", After: "on", Reason: MerchantNoAuto, FreeText: true})
		}
		return rows, nil
	}
	base := actions.DiffRow{Entity: "finance_rule", Label: label, Reason: MerchantRule, Shared: shared}
	match := base
	match.Field, match.After, match.FreeText = "match", label, true
	if !d.Existed {
		rows = append(rows, match)
	}
	if !d.Existed || d.BeforeCategory != d.Category || d.BeforeStatus != string(RuleActive) {
		c := base
		c.Field, c.Before, c.After = "category", d.BeforeCategory, d.Category
		rows = append(rows, c)
	}
	if shared {
		v := base
		v.Field, v.After = "visibility", d.Visibility
		rows = append(rows, v)
	}
	for _, b := range res.Changes.Bookings {
		rows = append(rows, actions.DiffRow{Entity: SubjectTransaction, ID: b.TransactionID.String(), Field: "category",
			Before: b.BeforeCategory, After: b.AfterCategory, Reason: MerchantRule, Shared: b.Visibility == string(scope.Household)})
	}
	return rows, nil
}

// Revert implements actions.Action: bookings whose category is still the rule's get theirs back
// (one changed or locked since stays), then the rule goes, or the rule the plan took over gets its
// settings back; an entry «never guess» the plan added goes.
func (a MerchantRuleAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var res MerchantRuleResult
	if err := json.Unmarshal(result, &res); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	d := res.Changes.Rule
	if d.Kind == MerchantNoAuto {
		if d.Existed {
			return nil
		}
		return run.AsAuthor(ctx, func() error {
			return setNoAuto(ctx, run.Tx, run.Scope, ScopeKey{Field: d.Field, Value: d.Value}, false)
		})
	}
	n := 0
	for _, b := range res.Changes.Bookings {
		ref := SubjectTransaction + ":" + b.TransactionID.String()
		if err := ensureUnlocked(ctx, run.Tx, b.TransactionID); err != nil {
			if errors.Is(err, ErrNotFound) {
				run.Skip(ref, actions.SkipDeleted)
				continue
			}
			run.Skip(ref, actions.SkipLocked)
			continue
		}
		st, ok := res.Restore[b.TransactionID.String()]
		if !ok {
			continue
		}
		ct, err := run.Tx.Exec(ctx, `UPDATE transactions t SET category_key = p.category_key, category_source = p.category_source,
			category_confidence = p.category_confidence, category_rule_id = p.category_rule_id, category_model = p.category_model,
			is_transfer = CASE WHEN t.owner_id = lh_user_id() THEN p.is_transfer ELSE t.is_transfer END,
			suggested_category = p.suggested_category, needs_review = p.needs_review,
			tax_tag = CASE WHEN t.tax_tag_manual THEN t.tax_tag ELSE p.tax_tag END, categorized_at = p.categorized_at
			FROM jsonb_populate_record(NULL::transactions, $2::jsonb) p
			WHERE t.id = $1 AND t.category_source = 'user_rule' AND t.category_rule_id = $3 AND t.category_key = $4`,
			b.TransactionID, st, res.RuleID, b.AfterCategory)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		n++
	}
	run.Reverted(n)
	return run.AsAuthor(ctx, func() error {
		if len(res.PrevRule) == 0 {
			return deleteRule(ctx, run.Tx, res.RuleID)
		}
		_, err := run.Tx.Exec(ctx, `UPDATE finance_rules r SET visibility = p.visibility, name = p.name, category_key = p.category_key,
			tax_tag = p.tax_tag, status = p.status, priority = p.priority, applied_at = p.applied_at
			FROM jsonb_populate_record(NULL::finance_rules, $2::jsonb) p WHERE r.id = $1 AND r.owner_id = lh_user_id()`,
			res.RuleID, res.PrevRule)
		return err
	})
}
