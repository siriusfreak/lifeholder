package permits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	payde "github.com/siriusfreak/lifeholder/internal/payroll/port/de"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues a job inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// DocumentSource lists the caller's own extracted documents that may hold identity documents
// (server adapts documents.Service.IdentityDocuments).
type DocumentSource interface {
	IdentityDocuments(ctx context.Context, s scope.Scope) ([]SourceDocument, error)
}

// CalendarSource lists the caller's own calendar events of [from, to) (server adapts calendar).
type CalendarSource interface {
	CalendarEvents(ctx context.Context, s scope.Scope, from, to time.Time) ([]CalendarEvent, error)
}

// Tasks creates and closes the module's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Event kinds and subjects.
const (
	KindUpdated   = "permits.updated"
	SubjectPerson = "permits_person"
	// SourceKindDocument is the to-dos' source kind (tasks).
	SourceKindDocument = "permit_document"
	SourceKindTrip     = "permit_trip"
	SourceKindHolder   = "permit_holder"
)

// KindSpecs declares the module's events (private).
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectPerson,
		Description: "the member's identity documents, permits or trips changed (private; subject is the member)"}}
}

// Errors.
var (
	ErrNotFound = errors.New("permits: not found")
	ErrInvalid  = errors.New("permits: invalid input")
)

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	docs      DocumentSource
	calendar  CalendarSource
	rv        payport.KVContributions
	tasks     Tasks
	// law is the residence law of the caller's household (Deps.Law; nil: none); regions its region.
	law     regimes.Resolver[residencelaw.Law]
	regions region.Resolver
	clock   clock.Clock
	loc     *time.Location
	logger  *slog.Logger
}

func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectPerson, SubjectID: sc.UserID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Payload: json.RawMessage(`{}`), Origin: origin})
}

// changed publishes the update and queues a check (to-dos follow the change).
func (s *Service) changed(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	if err := s.publish(ctx, tx, sc, "user"); err != nil {
		return err
	}
	return queueCheck(ctx, s.jobs, tx, sc, nil)
}

// HolderView is a holder with their readiness.
type HolderView struct {
	Holder
	Readiness Readiness
}

// DocumentView is a document with its state on today.
type DocumentView struct {
	Document
	State string
	DueOn *time.Time
	Mine  bool
}

// Overview is everything the page shows.
type Overview struct {
	Today     time.Time
	Holders   []HolderView
	Documents []DocumentView
	Shared    []DocumentView
	Trips     []Trip
	// Sources are the legal sources and office pages the page cites (the household's law's).
	Sources []residencelaw.Source
}

type snapshot struct {
	self    holderRow
	holders []holderRow
	docs    []Document
	shared  []Document
	trips   []Trip
	locale  string
	// legal is the household's residence law and region.
	legal legal
}

func (s *Service) load(ctx context.Context, sc scope.Scope) (snapshot, error) {
	sn := snapshot{legal: s.legalFor(ctx, sc)}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if sn.self, err = ensureSelf(ctx, tx, sc); err != nil {
			return err
		}
		if sn.holders, err = listHolders(ctx, tx); err != nil {
			return err
		}
		if sn.docs, err = listDocuments(ctx, tx, true); err != nil {
			return err
		}
		if sn.shared, err = listDocuments(ctx, tx, false); err != nil {
			return err
		}
		if sn.trips, err = listTrips(ctx, tx); err != nil {
			return err
		}
		sn.locale, err = userLocale(ctx, tx)
		return err
	})
	return sn, err
}

// rvMonths are the months with a pension contribution on the caller's own payslips (payroll/port,
// the German employee RV share through payroll/port/de: the readiness check is German law).
func (s *Service) rvMonths(ctx context.Context, sc scope.Scope, today time.Time) ([]time.Time, error) {
	if s.rv == nil {
		return nil, nil
	}
	var out []time.Time
	for y := today.Year() - 8; y <= today.Year(); y++ {
		cs, err := s.rv.KVContributions(ctx, sc, y)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			if payde.RV(c).IsPositive() {
				out = append(out, c.Period)
			}
		}
	}
	return out, nil
}

func (sn snapshot) assess(h holderRow, rv []time.Time, today time.Time) Readiness {
	var docs []Document
	for _, d := range sn.docs {
		if d.HolderID != nil && *d.HolderID == h.ID {
			docs = append(docs, d)
		}
	}
	var trips []Trip
	for _, t := range sn.trips {
		if t.HolderID == h.ID {
			trips = append(trips, t)
		}
	}
	if !h.IsSelf {
		rv = nil
	}
	return sn.legal.of().Assess(h.Holder, docs, trips, rv, familyOfBlueCard(h.ID, sn.docs, today), today)
}

