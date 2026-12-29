package rent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service holds the use cases.
type Service struct {
	db         ModuleDB
	publisher  events.Publisher
	jobs       JobClient
	bookings   finport.Bookings
	contracts  Contracts
	statements StatementSource
	tasks      Tasks
	// laws is the household's rent law (Deps.Law; nil: none, the neutral law); regions its
	// region (Deps.Regions; nil: the installation default), which picks a new tenancy's city.
	laws    regimes.Resolver[rentlaw.Law]
	regions region.Resolver
	clock   clock.Clock
	loc     *time.Location
	logger  *slog.Logger
}

// today is the household day as a UTC date.
func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

// bookingYears is how far back the rent series reads (a Kappungsgrenze looks three years back).
const bookingYears = 5

func (s *Service) visibleBookings(ctx context.Context, sc scope.Scope) ([]finport.Booking, error) {
	if s.bookings == nil {
		return nil, nil
	}
	return s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: s.today().AddDate(-bookingYears, 0, 0)})
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, vis scope.Visibility, origin string) error {
	if vis == "" {
		vis = scope.Private
	}
	payload, err := json.Marshal(map[string]string{"subject": id.String()})
	if err != nil {
		return err
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectRent, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Payload: payload, Origin: origin})
}

// ---- views ----

// LeaseView is a tenancy with what the page shows.
type LeaseView struct {
	Lease
	Mine     bool
	Outlook  Outlook
	MPB      MPBCheck
	Checks   map[uuid.UUID]RequestCheck
	Series   *Series
	Contract *RentContract
	// law is the household's rent law the checks were computed with.
	law rentlaw.Law
}

// StatementView is a statement with its check.
type StatementView struct {
	Statement
	Mine  bool
	Check StatementCheck
}

// Overview is the page.
type Overview struct {
	Leases     []LeaseView
	Statements []StatementView
	// Unmatched are rent series no tenancy claims (by IBAN).
	Unmatched []*Series
}

func (s *Service) leaseView(law rentlaw.Law, l Lease, viewer uuid.UUID, series map[string]*Series, today time.Time) LeaseView {
	v := LeaseView{Lease: l, Mine: l.OwnerID == viewer, Outlook: law.Outlook(l, today), MPB: law.CheckStart(l, today),
		Checks: map[uuid.UUID]RequestCheck{}, law: law}
	for _, r := range l.Requests {
		v.Checks[r.ID] = law.CheckRequest(l, r)
	}
	if l.LandlordIBAN != "" {
		v.Series = series[l.LandlordIBAN]
	}
	return v
}

func leaseByID(ls []Lease) map[uuid.UUID]Lease {
	out := make(map[uuid.UUID]Lease, len(ls))
	for _, l := range ls {
		out[l.ID] = l
	}
	return out
}

// statementView judges st; a statement without a tenancy is judged as one in city (the law's for
// the household's region, defaultCity: the German law's Berlin for a household in Berlin, as before
// packs), as its objection letter is.
func (s *Service) statementView(law rentlaw.Law, city string, st Statement, viewer uuid.UUID, leases map[uuid.UUID]Lease) StatementView {
	area := (*decimal.Decimal)(nil)
	if st.LeaseID != nil {
		if l, ok := leases[*st.LeaseID]; ok {
			city, area = l.City, l.AreaM2
		}
	}
	return StatementView{Statement: st, Mine: st.OwnerID == viewer, Check: law.CheckStatement(st, city, area)}
}

// Overview returns every tenancy and statement the caller sees, with the checks.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	law := s.law(ctx, sc)
	city := s.defaultCity(ctx, sc, law)
	bs, err := s.visibleBookings(ctx, sc)
	if err != nil {
		return Overview{}, err
	}
	var contracts []RentContract
	if s.contracts != nil {
		if contracts, err = s.contracts.RentContracts(ctx, sc); err != nil {
			return Overview{}, err
		}
	}
	var ls []Lease
	var sts []Statement
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if ls, err = listLeases(ctx, tx); err != nil {
			return err
		}
		sts, err = listStatements(ctx, tx)
		return err
	})
	if err != nil {
		return Overview{}, err
	}
	known := map[string]bool{}
	for _, l := range ls {
		if l.LandlordIBAN != "" {
			known[l.LandlordIBAN] = true
		}
	}
	series := BuildSeries(bs, known)
	today := s.today()
	out := Overview{Leases: []LeaseView{}, Statements: []StatementView{}, Unmatched: []*Series{}}
	for _, l := range ls {
		if l.Status == LeaseDismissed {
			continue
		}
		v := s.leaseView(law, l, sc.UserID, series, today)
		if l.ContractID != nil {
			for i := range contracts {
				if contracts[i].ID == *l.ContractID {
					v.Contract = &contracts[i]
				}
			}
		}
		out.Leases = append(out.Leases, v)
	}
	byID := leaseByID(ls)
	for _, st := range sts {
		if !st.Dismissed {
			out.Statements = append(out.Statements, s.statementView(law, city, st, sc.UserID, byID))
		}
	}
	for iban, se := range series {
		if !known[iban] && len(se.Points) >= 2 {
			out.Unmatched = append(out.Unmatched, se)
		}
	}
	slices.SortFunc(out.Unmatched, func(a, b *Series) int { return b.Last.Compare(a.Last) })
	return out, nil
}

