package finance

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the part of db.DB the use cases need: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Event kinds this module publishes. They live in the module's namespace (module.Set enforces
// it): the transaction/bank kinds of the architecture are finance.transaction_imported,
// finance.transaction_categorized, finance.consent_expiring and finance.sync_failed.
const (
	KindTxImported      = "finance.transaction_imported"
	KindTxCategorized   = "finance.transaction_categorized"
	KindAccountCreated  = "finance.account_created"
	KindAccountUpdated  = "finance.account_updated"
	KindAccountDeleted  = "finance.account_deleted"
	KindBankLinked      = "finance.bank_linked"
	KindBankLinkFailed  = "finance.bank_link_failed"
	KindConsentExpiring = "finance.consent_expiring"
	KindSyncFailed      = "finance.sync_failed"
	KindTxRenamed       = "finance.transaction_renamed"
	KindReceiptMatched  = "finance.receipt_matched"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindTxImported, SubjectKind: SubjectTransaction, Description: "a booked transaction arrived from the bank or a statement file"},
		{Kind: KindTxCategorized, SubjectKind: SubjectTransaction, Description: "a transaction got its category (pipeline or by hand); payload: category, source"},
		{Kind: KindAccountCreated, SubjectKind: SubjectAccount, Description: "a bank account appeared (bank link or statement import)"},
		{Kind: KindAccountUpdated, SubjectKind: SubjectAccount, Description: "an account was renamed, shared, unshared or synced"},
		{Kind: KindAccountDeleted, SubjectKind: SubjectAccount, Description: "an account and its transactions were deleted"},
		{Kind: KindBankLinked, SubjectKind: SubjectConnection, Description: "a bank connection (Enable Banking consent) was established"},
		{Kind: KindBankLinkFailed, SubjectKind: SubjectLinkAttempt, Description: "linking a bank failed; payload: error"},
		{Kind: KindConsentExpiring, SubjectKind: SubjectConnection, Description: "a bank consent ends within 14 days; payload: days_left, expires_at (RFC3339)"},
		{Kind: KindSyncFailed, SubjectKind: SubjectAccount, Description: "fetching transactions failed; payload: reason"},
		{Kind: KindTxRenamed, SubjectKind: SubjectTransaction, Description: "a nameless transaction got a derived display name"},
		{Kind: KindReceiptMatched, SubjectKind: SubjectExtraction, Description: "the payment status of a mail receipt, invoice or order changed (matched, unmatched, paid otherwise, awaiting); payload: status"},
		{Kind: KindBalanceDrift, SubjectKind: SubjectAccount, Description: "the bank's balance and the stored bookings disagree on two syncs in a row (a booking is missing or stored twice); payload: drift, currency, since"},
		{Kind: KindSyncStale, SubjectKind: SubjectAccount, Description: "a linked account with an active consent has not synced for 72 hours; payload: since (RFC3339)"},
		{Kind: KindSyncGap, SubjectKind: SubjectAccount, Description: "no booking for more than three times the account's usual gap; payload: since (last booking day), days"},
		{Kind: KindDuplicateSuspected, SubjectKind: SubjectAccount, Description: "more bookings of the account look stored twice (review queue); payload: count"},
		{Kind: KindDebitAlert, SubjectKind: SubjectTransaction, Description: "a direct debit from a new creditor or mandate, or far above the mandate's usual amount; payload: reason, return_by, amount, currency, with_mandate"},
		{Kind: KindCashUpdated, SubjectKind: SubjectAccount, Description: "a cash wallet's entries, withdrawals or counts changed (§9.48)"},
		{Kind: KindDocumentMatched, SubjectKind: SubjectDocument, Description: "the payment status of a receipt or invoice document (scan, upload, mail attachment) changed; payload: status"},
	}
}

// ServiceConfig tunes the use cases.
type ServiceConfig struct {
	MaxUploadBytes int64
	// Derived are the holders of rows derived from transactions (search chunks).
	Derived []Derived
	// HistoryStart is the household's "load data since" date (identity/port): bookings before it
	// are not imported. Nil = identport.DefaultHistoryStart.
	HistoryStart identport.HistoryStart
	// ReceiptMatching re-runs the receipt matcher after the pairing changed something.
	ReceiptMatching bool
	// Broker reads the broker deposits and withdrawals (invest/port) the pairing links bank
	// transfers to; nil leaves the bank ↔ broker links as they are.
	Broker investport.CashMovementReader
	// StoryTasks creates and closes the to-dos of overdue refunds in stories (tasks/port); nil:
	// none.
	StoryTasks TaskCreator
	// Location is the household's time zone (the feed guard's days); nil = UTC.
	Location *time.Location
}

