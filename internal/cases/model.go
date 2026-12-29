package cases

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	taskport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectCase is how cases appear in events, refs and as a task's source.
const SubjectCase = "case"

// Event kinds.
const (
	KindChanged = "case.changed"
	KindDeleted = "case.deleted"
)

// Kind is what a case is about; it decides the suggested steps.
type Kind string

const (
	KindGeneral        Kind = "general"
	KindAccident       Kind = "accident"
	KindInsuranceClaim Kind = "insurance_claim"
	KindTax            Kind = "tax"
	KindResidence      Kind = "residence"
	KindNaturalisation Kind = "naturalisation"
	KindPension        Kind = "pension"
	KindDispute        Kind = "dispute"
	KindMove           Kind = "move"
	KindHealth         Kind = "health"
)

// Kinds lists every kind.
var Kinds = []Kind{KindGeneral, KindAccident, KindInsuranceClaim, KindTax, KindResidence, KindNaturalisation,
	KindPension, KindDispute, KindMove, KindHealth}

// Valid reports whether k is known.
func (k Kind) Valid() bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Status of a case.
type Status string

const (
	StatusOpen    Status = "open"
	StatusWaiting Status = "waiting"
	StatusClosed  Status = "closed"
)

// Valid reports whether s is known.
func (s Status) Valid() bool { return s == StatusOpen || s == StatusWaiting || s == StatusClosed }

// Subject kinds an item may point at.
const (
	ItemDocument    = "document"
	ItemTransaction = "transaction"
	ItemTask        = "task"
	ItemExtraction  = "mail_extraction"
	ItemEmail       = "email"
	ItemNote        = "note"
	// ItemDunning is a Mahnung/Inkasso letter (§9.42): private to its owner, like an email.
	ItemDunning = "dunning_letter"
)

// An item may also point at a record of any kind a pack or plugin declares (vocab.go, SetItemKind).

// Case is one case as the caller sees it.
type Case struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Kind       Kind
	Status     Status
	Reference  string
	Notes      string
	OpenedOn   time.Time
	ClosedOn   *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
	// Items counts the items the caller sees; LastActivity is the latest item day (or the update).
	Items        int
	LastActivity time.Time
}

// Item is one entry of a case's timeline, resolved for the viewer.
type Item struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	Kind        string
	SubjectID   *uuid.UUID
	Title       string
	URL         string
	Note        string
	OccurredOn  *time.Time
	Origin      string
	CreatedAt   time.Time
	Unavailable bool // the record is gone or no longer visible (shown to the item's owner only)
}

// Detail is a case with its timeline.
type Detail struct {
	Case
	Items []Item
}

// Input creates or edits a case; nil fields stay on edit.
type Input struct {
	Title      *string
	Kind       *Kind
	Status     *Status
	Reference  *string
	Notes      *string
	OpenedOn   *time.Time
	Visibility *scope.Visibility // create only
}

// ItemInput adds an item.
type ItemInput struct {
	Kind       string
	SubjectID  *uuid.UUID
	Note       string
	OccurredOn *time.Time
}

// Errors.
var (
	ErrNotFound  = errors.New("cases: not found")
	ErrForbidden = errors.New("cases: only the owner may do this")
	ErrInvalid   = errors.New("cases: invalid input")
	ErrConflict  = errors.New("cases: conflict")
)

// Limits.
const (
	MaxTitle     = 200
	MaxReference = 100
	MaxNotes     = 4000
	MaxNote      = 2000
	maxItems     = 500
)

// ---- consumer-owned ports (§9.7), adapted in server ----

// DocRef is a case reference a document names.
type DocRef struct {
	Kind    string // aktenzeichen | claim | file | kassenzeichen | tax_number | pension_number
	Value   string // letters and digits, upper case
	Display string
}

// SourceDocument is an extracted document visible to the caller with its case references.
type SourceDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	DocType    string
	Date       *time.Time
	CreatedAt  time.Time
	Superseded bool
	Refs       []DocRef
}

// Documents reads the documents module.
type Documents interface {
	CaseDocuments(ctx context.Context, s scope.Scope) ([]SourceDocument, error)
	// DocumentDate is a visible document's own date (else its import day).
	DocumentDate(ctx context.Context, s scope.Scope, id uuid.UUID) (*time.Time, error)
}

// RefResolver turns keys into titled links in the viewer's scope (refs.Registry, late-bound).
type RefResolver interface {
	Kinds() []string
	Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error)
}

// Sources are the read ports of the suggestions; each may be nil.
type Sources struct {
	Documents Documents
	Bookings  finport.Bookings
	Payables  mailport.Payables
}

// Tasks creates the case's to-dos.
type Tasks interface {
	taskport.Creator
}