// ---- tenancies ----

// LeaseInput is what a person enters for a tenancy (nil pointers clear the value).
type LeaseInput struct {
	Title, Landlord, LandlordAddress, LandlordIBAN, TenantNames, PropertyAddress string
	ContractID, DocumentID                                                       *uuid.UUID
	City                                                                         string
	StartOn, EndOn                                                               *time.Time
	AreaM2                                                                       *decimal.Decimal
	RentKind                                                                     string
	PrepayOperating, PrepayHeating                                               *decimal.Decimal
	MS                                                                           Mietspiegel
	StartRef, PrevRent                                                           *decimal.Decimal
	NewBuild, Modernised                                                         bool
	IndexBaseMonth                                                               *time.Time
	IndexBaseValue                                                               *decimal.Decimal
	Note                                                                         string
	// StartRent records the net rent at the start as the history's first step (create only).
	StartRent *decimal.Decimal
	// Shared: nil keeps the visibility (household for a new tenancy).
	Shared *bool
}

func validIBAN(s string) bool {
	if s == "" {
		return true
	}
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	for i, r := range s {
		if i < 2 && (r < 'A' || r > 'Z') || !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func positive(ds ...*decimal.Decimal) bool {
	for _, x := range ds {
		if x != nil && !x.IsPositive() {
			return false
		}
	}
	return true
}

// normalise checks in; a tenancy without a city gets city (the law's for the household's region).
func (in *LeaseInput) normalise(city string) error {
	in.LandlordIBAN = normIBAN(in.LandlordIBAN)
	if in.City == "" {
		in.City = city
	}
	if in.RentKind == "" {
		in.RentKind = KindStandard
	}
	switch {
	case in.City != CityBerlin && in.City != CityOther:
		return fmt.Errorf("%w: city", ErrInvalid)
	case in.RentKind != KindStandard && in.RentKind != KindIndex && in.RentKind != KindStaffel:
		return fmt.Errorf("%w: rent kind", ErrInvalid)
	case !validIBAN(in.LandlordIBAN):
		return fmt.Errorf("%w: IBAN", ErrInvalid)
	case !positive(in.AreaM2, in.MS.Lower, in.MS.Mid, in.MS.Upper, in.MS.Own, in.StartRef, in.PrevRent, in.IndexBaseValue, in.StartRent):
		return fmt.Errorf("%w: amounts must be positive", ErrInvalid)
	case in.PrepayOperating != nil && in.PrepayOperating.IsNegative(), in.PrepayHeating != nil && in.PrepayHeating.IsNegative():
		return fmt.Errorf("%w: advances", ErrInvalid)
	case in.StartOn != nil && in.EndOn != nil && in.EndOn.Before(*in.StartOn):
		return fmt.Errorf("%w: the end is before the start", ErrInvalid)
	case in.MS.Lower != nil && in.MS.Upper != nil && in.MS.Lower.GreaterThan(*in.MS.Upper):
		return fmt.Errorf("%w: Mietspiegel range", ErrInvalid)
	case len(in.Title) > 200 || len(in.Landlord) > 200 || len(in.LandlordAddress) > 400 || len(in.TenantNames) > 300 ||
		len(in.PropertyAddress) > 400 || len(in.MS.Edition) > 80 || len(in.MS.Field) > 40 || len(in.Note) > 2000:
		return fmt.Errorf("%w: text too long", ErrInvalid)
	}
	in.StartOn, in.EndOn, in.IndexBaseMonth = civilPtr(in.StartOn), civilPtr(in.EndOn), civilPtr(in.IndexBaseMonth)
	return nil
}

func (in LeaseInput) apply(l *Lease) {
	l.Title, l.Landlord, l.LandlordAddress, l.LandlordIBAN = strings.TrimSpace(in.Title), strings.TrimSpace(in.Landlord), strings.TrimSpace(in.LandlordAddress), in.LandlordIBAN
	l.TenantNames, l.PropertyAddress = strings.TrimSpace(in.TenantNames), strings.TrimSpace(in.PropertyAddress)
	l.ContractID, l.DocumentID, l.City, l.StartOn, l.EndOn, l.AreaM2 = in.ContractID, in.DocumentID, in.City, in.StartOn, in.EndOn, in.AreaM2
	l.RentKind, l.PrepayOperating, l.PrepayHeating, l.MS = in.RentKind, in.PrepayOperating, in.PrepayHeating, in.MS
	l.MS.Edition, l.MS.Field = strings.TrimSpace(l.MS.Edition), strings.TrimSpace(l.MS.Field)
	l.StartRef, l.PrevRent, l.NewBuild, l.Modernised = in.StartRef, in.PrevRent, in.NewBuild, in.Modernised
	l.IndexBaseMonth, l.IndexBaseValue, l.Note = in.IndexBaseMonth, in.IndexBaseValue, strings.TrimSpace(in.Note)
}

// CreateLease records a tenancy (household unless Shared is false).
func (s *Service) CreateLease(ctx context.Context, sc scope.Scope, in LeaseInput) (LeaseView, error) {
	if err := in.normalise(s.defaultCity(ctx, sc, s.law(ctx, sc))); err != nil {
		return LeaseView{}, err
	}
	l := Lease{Visibility: scope.Household, Status: LeaseActive, Source: SourceManual}
	if in.Shared != nil && !*in.Shared {
		l.Visibility = scope.Private
	}
	in.apply(&l)
	if l.EndOn != nil && !l.EndOn.After(s.today()) {
		l.Status = LeaseEnded
	}
	var out Lease
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		id, err := insertLease(ctx, tx, sc, l)
		if err != nil {
			return err
		}
		if in.StartRent != nil {
			from := s.today()
			if l.StartOn != nil {
				from = *l.StartOn
			}
			if _, err := insertStep(ctx, tx, sc, Step{Visibility: l.Visibility, LeaseID: id, From: from, Net: in.StartRent,
				Kind: StepStart, Status: StepConfirmed, Source: SourceManual}); err != nil {
				return err
			}
		}
		if out, err = getLease(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, l.Visibility, "user")
	})
	if err != nil {
		return LeaseView{}, err
	}
	return s.leaseView(s.law(ctx, sc), out, sc.UserID, nil, s.today()), nil
}

