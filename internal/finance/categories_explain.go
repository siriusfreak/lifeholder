package finance

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CategoryExplanation answers «why this category» for one booking in the drawer: the pipeline
// step that set it and what in that step decided (the rule, the keyword or code, the merchant
// knowledge, the model, the pair), plus the rule that would decide it now.
type CategoryExplanation struct {
	Category      string
	Source        CategorySource
	Confidence    *float64
	NeedsReview   bool
	Suggested     string
	CategorizedAt *time.Time
	// Rule set it (user_rule) and the caller sees it; RuleGone: it was deleted (or is the other
	// member's private rule, which the caller does not see: the two are not told apart).
	Rule     *Rule
	RuleGone bool
	// Hard is the hard rule's reason (Hard*) and Keyword the word it found.
	Hard    string
	Keyword string
	// Merchant is the normalised merchant; MerchantKnowledge where its category came from: user
	// (the caller's corrections), llm (an earlier confident answer), directory (built in), or ""
	// (the other member's knowledge, which the caller does not see).
	MerchantKey       string
	Merchant          string
	MerchantKnowledge string
	Model             string
	// Pair is the movement between own accounts that made it a transfer.
	Pair         *TxPair
	PairOverride PairOverride
	// ByMe: a person set it (source user) and it was the caller (else the other member).
	ByMe bool
	// LastChange is the caller's own last correction of the booking.
	LastChange *CategoryChangeLog
	// NowRule is the first active rule that matches the booking now, when it is not the one that
	// set it (a rule created later; applying it to existing bookings would change this one).
	NowRule *Rule
}

// CategoryChangeLog is one correction by hand.
type CategoryChangeLog struct {
	At       time.Time
	From     string
	FromSrc  CategorySource
	To       string
	Proposal bool
}

// ExplainCategory explains the category of a booking the caller sees.
func (s *Service) ExplainCategory(ctx context.Context, sc scope.Scope, id uuid.UUID) (CategoryExplanation, error) {
	var out CategoryExplanation
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := getTransaction(ctx, tx, id)
		if err != nil {
			return err
		}
		out = CategoryExplanation{Category: t.CategoryKey, Source: t.CategorySource, Confidence: t.CategoryConfidence,
			NeedsReview: t.NeedsReview, Suggested: t.SuggestedCategory, MerchantKey: t.MerchantKey, Merchant: t.MerchantName,
			Pair: t.Pair, PairOverride: t.PairOverride}
		var ruleID *uuid.UUID
		var model *string
		if err := tx.QueryRow(ctx, `SELECT category_rule_id, category_model, categorized_at FROM transactions WHERE id = $1`, id).
			Scan(&ruleID, &model, &out.CategorizedAt); err != nil {
			return err
		}
		out.Model = deref(model)
		c := candidate{ID: t.ID, OwnerID: t.OwnerID, AccountID: t.AccountID, Amount: t.Amount, Counterparty: t.Counterparty,
			CounterpartyIBAN: t.CounterpartyIBAN, CreditorID: t.CreditorID, Purpose: t.Purpose, BankTxCode: t.BankTxCode,
			Merchant: Merchant{Key: t.MerchantKey, Name: t.MerchantName}, HasMerchant: t.MerchantKey != ""}
		switch t.CategorySource {
		case SourceUserRule:
			if ruleID == nil {
				out.RuleGone = true
				break
			}
			r, err := getRule(ctx, tx, *ruleID)
			switch {
			case errors.Is(err, ErrNotFound):
				out.RuleGone = true
			case err != nil:
				return err
			default:
				out.Rule = &r
			}
		case SourceHardRule:
			ibans, err := visibleIBANs(ctx, tx)
			if err != nil {
				return err
			}
			if _, why, word, ok := hardRuleWhy(c, ibans); ok {
				out.Hard, out.Keyword = why, word
			} else if _, ok := unionRule(c); ok {
				out.Hard = HardUnion
			} else if t.CategoryKey == "other.credit_card" {
				out.Hard = HardCardNotLinked
			}
		case SourceMerchant:
			out.MerchantKnowledge, err = merchantKnowledge(ctx, tx, t)
			if err != nil {
				return err
			}
		}
		var last CategoryChangeLog
		var from, fromSrc *string
		var proposal *uuid.UUID
		err = tx.QueryRow(ctx, `SELECT created_at, previous_category, previous_source, new_category, proposal_id
			FROM finance_category_changes WHERE transaction_id = $1 AND owner_id = lh_user_id()
			ORDER BY created_at DESC, id DESC LIMIT 1`, id).Scan(&last.At, &from, &fromSrc, &last.To, &proposal)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			last.From, last.FromSrc, last.Proposal = deref(from), CategorySource(deref(fromSrc)), proposal != nil
			out.LastChange = &last
			// The caller chose the category by hand when their own last correction set the
			// category the booking has now (the other member's corrections are private: when they
			// changed it since, the categories differ).
			out.ByMe = t.CategorySource == SourceUser && last.To == t.CategoryKey
		}
		// A rule never overwrites these (rules_store.go protected), so none "would match now".
		if t.CategorySource == SourcePair || t.CategorySource == SourceUser || t.CategorySource == SourceStory ||
			t.CategorySource == SourceSplit {
			return nil
		}
		// The other member's booking that a rule hidden from the caller categorised: their rules
		// run first and a household rule of the caller does not overwrite it, so none "would match now".
		if t.OwnerID != sc.UserID && (out.RuleGone || t.IsTransfer) {
			return nil
		}
		active, err := activeRules(ctx, tx)
		if err != nil {
			return err
		}
		// A private rule categorises only its owner's bookings.
		active = slices.DeleteFunc(active, func(r Rule) bool { return r.OwnerID != t.OwnerID && r.Visibility != scope.Household })
		if d, ok := userRule(c, orderRules(active, t.OwnerID)); ok && d.RuleID != nil &&
			(ruleID == nil || *d.RuleID != *ruleID) {
			for _, r := range active {
				if r.ID == *d.RuleID {
					out.NowRule = &r
					break
				}
			}
		}
		return nil
	})
	return out, err
}

// merchantKnowledge says where a merchant category came from, for the booking's owner.
func merchantKnowledge(ctx context.Context, tx pgx.Tx, t Transaction) (string, error) {
	if t.MerchantKey == "" {
		return "", nil
	}
	var src string
	err := tx.QueryRow(ctx, `SELECT source FROM finance_merchants WHERE owner_id = $1 AND key = $2`, t.OwnerID, t.MerchantKey).
		Scan(&src)
	switch {
	case err == nil:
		return src, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return "", err
	}
	if cat, ok := directoryCategory(t.MerchantKey); ok && cat == t.CategoryKey {
		return "directory", nil
	}
	return "", nil
}
