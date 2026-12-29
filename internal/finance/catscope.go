package finance

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Category correction scope (§9.66). A person who corrects a booking's category picks how far the
// correction reaches: this booking only (nothing is learned), this merchant from now on (an active
// rule, applied to the review queue), or this merchant retroactively (the rule also re-categorises
// the bookings it may change, never one set by hand, by the pairing or the stories run, nor a
// locked one). «Never guess automatically» per merchant keeps the categoriser's guesses (merchant
// knowledge, keywords, kNN, LLM) away from that merchant's bookings: only the person's rules and
// own-IBAN transfers categorise them, the rest goes to the review queue.

// CorrectionScope is how far a category correction reaches.
type CorrectionScope string

// Correction scopes.
const (
	ScopeOne          CorrectionScope = "one"
	ScopeMerchant     CorrectionScope = "merchant"
	ScopeRetroactive  CorrectionScope = "retroactive"
	maxNoAutoPerOwner                 = 500
)

// ScopeKey is what «this merchant» means for a booking: its merchant key, else its counterparty as
// the bank writes it.
type ScopeKey struct {
	Field RuleField
	Value string
	Label string
	// Intermediary: the merchant is a payment intermediary (PayPal, Klarna) that books every shop
	// under its own name; a rule on it would categorise them all, so only «one» is offered.
	Intermediary bool
}

// scopeKeyOf returns the booking's merchant identity; ok is false when it names none.
func scopeKeyOf(t Transaction) (ScopeKey, bool) {
	switch {
	case t.MerchantKey != "":
		return ScopeKey{Field: FieldMerchant, Value: t.MerchantKey, Label: firstNonEmpty(t.MerchantName, t.MerchantKey),
			Intermediary: intermediaryKey(t.MerchantKey)}, true
	case strings.TrimSpace(t.Counterparty) != "":
		cp := truncate(t.Counterparty, 120)
		return ScopeKey{Field: FieldCounterparty, Value: cp, Label: cp}, true
	}
	return ScopeKey{}, false
}

// rule is the draft rule of a merchant scope.
func (k ScopeKey) rule(category string, vis scope.Visibility) Rule {
	return Rule{Field: k.Field, Op: OpEquals, Value: k.Value, CategoryKey: category, Visibility: vis, Status: RuleActive}
}

// ScopePreview says what each scope of a correction would do, before anything is stored.
type ScopePreview struct {
	Key    *ScopeKey
	NoAuto bool // the caller has «never guess automatically» for this merchant
	// ExistingRule is the caller's rule with exactly these conditions (any status): a merchant scope
	// updates it instead of adding a second one.
	ExistingRule *Rule
	// Future: bookings of the merchant in the review queue the rule takes at once (scope merchant).
	Future int
	// Retro: bookings of the merchant the rule would re-categorise (scope retroactive), without the
	// booking corrected now and without locked ones (Locked).
	Retro     int
	Locked    int
	Protected int // set by hand, by the pairing or the stories run: left alone
	Shadowed  int // an earlier rule of the caller wins
	Same      int // have the category already
	// Auto: the merchant's bookings categorised automatically now (keywords, merchant knowledge,
	// kNN, LLM): what «never guess» would have kept in the review queue.
	Auto   int
	Sample []RuleMatch
}

// ScopeInput is a category correction with its scope.
type ScopeInput struct {
	Category string
	TaxTag   *TaxTag
	Scope    CorrectionScope
	// RuleVisibility of the rule a merchant scope creates (default private) or updates (default:
	// the existing rule's, so a household rule stays shared).
	RuleVisibility scope.Visibility
	// NeverAuto sets (true) or clears (false) «never guess automatically» for the merchant; nil
	// leaves it.
	NeverAuto *bool
}

// ScopeResult is what a scoped correction did.
type ScopeResult struct {
	Transaction Transaction
	Rule        *Rule
	Applied     int // other bookings re-categorised
	Locked      int // matched but locked by a reconciliation (§9.56), left alone
	NoAuto      bool
}

