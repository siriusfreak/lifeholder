package finance

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Rules are visible and editable (roadmap #13). A rule runs in the categorisation of new bookings
// (after the owner's own IBANs, before the built-in codes and keywords, the merchant knowledge and
// the LLM), on the review queue whenever it is created, switched on or edited, and — only when the
// owner asks («apply to existing») — on bookings already categorised. It never touches a category a
// person set, one the pairing set (a transfer between own accounts) or a transfer to an own IBAN.
// A private rule categorises its owner's bookings only; a household rule also the other member's
// shared ones (both may categorise those, §9.1), but never makes them a transfer: only the owner
// of a booking decides that.

// ListRules returns the caller's rules and suggestions and the household's shared rules.
func (s *Service) ListRules(ctx context.Context, sc scope.Scope) ([]Rule, error) {
	var out []Rule
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listRules(ctx, tx)
		return err
	})
	return out, err
}

// maxRegex bounds a rule's expression (RE2: linear time, but the input is user text).
const maxRegex = 120

func validateRule(r Rule) (Rule, error) {
	switch r.Field {
	case FieldMerchant, FieldCounterparty, FieldPurpose, FieldIBAN, FieldCreditorID, FieldAny:
	default:
		return Rule{}, fmt.Errorf("%w: rule field", ErrInvalid)
	}
	if r.Field == FieldAny {
		r.Op, r.Value = OpEquals, ""
	}
	if r.Op != OpEquals && r.Op != OpContains && r.Op != OpRegex {
		return Rule{}, fmt.Errorf("%w: rule op", ErrInvalid)
	}
	if r.Direction == "" {
		r.Direction = DirAny
	}
	if r.Direction != DirAny && r.Direction != DirDebit && r.Direction != DirCredit {
		return Rule{}, fmt.Errorf("%w: rule direction", ErrInvalid)
	}
	r.Name = clean(r.Name)
	if len([]rune(r.Name)) > 80 {
		return Rule{}, fmt.Errorf("%w: rule name", ErrInvalid)
	}
	switch {
	case r.Field == FieldAny:
		if r.AmountMin == nil && r.AmountMax == nil && r.AccountID == nil {
			return Rule{}, fmt.Errorf("%w: a rule without text needs an amount or an account", ErrInvalid)
		}
	case r.Op == OpRegex:
		r.Value = strings.TrimSpace(r.Value)
		if r.Value == "" || len(r.Value) > maxRegex {
			return Rule{}, fmt.Errorf("%w: rule value", ErrInvalid)
		}
		if _, err := regexp.Compile("(?i)" + r.Value); err != nil {
			return Rule{}, fmt.Errorf("%w: regular expression: %s", ErrInvalid, strings.TrimPrefix(err.Error(), "error parsing regexp: "))
		}
	default:
		r.Value = clean(r.Value)
		if r.Field == FieldMerchant {
			r.Value = merchantKey(r.Value)
		}
		if r.Value == "" || len([]rune(r.Value)) > 120 {
			return Rule{}, fmt.Errorf("%w: rule value", ErrInvalid)
		}
	}
	for _, a := range []*decimal.Decimal{r.AmountMin, r.AmountMax} {
		if a != nil && (a.IsNegative() || a.GreaterThan(decimal.NewFromInt(1_000_000_000))) {
			return Rule{}, fmt.Errorf("%w: rule amount", ErrInvalid)
		}
	}
	if r.AmountMin != nil && r.AmountMax != nil && r.AmountMin.GreaterThan(*r.AmountMax) {
		return Rule{}, fmt.Errorf("%w: rule amount range", ErrInvalid)
	}
	if _, ok := LookupCategory(r.CategoryKey); !ok {
		return Rule{}, fmt.Errorf("%w: unknown category", ErrInvalid)
	}
	if r.TaxTag != "" && !knownTaxTag(r.TaxTag) {
		return Rule{}, fmt.Errorf("%w: tax tag", ErrInvalid)
	}
	if r.Visibility == "" {
		r.Visibility = scope.Private
	}
	if !r.Visibility.Valid() {
		return Rule{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if r.Priority < 0 || r.Priority > 1_000_000 {
		return Rule{}, fmt.Errorf("%w: priority", ErrInvalid)
	}
	if r.Priority == 0 { // not given (the API's minimum is 1)
		r.Priority = defaultPriority
	}
	return r, nil
}

// checkRuleAccount: a rule names only an account of the caller, and a household rule only a
// shared one (the other member must not learn of a private account through a shared rule).
func checkRuleAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule) error {
	if r.AccountID == nil {
		return nil
	}
	var owner uuid.UUID
	var vis string
	err := tx.QueryRow(ctx, `SELECT owner_id, visibility FROM accounts WHERE id = $1`, *r.AccountID).Scan(&owner, &vis)
	if err != nil || owner != sc.UserID {
		return fmt.Errorf("%w: rule account", ErrInvalid)
	}
	if r.Visibility == scope.Household && vis != string(scope.Household) {
		return fmt.Errorf("%w: a household rule may name only a shared account", ErrInvalid)
	}
	return nil
}

// CreateRule adds an active rule and applies it to the caller's review queue at once.
func (s *Service) CreateRule(ctx context.Context, sc scope.Scope, r Rule) (Rule, error) {
	out, _, err := s.CreateRuleWith(ctx, sc, r, false)
	return out, err
}

// CreateRuleWith adds an active rule and applies it to the review queue, or (retro) to every
// booking it may categorise; applied counts the bookings it changed.
func (s *Service) CreateRuleWith(ctx context.Context, sc scope.Scope, r Rule, retro bool) (Rule, int, error) {
	r, err := validateRule(r)
	if err != nil {
		return Rule{}, 0, err
	}
	r.Status = RuleActive
	var out Rule
	var applied int
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := checkRuleAccount(ctx, tx, sc, r); err != nil {
			return err
		}
		var err error
		if out, _, err = upsertRule(ctx, tx, sc, r); err != nil {
			return err
		}
		applied, err = s.applyRule(ctx, tx, sc, out, !retro)
		if err != nil {
			return err
		}
		if retro {
			return markRuleApplied(ctx, tx, out.ID, s.clock.Now())
		}
		return nil
	})
	return out, applied, err
}

