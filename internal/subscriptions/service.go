package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// DB is the part of db.DB the use cases need: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the periodic member fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	jobs.ManyInserter
}

// Tasks creates and closes the module's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// SourceDocument is what the terms extraction needs from a document.
type SourceDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Text       string // the extraction's transcription; "" before extraction
}

// DocumentReader reads one document in the caller's scope (documents.Service adapted in main); a
// missing or invisible document is ErrDocumentNotFound.
type DocumentReader interface {
	Document(ctx context.Context, s scope.Scope, id uuid.UUID) (SourceDocument, error)
}

// CalendarEvent is an all-day reminder in the person's «Lifeholder» calendar.
type CalendarEvent struct {
	Title       string
	Date        time.Time
	Description string
}

// CalendarProposer proposes a calendar entry (calendar.create_event, approved by the person, §9.10)
// and withdraws a proposal that is still pending when its deadline moved (one already decided is
// left alone: nil).
type CalendarProposer interface {
	ProposeCalendarEvent(ctx context.Context, s scope.Scope, e CalendarEvent) (uuid.UUID, error)
	WithdrawCalendarEvent(ctx context.Context, s scope.Scope, proposalID uuid.UUID) error
}

// Event kinds this module publishes.
const (
	KindDetected        = "subscription.detected"
	KindUpdated         = "subscription.updated"
	KindPriceChanged    = "subscription.price_changed"
	KindChargeMissing   = "subscription.charge_missing"
	KindChargedTwice    = "subscription.charged_twice"
	KindCancellationDue = "subscription.cancellation_due"
	KindSignalFound     = "subscription.signal_found"
	KindTrialEnding     = "subscription.trial_ending"
	// KindChargedAfterCancel: a charge after the end a sent Kündigung named.
	KindChargedAfterCancel = "subscription.charged_after_cancel"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return append([]events.KindSpec{
		{Kind: KindDetected, SubjectKind: SubjectSubscription, Description: "a recurring payment was found; payload: cadence, confidence, origin"},
		{Kind: KindUpdated, SubjectKind: SubjectSubscription, Description: "a person changed a subscription (status, terms, tax marks, documents)"},
		{Kind: KindPriceChanged, SubjectKind: SubjectSubscription, Description: "the amount went up; payload: old_amount, new_amount, on, source (bank|mail)"},
		{Kind: KindChargeMissing, SubjectKind: SubjectSubscription, Description: "an expected charge is overdue past its grace; payload: expected_on"},
		{Kind: KindChargedTwice, SubjectKind: SubjectSubscription, Description: "a second charge inside one period; payload: on, amount"},
		{Kind: KindCancellationDue, SubjectKind: SubjectSubscription, Description: "the last day to cancel is within the reminder window (or a trial ends); payload: cancel_by, days_left"},
		{Kind: KindSignalFound, SubjectKind: SubjectSignal, Description: "mail says something about a subscription (private); payload: kind"},
		{Kind: KindChargedAfterCancel, SubjectKind: SubjectSubscription, Description: "a charge after the end a sent Kündigung named; payload: on, amount, source"},
		{Kind: KindPoolUpdated, SubjectKind: SubjectSubscription, Description: "the participants or payments of a shared subscription («Shared with others», «Складчина») changed; payload: change"},
		{Kind: KindTrialEnding, SubjectKind: SubjectSignal, Description: "mail says a free trial ends: cancel before it turns paid (private); payload: cancel_by, days_left"},
	}, promoKindSpecs()...)
}