// Derived is implemented (and wired in main) by modules holding rows derived from transactions,
// such as search chunks. §9.1: when an account is shared, unshared or deleted, the derived rows of
// its transactions change in the same transaction.
type Derived interface {
	SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID, v scope.Visibility) error
	DeleteSubjects(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID) error
}

// location is the household's time zone.
func (s *Service) location() *time.Location {
	if s.cfg.Location == nil {
		return time.UTC
	}
	return s.cfg.Location
}

// DefaultMaxUploadBytes bounds statement files: a year of CAMT for a busy account is ~2 MB.
const DefaultMaxUploadBytes = 10 << 20

// Service holds the finance use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	clock     clock.Clock
	importers Importers
	cfg       ServiceConfig
	logger    *slog.Logger
	// fx converts across currencies for the transfer pairing (§9.53; nil: no such pairs). Set by
	// UseFX before serving.
	fx fxport.TxReader
}

// NewService builds the service.
func NewService(db DB, pub events.Publisher, ins Inserter, c clock.Clock, importers Importers, cfg ServiceConfig, logger *slog.Logger) *Service {
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = DefaultMaxUploadBytes
	}
	if importers == nil {
		importers = DefaultImporters()
	}
	if cfg.HistoryStart == nil {
		cfg.HistoryStart = identport.Fixed(identport.DefaultHistoryStart)
	}
	return &Service{db: db, publisher: pub, jobs: ins, clock: c, importers: importers, cfg: cfg, logger: logger}
}

// MaxUploadBytes is the statement file limit.
func (s *Service) MaxUploadBytes() int64 { return s.cfg.MaxUploadBytes }

type subject struct {
	kind  string
	id    uuid.UUID
	owner uuid.UUID
	hh    uuid.UUID
	vis   scope.Visibility
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sub subject, kind, origin string, payload map[string]any) error {
	var raw json.RawMessage
	if len(payload) > 0 {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: sub.kind, SubjectID: sub.id,
		OwnerID: sub.owner, HouseholdID: sub.hh, Visibility: sub.vis, Origin: origin, Payload: raw})
}

func accountSubject(a Account) subject {
	return subject{kind: SubjectAccount, id: a.ID, owner: a.OwnerID, hh: a.HouseholdID, vis: a.Visibility}
}

// ---- accounts ----

// ListAccounts returns the accounts visible in sc.
func (s *Service) ListAccounts(ctx context.Context, sc scope.Scope, ls ListScope) ([]Account, error) {
	if !ls.Valid() {
		return nil, fmt.Errorf("%w: scope", ErrInvalid)
	}
	var out []Account
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listAccounts(ctx, tx, ls)
		return err
	})
	return out, err
}

// AccountPatch changes an account; nil fields stay.
type AccountPatch struct {
	Name       *string
	Visibility *scope.Visibility
	// Kind set by a person; the guess leaves it alone afterwards.
	Kind *AccountKind
}