// UpdateLease edits a tenancy: either member edits a shared one; only its owner shares or unshares
// it. Unsharing is refused while the partner has entries on it (they would lose sight of them).
func (s *Service) UpdateLease(ctx context.Context, sc scope.Scope, id uuid.UUID, in LeaseInput) (LeaseView, error) {
	if err := in.normalise(s.defaultCity(ctx, sc, s.law(ctx, sc))); err != nil {
		return LeaseView{}, err
	}
	var out Lease
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLease(ctx, tx, id)
		if err != nil {
			return err
		}
		if l.Visibility == scope.Private && l.OwnerID != sc.UserID {
			return ErrNotFound
		}
		in.apply(&l)
		if l.Status == LeaseActive && l.EndOn != nil && !l.EndOn.After(s.today()) {
			l.Status = LeaseEnded
		}
		if err := saveLease(ctx, tx, l); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rent_leases SET edited = true WHERE id = $1 AND NOT edited`, id); err != nil {
			return err
		}
		if in.Shared != nil {
			want := scope.Private
			if *in.Shared {
				want = scope.Household
			}
			if want != l.Visibility {
				if err := setLeaseVisibility(ctx, tx, sc, l, want); err != nil {
					return err
				}
				l.Visibility = want
			}
		}
		if out, err = getLease(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, l.Visibility, "user")
	})
	if err != nil {
		return LeaseView{}, err
	}
	return s.leaseView(s.law(ctx, sc), out, sc.UserID, nil, s.today()), nil
}

// setLeaseVisibility moves a tenancy and the owner's entries on it (a proposed bank step stays
// private: its bookings may be on a private account until the owner confirms it).
func setLeaseVisibility(ctx context.Context, tx pgx.Tx, sc scope.Scope, l Lease, v scope.Visibility) error {
	if l.OwnerID != sc.UserID {
		return ErrForbidden
	}
	if v == scope.Private {
		var n int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM rent_steps WHERE lease_id = $1 AND owner_id <> lh_user_id())
			+ (SELECT count(*) FROM rent_requests WHERE lease_id = $1 AND owner_id <> lh_user_id())`, l.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: the partner has entries on this tenancy", ErrConflict)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE rent_leases SET visibility = $2 WHERE id = $1`, l.ID, string(v)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE rent_steps SET visibility = $2 WHERE lease_id = $1 AND owner_id = lh_user_id()
		AND (status <> 'proposed' OR $2 = 'private')`, l.ID, string(v)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE rent_requests SET visibility = $2 WHERE lease_id = $1 AND owner_id = lh_user_id()`, l.ID, string(v))
	return err
}

