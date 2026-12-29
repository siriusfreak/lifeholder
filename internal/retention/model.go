package retention

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// KindUpdated is the module's event (ids only): a paper original was marked shredded or the mark undone.
const KindUpdated = "retention.updated"

// SubjectDocument is the subject of the event: the document whose paper changed.
const SubjectDocument = "retention_document"

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectDocument,
		Description: "a document's paper original was marked shredded, or the mark undone (ids only; the document's visibility)"}}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound = errors.New("retention: not found")
	ErrConflict = errors.New("retention: the paper may not be shredded now")
)

// Document is what the rules decide on (cmd adapter over documents.RetentionDocuments).
type Document struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	Visibility       scope.Visibility
	Title            string
	Issuer           string
	DocType          string
	Date             *time.Time
	CreatedAt        time.Time
	TaxCategory      string
	TaxYear          *int
	OriginalLocation string
	HasCopy          bool
	Text             string
	Links            []string
}

// KontenStatus is the caller's own state of the pension account clarification (§149 Abs. 4 SGB VI):
// a Versicherungsverlauf covering a year with no open gap findings means the payslips of that year are
// no longer needed as evidence.
type KontenStatus struct {
	HasVerlauf bool
	// Through is the last day the newest Versicherungsverlauf covers (nil: none).
	Through *time.Time
	// OpenFindings counts the gap check's findings still to clarify.
	OpenFindings int
}

// Deposit is a Mietkaution the caller tracks in «Нам должны» (receivables).
type Deposit struct {
	Counterparty string
	Open         bool       // still expected (open or claimed)
	PaidOn       *time.Time // repaid on (nil while open or unknown)
	OwnerID      uuid.UUID  // who tracks it
	Shared       bool       // household-visible (a private one decides only its owner's leases)
}

// ---- ports ----

// DB runs fn in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Documents reads every document the caller sees (documents.RetentionDocuments).
type Documents interface {
	RetentionDocuments(ctx context.Context, s scope.Scope) ([]Document, error)
}

// Locations clears the paper location of one of the caller's own documents (documents.Service.Update).
type Locations interface {
	ClearOriginalLocation(ctx context.Context, s scope.Scope, id uuid.UUID) error
}

// Pension reads the caller's own Kontenklärung state (nil: payslips wait for the owner's decision).
type Pension interface {
	KontenStatus(ctx context.Context, s scope.Scope) (KontenStatus, error)
}

// Deposits lists the Mietkautionen the caller sees (nil: leases are kept).
type Deposits interface {
	Deposits(ctx context.Context, s scope.Scope) ([]Deposit, error)
}