// UpdateAccount renames or (un)shares an account (owner only). Sharing a joint account shares its
// transactions in the same transaction.
func (s *Service) UpdateAccount(ctx context.Context, sc scope.Scope, id uuid.UUID, p AccountPatch) (Account, error) {
	if p.Visibility != nil && !p.Visibility.Valid() {
		return Account{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if p.Kind != nil && !p.Kind.Valid() {
		return Account{}, fmt.Errorf("%w: kind", ErrInvalid)
	}
	var name string
	if p.Name != nil {
		name = clean(*p.Name)
		if name == "" || len([]rune(name)) > 120 {
			return Account{}, fmt.Errorf("%w: name", ErrInvalid)
		}
	}
	var out Account
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := lockOwnedAccount(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if a.Kind == KindCash && p.Kind != nil {
			return fmt.Errorf("%w: a cash wallet keeps its kind", ErrInvalid)
		}
		if p.Visibility != nil && *p.Visibility == scope.Private {
			if err := cashGuard(ctx, tx, a); err != nil {
				return err
			}
		}
		changed, eventVis := false, a.Visibility
		if p.Name != nil && name != a.Name {
			if err := renameAccount(ctx, tx, id, name); err != nil {
				return err
			}
			changed = true
		}
		if p.Kind != nil && (*p.Kind != a.Kind || !a.KindManual) {
			if err := setAccountKind(ctx, tx, id, *p.Kind, true); err != nil {
				return err
			}
			changed = true
		}
		if p.Visibility != nil && *p.Visibility != a.Visibility {
			if *p.Visibility == scope.Household {
				if shared, err := sharedBySpouse(ctx, tx, a.IBAN); err != nil {
					return err
				} else if shared {
					return ErrSharedBySpouse
				}
			}
			txIDs, err := setAccountVisibility(ctx, tx, id, *p.Visibility)
			if err != nil {
				return err
			}
			if err := setSplitVisibility(ctx, tx, id, *p.Visibility); err != nil {
				return err
			}
			// Derived names depend on visibility (a shared booking is named only from shared ones).
			if _, err := refreshNames(ctx, tx, s.publisher, sc); err != nil {
				return err
			}
			for _, d := range s.cfg.Derived {
				if err := d.SetSubjectsVisibility(ctx, tx, SubjectTransaction, txIDs, *p.Visibility); err != nil {
					return err
				}
			}
			// Tell the household either way, so the spouse's view drops an account made private.
			changed, eventVis = true, scope.Household
		}
		if changed {
			sub := accountSubject(a)
			sub.vis = eventVis
			if err := s.publish(ctx, tx, sub, KindAccountUpdated, "user", nil); err != nil {
				return err
			}
		}
		out, err = getAccount(ctx, tx, id, false)
		return err
	})
	return out, err
}

// DeleteAccount removes an account with its transactions (owner only).
func (s *Service) DeleteAccount(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := lockOwnedAccount(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if err := cashGuard(ctx, tx, a); err != nil {
			return err
		}
		txIDs, err := deleteAccount(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, d := range s.cfg.Derived {
			if err := d.DeleteSubjects(ctx, tx, SubjectTransaction, txIDs); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, accountSubject(a), KindAccountDeleted, "user", nil)
	})
}

// lockOwnedAccount reads first without a lock: FOR UPDATE applies the owner-only UPDATE policy,
// which would turn the spouse's "not yours" into a misleading "not found" for a shared account.
func lockOwnedAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Account, error) {
	a, err := getAccount(ctx, tx, id, false)
	if err != nil {
		return Account{}, err
	}
	if a.OwnerID != sc.UserID {
		return Account{}, ErrForbidden
	}
	return getAccount(ctx, tx, id, true)
}

// ---- transactions ----

// ListTransactions returns one page of transactions visible in sc.
func (s *Service) ListTransactions(ctx context.Context, sc scope.Scope, f TxFilter) (TxPage, error) {
	if !f.Scope.Valid() || (f.TaxTag != "" && !knownTaxTag(f.TaxTag)) {
		return TxPage{}, fmt.Errorf("%w: filter", ErrInvalid)
	}
	if f.Category != "" {
		if _, ok := LookupCategory(f.Category); !ok {
			return TxPage{}, fmt.Errorf("%w: unknown category", ErrInvalid)
		}
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	f.Limit = min(f.Limit, 500)
	after, err := decodeCursor(f.Cursor)
	if err != nil {
		return TxPage{}, err
	}
	var items []Transaction
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		items, err = listTransactions(ctx, tx, f, after)
		return err
	})
	if err != nil {
		return TxPage{}, err
	}
	page := TxPage{Items: items}
	if len(items) > f.Limit {
		page.Items = items[:f.Limit]
		last := page.Items[f.Limit-1]
		page.NextCursor = txCursor{Date: last.BookingDate, ID: last.ID}.encode()
	}
	return page, nil
}