// Lease status actions.
const (
	ActionConfirm = "confirm" // a proposed tenancy becomes active
	ActionDismiss = "dismiss" // a proposal is dismissed (never proposed again)
	ActionEnd     = "end"
	ActionReopen  = "reopen"
)

// SetLeaseStatus confirms, dismisses, ends or reopens a tenancy.
func (s *Service) SetLeaseStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, action string) (LeaseView, error) {
	var out Lease
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLease(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case action == ActionConfirm && l.Status == LeaseProposed:
			l.Status = LeaseActive
		case action == ActionDismiss && l.Status == LeaseProposed:
			l.Status = LeaseDismissed
		case action == ActionEnd && l.Status == LeaseActive:
			l.Status = LeaseEnded
			if l.EndOn == nil {
				l.EndOn = dayPtr(s.today())
			}
		case action == ActionReopen && (l.Status == LeaseEnded || l.Status == LeaseDismissed):
			l.Status = LeaseActive
			if l.EndOn != nil && !l.EndOn.After(s.today()) {
				l.EndOn = nil
			}
		default:
			return fmt.Errorf("%w: %s on a %s tenancy", ErrInvalid, action, l.Status)
		}
		if err := saveLease(ctx, tx, l); err != nil {
			return err
		}
		if out, err = getLease(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, l.Visibility, "user")
	})
	if err != nil {
		return LeaseView{}, err
	}
	return s.leaseView(s.law(ctx, sc), out, sc.UserID, nil, s.today()), nil
}

// DeleteLease deletes the owner's tenancy with its history and requests; a proposal is dismissed
// instead (its source is never proposed again).
func (s *Service) DeleteLease(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var l Lease
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if l, err = getLease(ctx, tx, id); err != nil {
			return err
		}
		if l.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if l.SourceKey != "" {
			l.Status = LeaseDismissed
			if err := saveLease(ctx, tx, l); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM rent_steps WHERE lease_id = $1`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM rent_requests WHERE lease_id = $1`, id); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `DELETE FROM rent_leases WHERE id = $1`, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, l.Visibility, "user")
	})
	if err != nil {
		return err
	}
	s.closeLeaseTasks(ctx, sc, l)
	return nil
}

// ---- rent history ----

// StepInput is a step a person enters or confirms.
type StepInput struct {
	From  time.Time
	Net   *decimal.Decimal
	Gross *decimal.Decimal
	Kind  string
	Note  string
}

func (in *StepInput) validate() error {
	in.From = civil(in.From)
	switch {
	case in.From.IsZero():
		return fmt.Errorf("%w: the day is required", ErrInvalid)
	case !slices.Contains(stepKinds, in.Kind) || in.Kind == StepUnknown:
		return fmt.Errorf("%w: kind", ErrInvalid)
	case in.Net == nil && in.Kind != Step560:
		return fmt.Errorf("%w: the net rent is required", ErrInvalid)
	case !positive(in.Net, in.Gross):
		return fmt.Errorf("%w: amounts must be positive", ErrInvalid)
	case len(in.Note) > 1000:
		return fmt.Errorf("%w: note too long", ErrInvalid)
	}
	return nil
}

// AddStep adds a confirmed step to a visible tenancy (with the tenancy's visibility).
func (s *Service) AddStep(ctx context.Context, sc scope.Scope, leaseID uuid.UUID, in StepInput) (Step, error) {
	if err := in.validate(); err != nil {
		return Step{}, err
	}
	var out Step
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLease(ctx, tx, leaseID)
		if err != nil {
			return err
		}
		id, err := insertStep(ctx, tx, sc, Step{Visibility: l.Visibility, LeaseID: l.ID, From: in.From, Net: in.Net, Gross: in.Gross,
			Kind: in.Kind, Status: StepConfirmed, Source: SourceManual, Note: strings.TrimSpace(in.Note)})
		if err != nil {
			return err
		}
		if out, err = getStep(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, l.ID, l.Visibility, "user")
	})
	return out, err
}