func (in ScopeInput) validate() (ScopeInput, error) {
	if err := validateChange(CategoryChange{Category: in.Category, TaxTag: in.TaxTag}); err != nil {
		return in, err
	}
	switch in.Scope {
	case "":
		in.Scope = ScopeOne
	case ScopeOne, ScopeMerchant, ScopeRetroactive:
	default:
		return in, fmt.Errorf("%w: scope", ErrInvalid)
	}
	if in.RuleVisibility != "" && !in.RuleVisibility.Valid() {
		return in, fmt.Errorf("%w: rule visibility", ErrInvalid)
	}
	return in, nil
}

// PreviewCategoryScope counts what each scope of correcting booking id to category would do.
// Nothing is stored.
func (s *Service) PreviewCategoryScope(ctx context.Context, sc scope.Scope, id uuid.UUID, category string,
	vis scope.Visibility) (ScopePreview, error) {
	in, err := ScopeInput{Category: category, Scope: ScopeOne, RuleVisibility: vis}.validate()
	if err != nil {
		return ScopePreview{}, err
	}
	var out ScopePreview
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := getTransaction(ctx, tx, id)
		if err != nil {
			return err
		}
		key, ok := scopeKeyOf(t)
		if !ok {
			return nil
		}
		out.Key = &key
		if out.NoAuto, err = hasNoAuto(ctx, tx, key); err != nil {
			return err
		}
		if out.Auto, err = autoCount(ctx, tx, key, id); err != nil {
			return err
		}
		if key.Intermediary {
			return nil
		}
		r, existing, err := draftScopeRule(ctx, tx, sc, key, in, t, false)
		if err != nil {
			return err
		}
		if existing != nil {
			out.ExistingRule = existing
			r.ID = existing.ID
		} else {
			r.ID = uuid.New()
		}
		r.OwnerID = sc.UserID
		p, change, review, err := scopeVerdicts(ctx, tx, sc, r, id)
		if err != nil {
			return err
		}
		locked, err := lockedSet(ctx, tx, change)
		if err != nil {
			return err
		}
		out.Locked = len(locked)
		out.Retro = p.Change - out.Locked
		for _, x := range review {
			// A locked booking in the queue is not taken by the merchant scope either.
			if !locked[x] {
				out.Future++
			}
		}
		out.Protected, out.Shadowed, out.Same, out.Sample = p.Protected, p.Shadowed, p.Same, p.Sample
		return nil
	})
	return out, err
}

// draftScopeRule drafts the rule of a merchant scope and returns the caller's existing rule with
// these conditions (nil if none), which the scope updates. The existing rule keeps its visibility
// (a household rule stays shared with the spouse's bookings) and priority unless the correction
// names a visibility. The rule's tax tag is the one the correction names, unless it is only the
// corrected booking's tag carried over from its old category (§9.66: a merchant-wide rule must not
// spread e.g. «Werbungskosten» of a guessed work.equipment onto private shopping, § 9 EStG); an
// existing rule of the same category keeps its own tag then. withTag false leaves the tag out (the
// preview counts bookings, not tags).
func draftScopeRule(ctx context.Context, tx pgx.Tx, sc scope.Scope, key ScopeKey, in ScopeInput, booking Transaction,
	withTag bool) (Rule, *Rule, error) {
	vis := in.RuleVisibility
	if vis == "" {
		vis = scope.Private
	}
	r := key.rule(in.Category, vis)
	existing, err := ownRuleLike(ctx, tx, sc, r)
	if err != nil {
		return Rule{}, nil, err
	}
	if existing != nil {
		if in.RuleVisibility == "" {
			r.Visibility = existing.Visibility
		}
		r.Priority = existing.Priority
	}
	if !withTag {
		return r, existing, nil
	}
	switch {
	case in.TaxTag != nil && *in.TaxTag != "" && !carriedTag(in, booking):
		r.TaxTag = *in.TaxTag
	case existing != nil && existing.CategoryKey == in.Category:
		r.TaxTag = existing.TaxTag
	}
	return r, existing, nil
}