// CountTransactions counts the bookings f matches (its cursor and limit aside).
func (s *Service) CountTransactions(ctx context.Context, sc scope.Scope, f TxFilter) (int, error) {
	if !f.Scope.Valid() || (f.TaxTag != "" && !knownTaxTag(f.TaxTag)) {
		return 0, fmt.Errorf("%w: filter", ErrInvalid)
	}
	var n int
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM transactions t WHERE `+txFilterWhere, txFilterArgs(f)...).Scan(&n)
	})
	return n, err
}

// GetTransaction returns one transaction, with the hint why a card settlement or wallet payment
// has no counterpart.
func (s *Service) GetTransaction(ctx context.Context, sc scope.Scope, id uuid.UUID) (Transaction, error) {
	var t Transaction
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		t, err = s.withHint(ctx, tx, id)
		return err
	})
	if err != nil {
		return t, err
	}
	return s.withBroker(ctx, sc, t, nil), nil
}

// CategoryChange is a category set by a person (directly or by approving a proposal).
type CategoryChange struct {
	Category string
	// TaxTag: nil keeps the category's default; "" clears a manual tag back to the default.
	TaxTag *TaxTag
	// ProposalID makes the change idempotent for actions (one change row per proposal).
	ProposalID uuid.UUID
	Origin     string
}

// changeResult is what a correction did, for learning and for reverting.
type changeResult struct {
	Transaction Transaction
	Previous    previousCategory
	Changed     bool
}

type previousCategory struct {
	Category string `json:"category,omitempty"`
	Source   string `json:"source,omitempty"`
	TaxTag   string `json:"tax_tag,omitempty"`
	Review   bool   `json:"review"`
}

func validateChange(ch CategoryChange) error {
	if _, ok := LookupCategory(ch.Category); !ok {
		return fmt.Errorf("%w: unknown category %q", ErrInvalid, ch.Category)
	}
	if ch.TaxTag != nil && *ch.TaxTag != "" && !knownTaxTag(*ch.TaxTag) {
		return fmt.Errorf("%w: tax tag", ErrInvalid)
	}
	return nil
}

// setCategory applies a person's category inside tx: both members may categorise a shared
// transaction (co-owned exception, §9.1). It logs the change (proposal-idempotent) and publishes
// transaction.categorized as the actor.
func (s *Service) setCategory(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, ch CategoryChange) (changeResult, error) {
	if ch.ProposalID != uuid.Nil {
		var done bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM finance_category_changes WHERE proposal_id = $1)`,
			ch.ProposalID).Scan(&done); err != nil {
			return changeResult{}, err
		}
		if done {
			t, err := getTransaction(ctx, tx, id)
			return changeResult{Transaction: t}, err
		}
	}
	t, err := getTransaction(ctx, tx, id)
	if err != nil {
		return changeResult{}, err
	}
	if t.OwnerID != sc.UserID && t.Visibility != scope.Household {
		return changeResult{}, ErrNotFound
	}
	if err := ensureUnlocked(ctx, tx, id); err != nil { // §9.56
		return changeResult{}, err
	}
	if t, err = getTransactionForUpdate(ctx, tx, id); err != nil {
		return changeResult{}, err
	}
	if t.OwnerID != sc.UserID && t.CategorySource == SourcePair && Top(ch.Category) != "transfers" {
		// A transfer between the owner's own accounts: only the owner decides it is spending
		// (SetPairOverride); the other member's category would stay hidden from the totals.
		return changeResult{}, fmt.Errorf("%w: a transfer between the owner's own accounts", ErrForbidden)
	}
	prev := previousCategory{Category: t.CategoryKey, Source: string(t.CategorySource), TaxTag: string(t.TaxTag), Review: t.NeedsReview}
	tag, manual := DefaultTaxTag(ch.Category), false
	if ch.TaxTag != nil && *ch.TaxTag != "" {
		tag, manual = *ch.TaxTag, true
	}
	var proposal any
	if ch.ProposalID != uuid.Nil {
		proposal = ch.ProposalID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO finance_category_changes (owner_id, household_id, transaction_id, proposal_id,
		previous_category, previous_source, previous_tax_tag, previous_review, new_category)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, sc.UserID, sc.HouseholdID, id, proposal, nullable(prev.Category),
		nullable(prev.Source), nullable(prev.TaxTag), prev.Review, ch.Category); err != nil {
		return changeResult{}, err
	}
	// A person's category beats the pairing: a paired booking set to anything but a transfer is
	// spending from now on (pair_override), and what the pairing kept is dropped (owner only).
	var wasPaired bool
	if err := tx.QueryRow(ctx, `SELECT pre_pair IS NOT NULL AND owner_id = lh_user_id() FROM transactions WHERE id = $1`,
		id).Scan(&wasPaired); err != nil {
		return changeResult{}, err
	}
	transfer := Top(ch.Category) == "transfers"
	// One category by hand replaces a split into parts (§9.47), whatever the source says now (a
	// reverted action or the pairing may have changed it while the parts stayed).
	if err := dropSplitOnCategory(ctx, tx, id); err != nil {
		return changeResult{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = 'user', category_confidence = 1,
		category_rule_id = NULL, category_model = NULL, suggested_category = NULL, needs_review = false,
		is_transfer = CASE WHEN owner_id = lh_user_id() THEN $3 ELSE is_transfer END,
		pair_override = CASE WHEN owner_id = lh_user_id() AND pre_pair IS NOT NULL AND NOT $3 THEN 'spending'
			ELSE pair_override END,
		pre_pair = CASE WHEN owner_id = lh_user_id() THEN NULL ELSE pre_pair END,
		tax_tag = $4, tax_tag_manual = $5, categorized_at = $6 WHERE id = $1`,
		id, ch.Category, transfer, nullable(string(tag)), manual, s.clock.Now()); err != nil {
		return changeResult{}, err
	}
	if wasPaired && !transfer {
		// The former counterpart is restored by the next pairing run.
		if err := queuePair(ctx, s.jobs, tx, sc, nil); err != nil {
			return changeResult{}, err
		}
	}
	origin := ch.Origin
	if origin == "" {
		origin = "user"
	}
	if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: sc.UserID, hh: sc.HouseholdID, vis: t.Visibility},
		KindTxCategorized, origin, map[string]any{"category": ch.Category, "source": string(SourceUser)}); err != nil {
		return changeResult{}, err
	}
	out, err := getTransaction(ctx, tx, id)
	return changeResult{Transaction: out, Previous: prev, Changed: true}, err
}

// Categorize sets a category by hand. The correction teaches the pipeline: the merchant is
// remembered for the owner, and a rule is suggested (not activated) for this merchant or
// counterparty unless one exists.
func (s *Service) Categorize(ctx context.Context, sc scope.Scope, id uuid.UUID, ch CategoryChange) (Transaction, *Rule, error) {
	if err := validateChange(ch); err != nil {
		return Transaction{}, nil, err
	}
	var out Transaction
	var suggestion *Rule
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		res, err := s.setCategory(ctx, tx, sc, id, ch)
		if err != nil {
			return err
		}
		out = res.Transaction
		if res.Previous.Category == ch.Category && res.Previous.Source == string(SourceUser) {
			return nil
		}
		suggestion, err = s.learn(ctx, tx, sc, out)
		return err
	})
	return out, suggestion, err
}

// learn records a correction: the merchant for the caller's future transactions and a suggested
// rule they can accept (and share) in the UI.
func (s *Service) learn(ctx context.Context, tx pgx.Tx, sc scope.Scope, t Transaction) (*Rule, error) {
	if never, err := isNoAuto(ctx, tx, t); err != nil || never {
		return nil, err // §9.66: a «never guess» merchant is decided booking by booking
	}
	if t.MerchantKey != "" {
		if err := learnMerchant(ctx, tx, sc, Merchant{Key: t.MerchantKey, Name: t.MerchantName}, t.CategoryKey, "user", 1); err != nil {
			return nil, err
		}
	}
	r := Rule{Visibility: scope.Private, Op: OpEquals, CategoryKey: t.CategoryKey, Status: RuleSuggested}
	switch {
	case t.MerchantKey != "":
		r.Field, r.Value = FieldMerchant, t.MerchantKey
	case t.Counterparty != "":
		r.Field, r.Value = FieldCounterparty, truncate(t.Counterparty, 120)
	default:
		return nil, nil
	}
	existing, err := activeRules(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, e := range existing {
		if e.OwnerID == sc.UserID && e.Field == r.Field && e.Op == r.Op && strings.EqualFold(e.Value, r.Value) {
			return nil, nil
		}
	}
	rule, created, err := insertRule(ctx, tx, sc, r)
	if err != nil || !created {
		return nil, err
	}
	return &rule, nil
}

// ---- ingest ----

// ingestResult counts what an ingest did.
type ingestResult struct {
	Imported   int
	Duplicates int
	// SkippedOld counts bookings before the household's "load data since" date.
	SkippedOld int
}

// historyStart is the household's "load data since" date.
func (s *Service) historyStart(ctx context.Context, sc scope.Scope) (time.Time, error) {
	t, err := s.cfg.HistoryStart.HistoryStart(ctx, sc)
	if err != nil {
		return time.Time{}, fmt.Errorf("finance: load data since: %w", err)
	}
	return t, nil
}

// ingest stores new bookings of acct inside tx, publishes transaction.imported for each and queues
// the owner's categorisation. Bookings the account already has are counted as duplicates; those
// booked before since (the "load data since" date) are skipped and counted as SkippedOld.
func (s *Service) ingest(ctx context.Context, tx pgx.Tx, acct Account, importID *uuid.UUID, src TxSource, raws []RawTransaction,
	origin string, since time.Time) (ingestResult, error) {
	var res ingestResult
	kept := raws[:0:0]
	for _, r := range raws {
		if r.BookingDate.Before(since) {
			res.SkippedOld++
			continue
		}
		kept = append(kept, r)
	}
	raws = kept
	hashes := dedupeHashes(acct.ID, raws)
	known, err := otherSourceBookings(ctx, tx, acct.ID, src, raws)
	if err != nil {
		return res, err
	}
	var stored []uuid.UUID
	// The owner's hiding rules (hide.go) decide at once whether a booking of a shared account is
	// stored hidden from other members; ingest runs in the account owner's scope.
	hiding := false
	if acct.Visibility == scope.Household && acct.Kind != KindCash {
		if hiding, err = hasHideRules(ctx, tx); err != nil {
			return res, err
		}
	}
	for i, r := range raws {
		if r.Currency == "" {
			r.Currency = acct.Currency
		}
		// The same booking from another source (bank API vs. statement file) differs in purpose
		// text and counterparty IBAN, so its hash differs: match it by day and amount, each
		// stored booking standing for one incoming one.
		if k := bookingKey(r.BookingDate, r.Amount); known[k] > 0 {
			known[k]--
			res.Duplicates++
			continue
		}
		var hideRule *hideRuleMatch
		if hiding {
			if hideRule, err = matchHideRule(ctx, tx, r); err != nil {
				return res, err
			}
		}
		id, ok, err := insertTransaction(ctx, tx, acct, importID, src, r, hashes[i], hideRule)
		if err != nil {
			return res, err
		}
		if !ok {
			res.Duplicates++
			continue
		}
		res.Imported++
		stored = append(stored, id)
		vis := acct.Visibility
		if hideRule != nil {
			vis = scope.Private
		}
		if err := s.publish(ctx, tx, subject{kind: SubjectTransaction, id: id, owner: acct.OwnerID, hh: acct.HouseholdID,
			vis: vis}, KindTxImported, origin, map[string]any{"account_id": acct.ID.String(), "source": string(src)}); err != nil {
			return res, err
		}
	}
	// Bank feed guard: new direct debits against the account's history (debitwatch.go).
	if err := s.watchDebits(ctx, tx, acct, stored); err != nil {
		return res, err
	}
	if res.Imported > 0 {
		owner := scope.Scope{UserID: acct.OwnerID, HouseholdID: acct.HouseholdID}
		if _, err := refreshNames(ctx, tx, s.publisher, owner); err != nil {
			return res, err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, CategorizeArgs{ScopedArgs: jobs.Scoped(scope.Scope{UserID: acct.OwnerID,
			HouseholdID: acct.HouseholdID})}, nil); err != nil {
			return res, err
		}
	}
	return res, nil
}

// ImportInput is an uploaded statement.
type ImportInput struct {
	Filename   string
	Data       []byte
	AccountID  *uuid.UUID
	Visibility scope.Visibility // for an account the file creates; default private
	// SkipRows are rows the person excluded after the preview (§9.66): indices into the file's
	// bookings as PreviewImport numbers them.
	SkipRows []int
	// SkipRowsSet: SkipRows is the person's choice after a preview (the form sent skip_rows, perhaps
	// empty). Without it, a file imported before keeps the rows left out then out.
	SkipRowsSet bool
}

// Import reads a statement file into the account it names (or AccountID). A file imported before
// returns the earlier import (created false).
func (s *Service) Import(ctx context.Context, sc scope.Scope, in ImportInput) (Import, bool, error) {
	if len(in.Data) == 0 {
		return Import{}, false, fmt.Errorf("%w: empty file", ErrInvalid)
	}
	if int64(len(in.Data)) > s.cfg.MaxUploadBytes {
		return Import{}, false, ErrTooLarge
	}
	if in.Visibility == "" {
		in.Visibility = scope.Private
	}
	if !in.Visibility.Valid() {
		return Import{}, false, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	imp, err := s.importers.Pick(in.Filename, in.Data)
	if err != nil {
		return Import{}, false, err
	}
	st, err := imp.Parse(in.Data)
	if err != nil {
		return Import{}, false, err
	}
	all := st.Transactions
	skip, err := normSkips(in.SkipRows, len(all))
	if err != nil {
		return Import{}, false, err
	}
	if st.Transactions, err = skipRows(all, skip); err != nil {
		return Import{}, false, err
	}
	since, err := s.historyStart(ctx, sc)
	if err != nil {
		return Import{}, false, err
	}
	sum := sha256.Sum256(in.Data)
	src := TxCSV
	switch imp.Format() {
	case string(TxCAMT053):
		src = TxCAMT053
	case string(TxMT940):
		src = TxMT940
	}
	var out Import
	created := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		prev, err := findImport(ctx, tx, sum[:])
		if err == nil {
			out = prev
			// Rows left out then stay out, unless the person ticked them again in a new preview
			// (rows past the listed ones were never shown there, so they stay out either way).
			eff := prev.SkippedRows
			if in.SkipRowsSet {
				eff = keptSkips(skip, prev.SkippedRows)
			}
			newlyIn := !subsetOf(prev.SkippedRows, eff)
			if prev.SkippedOld == 0 && !newlyIn {
				return nil
			}
			// The file had rows older than the "load data since" date then (the date may be
			// earlier now), or the person ticked a row left out then: import what is in range
			// today into the same import.
			raws, err := skipRows(all, eff)
			if err != nil {
				return err
			}
			var re bool
			out, re, err = s.reimport(ctx, tx, sc, prev, src, raws, eff, since)
			created = re
			return err
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		acct, err := s.importAccount(ctx, tx, sc, in, st)
		if err != nil {
			return err
		}
		id, err := insertImport(ctx, tx, sc, acct.ID, imp.Format(), in.Filename, sum[:])
		if err != nil {
			return err
		}
		res, err := s.ingest(ctx, tx, acct, &id, src, st.Transactions, "user", since)
		if err != nil {
			return err
		}
		if err := finishImport(ctx, tx, id, res.Imported, res.Duplicates, res.SkippedOld); err != nil {
			return err
		}
		if err := storeImportSkips(ctx, tx, id, skip); err != nil {
			return err
		}
		if err := storeImportOpening(ctx, tx, id, st); err != nil {
			return err
		}
		var through *time.Time
		for _, t := range st.Transactions {
			if through == nil || t.BookingDate.After(*through) {
				d := t.BookingDate
				through = &d
			}
		}
		if acct.Source == AccountFile {
			if err := storeSync(ctx, tx, acct.ID, syncUpdate{at: s.clock.Now(), syncedThrough: through, balance: st.Balance,
				balanceAt: st.BalanceAt}); err != nil {
				return err
			}
		}
		created = true
		out = Import{ID: id, AccountID: acct.ID, AccountName: acct.Name, Format: imp.Format(), Filename: in.Filename,
			Imported: res.Imported, Duplicates: res.Duplicates, SkippedOld: res.SkippedOld, SkippedRows: skip,
			CreatedAt: s.clock.Now()}
		return s.publish(ctx, tx, accountSubject(acct), KindAccountUpdated, "user", nil)
	})
	return out, created, err
}

// reimport ingests a file imported before again, because some of its rows were older than the
// "load data since" date at the time or the person ticked a row left out then (raws are the
// file's rows without skip, the rows left out now). Rows stored then count as duplicates of
// themselves and are left out of the totals: imported grows by what is new, skipped_old is what is
// still too old. changed is false when nothing new was stored (the earlier import is answered as
// is).
func (s *Service) reimport(ctx context.Context, tx pgx.Tx, sc scope.Scope, prev Import, src TxSource, raws []RawTransaction,
	skip []int, since time.Time) (Import, bool, error) {
	acct, err := lockOwnedAccount(ctx, tx, sc, prev.AccountID)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		return prev, false, nil
	}
	if err != nil {
		return prev, false, err
	}
	res, err := s.ingest(ctx, tx, acct, &prev.ID, src, raws, "user", since)
	if err != nil || (res.Imported == 0 && res.SkippedOld >= prev.SkippedOld) {
		// Nothing new stored and nothing newly in range (the date is the same or moved later):
		// rows stored before stay counted as imported, never also as skipped, so the earlier
		// record is kept as is.
		return prev, false, err
	}
	out := prev
	out.Imported, out.SkippedOld, out.SkippedRows = prev.Imported+res.Imported, res.SkippedOld, skip
	if err := finishImport(ctx, tx, prev.ID, out.Imported, out.Duplicates, out.SkippedOld); err != nil {
		return prev, false, err
	}
	if err := storeImportSkips(ctx, tx, prev.ID, skip); err != nil {
		return prev, false, err
	}
	if res.Imported == 0 {
		return out, false, nil
	}
	return out, true, s.publish(ctx, tx, accountSubject(acct), KindAccountUpdated, "user", nil)
}

// importAccount resolves the target account: the given one (owner only), the caller's account
// with the file's IBAN, or a new file account. A joint account the spouse already shares is
// refused instead of being duplicated.
func (s *Service) importAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, in ImportInput, st Statement) (Account, error) {
	if in.AccountID != nil {
		a, err := lockOwnedAccount(ctx, tx, sc, *in.AccountID)
		if err != nil {
			return Account{}, err
		}
		if st.IBAN != "" && a.IBAN != "" && st.IBAN != a.IBAN {
			return Account{}, fmt.Errorf("%w: the file belongs to another account (IBAN mismatch)", ErrInvalid)
		}
		return a, nil
	}
	if st.IBAN == "" && st.AccountUID != "" {
		return s.cardAccount(ctx, tx, sc, in, st)
	}
	if st.IBAN == "" {
		return Account{}, ErrNeedAccount
	}
	a, err := ownAccountByKey(ctx, tx, "", st.IBAN)
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Account{}, err
	}
	if shared, err := sharedBySpouse(ctx, tx, st.IBAN); err != nil {
		return Account{}, err
	} else if shared {
		return Account{}, ErrSharedBySpouse
	}
	currency := st.Currency
	if len(currency) != 3 {
		currency = "EUR"
	}
	name := st.BankName
	if name == "" {
		name = "Konto"
	}
	name = truncate(name+" …"+st.IBAN[len(st.IBAN)-4:], 120)
	id, err := insertAccount(ctx, tx, sc, newAccount{source: AccountFile, visibility: in.Visibility, iban: st.IBAN,
		name: name, bankName: st.BankName, currency: currency})
	if err != nil {
		return Account{}, err
	}
	a, err = getAccount(ctx, tx, id, true)
	if err != nil {
		return Account{}, err
	}
	return a, s.publish(ctx, tx, accountSubject(a), KindAccountCreated, "user", nil)
}

// cardAccount resolves the account of a card statement (no IBAN; the card number's last digits
// in st.AccountUID): the caller's account with that key, else a new file account of the card's
// kind.
func (s *Service) cardAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, in ImportInput, st Statement) (Account, error) {
	a, err := ownCardAccount(ctx, tx, st)
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Account{}, err
	}
	currency := st.Currency
	if len(currency) != 3 {
		currency = "EUR"
	}
	name := firstNonEmpty(st.AccountName, st.BankName, "Karte")
	id, err := insertAccount(ctx, tx, sc, newAccount{source: AccountFile, visibility: in.Visibility, providerUID: st.AccountUID,
		name: truncate(name, 120), bankName: st.BankName, currency: currency, kind: st.Kind})
	if err != nil {
		return Account{}, err
	}
	a, err = getAccount(ctx, tx, id, true)
	if err != nil {
		return Account{}, err
	}
	return a, s.publish(ctx, tx, accountSubject(a), KindAccountCreated, "user", nil)
}

// ListImports returns the caller's recent imports.
func (s *Service) ListImports(ctx context.Context, sc scope.Scope) ([]Import, error) {
	var out []Import
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listImports(ctx, tx, 50)
		return err
	})
	return out, err
}
