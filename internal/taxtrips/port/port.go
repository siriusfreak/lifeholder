// Package port is what other modules may import from taxtrips (§9.7, ARCH §4.3): the trips
// register (roadmap T10/G13 Reisekosten, T08 Bewerbungskosten, T09 Umzugskosten; ARCHITECTURE.md
// §9.38) — the owner's trips with their costs, the per-year work claims and the application mails —
// and the Store the tax core reads and writes them through. Every table is private: RLS shows each
// member their own rows only. The core keeps the calculation (allowances, the three-month limit,
// the Kürzung), the findings R100–R104 and the items of the return.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the register; every statement runs in the caller's scope. A missing row is
// taxport.ErrNotFound unless a method says otherwise.
type Store interface {
	// Facts reads the caller's register of a year: the trips that count in it (the year's own,
	// and other years' trips with a day or a paid cost in it: §11 Abs. 2 EStG) with their costs, the
	// year before's other trips as the three-month context, the claims with their costs, application
	// mails.
	Facts(ctx context.Context, tx pgx.Tx, year int) (TripFacts, error)
	// Lock serialises the trips refresh and the owner's edits per owner.
	Lock(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error
	// UpsertCalendarTrip stores a calendar trip: a new one with the guessed place; an existing one gets
	// its end day and title from the calendar (the place stays the owner's). It returns the trip id.
	UpsertCalendarTrip(ctx context.Context, tx pgx.Tx, sc scope.Scope, t Trip) (uuid.UUID, error)
	// PruneCalendarTrips deletes the caller's suggested calendar trips of year the calendar no longer
	// has (keep are the current source keys); decided trips stay.
	PruneCalendarTrips(ctx context.Context, tx pgx.Tx, year int, keep []string) (int, error)
	// InsertCost links a cost unless the same source is linked to that trip or claim already.
	InsertCost(ctx context.Context, tx pgx.Tx, sc scope.Scope, c TripCost) (bool, error)
	// PruneSuggestedCosts removes the caller's suggested, detected costs of year that the refresh no
	// longer matches to the same trip or claim (keep: cost ids still matched); linked and excluded
	// costs and costs typed by hand stay.
	PruneSuggestedCosts(ctx context.Context, tx pgx.Tx, year int, keep []uuid.UUID) (int, error)
	// CostIDBySource finds the caller's cost of a source on a trip or claim.
	CostIDBySource(ctx context.Context, tx pgx.Tx, trip, claim *uuid.UUID, kind string, source uuid.UUID) (uuid.UUID, error)
	// DecidedCostSources lists the sources (kind:id) the caller linked or excluded on a trip or claim:
	// the refresh never offers them to another one.
	DecidedCostSources(ctx context.Context, tx pgx.Tx) (map[string]bool, error)
	GetTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Trip, error)
	InsertTrip(ctx context.Context, tx pgx.Tx, sc scope.Scope, t Trip) (uuid.UUID, error)
	UpdateTrip(ctx context.Context, tx pgx.Tx, t Trip) error
	DeleteManualTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	GetCost(ctx context.Context, tx pgx.Tx, id uuid.UUID) (TripCost, error)
	UpdateCost(ctx context.Context, tx pgx.Tx, c TripCost) error
	// InsertManualCost stores a cost typed by hand on a trip of the caller and returns its id (the MCP
	// plan action records it for its revert, §9.81).
	InsertManualCost(ctx context.Context, tx pgx.Tx, sc scope.Scope, trip uuid.UUID, c TripCost) (uuid.UUID, error)
	// DeleteClaim removes a claim of the caller (the revert of a plan that created it).
	DeleteClaim(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	DeleteManualCost(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// EnsureClaim creates the caller's claim (suggested) unless it exists; it returns the row.
	EnsureClaim(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, kind ClaimKind, key string, moveOn *time.Time, persons *int) (WorkClaim, error)
	UpdateClaim(ctx context.Context, tx pgx.Tx, c WorkClaim) error
	// PruneSuggestedMoves deletes the caller's suggested moves of year that the refresh no longer
	// detects (decided ones and moves added by hand, which are accepted, stay).
	PruneSuggestedMoves(ctx context.Context, tx pgx.Tx, year int, keep []string) error
	// InsertApplication stores an application mail once.
	InsertApplication(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, a ApplicationSignal) (bool, error)
	// PruneDetectedApplications drops the year's application rows the mail scan no longer finds (the
	// detector got stricter: a tenancy application, a thread reply), keeping every row the person
	// decided on by hand (user_set).
	PruneDetectedApplications(ctx context.Context, tx pgx.Tx, year int, keep []uuid.UUID) (int, error)
	SetApplicationExcluded(ctx context.Context, tx pgx.Tx, id uuid.UUID, excluded bool) error
	// GetClaim reads the caller's claim of a year by kind and key.
	GetClaim(ctx context.Context, tx pgx.Tx, year int, kind ClaimKind, key string) (WorkClaim, error)
	// GetApplication reads one of the caller's application mails (pgx.ErrNoRows when none).
	GetApplication(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Application, error)
	// ClaimYear is the year of one of the caller's claims (pgx.ErrNoRows when none).
	ClaimYear(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error)
	// CostYear is the year of the trip or claim one of the caller's costs belongs to (pgx.ErrNoRows when none).
	CostYear(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error)
	// ApplicationYear is the year of one of the caller's application mails (pgx.ErrNoRows when none).
	ApplicationYear(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error)
	// AcceptSuggestedTrips accepts the caller's business trips still to decide that count in year
	// (the year's own, and a trip across the year end).
	AcceptSuggestedTrips(ctx context.Context, tx pgx.Tx, year int) error
	// SuggestedTripIDs are the business trips AcceptSuggestedTrips would accept, except one.
	SuggestedTripIDs(ctx context.Context, tx pgx.Tx, year int, except uuid.UUID) ([]uuid.UUID, error)
	// UnacceptTrips sets trips the caller's plan accepted back to suggested.
	UnacceptTrips(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error
}

// TripKind is a business trip (Auswärtstätigkeit) or a trip to a job interview.
type TripKind string

const (
	TripBusiness  TripKind = "business"
	TripInterview TripKind = "interview"
)

// TripStatus is the owner's decision on a trip.
type TripStatus string

const (
	TripSuggested TripStatus = "suggested"
	TripAccepted  TripStatus = "accepted"
	TripExcluded  TripStatus = "excluded"
)

// Trip sources.
const (
	TripFromCalendar = "calendar"
	TripManual       = "manual"
)

// CostKind is what a linked cost pays for.
type CostKind string

const (
	CostTransport     CostKind = "transport"     // tickets, flights, rental car, taxi (line 66)
	CostLodging       CostKind = "lodging"       // hotel (line 67)
	CostOther         CostKind = "other"         // parking, tolls, luggage (Reisenebenkosten, line 68)
	CostReimbursement CostKind = "reimbursement" // a credit from the employer (§3 Nr. 16)
	CostRemoval       CostKind = "removal"       // a move's removal company or van
)

// CostStatus: suggested costs count until the owner excludes them.
type CostStatus string

const (
	CostSuggested CostStatus = "suggested"
	CostLinked    CostStatus = "linked"
	CostExcluded  CostStatus = "excluded"
)

// Cost source kinds (evidence kinds of the refs registry).
const (
	CostSourceMail        = "mail_extraction"
	CostSourceDocument    = "document"
	CostSourceTransaction = "transaction"
	CostSourceManual      = "manual"
	// CostSourceEmail: an employer's expense statement in the owner's mail (§9.85); the email id.
	CostSourceEmail = "email"
)

// Trip is one trip of the owner (tax_trips row).
type Trip struct {
	ID                 uuid.UUID
	OwnerID            uuid.UUID
	Year               int
	Kind               TripKind
	Source             string
	SourceKey          string
	StartOn, EndOn     time.Time
	Title              string
	Destination        string
	RateKey            string // "" = Germany
	CarKm              decimal.Decimal
	Breakfasts         int
	Lunches            int
	Dinners            int
	HotelBreakfast     bool
	ReimbursedTravel   decimal.Decimal
	ReimbursedMeals    decimal.Decimal
	ReimbursementKnown bool
	Status             TripStatus
	Note               string
	Costs              []TripCost
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// Days is the number of calendar days of the trip.
func (t Trip) Days() int { return int(t.EndOn.Sub(t.StartOn).Hours()/24) + 1 }

// Foreign reports whether the trip went abroad.
func (t Trip) Foreign() bool { return t.RateKey != "" }

// TripCost is one cost or credit linked to a trip or a claim (tax_trip_costs row).
type TripCost struct {
	ID         uuid.UUID
	TripID     *uuid.UUID
	ClaimID    *uuid.UUID
	Kind       CostKind
	SourceKind string
	SourceID   *uuid.UUID
	Label      string
	On         time.Time
	Amount     decimal.Decimal
	Breakfast  bool // a hotel bill with breakfast in one price
	Status     CostStatus
	URL        string // where the receipt or booking opens (resolved for the API, not stored)
}

// Counts reports whether the cost is in the calculation.
func (c TripCost) Counts() bool { return c.Status != CostExcluded }

// ClaimKind is a per-year decision of the owner.
type ClaimKind string

const (
	ClaimTrips       ClaimKind = "trips"
	ClaimApplication ClaimKind = "application"
	ClaimMove        ClaimKind = "move"
)

// ClaimStatus of a work claim.
type ClaimStatus string

const (
	ClaimSuggested ClaimStatus = "suggested"
	ClaimAccepted  ClaimStatus = "accepted"
	ClaimDismissed ClaimStatus = "dismissed"
)

// WorkClaim is the owner's decision for a year: all trips, the Bewerbungskosten, or one move
// (tax_work_claims row).
type WorkClaim struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Year    int
	Kind    ClaimKind
	Key     string // the moving day for a move
	Status  ClaimStatus
	Share   bool // the amount goes into the household return
	Count   *int
	Rate    *decimal.Decimal
	Persons *int
	MoveOn  *time.Time
	Extra   decimal.Decimal
	Note    string
	Costs   []TripCost
}

// Application is one application mail (tax_applications row; no subject or company).
type Application struct {
	ID         uuid.UUID
	Year       int
	EmailID    uuid.UUID
	ReceivedOn time.Time
	Kind       string // ApplicationSent | ApplicationInterview
	Portal     string
	Excluded   bool
}

// Application kinds.
const (
	ApplicationSent      = "sent"
	ApplicationInterview = "interview"
)

// TripFacts is the caller's own trips register of a year (rows are private: always the caller's).
// Trips are the trips that count in the year: the year's own trips (Trip.Year), and trips of another
// year with a day or a cost paid in it (a trip across the year end, a ticket bought in December for
// January). Context are the year before's other trips, only for the three-month limit.
type TripFacts struct {
	Trips        []Trip
	Context      []Trip
	Claims       []WorkClaim
	Applications []Application
}

// Claim returns the claim of kind (and key).
func (f TripFacts) Claim(kind ClaimKind, key string) (WorkClaim, bool) {
	for _, c := range f.Claims {
		if c.Kind == kind && c.Key == key {
			return c, true
		}
	}
	return WorkClaim{}, false
}

// ApplicationSignal is one mail of the caller's own mailbox about a job application: a portal's or
// an employer's confirmation that an application was sent or received, or an invitation to an
// interview. Only the email id, the day, the kind and the sender's domain cross the boundary
// (§9.11): never the subject, the employer or the text.
type ApplicationSignal struct {
	EmailID    uuid.UUID
	ReceivedOn time.Time
	Kind       string // ApplicationSent | ApplicationInterview
	Portal     string // the sender's domain
}