// carriedTag reports whether the correction's tax tag is just the booking's tag from its old
// category: the category changes and the tag stays what it was.
func carriedTag(in ScopeInput, booking Transaction) bool {
	return in.TaxTag != nil && *in.TaxTag != "" && booking.CategoryKey != in.Category && *in.TaxTag == booking.TaxTag
}

// scopeVerdicts is the rule preview of r without the booking being corrected (skip), the ids of
// the bookings it would change and, of those, the ones in the review queue.
func scopeVerdicts(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule, skip uuid.UUID) (RulePreview, []uuid.UUID,
	[]uuid.UUID, error) {
	targets, err := ruleTargets(ctx, tx, r.Visibility, false)
	if err != nil {
		return RulePreview{}, nil, nil, err
	}
	targets = slices.DeleteFunc(targets, func(t ruleTarget) bool { return t.ID == skip })
	active, err := activeRules(ctx, tx)
	if err != nil {
		return RulePreview{}, nil, nil, err
	}
	j := newRuleJudge(sc.UserID, r, active)
	var change, review []uuid.UUID
	for _, t := range targets {
		if j.verdict(t) == verdictChange {
			change = append(change, t.ID)
			if t.Review {
				review = append(review, t.ID)
			}
		}
	}
	return previewOf(j, targets), change, review, nil
}