// UpdateStep edits a step, or confirms a proposed one (it takes the tenancy's visibility then: the
// owner of a private proposal shares it by confirming it). A §560 step keeps the net rent before it.
func (s *Service) UpdateStep(ctx context.Context, sc scope.Scope, id uuid.UUID, in StepInput) (Step, error) {
	if err := in.validate(); err != nil {
		return Step{}, err
	}
	var out Step
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := getStep(ctx, tx, id)
		if err != nil {
			return err
		}
		l, err := getLease(ctx, tx, st.LeaseID)
		if err != nil {
			return err
		}
		if st.Source == SourceRequest {
			return fmt.Errorf("%w: this step follows its request; change the request", ErrConflict)
		}
		st.From, st.Net, st.Kind, st.Status, st.Note = in.From, in.Net, in.Kind, StepConfirmed, strings.TrimSpace(in.Note)
		if in.Gross != nil {
			st.Gross = in.Gross
		}
		if st.Kind == Step560 && st.Net == nil {
			st.Net = rentAt(l.Steps, st.From.AddDate(0, 0, -1))
		}
		if err := saveStep(ctx, tx, st); err != nil {
			return err
		}
		if st.Visibility != l.Visibility && st.OwnerID == sc.UserID {
			if _, err := tx.Exec(ctx, `UPDATE rent_steps SET visibility = $2 WHERE id = $1`, id, string(l.Visibility)); err != nil {
				return err
			}
		}
		if out, err = getStep(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, l.ID, l.Visibility, "user")
	})
	if err != nil {
		return Step{}, err
	}
	s.closeKeys(ctx, sc, []string{stepTaskKey(out)})
	return out, err
}

// DeleteStep deletes a step; a proposed bank step is dismissed instead (never proposed again).
func (s *Service) DeleteStep(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var st Step
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st, err = getStep(ctx, tx, id); err != nil {
			return err
		}
		if st.Visibility == scope.Private && st.OwnerID != sc.UserID {
			return ErrNotFound
		}
		if st.Source == SourceRequest {
			return fmt.Errorf("%w: this step follows its request; change the request", ErrConflict)
		}
		if st.Source == SourceBank {
			st.Status = StepDismissed
			if err := saveStep(ctx, tx, st); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `DELETE FROM rent_steps WHERE id = $1`, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, st.LeaseID, st.Visibility, "user")
	})
	if err == nil && st.OwnerID == sc.UserID {
		s.closeKeys(ctx, sc, []string{stepTaskKey(st)})
	}
	return err
}

// ---- requests ----

// RequestInput is a landlord's request as entered, with the household's decision.
type RequestInput struct {
	Kind          string
	ReceivedOn    time.Time
	LetterDate    *time.Time
	RequestedRent decimal.Decimal
	RequestedFrom *time.Time
	Basis         string
	LandlordRef   *decimal.Decimal
	IndexOld      *decimal.Decimal
	IndexNew      *decimal.Decimal
	Decision      string
	DecidedOn     *time.Time
	AgreedRent    *decimal.Decimal
	Note          string
}

func (in *RequestInput) validate(today time.Time) error {
	in.ReceivedOn = civil(in.ReceivedOn)
	in.LetterDate, in.RequestedFrom, in.DecidedOn = civilPtr(in.LetterDate), civilPtr(in.RequestedFrom), civilPtr(in.DecidedOn)
	if in.Kind == "" {
		in.Kind = Req558
	}
	if in.Basis == "" {
		in.Basis = map[bool]string{true: "index", false: "mietspiegel"}[in.Kind == Req557b]
	}
	if in.Decision == "" {
		in.Decision = DecisionOpen
	}
	switch {
	case in.Kind != Req558 && in.Kind != Req557b:
		return fmt.Errorf("%w: kind", ErrInvalid)
	case in.ReceivedOn.IsZero() || in.ReceivedOn.After(today):
		return fmt.Errorf("%w: the day it reached you", ErrInvalid)
	case !in.RequestedRent.IsPositive() || !positive(in.LandlordRef, in.IndexOld, in.IndexNew, in.AgreedRent):
		return fmt.Errorf("%w: amounts must be positive", ErrInvalid)
	case !slices.Contains([]string{"mietspiegel", "gutachten", "vergleich", "index", "other"}, in.Basis):
		return fmt.Errorf("%w: basis", ErrInvalid)
	case !slices.Contains([]string{DecisionOpen, DecisionAgreed, DecisionPartial, DecisionRejected}, in.Decision):
		return fmt.Errorf("%w: decision", ErrInvalid)
	case in.Decision == DecisionPartial && in.AgreedRent == nil:
		return fmt.Errorf("%w: a partial consent needs the agreed rent", ErrInvalid)
	case len(in.Note) > 1000:
		return fmt.Errorf("%w: note too long", ErrInvalid)
	}
	if in.Decision == DecisionOpen {
		in.DecidedOn, in.AgreedRent = nil, nil
	} else if in.DecidedOn == nil {
		in.DecidedOn = &today
	}
	return nil
}