// upsertRule stores rule r (validated, with its status) for the caller. When the caller already
// has a rule with the same conditions — perhaps disabled, or a dismissed suggestion the list
// hides — that rule takes r's category, tax tag, visibility, priority and status (and its name,
// when r names one) instead of a second rule; created is false then.
func upsertRule(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule) (Rule, bool, error) {
	out, created, err := insertRule(ctx, tx, sc, r)
	if err != nil || created {
		return out, created, err
	}
	next := out
	next.CategoryKey, next.TaxTag, next.Visibility, next.Priority, next.Status = r.CategoryKey, r.TaxTag, r.Visibility,
		r.Priority, r.Status
	if r.Name != "" {
		next.Name = r.Name
	}
	if err := updateRuleRow(ctx, tx, next); err != nil {
		return Rule{}, false, err
	}
	out, err = getRule(ctx, tx, out.ID)
	return out, false, err
}

// SetRuleStatus accepts or dismisses a suggestion or switches a rule on or off (owner only).
// Switching it on applies the rule to the caller's review queue.
func (s *Service) SetRuleStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, st RuleStatus) (Rule, error) {
	return s.UpdateRule(ctx, sc, id, RulePatch{Status: &st})
}

// RulePatch changes a rule; nil fields stay. ClearAmountMin/Max and ClearAccount drop a condition.
type RulePatch struct {
	Status         *RuleStatus
	Name           *string
	Field          *RuleField
	Op             *RuleOp
	Value          *string
	AmountMin      *decimal.Decimal
	AmountMax      *decimal.Decimal
	ClearAmountMin bool
	ClearAmountMax bool
	Direction      *RuleDirection
	AccountID      *uuid.UUID
	ClearAccount   bool
	Category       *string
	TaxTag         *TaxTag // "" clears it (the category's default applies)
	Visibility     *scope.Visibility
	Priority       *int
}