func (l legal) view(d Document, all []Document, today time.Time, mine bool) DocumentView {
	v := DocumentView{Document: d, State: l.stateOf(d, all, today), Mine: mine}
	if v.State == StateValid || v.State == StateExpiring || v.State == StateExpired {
		v.DueOn = l.dueOn(d)
	}
	return v
}

// Overview reads the caller's page.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	today := s.today()
	sn, err := s.load(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	rv, err := s.rvMonths(ctx, sc, today)
	if err != nil {
		return Overview{}, err
	}
	out := Overview{Today: today, Trips: sn.trips, Sources: sn.legal.of().Sources(sn.legal.region)}
	for _, h := range sn.holders {
		out.Holders = append(out.Holders, HolderView{Holder: h.Holder, Readiness: sn.assess(h, rv, today)})
	}
	for _, d := range sn.docs {
		out.Documents = append(out.Documents, sn.legal.view(d, sn.docs, today, true))
	}
	for _, d := range sn.shared {
		out.Shared = append(out.Shared, sn.legal.view(d, sn.shared, today, false))
	}
	return out, nil
}

func cleanHolder(in HolderInput) (HolderInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.ResidentSince, in.BlueCardSince = civilPtr(in.ResidentSince), civilPtr(in.BlueCardSince)
	in.TestPassedOn, in.RVManualThrough = civilPtr(in.TestPassedOn), civilPtr(in.RVManualThrough)
	if !residencelaw.ValidLevel(in.GermanLevel) || utf8.RuneCountInString(in.Name) > 120 || in.RVMonthsManual < 0 || in.RVMonthsManual > 600 {
		return in, fmt.Errorf("%w: person", ErrInvalid)
	}
	return in, nil
}

