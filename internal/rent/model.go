package rent

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectRent is the events / tasks subject kind of every rent row.
const SubjectRent = "rent"

// KindUpdated is the module's one event (ids only; the row's visibility).
const KindUpdated = "rent.updated"

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectRent,
		Description: "a tenancy, its rent history, a rent increase request or a Nebenkosten statement changed (ids only)"}}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound  = errors.New("rent: not found")
	ErrInvalid   = rentlaw.ErrInvalid
	ErrForbidden = errors.New("rent: only the owner may do that")
	ErrConflict  = errors.New("rent: conflict")
)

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

// Tasks creates and closes the module's to-dos (tasks/port), so notify and the ICS feeds carry them.
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// RentContract is a rent contract of the contracts register (subscriptions, category rent) the
// caller sees; read only here (contracts owns the Mietvertrag).
type RentContract struct {
	ID       uuid.UUID
	Name     string
	Merchant string
	Shared   bool
	Amount   decimal.Decimal
	// Start is the contract's start (its terms), else the first charge.
	Start *time.Time
	Ends  *time.Time
	// DocumentID is the Mietvertrag the contract's terms were read from.
	DocumentID *uuid.UUID
}

// Contracts lists the caller's visible rent contracts (cmd adapts subscriptions).
type Contracts interface {
	RentContracts(ctx context.Context, s scope.Scope) ([]RentContract, error)
}

// SourceStatement is one of the caller's OWN Neben-/Betriebs-/Heizkostenabrechnungen: what tax's
// §35a parser read from it (period, balance, advances, the Zugang) and the document's text, for
// the cost lines (read only; cmd adapts tax and documents).
type SourceStatement struct {
	DocumentID uuid.UUID
	Shared     bool
	Title      string
	Landlord   string
	IssuedOn   *time.Time
	ReceivedOn *time.Time
	PeriodFrom *time.Time
	PeriodTo   *time.Time
	Balance    *decimal.Decimal
	Advances   *decimal.Decimal
	Text       string
}

// StatementSource reads the caller's own statements.
type StatementSource interface {
	OwnStatements(ctx context.Context, s scope.Scope) ([]SourceStatement, error)
}
