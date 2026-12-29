package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service holds the inbox use cases. Every method runs in the caller's scope; emails are only
// ever the caller's own, extractions are the caller's own plus those shared with the household.
type Service struct {
	db       DB
	pub      events.Publisher
	jobs     Inserter
	proposer Proposer
	now      func() time.Time
	// loc is the household zone the lists' days and months are counted in (nil = UTC).
	loc *time.Location
	// derived hold rows that follow an extraction's visibility (finance's payment verdicts and
	// links); they change in the same transaction as the extraction (§9.1).
	derived []ExtractionDerived
	// blobs hold the raw messages (EmailHTML renders their HTML part on open).
	blobs Blobs
	// parsed are the messages EmailHTML parsed last, for the next asks of the same one.
	parsed *parsedCache
}

// ExtractionDerived is implemented (and wired in main) by modules holding rows derived from a
// mail extraction: sharing or unsharing the extraction carries them along in the same transaction.
type ExtractionDerived interface {
	SetExtractionVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error
}

// NewService builds the service; proposer may be nil (then label/archive answer an error).
func NewService(db DB, pub events.Publisher, ins Inserter, proposer Proposer, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, pub: pub, jobs: ins, proposer: proposer, now: now, parsed: &parsedCache{}}
}

// WithLocation sets the household zone the month jumper counts in (HOUSEHOLD_TZ).
func (s *Service) WithLocation(loc *time.Location) *Service {
	s.loc = loc
	return s
}

// EmailPage is one page of emails.
type EmailPage struct {
	Items      []Email
	NextCursor string
}

func normLimit(n int) int {
	if n <= 0 {
		return DefaultLimit
	}
	return min(n, MaxLimit)
}

// ListEmails returns the caller's emails, newest first, with their extractions; before (zero =
// none) starts the list at the end of the day before it (the month jumper).
func (s *Service) ListEmails(ctx context.Context, sc scope.Scope, view View, cursor string, before time.Time, limit int) (EmailPage, error) {
	if view != ViewTriage && view != ViewAll {
		return EmailPage{}, fmt.Errorf("%w: view", ErrInvalid)
	}
	after, err := decodeCursor(cursor)
	if err != nil {
		return EmailPage{}, err
	}
	limit = normLimit(limit)
	var page EmailPage
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		items, err := listEmails(ctx, tx, view, after, before, zoneName(s.loc), limit)
		if err != nil {
			return err
		}
		if len(items) > limit {
			items = items[:limit]
			last := items[limit-1]
			page.NextCursor = emailCursor{At: last.InternalAt, ID: last.ID}.encode()
		}
		ids := make([]uuid.UUID, len(items))
		for i, e := range items {
			ids[i] = e.ID
		}
		byEmail, err := extractionsOfEmails(ctx, tx, ids)
		if err != nil {
			return err
		}
		for i := range items {
			items[i].Extractions = byEmail[items[i].ID]
		}
		page.Items = items
		return nil
	})
	return page, err
}

// GetEmail returns one of the caller's emails with body, attachments, the messages inside it
// (Parts: forwarded .eml/.msg attachments with their sender, sent time, subject and text, §9.85),
// extractions and the Gmail actions proposed for it. Only the mailbox owner gets it (ErrNotFound
// for anyone else): this is what a tool reading one own mail's content calls.
func (s *Service) GetEmail(ctx context.Context, sc scope.Scope, id uuid.UUID) (Email, error) {
	var e Email
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if e, err = getEmail(ctx, tx, id, true); err != nil {
			return err
		}
		if e.Attachments, err = listAttachments(ctx, tx, id); err != nil {
			return err
		}
		if e.Parts, err = listParts(ctx, tx, id); err != nil {
			return err
		}
		if e.Extractions, err = extractionsOfEmail(ctx, tx, id); err != nil {
			return err
		}
		e.Actions, err = actionsOfEmail(ctx, tx, id)
		return err
	})
	return e, err
}

// SetDone marks an email handled ("Готово") or back to triage. Internal state only: Gmail is not
// touched.
func (s *Service) SetDone(ctx context.Context, sc scope.Scope, id uuid.UUID, done bool) (Email, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ok, err := setDone(ctx, tx, id, done)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		return publish(ctx, s.pub, tx, KindEmailUpdated, SubjectEmail, id, sc, scope.Private, "user", nil)
	})
	if err != nil {
		return Email{}, err
	}
	return s.GetEmail(ctx, sc, id)
}

// ActionRequest is a Gmail change requested from the inbox.
type ActionRequest struct {
	Kind   string // ActionLabel or ActionArchive
	Add    []string
	Remove []string
	// Approve: the owner clicked the button themselves, which is the approval; the proposal is
	// still recorded (mutation log, revert) and executed by the actions job.
	Approve bool
}

// RequestAction records a gmail.label / gmail.archive proposal for one of the caller's emails.
func (s *Service) RequestAction(ctx context.Context, sc scope.Scope, emailID uuid.UUID, r ActionRequest) (ActionRef, error) {
	if s.proposer == nil {
		return ActionRef{}, errNoProposer
	}
	var params any
	switch r.Kind {
	case ActionLabel:
		p := LabelParams{EmailID: emailID, Add: r.Add, Remove: r.Remove}
		if err := checkLabelParams(p); err != nil {
			return ActionRef{}, err
		}
		params = p
	case ActionArchive:
		params = ArchiveParams{EmailID: emailID}
	default:
		return ActionRef{}, fmt.Errorf("%w: action kind", ErrInvalid)
	}
	// The email must be the caller's: proposals for invisible ids are refused here, not at
	// execution time.
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := getEmail(ctx, tx, emailID, false)
		return err
	}); err != nil {
		return ActionRef{}, err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return ActionRef{}, err
	}
	p, err := s.proposer.Propose(ctx, sc, actions.NewProposal{Kind: r.Kind, Params: raw, Origin: actions.OriginChat,
		OriginRef: "inbox", Visibility: scope.Private})
	if err != nil {
		return ActionRef{}, err
	}
	if r.Approve {
		if p, err = s.proposer.Approve(ctx, sc, p.ID); err != nil {
			return ActionRef{}, err
		}
	}
	return ActionRef{ID: p.ID, Kind: p.Kind, Status: string(p.Status), Params: p.Params, CreatedAt: p.CreatedAt}, nil
}