// patched applies p to r.
func (p RulePatch) patched(r Rule) Rule {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&r.Name, p.Name)
	set(&r.Value, p.Value)
	set(&r.CategoryKey, p.Category)
	if p.Status != nil {
		r.Status = *p.Status
	}
	if p.Field != nil {
		r.Field = *p.Field
	}
	if p.Op != nil {
		r.Op = *p.Op
	}
	if p.Direction != nil {
		r.Direction = *p.Direction
	}
	if p.TaxTag != nil {
		r.TaxTag = *p.TaxTag
	}
	if p.Visibility != nil {
		r.Visibility = *p.Visibility
	}
	if p.Priority != nil {
		r.Priority = *p.Priority
	}
	switch {
	case p.ClearAmountMin:
		r.AmountMin = nil
	case p.AmountMin != nil:
		r.AmountMin = p.AmountMin
	}
	switch {
	case p.ClearAmountMax:
		r.AmountMax = nil
	case p.AmountMax != nil:
		r.AmountMax = p.AmountMax
	}
	switch {
	case p.ClearAccount:
		r.AccountID = nil
	case p.AccountID != nil:
		r.AccountID = p.AccountID
	}
	return r
}

// UpdateRule edits the caller's own rule. An active rule (or one switched on) is applied to the
// review queue at once; bookings it categorised before keep their category until applied again.
func (s *Service) UpdateRule(ctx context.Context, sc scope.Scope, id uuid.UUID, p RulePatch) (Rule, error) {
	if p.Status != nil {
		switch *p.Status {
		case RuleActive, RuleSuggested, RuleDismissed, RuleDisabled:
		default:
			return Rule{}, fmt.Errorf("%w: status", ErrInvalid)
		}
	}
	var out Rule
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := getRule(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.OwnerID != sc.UserID {
			return ErrForbidden
		}
		next, err := validateRule(p.patched(r))
		if err != nil {
			return err
		}
		if err := checkRuleAccount(ctx, tx, sc, next); err != nil {
			return err
		}
		if err := updateRuleRow(ctx, tx, next); err != nil {
			return err
		}
		if out, err = getRule(ctx, tx, id); err != nil {
			return err
		}
		if out.Status == RuleActive {
			_, err = s.applyRule(ctx, tx, sc, out, true)
		}
		return err
	})
	return out, err
}

// DeleteRule removes a rule (owner only). Bookings it categorised keep their category; the
// drawer then says the rule is gone.
func (s *Service) DeleteRule(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := getRule(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.OwnerID != sc.UserID {
			return ErrForbidden
		}
		return deleteRule(ctx, tx, id)
	})
}

// ReorderRules sets the priority of the caller's rules in the order given (first runs first).
// Rules not named keep their priority; other members' rules cannot be reordered.
func (s *Service) ReorderRules(ctx context.Context, sc scope.Scope, ids []uuid.UUID) ([]Rule, error) {
	if len(ids) == 0 || len(ids) > 1000 {
		return nil, fmt.Errorf("%w: rule ids", ErrInvalid)
	}
	var out []Rule
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		seen := map[uuid.UUID]bool{}
		for i, id := range ids {
			if seen[id] {
				return fmt.Errorf("%w: duplicate rule id", ErrInvalid)
			}
			seen[id] = true
			r, err := getRule(ctx, tx, id)
			if err != nil {
				return err
			}
			if r.OwnerID != sc.UserID {
				return ErrForbidden
			}
			if err := setRulePriority(ctx, tx, id, (i+1)*10); err != nil {
				return err
			}
		}
		var err error
		out, err = listRules(ctx, tx)
		return err
	})
	return out, err
}

// ApplyRule applies the caller's active rule to every booking it may categorise (not only the
// review queue): the opt-in «apply to existing». It returns how many bookings changed.
func (s *Service) ApplyRule(ctx context.Context, sc scope.Scope, id uuid.UUID) (int, error) {
	var n int
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := getRule(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if r.Status != RuleActive {
			return fmt.Errorf("%w: switch the rule on first", ErrInvalid)
		}
		if n, err = s.applyRule(ctx, tx, sc, r, false); err != nil {
			return err
		}
		return markRuleApplied(ctx, tx, id, s.clock.Now())
	})
	return n, err
}