// AddHolder adds a person.
func (s *Service) AddHolder(ctx context.Context, sc scope.Scope, in HolderInput) (Holder, error) {
	in, err := cleanHolder(in)
	if err != nil {
		return Holder{}, err
	}
	if in.Name == "" {
		return Holder{}, fmt.Errorf("%w: name", ErrInvalid)
	}
	var h holderRow
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := ensureSelf(ctx, tx, sc); err != nil {
			return err
		}
		id, err := insertHolder(ctx, tx, sc, in, nil)
		if err != nil {
			return err
		}
		if h, err = getHolder(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return h.Holder, err
}

// SaveHolder replaces a person's details.
func (s *Service) SaveHolder(ctx context.Context, sc scope.Scope, id uuid.UUID, in HolderInput) (Holder, error) {
	in, err := cleanHolder(in)
	if err != nil {
		return Holder{}, err
	}
	var h holderRow
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := updateHolder(ctx, tx, id, in); err != nil {
			return err
		}
		if h, err = getHolder(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return h.Holder, err
}

// DeleteHolder deletes a person with their documents and trips; the member's own entry stays. Their
// open to-dos are closed.
func (s *Service) DeleteHolder(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var keys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		h, err := getHolder(ctx, tx, id)
		if err != nil {
			return err
		}
		if h.IsSelf {
			return fmt.Errorf("%w: the own entry cannot be deleted", ErrInvalid)
		}
		keys = append(keys, h.NETaskKey)
		docs, err := listDocuments(ctx, tx, true)
		if err != nil {
			return err
		}
		for _, d := range docs {
			if d.HolderID != nil && *d.HolderID == id {
				keys = append(keys, d.TaskKey)
			}
		}
		trips, err := listTrips(ctx, tx)
		if err != nil {
			return err
		}
		for _, t := range trips {
			if t.HolderID == id {
				keys = append(keys, t.TaskKey)
			}
		}
		if err := deleteHolder(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	if err != nil {
		return err
	}
	return s.closeKeys(ctx, sc, keys...)
}

func (s *Service) closeKeys(ctx context.Context, sc scope.Scope, keys ...string) error {
	if s.tasks == nil {
		return nil
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, err := s.tasks.CloseTask(ctx, sc, k); err != nil {
			return err
		}
	}
	return nil
}

func cleanDocument(law residencelaw.Law, in DocumentInput) (DocumentInput, error) {
	in.Title, in.Country = strings.TrimSpace(in.Title), strings.ToUpper(strings.TrimSpace(in.Country))
	in.NumberTail, in.LegalBasis, in.Notes = strings.TrimSpace(in.NumberTail), strings.TrimSpace(in.LegalBasis), strings.TrimSpace(in.Notes)
	in.IssuedOn, in.ExpiresOn, in.TitleValidUntil = civilPtr(in.IssuedOn), civilPtr(in.ExpiresOn), civilPtr(in.TitleValidUntil)
	if !in.Kind.Residence() {
		in.TitleValidUntil, in.Unlimited, in.LegalBasis = nil, false, ""
	}
	if in.Kind.Settled() {
		in.Unlimited = true
	}
	if in.Unlimited {
		in.TitleValidUntil = nil
	}
	switch {
	case !validKind(in.Kind), utf8.RuneCountInString(in.Title) > 200, utf8.RuneCountInString(in.NumberTail) > 4,
		utf8.RuneCountInString(in.LegalBasis) > 80, utf8.RuneCountInString(in.Notes) > 1000,
		in.Country != "" && (len(in.Country) != 3 || strings.Trim(in.Country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != ""):
		return in, fmt.Errorf("%w: document", ErrInvalid)
	case in.IssuedOn != nil && in.ExpiresOn != nil && in.ExpiresOn.Before(*in.IssuedOn):
		return in, fmt.Errorf("%w: expires before it was issued", ErrInvalid)
	}
	if in.Title == "" {
		in.Title = law.KindTitle(in.Kind)
	}
	return in, nil
}

// AddDocument records a document by hand.
func (s *Service) AddDocument(ctx context.Context, sc scope.Scope, in DocumentInput) (DocumentView, error) {
	in, err := cleanDocument(s.legalFor(ctx, sc).of(), in)
	if err != nil {
		return DocumentView{}, err
	}
	var d Document
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		h, err := getHolder(ctx, tx, in.HolderID)
		if err != nil {
			return fmt.Errorf("%w: person", ErrInvalid)
		}
		id, err := insertDocument(ctx, tx, sc, in, h.Name)
		if err != nil {
			return err
		}
		if d, err = getDocument(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return s.legalFor(ctx, sc).view(d, []Document{d}, s.today(), true), err
}

// SaveDocument replaces a document's details; a proposal is confirmed.
func (s *Service) SaveDocument(ctx context.Context, sc scope.Scope, id uuid.UUID, in DocumentInput) (DocumentView, error) {
	in, err := cleanDocument(s.legalFor(ctx, sc).of(), in)
	if err != nil {
		return DocumentView{}, err
	}
	var d Document
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		h, err := getHolder(ctx, tx, in.HolderID)
		if err != nil {
			return fmt.Errorf("%w: person", ErrInvalid)
		}
		if err := updateDocument(ctx, tx, id, in, h.Name); err != nil {
			return err
		}
		if d, err = getDocument(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return s.legalFor(ctx, sc).view(d, []Document{d}, s.today(), true), err
}

// DeleteDocument deletes a manual document; one read from a document is dismissed so it is not
// proposed again. Its to-do is closed.
func (s *Service) DeleteDocument(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var key string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := getDocument(ctx, tx, id)
		if err != nil {
			return err
		}
		key = d.TaskKey
		if d.Source == SourceDoc {
			if err := setDocumentStatus(ctx, tx, id, StatusDismissed); err != nil {
				return err
			}
			if err := setDocumentTaskKey(ctx, tx, id, ""); err != nil {
				return err
			}
		} else if err := deleteDocument(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	if err != nil {
		return err
	}
	return s.closeKeys(ctx, sc, key)
}

// StatusInput confirms a proposal for a person (or a new person) or dismisses it.
type StatusInput struct {
	Status        string
	HolderID      *uuid.UUID
	NewHolderName string
}

// SetStatus confirms or dismisses a document. Confirming assigns the person; the name read from the
// document becomes the person's alias, and other open proposals with that name follow.
func (s *Service) SetStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, in StatusInput) (DocumentView, error) {
	in.NewHolderName = strings.TrimSpace(in.NewHolderName)
	if (in.Status != StatusConfirmed && in.Status != StatusDismissed) || utf8.RuneCountInString(in.NewHolderName) > 120 {
		return DocumentView{}, fmt.Errorf("%w: status", ErrInvalid)
	}
	var d Document
	var closeKey string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if d, err = getDocument(ctx, tx, id); err != nil {
			return err
		}
		if in.Status == StatusDismissed {
			closeKey = d.TaskKey
			if err := setDocumentStatus(ctx, tx, id, StatusDismissed); err != nil {
				return err
			}
			if err := setDocumentTaskKey(ctx, tx, id, ""); err != nil {
				return err
			}
		} else {
			var h holderRow
			switch {
			case in.HolderID != nil:
				if h, err = getHolder(ctx, tx, *in.HolderID); err != nil {
					return fmt.Errorf("%w: person", ErrInvalid)
				}
			case in.NewHolderName != "":
				hid, err := insertHolder(ctx, tx, sc, HolderInput{Name: in.NewHolderName}, nil)
				if err != nil {
					return err
				}
				if h, err = getHolder(ctx, tx, hid); err != nil {
					return err
				}
			case d.HolderID != nil:
				if h, err = getHolder(ctx, tx, *d.HolderID); err != nil {
					return err
				}
			default:
				return fmt.Errorf("%w: whose document is it", ErrInvalid)
			}
			if err := s.learnName(ctx, tx, &h, d.HolderHint); err != nil {
				return err
			}
			if err := assignProposal(ctx, tx, id, h, true); err != nil {
				return err
			}
		}
		if d, err = getDocument(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	if err != nil {
		return DocumentView{}, err
	}
	return s.legalFor(ctx, sc).view(d, []Document{d}, s.today(), true), s.closeKeys(ctx, sc, closeKey)
}

// learnName remembers the document's name for the person (an empty name takes it) and assigns the
// other open proposals that carry it.
func (s *Service) learnName(ctx context.Context, tx pgx.Tx, h *holderRow, hint string) error {
	if hint == "" {
		return nil
	}
	if h.Name == "" {
		h.Name = hint
		if err := setHolderName(ctx, tx, h.ID, hint); err != nil {
			return err
		}
	} else if !sameName(h.Name, hint) {
		if err := addAlias(ctx, tx, h.ID, hint); err != nil {
			return err
		}
	}
	docs, err := listDocuments(ctx, tx, true)
	if err != nil {
		return err
	}
	for _, o := range docs {
		if o.Status == StatusProposed && o.HolderID == nil && sameName(o.HolderHint, hint) {
			if err := assignProposal(ctx, tx, o.ID, *h, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// SetVisibility shares one confirmed item with the spouse, or takes it back. Only the owner can.
func (s *Service) SetVisibility(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (DocumentView, error) {
	if !v.Valid() {
		return DocumentView{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var d Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if d, err = getDocument(ctx, tx, id); err != nil {
			return err
		}
		if v == scope.Household && d.Status != StatusConfirmed {
			return fmt.Errorf("%w: only a confirmed item can be shared", ErrInvalid)
		}
		if err := setDocumentVisibility(ctx, tx, id, v); err != nil {
			return err
		}
		d.Visibility = v
		return s.publish(ctx, tx, sc, "user")
	})
	return s.legalFor(ctx, sc).view(d, []Document{d}, s.today(), true), err
}

func cleanTrip(in TripInput, today time.Time) (TripInput, error) {
	in.LeftOn, in.ReturnedOn, in.Destination = civil(in.LeftOn), civilPtr(in.ReturnedOn), strings.TrimSpace(in.Destination)
	if in.LeftOn.Year() < 1950 || (in.ReturnedOn != nil && in.ReturnedOn.Before(in.LeftOn)) ||
		utf8.RuneCountInString(in.Destination) > 120 {
		return in, fmt.Errorf("%w: trip", ErrInvalid)
	}
	if in.ReturnedOn == nil && !in.StillAbroad && in.LeftOn.Before(today.AddDate(0, 0, -openTripGraceDays)) {
		return in, fmt.Errorf("%w: trip return date (or still abroad)", ErrInvalid)
	}
	return in, nil
}

// AddTrip records a stay abroad.
func (s *Service) AddTrip(ctx context.Context, sc scope.Scope, in TripInput) (Trip, error) {
	in, err := cleanTrip(in, s.today())
	if err != nil {
		return Trip{}, err
	}
	var t Trip
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := getHolder(ctx, tx, in.HolderID); err != nil {
			return fmt.Errorf("%w: person", ErrInvalid)
		}
		id, err := insertTrip(ctx, tx, sc, in)
		if err != nil {
			return err
		}
		if t, err = getTrip(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return t, err
}

// SaveTrip replaces a trip; a calendar proposal is confirmed.
func (s *Service) SaveTrip(ctx context.Context, sc scope.Scope, id uuid.UUID, in TripInput) (Trip, error) {
	in, err := cleanTrip(in, s.today())
	if err != nil {
		return Trip{}, err
	}
	var t Trip
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := getHolder(ctx, tx, in.HolderID); err != nil {
			return fmt.Errorf("%w: person", ErrInvalid)
		}
		if err := updateTrip(ctx, tx, id, in); err != nil {
			return err
		}
		if t, err = getTrip(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return t, err
}

// DeleteTrip deletes a manual trip; a calendar one is dismissed. Its to-do is closed.
func (s *Service) DeleteTrip(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var key string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		t, err := getTrip(ctx, tx, id)
		if err != nil {
			return err
		}
		key = t.TaskKey
		if t.Source == SourceCalendar {
			if err := setTripStatus(ctx, tx, id, StatusDismissed); err != nil {
				return err
			}
			if err := setTripTaskKey(ctx, tx, id, ""); err != nil {
				return err
			}
		} else if err := deleteTrip(ctx, tx, id); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	if err != nil {
		return err
	}
	return s.closeKeys(ctx, sc, key)
}

// RequestCheck queues the caller's check.
func (s *Service) RequestCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueCheck(ctx, s.jobs, tx, sc, nil) })
}
