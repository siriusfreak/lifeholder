package receivables

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Statuses (port.StatusOpen and port.StatusClaimed are the expected ones).
const (
	StatusProposed   = "proposed"
	StatusOpen       = port.StatusOpen
	StatusClaimed    = port.StatusClaimed
	StatusPaid       = "paid"
	StatusWrittenOff = "written_off"
	StatusDismissed  = "dismissed"
)

// Sources of a receivable.
const (
	SourceManual   = "manual"
	SourceBookings = "bookings"
	SourceCalendar = "calendar"
	SourceModule   = "module"
)

// Link roles in evidence_links (receivable → transaction).
const (
	RoleSettles = "settles" // the credit that paid it (or part of it)
	RoleOrigin  = "origin"  // the money that went out first (the loan, the Kaution, the purchase)
)

// SubjectReceivable is the evidence_links / events / tasks kind of a receivable.
const SubjectReceivable = "receivable"

// Event kinds.
const (
	KindUpdated = "receivable.updated"
	KindSettled = "receivable.settled"
)

// KindSpecs declares the module's events (visibility = the receivable's).
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindUpdated, SubjectKind: SubjectReceivable,
			Description: "a receivable was created, proposed, edited or changed status (ids only)"},
		{Kind: KindSettled, SubjectKind: SubjectReceivable,
			Description: "the money of a receivable arrived (a matched credit or the owner's mark; ids only)"},
	}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound  = errors.New("receivables: not found")
	ErrInvalid   = errors.New("receivables: invalid input")
	ErrForbidden = errors.New("receivables: only the owner may change it")
)

// Receivable is one row as the module sees it.
type Receivable struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	Visibility       scope.Visibility
	Kind             string
	Status           string
	Title            string
	Counterparty     string
	CounterpartyIBAN string
	Reference        string
	Amount           *decimal.Decimal
	Currency         string
	Received         decimal.Decimal
	OriginOn         *time.Time
	EventOn          *time.Time
	EventEstimated   bool
	ExpectedBy       *time.Time
	ClaimDeadline    *time.Time
	DatesManual      bool
	ClaimedOn        *time.Time
	PaidOn           *time.Time
	SettleManual     bool
	ContractID       *uuid.UUID
	Source           string
	SourceKey        string
	Note             string
	StoryAttached    bool
	OverdueSeq       int
	OverdueFor       *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time

	// Links are the visible links (origin and settles), filled on read.
	Links []Link
}

// Link is a booking linked to a receivable, with what the caller sees of it.
type Link struct {
	TransactionID uuid.UUID
	Role          string
	Manual        bool
	OwnerID       uuid.UUID
	// Booking details when the caller sees the booking (else zero: Seen false).
	Seen        bool
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string
	AccountName string
}

// Expected reports whether the money is still expected.
func (r Receivable) Expected() bool { return r.Status == StatusOpen || r.Status == StatusClaimed }

// Outstanding is Amount − Received (nil without an amount), never below zero.
func (r Receivable) Outstanding() *decimal.Decimal {
	if r.Amount == nil {
		return nil
	}
	o := decimal.Max(r.Amount.Sub(r.Received), decimal.Zero)
	return &o
}

// Overdue reports whether the expected day passed while the money is still expected.
func (r Receivable) Overdue(today time.Time) bool {
	return r.Expected() && r.ExpectedBy != nil && r.ExpectedBy.Before(today)
}

// OriginTx is the outgoing booking (uuid.Nil: none).
func (r Receivable) OriginTx() uuid.UUID {
	for _, l := range r.Links {
		if l.Role == RoleOrigin {
			return l.TransactionID
		}
	}
	return uuid.Nil
}

// Settling lists the settles links.
func (r Receivable) Settling() []Link {
	var out []Link
	for _, l := range r.Links {
		if l.Role == RoleSettles {
			out = append(out, l)
		}
	}
	return out
}

func validKind(k string) bool { return slices.Contains(port.Kinds, k) }

// ---- consumer-owned ports (wired in server) ----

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

// Tasks creates and closes the module's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// CalendarEvent is one of the caller's own calendar events.
type CalendarEvent struct {
	Ref     string // the calendar's event id
	Summary string
	Day     time.Time
}

// CalendarSource lists the caller's own calendar events of [from, to) (cmd adapts calendar).
type CalendarSource interface {
	CalendarEvents(ctx context.Context, s scope.Scope, from, to time.Time) ([]CalendarEvent, error)
}

// RentContract is a rent contract of the contracts register (subscriptions, category rent) the
// caller sees; only read here (contracts owns the Mietvertrag).
type RentContract struct {
	ID   uuid.UUID
	Name string
	// Merchant is the payee the contract's bookings name (the landlord or the Hausverwaltung).
	Merchant string
	Shared   bool
	// Ends is the end of the tenancy (the Kündigung's effective day or the day it was cancelled):
	// the move-out; nil while it runs.
	Ends *time.Time
}

// Contracts lists the caller's visible rent contracts (cmd adapts subscriptions).
type Contracts interface {
	RentContracts(ctx context.Context, s scope.Scope) ([]RentContract, error)
}

// Stories is finance's chain of bookings (§9.17), which the receivable joins instead of building
// its own: the credits already in the story of the outgoing booking settle it first, and a
// settlement found here is attached to that story (cmd adapts finance.Service).
type Stories interface {
	// StoryCredits lists the credits in the story of booking id the caller sees (none: no story).
	StoryCredits(ctx context.Context, s scope.Scope, id uuid.UUID) ([]uuid.UUID, error)
	// StoryMembers lists the bookings booked since then that the caller sees in some story as a
	// member (a refund, a reimbursement, a repayment: not the story's anchor).
	StoryMembers(ctx context.Context, s scope.Scope, since time.Time) (map[uuid.UUID]bool, error)
	// Attach links credit to origin in their story with role (returned_to, reimbursed_by) and drops
	// the story's «owes me» mark: the money came. Both bookings are the caller's own.
	Attach(ctx context.Context, s scope.Scope, origin, credit uuid.UUID, role string) error
}
