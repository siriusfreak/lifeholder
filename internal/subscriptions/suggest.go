package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Terms from a linked contract: when a contract document is linked to a subscription without terms
// (by the detection run or a person), a job on the LLM bulk queue (under the daily budget) reads
// its terms, numbers and the company's address with the strict terms schema and stores them as a
// suggestion. Nothing reaches the subscription until a person accepts it (§9.13: reviewed before
// saving). The suggestion has the link's visibility, so a private contract's text stays its
// owner's even on a shared subscription.

// TermsSuggestionRow is a stored suggestion.
type TermsSuggestionRow struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	SubscriptionID uuid.UUID
	DocumentID     uuid.UUID
	DocumentTitle  string
	Status         string // pending | accepted | dismissed
	TermsSuggestion
}

// ContractTermsArgs reads one linked contract's terms (ids only, §9.2).
type ContractTermsArgs struct {
	jobs.ScopedArgs
	SubscriptionID uuid.UUID `json:"subscription_id"`
	DocumentID     uuid.UUID `json:"document_id"`
}

// Kind implements river.JobArgs.
func (ContractTermsArgs) Kind() string { return "subscriptions.contract_terms" }

// InsertOpts implements river.JobArgsWithInsertOpts: the bulk LLM queue, once per link.
func (ContractTermsArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMBulk, MaxAttempts: 8, Priority: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// ContractTermsWorker runs ContractTermsArgs.
type ContractTermsWorker struct {
	river.WorkerDefaults[ContractTermsArgs]
	svc    *Service
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *ContractTermsWorker) Timeout(*river.Job[ContractTermsArgs]) time.Duration {
	return 3 * time.Minute
}

// Work implements river.Worker.
func (w *ContractTermsWorker) Work(ctx context.Context, job *river.Job[ContractTermsArgs]) error {
	made, err := w.svc.SuggestTerms(ctx, job.Args.Scope(), job.Args.SubscriptionID, job.Args.DocumentID)
	var verr *llm.ValidationError
	switch {
	case errors.Is(err, llm.ErrBudgetExceeded):
		// Today's LLM budget is spent: try again later instead of losing the suggestion (it is
		// queued only once per link).
		return river.JobSnooze(time.Hour)
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrDocumentNotFound), errors.Is(err, ErrNoText),
		errors.Is(err, llm.ErrRefused), errors.As(err, &verr):
		// The link or the document went, or there is nothing to read: no retry.
		w.logger.InfoContext(ctx, "subscriptions: contract terms not read", "reason", jobs.Safe("skipped", err).Error())
		return nil
	case err != nil:
		return jobs.Safe("reading contract terms failed", err)
	}
	w.logger.InfoContext(ctx, "subscriptions: contract terms read", "suggested", made)
	return nil
}