// ownRuleLike returns the caller's rule with r's conditions (field, op, value ignoring case and no
// other conditions), or nil.
func ownRuleLike(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Rule) (*Rule, error) {
	rules, err := listRules(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, x := range rules {
		if x.OwnerID == sc.UserID && x.Field == r.Field && x.Op == r.Op && strings.EqualFold(x.Value, r.Value) &&
			x.AmountMin == nil && x.AmountMax == nil && (x.Direction == "" || x.Direction == DirAny) && x.AccountID == nil {
			return &x, nil
		}
	}
	return nil, nil
}

// autoCount counts the visible bookings of the merchant (but skip) whose category the pipeline
// guessed: keywords and codes (not own-IBAN transfers), merchant knowledge, kNN or the LLM.
func autoCount(ctx context.Context, tx pgx.Tx, key ScopeKey, skip uuid.UUID) (int, error) {
	var n int
	col := "merchant_key"
	if key.Field == FieldCounterparty {
		col = "counterparty"
	}
	err := tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE owner_id = lh_user_id() AND id <> $2
		AND lower(`+col+`) = lower($1) AND category_source IN ('rule', 'merchant', 'knn', 'llm')
		AND NOT COALESCE(category_source = 'rule' AND category_key LIKE 'transfers.%', false)`, key.Value, skip).Scan(&n)
	return n, err
}

// CategorizeScoped corrects booking id by hand with a scope, in one transaction: the booking (as a
// person's category, §9.19), then for merchant scopes the caller's rule for the merchant (created,
// or the existing rule with these conditions updated and switched on), applied to the review queue
// or (retroactive) to every booking it may change. «Only this» learns nothing: no merchant
// knowledge, no suggested rule.
func (s *Service) CategorizeScoped(ctx context.Context, sc scope.Scope, id uuid.UUID, in ScopeInput) (ScopeResult, error) {
	in, err := in.validate()
	if err != nil {
		return ScopeResult{}, err
	}
	var out ScopeResult
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		before, err := getTransaction(ctx, tx, id)
		if err != nil {
			return err
		}
		var manualTag bool
		if err := tx.QueryRow(ctx, `SELECT tax_tag_manual FROM transactions WHERE id = $1`, id).Scan(&manualTag); err != nil {
			return err
		}
		booking := in
		if carriedTag(in, before) && !manualTag {
			// The old category's default tag, left in the form: the new category's default applies.
			booking.TaxTag = nil
		}
		res, err := s.setCategory(ctx, tx, sc, id, CategoryChange{Category: in.Category, TaxTag: booking.TaxTag})
		if err != nil {
			return err
		}
		out.Transaction = res.Transaction
		key, hasKey := scopeKeyOf(res.Transaction)
		if in.NeverAuto != nil {
			if !hasKey {
				return fmt.Errorf("%w: the booking names no merchant", ErrInvalid)
			}
			if err := setNoAuto(ctx, tx, sc, key, *in.NeverAuto); err != nil {
				return err
			}
		}
		if hasKey {
			if out.NoAuto, err = hasNoAuto(ctx, tx, key); err != nil {
				return err
			}
		}
		if in.Scope == ScopeOne {
			return nil
		}
		if !hasKey {
			return fmt.Errorf("%w: the booking names no merchant", ErrInvalid)
		}
		if key.Intermediary {
			return fmt.Errorf("%w: a payment intermediary books many shops under its name: correct this booking only", ErrInvalid)
		}
		draft, _, err := draftScopeRule(ctx, tx, sc, key, in, before, true)
		if err != nil {
			return err
		}
		r, err := validateRule(draft)
		if err != nil {
			return err
		}
		if err := checkRuleAccount(ctx, tx, sc, r); err != nil {
			return err
		}
		rule, _, err := upsertRule(ctx, tx, sc, r)
		if err != nil {
			return err
		}
		out.Rule = &rule
		retro := in.Scope == ScopeRetroactive
		if retro {
			_, change, _, err := scopeVerdicts(ctx, tx, sc, rule, id)
			if err != nil {
				return err
			}
			locked, err := lockedSet(ctx, tx, change)
			if err != nil {
				return err
			}
			out.Locked = len(locked)
		}
		if out.Applied, err = s.applyRule(ctx, tx, sc, rule, !retro); err != nil {
			return err
		}
		if retro {
			return markRuleApplied(ctx, tx, rule.ID, s.clock.Now())
		}
		return nil
	})
	return out, err
}

// ---- never guess automatically ----

// NoAutoEntry is one merchant the caller's categoriser never guesses for.
type NoAutoEntry struct {
	ID        uuid.UUID
	Field     RuleField
	Value     string
	Label     string
	CreatedAt time.Time
}

// ListNoAuto returns the caller's «never guess automatically» merchants, newest first.
func (s *Service) ListNoAuto(ctx context.Context, sc scope.Scope) ([]NoAutoEntry, error) {
	var out []NoAutoEntry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, field, value, label, created_at FROM finance_merchant_noauto
			WHERE owner_id = lh_user_id() ORDER BY created_at DESC, id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (NoAutoEntry, error) {
			var e NoAutoEntry
			var f string
			err := r.Scan(&e.ID, &f, &e.Value, &e.Label, &e.CreatedAt)
			e.Field = RuleField(f)
			return e, err
		})
		return err
	})
	return out, err
}

// AddNoAuto adds a merchant (by merchant key or counterparty) to the caller's list; adding one
// that is there already returns it.
func (s *Service) AddNoAuto(ctx context.Context, sc scope.Scope, field RuleField, value, label string) (NoAutoEntry, error) {
	if field != FieldMerchant && field != FieldCounterparty {
		return NoAutoEntry{}, fmt.Errorf("%w: field", ErrInvalid)
	}
	value = clean(value)
	if field == FieldMerchant {
		value = merchantKey(value)
	}
	if value == "" || len([]rune(value)) > 200 {
		return NoAutoEntry{}, fmt.Errorf("%w: value", ErrInvalid)
	}
	label = truncate(clean(label), 200)
	var out NoAutoEntry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := setNoAuto(ctx, tx, sc, ScopeKey{Field: field, Value: value, Label: label}, true); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT id, field, value, label, created_at FROM finance_merchant_noauto
			WHERE owner_id = lh_user_id() AND field = $1 AND lower(value) = lower($2)`, string(field), value).
			Scan(&out.ID, &out.Field, &out.Value, &out.Label, &out.CreatedAt)
	})
	return out, err
}