func (in RequestInput) apply(r *Request) {
	r.Kind, r.ReceivedOn, r.LetterDate, r.RequestedRent, r.RequestedFrom = in.Kind, in.ReceivedOn, in.LetterDate, in.RequestedRent, in.RequestedFrom
	r.Basis, r.LandlordRef, r.IndexOld, r.IndexNew = in.Basis, in.LandlordRef, in.IndexOld, in.IndexNew
	r.Decision, r.DecidedOn, r.AgreedRent, r.Note = in.Decision, in.DecidedOn, in.AgreedRent, strings.TrimSpace(in.Note)
}

// RequestView is a request with its check.
type RequestView struct {
	Request
	Check RequestCheck
}

// AddRequest records a landlord's request on a visible tenancy.
func (s *Service) AddRequest(ctx context.Context, sc scope.Scope, leaseID uuid.UUID, in RequestInput) (RequestView, error) {
	if err := in.validate(s.today()); err != nil {
		return RequestView{}, err
	}
	var out RequestView
	var l Lease
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if l, err = getLease(ctx, tx, leaseID); err != nil {
			return err
		}
		r := Request{Visibility: l.Visibility, LeaseID: l.ID}
		in.apply(&r)
		id, err := insertRequest(ctx, tx, sc, r)
		if err != nil {
			return err
		}
		if out, l, err = s.afterRequest(ctx, tx, sc, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, l.ID, l.Visibility, "user")
	})
	if err != nil {
		return RequestView{}, err
	}
	s.syncRequestTask(ctx, sc, l, out.Request)
	return out, nil
}

// UpdateRequest edits a request or records the decision (either member on a shared tenancy).
func (s *Service) UpdateRequest(ctx context.Context, sc scope.Scope, id uuid.UUID, in RequestInput) (RequestView, error) {
	if err := in.validate(s.today()); err != nil {
		return RequestView{}, err
	}
	var out RequestView
	var l Lease
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := getRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		in.apply(&r)
		if err := saveRequest(ctx, tx, r); err != nil {
			return err
		}
		if out, l, err = s.afterRequest(ctx, tx, sc, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, l.ID, l.Visibility, "user")
	})
	if err != nil {
		return RequestView{}, err
	}
	s.syncRequestTask(ctx, sc, l, out.Request)
	return out, nil
}

// afterRequest keeps the history in step with the decision: an agreed (or partly agreed) request
// is a confirmed step from the day the new rent is owed; any other decision removes it.
func (s *Service) afterRequest(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (RequestView, Lease, error) {
	r, err := getRequest(ctx, tx, id)
	if err != nil {
		return RequestView{}, Lease{}, err
	}
	key := "req:" + r.ID.String()
	if _, err := tx.Exec(ctx, `DELETE FROM rent_steps WHERE source = 'request' AND source_key = $1`, key); err != nil {
		return RequestView{}, Lease{}, err
	}
	l, err := getLease(ctx, tx, r.LeaseID)
	if err != nil {
		return RequestView{}, Lease{}, err
	}
	c := s.law(ctx, sc).CheckRequest(l, r)
	if r.Decision == DecisionAgreed || r.Decision == DecisionPartial {
		net := r.RequestedRent
		if r.Decision == DecisionPartial {
			net = *r.AgreedRent
		}
		kind := Step558
		if r.Kind == Req557b {
			kind = Step557b
		}
		if _, err := insertStep(ctx, tx, sc, Step{Visibility: l.Visibility, LeaseID: l.ID, From: c.OwedFrom, Net: &net,
			Kind: kind, Status: StepConfirmed, Source: SourceRequest, SourceKey: key}); err != nil {
			return RequestView{}, Lease{}, err
		}
		if l, err = getLease(ctx, tx, r.LeaseID); err != nil {
			return RequestView{}, Lease{}, err
		}
	}
	return RequestView{Request: r, Check: c}, l, nil
}

// DeleteRequest deletes a request (and the step its consent made).
func (s *Service) DeleteRequest(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var r Request
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if r, err = getRequest(ctx, tx, id); err != nil {
			return err
		}
		if r.Visibility == scope.Private && r.OwnerID != sc.UserID {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM rent_steps WHERE source = 'request' AND source_key = $1`, "req:"+id.String()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM rent_requests WHERE id = $1`, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, r.LeaseID, r.Visibility, "user")
	})
	if err == nil && r.OwnerID == sc.UserID {
		s.closeKeys(ctx, sc, []string{replyKey(r)})
	}
	return err
}