// Service holds the subscription use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	bookings  finport.Bookings
	payables  mailport.Payables         // nil: no mail subscriptions or receipt names
	mail      mailport.SubscriptionMail // nil: no mail signals
	docs      DocumentReader            // nil: no document links or terms from documents
	extractor Extractor                 // nil: terms by hand only
	tasks     Tasks                     // nil: no to-dos
	calendar  CalendarProposer          // nil: no calendar reminders
	bonuses   BonusReceivables          // nil: a Neukundenbonus is only watched here (late-bound)
	// supplyEnds: utility contracts' supply ends per subscription (late-bound); nil: none.
	supplyEnds SupplyEnds
	// law is the consumer-contract law of the caller's household (nil or none: the terms as stated).
	law    regimes.Resolver[contractlaw.Law]
	clock  clock.Clock
	loc    *time.Location
	logger *slog.Logger
	// vocab checks the categories and tax kinds a write stores (ADR 0002 §3; Module.UseVocabulary).
	vocab *vocab.Holder
}

// today is the household's current day.
func (s *Service) today() time.Time { return day(s.clock.Now().In(s.loc)) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, kind, subject string, id uuid.UUID, sc scope.Scope,
	v scope.Visibility, origin string, payload any) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subject, SubjectID: id, OwnerID: sc.UserID,
		HouseholdID: sc.HouseholdID, Visibility: v, Origin: origin, Payload: mustJSON(payload)})
}

// ListFilter narrows List.
type ListFilter struct {
	Scope     ListScope
	Status    Status
	Category  Category
	AccountID *uuid.UUID
}

// List returns the visible subscriptions, ignored ones last.
func (s *Service) List(ctx context.Context, sc scope.Scope, f ListFilter) ([]Subscription, error) {
	if f.Scope == "" {
		f.Scope = ListAll
	}
	if !f.Scope.Valid() || (f.Status != "" && !f.Status.Valid()) || (f.Category != "" && !s.knownCategory(f.Category)) {
		return nil, fmt.Errorf("%w: filter", ErrInvalid)
	}
	var subs []Subscription
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		subs, err = labeledSubs(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	names, err := s.accountNames(ctx, sc)
	if err != nil {
		return nil, err
	}
	out := subs[:0]
	for _, x := range subs {
		if !f.Scope.includes(sc.UserID, x.OwnerID, x.Visibility) || (f.Status != "" && x.Status != f.Status) ||
			(f.Category != "" && x.Category != f.Category) ||
			(f.AccountID != nil && (x.AccountID == nil || *x.AccountID != *f.AccountID)) {
			continue
		}
		if x.AccountID != nil {
			x.AccountName = names[*x.AccountID]
		}
		out = append(out, x)
	}
	return out, nil
}

func (s *Service) accountNames(ctx context.Context, sc scope.Scope) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if s.bookings == nil {
		return out, nil
	}
	accs, err := s.bookings.BookingAccounts(ctx, sc)
	if err != nil {
		return nil, err
	}
	for _, a := range accs {
		name := a.Name
		if a.IBANTail != "" && !strings.Contains(name, a.IBANTail) {
			name += " ·" + a.IBANTail
		}
		out[a.ID] = name
	}
	return out, nil
}

// labeledSubs is listSubs with the names the caller sees (labelSubs among all visible ones).
func labeledSubs(ctx context.Context, tx pgx.Tx) ([]Subscription, error) {
	subs, err := listSubs(ctx, tx, false)
	if err != nil {
		return nil, err
	}
	locale, err := userLocale(ctx, tx)
	if err != nil {
		return nil, err
	}
	labelSubs(subs, locale, false)
	return subs, nil
}

// Get returns one subscription with its charges, events, signals and documents.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Detail, error) {
	var out Detail
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out.Subscription, err = getSub(ctx, tx, id, false); err != nil {
			return err
		}
		all, err := labeledSubs(ctx, tx)
		if err != nil {
			return err
		}
		for _, x := range all {
			if x.ID == id {
				out.Display = x.Display
			}
		}
		if out.Charges, err = listCharges(ctx, tx, id); err != nil {
			return err
		}
		if out.Events, err = listEvents(ctx, tx, &id, false); err != nil {
			return err
		}
		if out.Signals, err = listSignals(ctx, tx, &id, false); err != nil {
			return err
		}
		if out.Documents, err = listDocuments(ctx, tx, id); err != nil {
			return err
		}
		if out.Suggestions, err = listSuggestions(ctx, tx, id); err != nil {
			return err
		}
		out.Merged, err = mergedSubs(ctx, tx, id)
		return err
	})
	if err != nil {
		return Detail{}, err
	}
	if out.AccountID != nil {
		names, err := s.accountNames(ctx, sc)
		if err != nil {
			return Detail{}, err
		}
		out.AccountName = names[*out.AccountID]
	}
	return out, nil
}

