package utilities

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	recvport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subsport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Contract kinds.
const (
	KindElectricity = "electricity"
	KindGas         = "gas"
	KindWater       = "water"
	KindHeat        = "heat"
)

// Kinds lists the kinds in page order.
var Kinds = []string{KindElectricity, KindGas, KindWater, KindHeat}

// Meter units.
const (
	UnitKWh = "kwh"
	UnitM3  = "m3"
)

// Reading sources.
const (
	SourceManual = "manual"
	SourcePhoto  = "photo"
	SourceBill   = "bill"
	SourceLetter = "letter"
	SourcePortal = "portal"
)

// Sources lists the reading sources.
var Sources = []string{SourceManual, SourcePhoto, SourceBill, SourceLetter, SourcePortal}

// Reading kinds.
const (
	ReadingActual           = "actual"
	ReadingEstimated        = "estimated"
	ReadingSupplierEstimate = "supplier_estimate"
)

// Supply types (§9.71).
const (
	SupplyNormal     = "normal"
	SupplyBasic      = "basic_supply"      // Grundversorgung (StromGVV/GasGVV)
	SupplySubstitute = "substitute_supply" // Ersatzversorgung (§38 EnWG)
)

// SupplyTypes lists the supply types.
var SupplyTypes = []string{SupplyNormal, SupplyBasic, SupplySubstitute}

// Contract statuses (derived, never stored).
const (
	StatusRequested = "requested"
	StatusConfirmed = "confirmed"
	StatusActive    = "active"
	StatusEnded     = "ended"
	StatusWithdrawn = "withdrawn"
)

// Contract origins.
const (
	OriginManual = "manual"
	OriginLetter = "letter"
	OriginMail   = "mail"
)

// SubjectSwitch is the source kind of a switch's to-dos.
const SubjectSwitch = "utility_switch"

// KindLetterClaimed says the claim on a document as an energy letter may have changed (ids only: the document):
// tasks re-sync its owner's document to-dos, which drop the generic deadline/action ones while ClaimedLetterSQL holds.
const KindLetterClaimed = "utilities.letter_claimed"

// SubjectContract is the subject of the module's event, its to-dos and its refs.
const SubjectContract = "utility_contract"

// KindUpdated is the module's event (ids only): a contract, its readings or its payments changed.
const KindUpdated = "utilities.updated"

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectContract,
		Description: "a utility contract, its meter readings or the Abschläge found for it changed (ids only; the contract's visibility)"},
		{Kind: KindLetterClaimed, SubjectKind: "document",
			Description: "a document's claim as an energy letter may have changed (ids only: the document; its visibility)"}}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound    = errors.New("utilities: not found")
	ErrInvalid     = errors.New("utilities: invalid input")
	ErrForbidden   = errors.New("utilities: only the owner may do this")
	ErrUnavailable = errors.New("utilities: reading photos is not available")
	ErrLimit       = errors.New("utilities: photo limit reached for today")
	// ErrOverlap: two contracts on one meter would supply the same day.
	ErrOverlap = errors.New("utilities: overlapping_supply")
	// ErrMeterMismatch: the contract and the letter name different meters.
	ErrMeterMismatch = errors.New("utilities: meter_mismatch")
)

// Contract is one electricity, gas, water or heat supply contract.
type Contract struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	Kind           string
	Provider       string
	Payee          string
	CustomerNumber string
	// MeterID is the meter the contract supplies; MeterNumber, Unit and Conversion are the meter's.
	MeterID     uuid.UUID
	MeterNumber string
	Unit        string
	// Conversion is kWh per m³ for a gas meter (Brennwert × Zustandszahl).
	Conversion *decimal.Decimal
	// UnitPriceCt is the Arbeitspreis in ct per billed unit; BasePriceYear the Grundpreis in € per year;
	// Abschlag the monthly instalment in €. All gross.
	UnitPriceCt    *decimal.Decimal
	BasePriceYear  *decimal.Decimal
	Abschlag       *decimal.Decimal
	PeriodStart    *time.Time
	GuaranteeUntil *time.Time
	SubscriptionID *uuid.UUID
	Reminders      bool
	Notes          string

	SupplyType     string
	SupplyFrom     *time.Time
	SupplyTo       *time.Time // last day, inclusive
	ConfirmedOn    *time.Time
	WithdrawnOn    *time.Time
	ContractNumber string
	MinTermUntil   *time.Time
	Notice         Notice
	GuaranteeScope string // full | excluding_levies | ""
	Bonus          Bonus
	FinalBill      FinalBill
	Origin         string
	SourceLetterID *uuid.UUID
	SwitchTaskKeys []string
	LateDebits     []LateDebit

	GuaranteeTaskKey string
	GapTaskKey       string
	CheckedAt        *time.Time
	CreatedAt        time.Time
}

// Notice is a contract's notice period (Value nil: not known).
type Notice struct {
	Value    *int
	Unit     string // day | week | month
	MonthEnd bool
	Anytime  bool
}

// Bonus is a contract's bonus.
type Bonus struct {
	Amount          *decimal.Decimal
	Kind            string // instant | new_customer | switch | ""
	ConditionMonths *int
	DueOn           *time.Time
	PaidOn          *time.Time
}

// FinalBill is what a Schlussrechnung stated.
type FinalBill struct {
	DocumentID *uuid.UUID
	On         *time.Time
	// Balance > 0: a refund to the household (Guthaben); < 0: a Nachzahlung.
	Balance *decimal.Decimal
}