// DeleteNoAuto removes one of the caller's entries: the categoriser guesses for the merchant again
// from its next run (bookings already in the review queue stay there until someone decides).
func (s *Service) DeleteNoAuto(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `DELETE FROM finance_merchant_noauto WHERE id = $1 AND owner_id = lh_user_id()`, id)
		if err == nil && ct.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

var errTooManyNoAuto = fmt.Errorf("%w: at most %d merchants without automatic guesses", ErrInvalid, maxNoAutoPerOwner)

func setNoAuto(ctx context.Context, tx pgx.Tx, sc scope.Scope, key ScopeKey, on bool) error {
	if !on {
		_, err := tx.Exec(ctx, `DELETE FROM finance_merchant_noauto WHERE owner_id = lh_user_id() AND field = $1
			AND lower(value) = lower($2)`, string(key.Field), key.Value)
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM finance_merchant_noauto WHERE owner_id = lh_user_id()`).Scan(&n); err != nil {
		return err
	}
	if n >= maxNoAutoPerOwner {
		if has, err := hasNoAuto(ctx, tx, key); err != nil || has {
			return err
		}
		return errTooManyNoAuto
	}
	_, err := tx.Exec(ctx, `INSERT INTO finance_merchant_noauto (owner_id, household_id, field, value, label)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`, sc.UserID, sc.HouseholdID, string(key.Field),
		truncate(key.Value, 200), truncate(key.Label, 200))
	return err
}

func hasNoAuto(ctx context.Context, tx pgx.Tx, key ScopeKey) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM finance_merchant_noauto WHERE owner_id = lh_user_id()
		AND field = $1 AND lower(value) = lower($2))`, string(key.Field), key.Value).Scan(&ok)
	return ok, err
}

// noAutoSet is the caller's «never guess» list for the categoriser.
type noAutoSet []Rule

func loadNoAuto(ctx context.Context, tx pgx.Tx) (noAutoSet, error) {
	rows, err := tx.Query(ctx, `SELECT field, value FROM finance_merchant_noauto WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Rule, error) {
		var f, v string
		err := r.Scan(&f, &v)
		return Rule{Field: RuleField(f), Op: OpEquals, Value: v, Status: RuleActive}, err
	})
}

// blocks reports whether the categoriser must not guess for c.
func (n noAutoSet) blocks(c candidate) bool {
	for _, r := range n {
		if r.matchText(c) {
			return true
		}
	}
	return false
}

// explicitOnly is the deterministic step for a «never guess» merchant: the person's own IBANs (a
// transfer) and their own rules only (not the spouse's household rules: those are the spouse's
// decision, not the person's).
func explicitOnly(c candidate, ownIBANs map[string]bool, rules []Rule) (decision, bool) {
	if d, ok := ownIBANRule(c, ownIBANs); ok {
		return d, true
	}
	own := make([]Rule, 0, len(rules))
	for _, r := range rules {
		if r.OwnerID == c.OwnerID {
			own = append(own, r)
		}
	}
	return userRule(c, own)
}

// isNoAuto reports whether the caller's list holds t's merchant (for learn: a correction of such a
// merchant suggests no rule and teaches no merchant knowledge).
func isNoAuto(ctx context.Context, tx pgx.Tx, t Transaction) (bool, error) {
	key, ok := scopeKeyOf(t)
	if !ok {
		return false, nil
	}
	has, err := hasNoAuto(ctx, tx, key)
	if err != nil || has || key.Field != FieldMerchant || t.Counterparty == "" {
		return has, err
	}
	// Listed by counterparty while the booking has a merchant key now.
	return hasNoAuto(ctx, tx, ScopeKey{Field: FieldCounterparty, Value: truncate(t.Counterparty, 120)})
}