// NewSubscription is a subscription added by hand.
type NewSubscription struct {
	Name      string
	Amount    decimal.Decimal
	Currency  string
	Cadence   Cadence
	Category  Category
	NextOn    *time.Time
	AccountID *uuid.UUID
	Shared    bool
	Notes     string
	// SignalID: the mail signal it was created from (linked to it).
	SignalID *uuid.UUID
	// Contract: added in «Договоры» (kept there even without terms or documents).
	Contract bool
}

// Create adds a manual subscription (active).
func (s *Service) Create(ctx context.Context, sc scope.Scope, n NewSubscription) (Subscription, error) {
	n.Name = clean(n.Name)
	if n.Currency == "" {
		n.Currency = "EUR"
	}
	if n.Category == "" {
		n.Category = GuessCategory(n.Name, "")
	}
	if n.Name == "" || n.Amount.IsNegative() || !n.Cadence.Valid() || !s.knownCategory(n.Category) || len(n.Currency) != 3 ||
		len([]rune(n.Notes)) > 2000 {
		return Subscription{}, fmt.Errorf("%w: name, amount, cadence or category", ErrInvalid)
	}
	if n.AccountID != nil {
		// Only an account the caller sees can pay it.
		names, err := s.accountNames(ctx, sc)
		if err != nil {
			return Subscription{}, err
		}
		if _, ok := names[*n.AccountID]; !ok {
			return Subscription{}, fmt.Errorf("%w: account", ErrInvalid)
		}
	}
	vis := scope.Private
	if n.Shared {
		vis = scope.Household
	}
	var out Subscription
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, status, origin, name,
				name_manual, merchant, category, category_manual, account_id, amount, currency, amount_manual, cadence,
				cadence_manual, next_charge, notes, contract)
			VALUES ($1, $2, $3, 'active', 'manual', $4, true, $4, $5, true, $6, $7::numeric, $8, true, $9, true, $10, $11, $12)
			RETURNING id`, sc.UserID, sc.HouseholdID, string(vis), n.Name, string(n.Category), n.AccountID, n.Amount.StringFixed(2),
			n.Currency, string(n.Cadence), nullDate(n.NextOn), n.Notes, n.Contract).Scan(&id); err != nil {
			return err
		}
		if n.SignalID != nil {
			if _, err := tx.Exec(ctx, `UPDATE subscription_signals SET subscription_id = $2, manual = true
				WHERE id = $1 AND owner_id = lh_user_id()`, *n.SignalID, id); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, vis, "user", map[string]string{"change": "created"}); err != nil {
			return err
		}
		var err error
		out, err = getSub(ctx, tx, id, false)
		return err
	})
	return out, err
}

// Patch changes a subscription; nil fields stay. Detected values a person sets are kept by later
// detection runs.
type Patch struct {
	Name             *string
	Status           *Status
	Category         *Category
	Amount           *decimal.Decimal
	Cadence          *Cadence
	NextOn           *time.Time
	Shared           *bool
	Notes            *string
	TaxKind          *TaxKind
	WorkShare        *decimal.Decimal
	ReminderDays     *int
	CalendarReminder *bool
	// Contract register: the «contract» mark and what a Kündigung letter needs ("" clears).
	Contract        *bool
	ContractNumber  *string
	CustomerNumber  *string
	ProviderAddress *string
}

// Update applies a patch. Both members may edit a shared subscription; only the owner may share
// or unshare it (and only a manual one: a detected one follows its account).
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Subscription, error) {
	if err := p.validate(); err != nil {
		return Subscription{}, err
	}
	if err := s.checkPatch(p); err != nil {
		return Subscription{}, err
	}
	var out Subscription
	var closeKeys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, closeKeys, err = s.updateTx(ctx, tx, sc, id, p)
		return err
	})
	if err != nil {
		return Subscription{}, err
	}
	s.closeTasks(ctx, sc, closeKeys)
	return out, nil
}

// updateTx is Update inside tx; it returns the task keys of the alerts it resolved, for the caller
// to close after the commit.
func (s *Service) updateTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, p Patch) (Subscription, []string, error) {
	var out Subscription
	var closeKeys []string
	err := func() error {
		cur, err := getSub(ctx, tx, id, true)
		if err != nil {
			return err
		}
		mine := cur.OwnerID == sc.UserID
		if !mine && cur.Visibility != scope.Household {
			return ErrNotFound
		}
		if p.Shared != nil && (!mine || cur.Origin != OriginManual) {
			return ErrNotOwner
		}
		set := []string{}
		args := []any{id}
		add := func(col string, v any) {
			args = append(args, v)
			set = append(set, fmt.Sprintf("%s = $%d", col, len(args)))
		}
		if p.Name != nil {
			add("name", clean(*p.Name))
			add("name_manual", true)
		}
		if p.Status != nil {
			add("status", string(*p.Status))
			if *p.Status == StatusCancelled {
				add("cancelled_on", s.today().Format(time.DateOnly))
			} else {
				add("cancelled_on", nil)
			}
		}
		if p.Category != nil {
			add("category", string(*p.Category))
			add("category_manual", true)
		}
		if p.Amount != nil {
			add("amount", p.Amount.StringFixed(2))
			add("amount_manual", true)
		}
		if p.Cadence != nil {
			add("cadence", string(*p.Cadence))
			add("cadence_manual", true)
		}
		if p.NextOn != nil {
			if !mine {
				return ErrNotOwner
			}
			add("next_charge", p.NextOn.Format(time.DateOnly))
		}
		if p.Shared != nil {
			v := scope.Private
			if *p.Shared {
				v = scope.Household
			}
			add("visibility", string(v))
		}
		if p.Notes != nil {
			add("notes", *p.Notes)
		}
		if p.TaxKind != nil {
			add("tax_kind", nullText(string(*p.TaxKind)))
			if *p.TaxKind == "" {
				add("work_share", nil)
			} else if p.WorkShare == nil && cur.WorkShare == nil {
				_, share := TaxHint(cur.Category, cur.Name)
				if *p.TaxKind == TaxVorsorge || share.IsZero() {
					share = decimal.NewFromInt(1)
				}
				add("work_share", share.String())
			}
		}
		if p.WorkShare != nil {
			add("work_share", p.WorkShare.String())
		}
		if p.ReminderDays != nil {
			add("reminder_days", *p.ReminderDays)
		}
		if p.CalendarReminder != nil {
			add("calendar_reminder", *p.CalendarReminder)
		}
		if p.Contract != nil {
			add("contract", *p.Contract)
		}
		if p.ContractNumber != nil {
			add("contract_number", nullText(strings.TrimSpace(*p.ContractNumber)))
		}
		if p.CustomerNumber != nil {
			add("customer_number", nullText(strings.TrimSpace(*p.CustomerNumber)))
		}
		if p.ProviderAddress != nil {
			add("provider_address", nullText(strings.TrimSpace(*p.ProviderAddress)))
		}
		if len(set) == 0 {
			out = cur
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET `+strings.Join(set, ", ")+` WHERE id = $1`, args...); err != nil {
			return err
		}
		if p.Shared != nil {
			if err := followVisibility(ctx, tx, id); err != nil {
				return err
			}
			if err := s.followPoolVisibility(ctx, tx, sc, id, nil); err != nil {
				return err
			}
		}
		// A subscription that is not running any more has nothing to warn about.
		if p.Status != nil && !p.Status.Counts() {
			if closeKeys, err = resolveOpenEvents(ctx, tx, id); err != nil {
				return err
			}
		}
		if out, err = getSub(ctx, tx, id, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, out.Visibility, "user", map[string]string{"change": "edited"})
	}()
	return out, closeKeys, err
}

