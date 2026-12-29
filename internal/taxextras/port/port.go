// Package port is what other modules may import from taxextras (§9.7, ARCH §4.3): the Nebenkosten
// statements (ARCHITECTURE.md §9.34, tax_nebenkosten) and the Pflege-Pauschbetrag care entries
// (§9.36, tax_medical_care) as stored rows, and the Store the tax core reads and writes them
// through, in the caller's scope. The core keeps the parsing, the §35a split, the deadlines, the
// medical totals, the rules and the items.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// NKParserVersion is stored on every statement row; a new parser re-parses on the next refresh.
const NKParserVersion = 2

// NKUpsert is the statement document a parsed row is stored for.
type NKUpsert struct {
	ID         uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	IssuedOn   *time.Time
	CreatedAt  time.Time
}

// Store is the SQL of the statements and the care entries. A missing row is taxport.ErrNotFound.
type Store interface {
	// ListStatements returns the statements the caller sees, oldest first.
	ListStatements(ctx context.Context, tx pgx.Tx) ([]NKStatement, error)
	// GetStatement reads one visible statement.
	GetStatement(ctx context.Context, tx pgx.Tx, id uuid.UUID) (NKStatement, error)
	// UpsertStatement stores a parsed document for its owner; the person's choices (allocation, Zugang)
	// stay. changed reports an insert or a change of what the rules read.
	UpsertStatement(ctx context.Context, tx pgx.Tx, sc scope.Scope, d NKUpsert, p NKParsed) (bool, error)
	// SetStatementVisibility moves the caller's statement of a document to v.
	SetStatementVisibility(ctx context.Context, tx pgx.Tx, doc uuid.UUID, v scope.Visibility) error
	// DeleteStatement removes the caller's statement of a document.
	DeleteStatement(ctx context.Context, tx pgx.Tx, doc uuid.UUID) error
	// PruneStatements removes the caller's statements whose document is not in keep and returns those
	// documents.
	PruneStatements(ctx context.Context, tx pgx.Tx, keep []uuid.UUID) ([]uuid.UUID, error)
	// SetAllocation stores the person's allocation and Zugang of a statement.
	SetAllocation(ctx context.Context, tx pgx.Tx, id uuid.UUID, a NKAllocation, receivedManual *time.Time) error
	// ListCare returns the caller's care entries of year (RLS: private rows, the caller's own).
	ListCare(ctx context.Context, tx pgx.Tx, year int) ([]CareEntry, error)
	// GetCare reads one of the caller's care entries FOR UPDATE.
	GetCare(ctx context.Context, tx pgx.Tx, id uuid.UUID) (CareEntry, error)
	// InsertCare stores a confirmed care entry (at home, unpaid) and returns its id.
	InsertCare(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, e CareEntry) (uuid.UUID, error)
	// UpdateCare writes a care entry's fields.
	UpdateCare(ctx context.Context, tx pgx.Tx, id uuid.UUID, e CareEntry) error
	// DeleteCare removes one of the caller's care entries.
	DeleteCare(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// DocumentVisible reports whether the caller can open a document (RLS).
	DocumentVisible(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error)
}

// NKClass is a statement line's §35a class.
type NKClass string

const (
	NKHaushaltsnah NKClass = "haushaltsnah" // §35a Abs. 2
	NKHandwerker   NKClass = "handwerker"   // §35a Abs. 3
)

// NKLineSource says where a line's labour figure comes from.
type NKLineSource string

const (
	NKFromCertificate NKLineSource = "certificate" // the §35a section / Bescheinigung of the statement
	NKFromEInvoice    NKLineSource = "einvoice"    // an e-invoice's work-time flag
	NKFromStatement   NKLineSource = "statement"   // the cost table: labour not stated
)

// NKLine is one §35a-eligible line of a statement. Amount is the tenant's share of the cost (for a
// certificate line: of the labour); Labour is nil when the statement does not state it.
type NKLine struct {
	Desc      string           `json:"desc"`
	Kind      string           `json:"kind"`
	Class     NKClass          `json:"class"`
	Amount    decimal.Decimal  `json:"amount"`
	Labour    *decimal.Decimal `json:"labour,omitempty"`
	Recurring bool             `json:"recurring"`
	Source    NKLineSource     `json:"source"`
}

// NKParsed is what the parser reads from a statement.
type NKParsed struct {
	PeriodFrom, PeriodTo *time.Time
	// Balance: positive = Nachzahlung the tenant owes, negative = Guthaben; nil = not found.
	Balance  *decimal.Decimal
	Advances *decimal.Decimal
	// HasCertificate: the statement carries a §35a section (or Bescheinigung) with amounts.
	HasCertificate bool
	Lines          []NKLine
}

// NKAllocation is the tenant's choice of BMF 09.11.2016 Rn. 47/48.
type NKAllocation string

const (
	// NKAllocAbrechnung: everything in the year the statement was issued.
	NKAllocAbrechnung NKAllocation = "abrechnung"
	// NKAllocVorauszahlung: recurring services in the years of the Vorauszahlungen (the period, by
	// month), one-off work in the year of the statement.
	NKAllocVorauszahlung NKAllocation = "vorauszahlung"
)

// NKStatement is a stored, parsed statement (tax_nebenkosten).
type NKStatement struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	DocumentID uuid.UUID
	Title      string
	Landlord   string
	IssuedOn   *time.Time
	// ReceivedOn is when it reached lifeholder (upload or mail); ReceivedManual what the person
	// entered as the actual receipt (Zugang), which wins.
	ReceivedOn     *time.Time
	ReceivedManual *time.Time
	NKParsed
	Allocation NKAllocation
	UpdatedAt  time.Time
}

// CareEntry is a confirmed Pflege-Pauschbetrag claim (tax_medical_care row, always private).
type CareEntry struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Year       int
	CaredName  string
	Pflegegrad int  // 1..5 (1 gives no Pauschbetrag since 2021)
	Helpless   bool // Merkzeichen H: 1,800 € like PG 4/5
	Carers     int  // persons sharing the Pauschbetrag (§33b Abs. 6 S. 6)
	DocumentID *uuid.UUID
	Shared     bool // the owner moved it into the joint return
	CreatedAt  time.Time
	UpdatedAt  time.Time
}