// ruleVerdict is what rule r would do to one booking.
type ruleVerdict int

const (
	verdictNoMatch   ruleVerdict = iota
	verdictSame                  // matches; the booking already has the rule's category
	verdictChange                // matches and would change it
	verdictProtected             // matches, but a person or the pairing decided the booking
	verdictShadowed              // matches, but an earlier rule wins
	verdictOtherOwn              // matches the other member's booking, which the rule may not make a transfer
)

// ruleJudge decides verdicts for one rule against the active rules the caller sees, ordered as
// the import orders them for the booking's owner (their own rules first).
type ruleJudge struct {
	me    uuid.UUID
	rule  Rule
	rules []Rule
	order map[uuid.UUID][]Rule // by booking owner
}

func newRuleJudge(me uuid.UUID, r Rule, active []Rule) ruleJudge {
	rules := slices.DeleteFunc(slices.Clone(active), func(x Rule) bool { return x.ID == r.ID })
	probe := r
	probe.Status = RuleActive
	rules = append(rules, probe)
	return ruleJudge{me: me, rule: probe, rules: rules, order: map[uuid.UUID][]Rule{}}
}

func (j ruleJudge) orderFor(owner uuid.UUID) []Rule {
	o, ok := j.order[owner]
	if !ok {
		o = orderRules(j.rules, owner)
		j.order[owner] = o
	}
	return o
}

func (j ruleJudge) verdict(t ruleTarget) ruleVerdict {
	if !j.rule.matches(t.candidate) {
		return verdictNoMatch
	}
	if t.protected() || t.ownerDecided(j.me) {
		return verdictProtected
	}
	for _, x := range j.orderFor(t.OwnerID) {
		// A private rule categorises only its owner's bookings.
		if x.Status != RuleActive || (x.OwnerID != t.OwnerID && x.Visibility != scope.Household) || !x.matches(t.candidate) {
			continue
		}
		if x.ID != j.rule.ID {
			return verdictShadowed
		}
		break
	}
	if t.OwnerID != j.me && Top(j.rule.CategoryKey) == "transfers" {
		return verdictOtherOwn
	}
	if t.Source == SourceUserRule && t.Category == j.rule.CategoryKey && t.RuleID != nil && *t.RuleID == j.rule.ID {
		return verdictSame
	}
	return verdictChange
}

// applyRule categorises the bookings rule r wins for: the caller's review queue (onlyReview) or
// every booking it may categorise. It returns how many changed.
func (s *Service) applyRule(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule, onlyReview bool) (int, error) {
	ids, err := s.applyRuleIDs(ctx, tx, sc, r, onlyReview, nil)
	return len(ids), err
}

// applyRuleIDs is applyRule returning the bookings it changed; before, when set, sees the
// bookings it is about to change (unlocked, the rule wins for them) first, so a plan can keep
// what they had (finance_plan_merchant_rule's undo).
func (s *Service) applyRuleIDs(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule, onlyReview bool,
	before func(ids []uuid.UUID) error) ([]uuid.UUID, error) {
	if r.Status != RuleActive {
		return nil, nil
	}
	targets, err := ruleTargets(ctx, tx, r.Visibility, onlyReview)
	if err != nil {
		return nil, err
	}
	active, err := activeRules(ctx, tx)
	if err != nil {
		return nil, err
	}
	j := newRuleJudge(sc.UserID, r, active)
	now := s.clock.Now()
	id := r.ID
	d := decision{Category: r.CategoryKey, Source: SourceUserRule, Confidence: 1, RuleID: &id, TaxTag: r.TaxTag,
		Transfer: Top(r.CategoryKey) == "transfers"}
	var change []ruleTarget
	for _, t := range targets {
		if j.verdict(t) == verdictChange {
			change = append(change, t)
		}
	}
	// Applying a rule is a person's change: bookings locked by a reconciliation stay as they are
	// until unlocked (§9.56).
	ids := make([]uuid.UUID, len(change))
	for i, t := range change {
		ids[i] = t.ID
	}
	locked, err := lockedSet(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	change = slices.DeleteFunc(change, func(t ruleTarget) bool { return locked[t.ID] })
	if before != nil && len(change) > 0 {
		open := make([]uuid.UUID, len(change))
		for i, t := range change {
			open[i] = t.ID
		}
		if err := before(open); err != nil {
			return nil, err
		}
	}
	var changed []uuid.UUID
	for _, t := range change {
		ok, err := applyRuleDecision(ctx, tx, t.ID, d, now)
		if err != nil {
			return changed, err
		}
		if !ok {
			continue
		}
		changed = append(changed, t.ID)
		if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: t.ID, owner: sc.UserID, hh: sc.HouseholdID, vis: t.Vis},
			KindTxCategorized, "user", map[string]any{"category": d.Category, "source": string(d.Source)}); err != nil {
			return changed, err
		}
	}
	if len(changed) > 0 {
		return changed, countRuleHits(ctx, tx, map[uuid.UUID]int{r.ID: len(changed)})
	}
	return changed, nil
}