func (p Patch) validate() error {
	switch {
	case p.Name != nil && clean(*p.Name) == "",
		p.Status != nil && !p.Status.Valid(),
		p.Amount != nil && p.Amount.IsNegative(),
		p.Cadence != nil && !p.Cadence.Valid(),
		p.Notes != nil && len([]rune(*p.Notes)) > 2000,
		p.WorkShare != nil && (p.WorkShare.IsNegative() || p.WorkShare.GreaterThan(decimal.NewFromInt(1))),
		p.ReminderDays != nil && (*p.ReminderDays < 0 || *p.ReminderDays > 90),
		p.ContractNumber != nil && len([]rune(strings.TrimSpace(*p.ContractNumber))) > 60,
		p.CustomerNumber != nil && len([]rune(strings.TrimSpace(*p.CustomerNumber))) > 60,
		p.ProviderAddress != nil && len([]rune(strings.TrimSpace(*p.ProviderAddress))) > 400:
		return fmt.Errorf("%w: patch", ErrInvalid)
	}
	return nil
}

// followVisibility gives the owner's events of a subscription its visibility (mail-derived events
// stay private), and the caller's document links and terms suggestions theirs (a link stays
// private while its document is).
func followVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE subscription_events e SET visibility = s.visibility FROM subscriptions s
		WHERE s.id = e.subscription_id AND e.subscription_id = $1 AND e.owner_id = lh_user_id() AND e.source <> 'mail'
		  AND e.visibility <> s.visibility`, id); err != nil {
		return err
	}
	return syncLinkVisibility(ctx, tx, &id, nil)
}

// resolveOpenEvents marks a subscription's open events resolved and returns their task keys.
func resolveOpenEvents(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `UPDATE subscription_events SET status = 'resolved'
		WHERE subscription_id = $1 AND status = 'open' AND owner_id = lh_user_id() AND kind <> 'charged_after_cancel'
		RETURNING COALESCE(task_key, '')`, id)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return slices.DeleteFunc(keys, func(k string) bool { return k == "" }), err
}

func (s *Service) closeTasks(ctx context.Context, sc scope.Scope, keys []string) {
	if s.tasks == nil {
		return
	}
	for _, k := range keys {
		if _, err := s.tasks.CloseTask(ctx, sc, k); err != nil {
			s.logger.WarnContext(ctx, "subscriptions: closing a to-do failed", "error", err)
		}
	}
}

// SetTerms stores contract terms (by hand, or confirmed from an extraction) and computes the
// cancellation deadline at once.
func (s *Service) SetTerms(ctx context.Context, sc scope.Scope, id uuid.UUID, t Terms, docID *uuid.UUID) (Subscription, error) {
	if err := checkTerms(t); err != nil {
		return Subscription{}, err
	}
	if t.Source == "" {
		t.Source = "manual"
	}
	var out Subscription
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.setTermsTx(ctx, tx, sc, id, t, docID)
		return err
	})
	if err != nil {
		return Subscription{}, err
	}
	// Reminders for the new deadline (task, calendar) come from the owner's next detection run.
	return out, s.RequestRefresh(ctx, scope.Scope{UserID: out.OwnerID, HouseholdID: out.HouseholdID})
}

// checkTerms validates terms a person or a suggestion sets.
func checkTerms(t Terms) error {
	if t.NoticeValue < 0 || t.NoticeValue > 365 || (t.NoticeValue > 0 && !t.NoticeUnit.Valid()) || t.MinTermMonths < 0 ||
		t.MinTermMonths > 120 || t.RenewalMonths < 0 || t.RenewalMonths > 60 ||
		(t.Source != "" && t.Source != "manual" && t.Source != "document" && t.Source != "mail") ||
		(t.Start != nil && t.End != nil && t.End.Before(*t.Start)) {
		return fmt.Errorf("%w: terms", ErrInvalid)
	}
	return nil
}

// setTermsTx stores validated terms (Source set) on a subscription the caller may edit, in tx.
func (s *Service) setTermsTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, t Terms, docID *uuid.UUID) (Subscription, error) {
	var unit any
	if t.NoticeValue > 0 {
		unit = string(t.NoticeUnit)
	}
	cur, err := getSub(ctx, tx, id, true)
	if err != nil {
		return Subscription{}, err
	}
	if cur.OwnerID != sc.UserID && cur.Visibility != scope.Household {
		return Subscription{}, ErrNotFound
	}
	if docID != nil {
		// The source document must exist and be visible to the caller (RLS).
		var seen bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1)`, *docID).Scan(&seen); err != nil {
			return Subscription{}, err
		}
		if !seen {
			return Subscription{}, fmt.Errorf("%w: document", ErrInvalid)
		}
	}
	var cancelBy, termEnd any
	anyTime := false
	if dl, ok := s.deadline(ctx, sc, t, cur.Category); ok {
		cancelBy, termEnd, anyTime = dl.CancelBy.Format(time.DateOnly), dl.TermEnd.Format(time.DateOnly), dl.AnyTime
	}
	source := any(t.Source)
	if !t.Set() {
		source = nil
	}
	if _, err := tx.Exec(ctx, `UPDATE subscriptions SET contract_start = $2, contract_end = $3, min_term_months = $4,
			notice_value = $5, notice_unit = $6, notice_month_end = $7, renewal_months = $8, consumer_rules = $9,
			terms_source = $10, terms_document_id = $11, cancel_by = $12, term_end = $13, cancel_anytime = $14
		WHERE id = $1`, id, nullDate(t.Start), nullDate(t.End), nullInt(t.MinTermMonths), nullInt(t.NoticeValue), unit,
		t.NoticeMonthEnd, t.RenewalMonths, t.Consumer, source, docID, cancelBy, termEnd, anyTime); err != nil {
		return Subscription{}, err
	}
	out, err := getSub(ctx, tx, id, false)
	if err != nil {
		return Subscription{}, err
	}
	return out, s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, out.Visibility, "user", map[string]string{"change": "terms"})
}