// RequestLetter builds an answer to a request (nothing is stored).
func (s *Service) RequestLetter(ctx context.Context, sc scope.Scope, id uuid.UUID, kind string) (Letter, error) {
	var l Lease
	var r Request
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if r, err = getRequest(ctx, tx, id); err != nil {
			return err
		}
		if l, err = getLease(ctx, tx, r.LeaseID); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	})
	if err != nil {
		return Letter{}, err
	}
	// The check without the step the decision itself made.
	l.Steps = slices.DeleteFunc(l.Steps, func(st Step) bool { return st.SourceKey == "req:"+r.ID.String() })
	law := s.law(ctx, sc)
	return law.RequestLetter(kind, l, r, law.CheckRequest(l, r), s.today(), locale)
}

// RuegeLetter builds the §556g Rüge for a tenancy whose start rent exceeds the cap.
func (s *Service) RuegeLetter(ctx context.Context, sc scope.Scope, leaseID uuid.UUID) (Letter, error) {
	var l Lease
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if l, err = getLease(ctx, tx, leaseID); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	})
	if err != nil {
		return Letter{}, err
	}
	law := s.law(ctx, sc)
	return law.RuegeLetter(l, law.CheckStart(l, s.today()), s.today(), locale)
}

// ---- statements ----

// StatementInput is what a person enters or corrects on a statement.
type StatementInput struct {
	LeaseID        *uuid.UUID
	Title          string
	PeriodFrom     *time.Time
	PeriodTo       *time.Time
	ReceivedOn     *time.Time
	AreaM2         *decimal.Decimal
	Lines          []CostLine
	HeatingMode    string
	RemoteReadable string
	MonthlyInfo    string
	Balance        *decimal.Decimal
	Advances       *decimal.Decimal
	Shared         *bool
}

// validate checks in; a line without a category gets the law's.
func (in *StatementInput) validate(law rentlaw.Law) error {
	in.PeriodFrom, in.PeriodTo, in.ReceivedOn = civilPtr(in.PeriodFrom), civilPtr(in.PeriodTo), civilPtr(in.ReceivedOn)
	for _, p := range []*string{&in.HeatingMode, &in.RemoteReadable, &in.MonthlyInfo} {
		if *p == "" {
			*p = Unknown
		}
	}
	switch {
	case !slices.Contains([]string{HeatUnknown, HeatConsumption, HeatFlat}, in.HeatingMode):
		return fmt.Errorf("%w: heating mode", ErrInvalid)
	case !slices.Contains([]string{Unknown, Yes, No}, in.RemoteReadable), !slices.Contains([]string{Unknown, Yes, No}, in.MonthlyInfo):
		return fmt.Errorf("%w: meters", ErrInvalid)
	case in.PeriodFrom != nil && in.PeriodTo != nil && in.PeriodTo.Before(*in.PeriodFrom):
		return fmt.Errorf("%w: period", ErrInvalid)
	case !positive(in.AreaM2):
		return fmt.Errorf("%w: area", ErrInvalid)
	case len(in.Lines) > 60 || len(in.Title) > 200:
		return fmt.Errorf("%w: too many lines", ErrInvalid)
	}
	for i := range in.Lines {
		ln := &in.Lines[i]
		ln.Label = strings.TrimSpace(ln.Label)
		if ln.Cat == "" {
			ln.Cat = law.ClassifyLine(ln.Label)
		}
		if !slices.Contains(Categories, ln.Cat) || len(ln.Label) > 120 || ln.Amount.IsNegative() {
			return fmt.Errorf("%w: line %d", ErrInvalid, i+1)
		}
	}
	return nil
}

// CreateStatement records a statement by hand.
func (s *Service) CreateStatement(ctx context.Context, sc scope.Scope, in StatementInput) (StatementView, error) {
	if err := in.validate(s.law(ctx, sc)); err != nil {
		return StatementView{}, err
	}
	st := Statement{Visibility: scope.Household, Source: SourceManual, LeaseID: in.LeaseID, Title: strings.TrimSpace(in.Title),
		PeriodFrom: in.PeriodFrom, PeriodTo: in.PeriodTo, ReceivedOn: in.ReceivedOn, AreaM2: in.AreaM2, Lines: in.Lines,
		LinesManual: true, HeatingMode: in.HeatingMode, HeatingManual: in.HeatingMode != HeatUnknown,
		RemoteReadable: in.RemoteReadable, MonthlyInfo: in.MonthlyInfo, Balance: in.Balance, Advances: in.Advances}
	if in.Shared != nil && !*in.Shared {
		st.Visibility = scope.Private
	}
	return s.writeStatement(ctx, sc, func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
		if err := checkLeaseVisible(ctx, tx, st.LeaseID); err != nil {
			return uuid.Nil, err
		}
		return insertStatement(ctx, tx, sc, st)
	})
}