// RevertAction asks the actions job to undo an executed Gmail change.
func (s *Service) RevertAction(ctx context.Context, sc scope.Scope, proposalID uuid.UUID) error {
	if s.proposer == nil {
		return errNoProposer
	}
	return s.proposer.RequestRevert(ctx, sc, proposalID)
}

// ExtractionPage is one page of extractions.
type ExtractionPage struct {
	Items      []Extraction
	NextCursor string
}

// EmailMonths counts the caller's own emails of a view per month, newest first: the month jumper's
// list. Only the caller's mail is counted, never the spouse's (§9.11).
func (s *Service) EmailMonths(ctx context.Context, sc scope.Scope, view View) ([]MonthCount, error) {
	if view != ViewTriage && view != ViewAll {
		return nil, fmt.Errorf("%w: view", ErrInvalid)
	}
	var out []MonthCount
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = emailMonths(ctx, tx, view, zoneName(s.loc))
		return err
	})
	return out, err
}

// ExtractionMonths counts the extractions of a list (kind and scope; Query and Before are ignored)
// per month, newest first, with the list's visibility.
func (s *Service) ExtractionMonths(ctx context.Context, sc scope.Scope, f ExtractionFilter) ([]MonthCount, error) {
	if err := normExtractionFilter(&f); err != nil {
		return nil, err
	}
	f.Query, f.Before, f.Zone = "", time.Time{}, zoneName(s.loc)
	var out []MonthCount
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = extractionMonths(ctx, tx, f)
		return err
	})
	return out, err
}

func normExtractionFilter(f *ExtractionFilter) error {
	if f.Kind != "" && !f.Kind.Valid() {
		return fmt.Errorf("%w: kind", ErrInvalid)
	}
	if f.Scope == "" {
		f.Scope = ListAll
	}
	if !f.Scope.Valid() {
		return fmt.Errorf("%w: scope", ErrInvalid)
	}
	return nil
}

// ListExtractions returns receipts, orders, offers or invoices visible to the caller.
func (s *Service) ListExtractions(ctx context.Context, sc scope.Scope, f ExtractionFilter) (ExtractionPage, error) {
	if err := normExtractionFilter(&f); err != nil {
		return ExtractionPage{}, err
	}
	f.Zone = zoneName(s.loc)
	f.Query = escapeLike(strings.TrimSpace(f.Query))
	f.Limit = normLimit(f.Limit)
	after, err := decodeCursor(f.Cursor)
	if err != nil {
		return ExtractionPage{}, err
	}
	var page ExtractionPage
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		items, err := listExtractions(ctx, tx, f, after)
		if err != nil {
			return err
		}
		if len(items) > f.Limit {
			items = items[:f.Limit]
			last := items[f.Limit-1]
			page.NextCursor = emailCursor{At: last.listedAt(), ID: last.ID}.encode()
		}
		page.Items = items
		return nil
	})
	return page, err
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// GetExtraction returns one extraction visible to the caller.
func (s *Service) GetExtraction(ctx context.Context, sc scope.Scope, id uuid.UUID) (Extraction, error) {
	var x Extraction
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		x, err = getExtraction(ctx, tx, id)
		return err
	})
	return x, err
}

// ShareExtraction changes who sees an extracted entity. Only its owner may; the source email
// stays private whatever the entity's visibility (§9.11).
func (s *Service) ShareExtraction(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (Extraction, error) {
	if !v.Valid() {
		return Extraction{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var out Extraction
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		x, err := getExtraction(ctx, tx, id)
		if err != nil {
			return err
		}
		if x.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if x.Visibility != v {
			if err := setExtractionVisibility(ctx, tx, id, v); err != nil {
				return err
			}
			for _, d := range s.derived {
				if err := d.SetExtractionVisibility(ctx, tx, id, v); err != nil {
					return err
				}
			}
			// The event carries the new visibility so the spouse's UI learns about it (or, when
			// unshared, the owner's alone).
			if err := publish(ctx, s.pub, tx, KindExtractionUpdated, SubjectExtraction, id, sc, v, "user",
				map[string]string{"kind": string(x.Kind), "visibility": string(v)}); err != nil {
				return err
			}
		}
		out, err = getExtraction(ctx, tx, id)
		return err
	})
	return out, err
}

// Counts returns the inbox section counters.
func (s *Service) Counts(ctx context.Context, sc scope.Scope) (Counts, error) {
	var c Counts
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		c, err = countEmails(ctx, tx, s.now())
		return err
	})
	return c, err
}

// SyncNow queues a sync of the caller's account.
func (s *Service) SyncNow(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		acc, err := ownAccount(ctx, tx, false)
		if err != nil {
			return err
		}
		_, err = s.jobs.InsertTx(ctx, tx, SyncAccountArgs{ScopedArgs: jobs.Scoped(sc), AccountID: acc.ID}, nil)
		return err
	})
}