// Delete removes a manual subscription (a detected one is ignored instead, or it would come back).
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var closeKeys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getSub(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.OwnerID != sc.UserID {
			return ErrNotOwner
		}
		if cur.Origin != OriginManual {
			return fmt.Errorf("%w: a detected subscription is ignored, not deleted", ErrInvalid)
		}
		// The participants go with it (cascade), and so do their «behind» to-dos.
		if closeKeys, err = poolBehindKeys(ctx, tx, id, nil); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM subscriptions WHERE id = $1`, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, cur.Visibility, "user", map[string]string{"change": "deleted"})
	})
	if err == nil {
		s.closeTasks(ctx, sc, closeKeys)
	}
	return err
}

// LinkDocument links one of the caller's visible documents (a person's link: manual). The link is
// shared only while both the subscription and the document are. A contract linked to a
// subscription without terms has them read by the LLM in the background (a suggestion to review).
func (s *Service) LinkDocument(ctx context.Context, sc scope.Scope, id, documentID uuid.UUID, role string) error {
	if role == "" {
		role = RoleContract
	}
	if !validDocRole(role) {
		return fmt.Errorf("%w: role", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sub, err := getSub(ctx, tx, id, false)
		if err != nil {
			return err
		}
		vis, err := putDocLink(ctx, tx, sc, id, documentID, role, true, 1)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM subscription_link_rejections WHERE owner_id = lh_user_id()
			AND subscription_id = $1 AND document_id = $2`, id, documentID); err != nil {
			return err
		}
		if role == RoleContract {
			if err := s.queueTerms(ctx, tx, sc, sub, documentID); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, vis, "user", map[string]string{"change": "document"})
	})
}