func checkLeaseVisible(ctx context.Context, tx pgx.Tx, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM rent_leases WHERE id = $1)`, *id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: tenancy", ErrInvalid)
	}
	return nil
}

// UpdateStatement corrects a statement: lines a person sends are kept by later reads of the
// document; so are the heating facts. Only the owner shares or unshares a manual one (a document's
// statement follows its document).
func (s *Service) UpdateStatement(ctx context.Context, sc scope.Scope, id uuid.UUID, in StatementInput) (StatementView, error) {
	if err := in.validate(s.law(ctx, sc)); err != nil {
		return StatementView{}, err
	}
	return s.writeStatement(ctx, sc, func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
		st, err := getStatement(ctx, tx, id)
		if err != nil {
			return uuid.Nil, err
		}
		if err := checkLeaseVisible(ctx, tx, in.LeaseID); err != nil {
			return uuid.Nil, err
		}
		st.LeaseID, st.Title, st.PeriodFrom, st.PeriodTo, st.ReceivedOn = in.LeaseID, strings.TrimSpace(in.Title), in.PeriodFrom, in.PeriodTo, in.ReceivedOn
		st.AreaM2, st.Balance, st.Advances = in.AreaM2, in.Balance, in.Advances
		if in.Lines != nil {
			st.Lines, st.LinesManual = in.Lines, true
		}
		if in.HeatingMode != st.HeatingMode {
			st.HeatingMode, st.HeatingManual = in.HeatingMode, true
		}
		st.RemoteReadable, st.MonthlyInfo = in.RemoteReadable, in.MonthlyInfo
		if err := saveStatement(ctx, tx, st); err != nil {
			return uuid.Nil, err
		}
		if in.Shared != nil && st.Source == SourceManual {
			want := map[bool]scope.Visibility{true: scope.Household, false: scope.Private}[*in.Shared]
			if want != st.Visibility {
				if st.OwnerID != sc.UserID {
					return uuid.Nil, ErrForbidden
				}
				if _, err := tx.Exec(ctx, `UPDATE rent_statements SET visibility = $2 WHERE id = $1`, id, string(want)); err != nil {
					return uuid.Nil, err
				}
			}
		}
		return id, nil
	})
}

func (s *Service) writeStatement(ctx context.Context, sc scope.Scope,
	fn func(context.Context, pgx.Tx) (uuid.UUID, error)) (StatementView, error) {
	law := s.law(ctx, sc)
	city := s.defaultCity(ctx, sc, law)
	var out StatementView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		id, err := fn(ctx, tx)
		if err != nil {
			return err
		}
		st, err := getStatement(ctx, tx, id)
		if err != nil {
			return err
		}
		ls, err := listLeases(ctx, tx)
		if err != nil {
			return err
		}
		out = s.statementView(law, city, st, sc.UserID, leaseByID(ls))
		return s.publish(ctx, tx, sc, id, st.Visibility, "user")
	})
	if err != nil {
		return StatementView{}, err
	}
	if out.OwnerID == sc.UserID {
		s.syncHeatTask(ctx, sc, law, out)
	}
	return out, nil
}

// DeleteStatement deletes a manual statement; one read from a document is dismissed (the document
// stays; deleting the document removes it).
func (s *Service) DeleteStatement(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var st Statement
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st, err = getStatement(ctx, tx, id); err != nil {
			return err
		}
		if st.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if st.Source == SourceDocument {
			st.Dismissed = true
			if err := saveStatement(ctx, tx, st); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `DELETE FROM rent_statements WHERE id = $1`, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, st.Visibility, "user")
	})
	if err == nil {
		s.closeKeys(ctx, sc, []string{heatKey(st)})
	}
	return err
}

// StatementLetter builds the objections to a statement.
func (s *Service) StatementLetter(ctx context.Context, sc scope.Scope, id uuid.UUID) (Letter, error) {
	law := s.law(ctx, sc)
	city := s.defaultCity(ctx, sc, law)
	var st Statement
	var l Lease
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if st, err = getStatement(ctx, tx, id); err != nil {
			return err
		}
		if st.LeaseID != nil {
			if l, err = getLease(ctx, tx, *st.LeaseID); err != nil {
				return err
			}
		} else {
			l.City = city
		}
		locale, err = userLocale(ctx, tx)
		return err
	})
	if err != nil {
		return Letter{}, err
	}
	return law.ObjectionLetter(l, st, law.CheckStatement(st, l.City, l.AreaM2), s.today(), locale)
}

// RequestCheck queues the caller's run now.
func (s *Service) RequestCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueCheck(ctx, s.jobs, tx, sc, nil) })
}