// RuleMatch is one booking of a rule preview.
type RuleMatch struct {
	ID          uuid.UUID
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string
	AccountName string
	Category    string
	Source      CategorySource
	Review      bool
	// Outcome: change, same, protected, shadowed or other_owner.
	Outcome string
}

// RulePreview says what a rule would do to the bookings it may categorise.
type RulePreview struct {
	Matches   int
	Change    int // would get the rule's category
	Same      int // have it already
	Protected int // a person's or the pairing's decision
	Shadowed  int // an earlier rule wins
	Review    int // of Change: in the review queue
	Sample    []RuleMatch
}

// maxPreviewSample bounds the bookings a preview lists (those it would change first).
const maxPreviewSample = 25

// PreviewRule shows which bookings rule r (a draft, or with r.ID an edited rule) matches and what
// applying it to existing bookings would do. Nothing is stored.
func (s *Service) PreviewRule(ctx context.Context, sc scope.Scope, r Rule) (RulePreview, error) {
	r, err := validateRule(r)
	if err != nil {
		return RulePreview{}, err
	}
	if r.ID == uuid.Nil {
		r.ID = uuid.New()
	}
	r.OwnerID = sc.UserID
	var out RulePreview
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := checkRuleAccount(ctx, tx, sc, r); err != nil {
			return err
		}
		targets, err := ruleTargets(ctx, tx, r.Visibility, false)
		if err != nil {
			return err
		}
		active, err := activeRules(ctx, tx)
		if err != nil {
			return err
		}
		out = previewOf(newRuleJudge(sc.UserID, r, active), targets)
		return nil
	})
	return out, err
}

// previewOf is the pure part of PreviewRule.
func previewOf(j ruleJudge, targets []ruleTarget) RulePreview {
	var out RulePreview
	var change, rest []RuleMatch
	for _, t := range targets {
		v := j.verdict(t)
		if v == verdictNoMatch {
			continue
		}
		out.Matches++
		m := RuleMatch{ID: t.ID, Date: t.Date, Amount: t.Amount, Currency: t.Currency, Name: t.Name, AccountName: t.AccountName,
			Category: t.Category, Source: t.Source, Review: t.Review}
		switch v {
		case verdictChange:
			out.Change++
			if t.Review {
				out.Review++
			}
			m.Outcome = "change"
		case verdictSame:
			out.Same++
			m.Outcome = "same"
		case verdictProtected:
			out.Protected++
			m.Outcome = "protected"
		case verdictShadowed:
			out.Shadowed++
			m.Outcome = "shadowed"
		case verdictOtherOwn:
			out.Protected++
			m.Outcome = "other_owner"
		}
		if v == verdictChange {
			change = append(change, m)
		} else {
			rest = append(rest, m)
		}
	}
	out.Sample = append(change, rest...)
	if len(out.Sample) > maxPreviewSample {
		out.Sample = out.Sample[:maxPreviewSample]
	}
	return out
}