// UnlinkDocument removes the caller's own link; the detection never links the two again.
func (s *Service) UnlinkDocument(ctx context.Context, sc scope.Scope, id, documentID uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = $1 AND from_id = $2
			AND to_kind = $3 AND to_id = $4`, linkFromKind, documentID, linkToKind, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `INSERT INTO subscription_link_rejections (owner_id, household_id, subscription_id, document_id)
			VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, subscription_id, document_id) DO NOTHING`,
			sc.UserID, sc.HouseholdID, id, documentID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM subscription_terms_suggestions WHERE owner_id = lh_user_id()
			AND subscription_id = $1 AND document_id = $2 AND status = 'pending'`, id, documentID); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, scope.Private, "user", map[string]string{"change": "document"})
	})
}

// DismissEvent closes one of the caller's events (and its to-do).
func (s *Service) DismissEvent(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var key string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var sub uuid.UUID
		var vis string
		err := tx.QueryRow(ctx, `UPDATE subscription_events SET status = 'dismissed' WHERE id = $1 AND owner_id = lh_user_id()
			AND status = 'open' RETURNING subscription_id, visibility, COALESCE(task_key, '')`, id).Scan(&sub, &vis, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, sub, sc, scope.Visibility(vis), "user", map[string]string{"change": "event"})
	})
	if err == nil && key != "" {
		s.closeTasks(ctx, sc, []string{key})
	}
	return err
}