// queueTerms queues the terms reading of a contract linked to a subscription that has no terms
// yet (and no suggestion from that document): a no-op without an extractor.
func (s *Service) queueTerms(ctx context.Context, tx pgx.Tx, sc scope.Scope, sub Subscription, docID uuid.UUID) error {
	if s.extractor == nil || sub.Terms.Source != "" || s.jobs == nil {
		return nil
	}
	var known bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscription_terms_suggestions WHERE owner_id = lh_user_id()
		AND subscription_id = $1 AND document_id = $2)`, sub.ID, docID).Scan(&known); err != nil || known {
		return err
	}
	_, err := s.jobs.InsertTx(ctx, tx, ContractTermsArgs{ScopedArgs: jobs.Scoped(sc), SubscriptionID: sub.ID, DocumentID: docID}, nil)
	return err
}

// SuggestTerms reads a linked contract's terms and stores them as a pending suggestion. made is
// false when there was nothing to do (terms set meanwhile, a suggestion exists, the link is gone).
func (s *Service) SuggestTerms(ctx context.Context, sc scope.Scope, subID, docID uuid.UUID) (bool, error) {
	if s.extractor == nil {
		return false, nil
	}
	var sub Subscription
	skip := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if sub, err = getSub(ctx, tx, subID, false); err != nil {
			return err
		}
		var linked, known bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM evidence_links WHERE owner_id = lh_user_id()
				AND from_kind = $1 AND from_id = $2 AND to_kind = $3 AND to_id = $4),
			EXISTS (SELECT 1 FROM subscription_terms_suggestions WHERE owner_id = lh_user_id()
				AND subscription_id = $4 AND document_id = $2)`,
			linkFromKind, docID, linkToKind, subID).Scan(&linked, &known); err != nil {
			return err
		}
		skip = !linked || known || sub.Terms.Source != ""
		return nil
	})
	if err != nil || skip {
		return false, err
	}
	text, source, err := s.termsText(ctx, sc, TermsSource{DocumentID: &docID})
	if err != nil {
		return false, err
	}
	sug, err := s.readTerms(ctx, sub, text, source)
	if err != nil {
		return false, err
	}
	terms, err := json.Marshal(termsJSON(sug.Terms, sug.AnyTime))
	if err != nil {
		return false, err
	}
	made := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		vis, err := linkVisibility(ctx, tx, subID, docID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO subscription_terms_suggestions (owner_id, household_id, visibility,
				subscription_id, document_id, terms, contract_number, customer_number, provider_name, provider_address, quote,
				provider, model)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			ON CONFLICT (owner_id, subscription_id, document_id) DO NOTHING`,
			sc.UserID, sc.HouseholdID, string(vis), subID, docID, terms, sug.ContractNumber, sug.CustomerNumber,
			truncateRunes(sug.ProviderName, 200), sug.ProviderAddress, sug.Quote, sug.Provider, sug.Model)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		made = true
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, subID, sc, vis, "ingest", map[string]string{"change": "terms_suggested"})
	})
	return made, err
}

// termsDoc is the stored shape of suggested terms.
type termsDoc struct {
	Start    *string `json:"contract_start"`
	End      *string `json:"contract_end"`
	MinTerm  int     `json:"min_term_months"`
	Notice   int     `json:"notice_value"`
	Unit     string  `json:"notice_unit"`
	MonthEnd bool    `json:"notice_month_end"`
	Renewal  int     `json:"renewal_months"`
	Consumer bool    `json:"consumer_rules"`
	AnyTime  bool    `json:"any_time"`
	Source   string  `json:"source"`
}

func termsJSON(t Terms, anyTime bool) termsDoc {
	str := func(p *time.Time) *string {
		if p == nil {
			return nil
		}
		s := p.Format(time.DateOnly)
		return &s
	}
	return termsDoc{Start: str(t.Start), End: str(t.End), MinTerm: t.MinTermMonths, Notice: t.NoticeValue,
		Unit: string(t.NoticeUnit), MonthEnd: t.NoticeMonthEnd, Renewal: t.RenewalMonths, Consumer: t.Consumer, AnyTime: anyTime,
		Source: t.Source}
}

func (d termsDoc) terms() (Terms, bool) {
	date := func(s *string) *time.Time {
		if s == nil {
			return nil
		}
		t, err := time.Parse(time.DateOnly, *s)
		if err != nil {
			return nil
		}
		return &t
	}
	t := Terms{Start: date(d.Start), End: date(d.End), MinTermMonths: d.MinTerm, NoticeValue: d.Notice,
		NoticeUnit: NoticeUnit(d.Unit), NoticeMonthEnd: d.MonthEnd, RenewalMonths: d.Renewal, Consumer: d.Consumer,
		Source: d.Source}
	if t.NoticeValue == 0 || !t.NoticeUnit.Valid() {
		t.NoticeValue, t.NoticeUnit = 0, ""
	}
	return t, d.AnyTime
}

// listSuggestions returns the visible suggestions of a subscription, pending first.
func listSuggestions(ctx context.Context, tx pgx.Tx, subID uuid.UUID) ([]TermsSuggestionRow, error) {
	rows, err := tx.Query(ctx, `SELECT g.id, g.owner_id, g.visibility, g.subscription_id, g.document_id, COALESCE(d.title, ''),
			g.status, g.terms, g.contract_number, g.customer_number, g.provider_name, g.provider_address, g.quote, g.provider,
			g.model
		FROM subscription_terms_suggestions g JOIN documents d ON d.id = g.document_id
		WHERE g.subscription_id = $1 AND g.status <> 'dismissed'
		ORDER BY g.status = 'pending' DESC, g.created_at DESC, g.id LIMIT 20`, subID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSuggestion)
}

func scanSuggestion(r pgx.CollectableRow) (TermsSuggestionRow, error) {
	var g TermsSuggestionRow
	var vis string
	var raw []byte
	if err := r.Scan(&g.ID, &g.OwnerID, &vis, &g.SubscriptionID, &g.DocumentID, &g.DocumentTitle, &g.Status, &raw,
		&g.ContractNumber, &g.CustomerNumber, &g.ProviderName, &g.ProviderAddress, &g.Quote, &g.Provider, &g.Model); err != nil {
		return g, err
	}
	g.Visibility = scope.Visibility(vis)
	var d termsDoc
	if err := json.Unmarshal(raw, &d); err != nil {
		return g, err
	}
	g.Terms, g.AnyTime = d.terms()
	return g, nil
}

// AcceptTermsSuggestion stores a suggestion's terms on its subscription (with the document as
// their source) and fills the contract and customer numbers and the company's address where
// they are empty, in one transaction. Only the suggestion's owner decides on it. A private
// suggestion (from a private document) on a shared subscription puts what it read in front of
// the other member: share must say the person agreed (§9.15), else ErrShareConfirm.
func (s *Service) AcceptTermsSuggestion(ctx context.Context, sc scope.Scope, id uuid.UUID, share bool) (Subscription, error) {
	var out Subscription
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT g.id, g.owner_id, g.visibility, g.subscription_id, g.document_id, COALESCE(d.title, ''),
				g.status, g.terms, g.contract_number, g.customer_number, g.provider_name, g.provider_address, g.quote,
				g.provider, g.model
			FROM subscription_terms_suggestions g JOIN documents d ON d.id = g.document_id WHERE g.id = $1 FOR UPDATE OF g`, id)
		if err != nil {
			return err
		}
		g, err := pgx.CollectExactlyOneRow(rows, scanSuggestion)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if g.OwnerID != sc.UserID {
			return ErrNotOwner
		}
		if g.Status != "pending" {
			return fmt.Errorf("%w: the suggestion was decided", ErrConflict)
		}
		if g.Visibility != scope.Household && !share {
			var shared bool
			if err := tx.QueryRow(ctx, `SELECT visibility = 'household' FROM subscriptions WHERE id = $1`,
				g.SubscriptionID).Scan(&shared); err != nil {
				return err
			}
			if shared {
				return ErrShareConfirm
			}
		}
		terms := g.Terms
		terms.Source = "document"
		if g.AnyTime {
			terms.RenewalMonths = 0
		}
		if err := checkTerms(terms); err != nil {
			return err
		}
		doc := g.DocumentID
		if _, err := s.setTermsTx(ctx, tx, sc, g.SubscriptionID, terms, &doc); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET
				contract_number = COALESCE(contract_number, NULLIF($2, '')),
				customer_number = COALESCE(customer_number, NULLIF($3, '')),
				provider_address = COALESCE(provider_address, NULLIF($4, ''))
			WHERE id = $1`, g.SubscriptionID, g.ContractNumber, g.CustomerNumber, g.ProviderAddress); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE subscription_terms_suggestions SET status = 'accepted' WHERE id = $1`, id); err != nil {
			return err
		}
		out, err = getSub(ctx, tx, g.SubscriptionID, false)
		return err
	})
	if err != nil {
		return Subscription{}, err
	}
	// Reminders for the new deadline (task, calendar) come from the owner's next detection run.
	return out, s.RequestRefresh(ctx, scope.Scope{UserID: out.OwnerID, HouseholdID: out.HouseholdID})
}

// DismissTermsSuggestion drops a suggestion (it is not made again from that document).
func (s *Service) DismissTermsSuggestion(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var sub uuid.UUID
		var vis string
		err := tx.QueryRow(ctx, `UPDATE subscription_terms_suggestions SET status = 'dismissed'
			WHERE id = $1 AND owner_id = lh_user_id() AND status = 'pending' RETURNING subscription_id, visibility`, id).Scan(&sub, &vis)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, sub, sc, scope.Visibility(vis), "user", map[string]string{"change": "terms_suggestion"})
	})
}