// Status is the contract's status on today: withdrawn, ended, active, confirmed or requested.
func (c Contract) Status(today time.Time) string {
	today = dayOf(today)
	switch {
	case c.WithdrawnOn != nil:
		return StatusWithdrawn
	case c.SupplyTo != nil && dayOf(*c.SupplyTo).Before(today):
		return StatusEnded
	case c.SupplyFrom == nil || !dayOf(*c.SupplyFrom).After(today):
		return StatusActive
	case c.ConfirmedOn != nil:
		return StatusConfirmed
	}
	return StatusRequested
}

// supplies reports whether the contract supplies day (withdrawn: never).
func (c Contract) supplies(day time.Time) bool {
	day = dayOf(day)
	if c.WithdrawnOn != nil {
		return false
	}
	return (c.SupplyFrom == nil || !dayOf(*c.SupplyFrom).After(day)) && (c.SupplyTo == nil || !dayOf(*c.SupplyTo).Before(day))
}

// Meter is a physical meter or market location (Marktlokation).
type Meter struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	Kind        string
	MeterNumber string
	MeterNorm   string
	MaLo        string
	Unit        string
	Conversion  *decimal.Decimal
	Label       string
	CreatedAt   time.Time
}

// Price causes.
const (
	CauseInitial    = "initial"
	CauseAdjustment = "adjustment"
	CauseLevy       = "levy"
)

// Price is one price step of a contract.
type Price struct {
	ID             uuid.UUID
	ContractID     uuid.UUID
	ValidFrom      time.Time
	UnitPriceCt    *decimal.Decimal
	BasePriceMonth *decimal.Decimal
	Gross          bool
	Cause          string
	DocumentID     *uuid.UUID
	NotifiedOn     *time.Time
	// SpecialUntil is the last day of the Sonderkündigungsrecht the letter names (nil: the day before).
	SpecialUntil *time.Time
}

// Switch links an old contract, a basic or substitute supply in between, and the new contract on one meter.
type Switch struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	Visibility    scope.Visibility
	MeterID       uuid.UUID
	FromID        *uuid.UUID
	ViaID         *uuid.UUID
	ToID          *uuid.UUID
	RequestedOn   *time.Time
	Channel       string // portal | direct | unknown
	ExpectedStart *time.Time
	Origin        string
	Suggested     bool
	SuggestedBy   *uuid.UUID
	TaskKeys      []string
	ClosedAt      *time.Time
	CreatedAt     time.Time
}

// LateDebit is a debit of the contract's supplier booked after the supply ended (written by the payer's run).
type LateDebit struct {
	Payer   uuid.UUID       `json:"payer"`
	Booking uuid.UUID       `json:"booking"`
	On      time.Time       `json:"on"`
	Amount  decimal.Decimal `json:"amount"`
}

// StepMark is a person's mark on a switch step: done on a day, or not applicable.
type StepMark struct {
	SwitchID   uuid.UUID
	Step       string
	DoneOn     *time.Time
	Dismissed  bool
	Note       string
	DocumentID *uuid.UUID
	EnteredBy  uuid.UUID
}

// Reading is one meter reading.
type Reading struct {
	ID         uuid.UUID
	MeterID    uuid.UUID
	ContractID *uuid.UUID
	Kind       string
	EnteredBy  uuid.UUID
	ReadOn     time.Time
	Value      decimal.Decimal
	Source     string
	DocumentID *uuid.UUID
}

// MonthPaid is what one member paid the supplier in one month (net Abschläge).
type MonthPaid struct {
	Month  time.Time
	Amount decimal.Decimal
	Count  int
	Mine   bool
}

// Bill is an extracted document that names a contract's meter or customer number.
type Bill struct {
	ID    uuid.UUID
	Title string
	Date  *time.Time
	Text  string
	// Matched are the needles (lower-cased, without spaces) the bill contains.
	Matched []string
}

// ---- ports ----

// DB runs fn in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient is Inserter plus batch inserts (the fan-out).
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Tasks creates and closes to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Bookings are finance's bookings (finance/port.Bookings): the run reads the caller's own.
type Bookings = finport.Bookings

// Bills reads the extracted documents the caller sees that contain one of the needles (cmd adapter over
// documents.BillDocuments).
type Bills interface {
	BillDocuments(ctx context.Context, s scope.Scope, needles []string) ([]Bill, error)
}

// Extractor reads a meter photo (platform/llm.Extractor under the daily LLM budget).
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// LetterDoc is a document the energy-letter pass reads (cmd adapter over documents).
type LetterDoc struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	Date       *time.Time
	DocType    string
	// Text is the transcription, cut to MaxLetterText characters.
	Text      string
	UpdatedAt time.Time
}

// Letters reads the documents the energy-letter pass looks at, in the caller's scope (RLS decides).
type Letters interface {
	// EnergyCandidates are extracted documents the caller sees, newest first, from since on, whose
	// transcription names one of the energy markers (a coarse SQL prefilter; Prefilter decides).
	EnergyCandidates(ctx context.Context, s scope.Scope, since time.Time, limit int) ([]LetterDoc, error)
	// LetterDocument is one extracted document (ErrNotFound when not visible or not extracted).
	LetterDocument(ctx context.Context, s scope.Scope, id uuid.UUID) (LetterDoc, error)
}

// Receivables proposes the refund and bonus receivables and reads their status (receivables/port).
type Receivables interface {
	recvport.Proposer
	recvport.StatusReader
}

// Promos reads the subscriptions' promo bonuses (subscriptions/port): a contract whose subscription has one
// gets no second bonus receivable.
type Promos = subsport.PromoReader