// Signals lists the caller's mail signals no subscription took (the «found in mail» list).
func (s *Service) Signals(ctx context.Context, sc scope.Scope) ([]Signal, error) {
	var out []Signal
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listSignals(ctx, tx, nil, true)
		return err
	})
	return out, err
}

// UpdateSignal dismisses a signal or links it to a visible subscription (nil unlinks).
func (s *Service) UpdateSignal(ctx context.Context, sc scope.Scope, id uuid.UUID, dismiss *bool, link *uuid.UUID, unlink bool) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if link != nil {
			if _, err := getSub(ctx, tx, *link, false); err != nil {
				return err
			}
		}
		set, args := []string{}, []any{id}
		if dismiss != nil {
			args = append(args, *dismiss)
			set = append(set, fmt.Sprintf("dismissed = $%d", len(args)))
		}
		if link != nil || unlink {
			args = append(args, link)
			set = append(set, fmt.Sprintf("subscription_id = $%d, manual = true", len(args)))
		}
		if len(set) == 0 {
			return fmt.Errorf("%w: nothing to change", ErrInvalid)
		}
		tag, err := tx.Exec(ctx, `UPDATE subscription_signals SET `+strings.Join(set, ", ")+` WHERE id = $1 AND owner_id = lh_user_id()`, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.publish(ctx, tx, KindSignalFound, SubjectSignal, id, sc, scope.Private, "user", map[string]string{"change": "edited"})
	})
}

// RequestRefresh queues the caller's detection run.
func (s *Service) RequestRefresh(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return queueDetect(ctx, s.jobs, tx, sc, nil)
	})
}

// ---- summary ----

// PersonTotal is one member's monthly sum.
type PersonTotal struct {
	OwnerID uuid.UUID
	Name    string
	Mine    bool
	Monthly decimal.Decimal
	Count   int
}

// Upcoming is a charge or deadline ahead.
type Upcoming struct {
	SubscriptionID uuid.UUID
	Name           string
	Kind           string // charge | cancel_by
	Date           time.Time
	Amount         decimal.Decimal
	Currency       string
	Mine           bool
}

// Summary is the page's KPIs.
type Summary struct {
	Monthly       decimal.Decimal
	Yearly        decimal.Decimal
	SharedMonthly decimal.Decimal
	Active        int
	Suggested     int
	OpenEvents    int
	ByPerson      []PersonTotal
	Upcoming      []Upcoming
	Deadlines     []Upcoming
}

// upcomingDays is how far ahead upcoming charges are listed; deadlinesDays for cancellations.
const (
	upcomingDays  = 30
	deadlinesDays = 90
)

// Summary computes totals (monthly equivalents of every running subscription), upcoming charges
// and cancellation deadlines over the visible subscriptions in the list scope.
func (s *Service) Summary(ctx context.Context, sc scope.Scope, ls ListScope) (Summary, error) {
	subs, err := s.List(ctx, sc, ListFilter{Scope: ls})
	if err != nil {
		return Summary{}, err
	}
	return summarize(subs, sc.UserID, s.today()), nil
}

func summarize(subs []Subscription, me uuid.UUID, today time.Time) Summary {
	var out Summary
	byOwner := map[uuid.UUID]*PersonTotal{}
	horizon := today.AddDate(0, 0, upcomingDays)
	for _, x := range subs {
		out.OpenEvents += x.OpenEvents
		if x.Status == StatusSuggested {
			// Waiting for confirmation: counted for the badge, not in the money (it may be a false
			// positive or a series that already ended).
			out.Suggested++
		}
		if !x.Status.InTotals() {
			continue
		}
		out.Active++
		m := x.Monthly()
		out.Monthly = out.Monthly.Add(m)
		if x.Visibility == scope.Household {
			out.SharedMonthly = out.SharedMonthly.Add(m)
		}
		p := byOwner[x.OwnerID]
		if p == nil {
			p = &PersonTotal{OwnerID: x.OwnerID, Name: x.OwnerName, Mine: x.OwnerID == me}
			byOwner[x.OwnerID] = p
		}
		p.Monthly, p.Count = p.Monthly.Add(m), p.Count+1
		name := x.Display
		if name == "" {
			name = viaName(x)
		}
		if x.NextCharge != nil {
			anchor := x.NextCharge.Day()
			for next, n := *x.NextCharge, 0; !next.After(horizon) && n < 10; next, n = x.Cadence.Next(next, anchor), n+1 {
				if !next.Before(today) {
					out.Upcoming = append(out.Upcoming, Upcoming{SubscriptionID: x.ID, Name: name, Kind: "charge", Date: next,
						Amount: x.Amount, Currency: x.Currency, Mine: x.OwnerID == me})
				}
			}
		}
		if x.CancelBy != nil && !x.AnyTime && x.CancelSentOn == nil && !x.CancelBy.Before(today) && !x.CancelBy.After(today.AddDate(0, 0, deadlinesDays)) {
			out.Deadlines = append(out.Deadlines, Upcoming{SubscriptionID: x.ID, Name: name, Kind: "cancel_by", Date: *x.CancelBy,
				Amount: x.Amount, Currency: x.Currency, Mine: x.OwnerID == me})
		}
	}
	out.Monthly = out.Monthly.Round(2)
	out.Yearly = out.Monthly.Mul(decimal.NewFromInt(12)).Round(2)
	out.SharedMonthly = out.SharedMonthly.Round(2)
	for _, p := range byOwner {
		p.Monthly = p.Monthly.Round(2)
		out.ByPerson = append(out.ByPerson, *p)
	}
	sort.Slice(out.ByPerson, func(i, j int) bool {
		if out.ByPerson[i].Mine != out.ByPerson[j].Mine {
			return out.ByPerson[i].Mine
		}
		return out.ByPerson[i].Name < out.ByPerson[j].Name
	})
	byDate := func(u []Upcoming) {
		sort.SliceStable(u, func(i, j int) bool {
			if !u[i].Date.Equal(u[j].Date) {
				return u[i].Date.Before(u[j].Date)
			}
			return u[i].Name < u[j].Name
		})
	}
	byDate(out.Upcoming)
	byDate(out.Deadlines)
	return out
}
