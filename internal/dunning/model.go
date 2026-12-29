package dunning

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
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Statuses of a letter.
const (
	StatusOpen      = "open"      // waiting for the owner
	StatusPaid      = "paid"      // paid after the letter (by the owner's mark or a matched payment)
	StatusDisputed  = "disputed"  // the owner objected (bereits bezahlt, Verjährung, bestritten)
	StatusResolved  = "resolved"  // settled otherwise (withdrawn, agreed)
	StatusDismissed = "dismissed" // not a dunning letter (a tombstone: never read again)
	// StatusStale: archived — nobody paid, but the claim is time-barred or nothing was heard of it
	// for 12 months (set and undone by the run; the owner may archive or reopen too).
	StatusStale = "stale"
)

// Why a letter is stale.
const (
	StaleTimeBarred = "time_barred" // the regular Verjährung ran (§§ 195, 199 BGB)
	StaleQuiet      = "quiet"       // older than 12 months, no newer letter of the case or creditor
	StaleManual     = "manual"      // the owner archived it
)

// How a payment was found (payment_basis).
const (
	BasisReceipt       = "receipt"        // finance's receipt matching linked it to the invoice
	BasisReference     = "reference"      // the purpose names a reference of the letter
	BasisIBAN          = "iban"           // to the IBAN the letter names
	BasisName          = "name"           // the creditor's or collector's name with the amount
	BasisReminderDebit = "reminder_debit" // the debit to the creditor right after a payment reminder
	BasisInstalments   = "instalments"    // instalments naming the reference (a Ratenzahlung)
	BasisManual        = "manual"         // the owner picked it
)

// Sources of a letter.
const (
	SourceDocument = "document"
	SourceMail     = "mail"
	SourceManual   = "manual"
)

// SubjectLetter is the evidence_links / events / tasks kind of a letter.
const SubjectLetter = "dunning_letter"

// Link roles in evidence_links (dunning_letter → …).
const (
	RoleInvoice  = "invoice"  // → document | mail_extraction: the original invoice
	RoleContract = "contract" // → subscription: the contract the claim comes from
	RolePayment  = "payment"  // → transaction: the payment of the claim
)

// Kinds of the invoice a letter links to.
const (
	InvoiceDocument = "document"
	InvoiceMail     = "mail_extraction"
)

// KindUpdated is the module's event (private, ids only).
const KindUpdated = "dunning.updated"

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectLetter,
		Description: "a dunning letter was found, read again, linked or changed status (private, ids only)"}}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound = errors.New("dunning: not found")
	ErrInvalid  = dunninglaw.ErrInvalid
)

// Letter is one row.
type Letter struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	Source       string
	SourceID     *uuid.UUID
	SourceKey    string
	Stage        string
	Level        int
	Title        string
	Creditor     string
	Collector    string
	Reference    string
	InvoiceRefs  []string
	CustomerRefs []string
	IBAN         string
	LetterDate   *time.Time
	ReceivedOn   *time.Time
	// ReceivedManual: the owner typed ReceivedOn (the service day of a court order).
	ReceivedManual bool
	ClaimDate      *time.Time
	DueDate        *time.Time
	PayBy          *time.Time

	Principal      *decimal.Decimal
	Interest       *decimal.Decimal
	InterestRate   *decimal.Decimal
	DunningFees    *decimal.Decimal
	CollectionFees *decimal.Decimal
	OtherFees      *decimal.Decimal
	Total          *decimal.Decimal
	FlatFee40      bool
	PublicLaw      bool
	Currency       string

	FactsManual bool
	Status      string
	StatusOn    *time.Time
	StatusAuto  bool
	// KeepOpen: the owner reopened a letter the run had closed (paid or stale): the run leaves it open.
	KeepOpen bool
	// StaleReason says why a stale letter is (StaleTimeBarred, StaleQuiet, StaleManual).
	StaleReason string
	Note        string
	CreatedAt   time.Time
	UpdatedAt   time.Time

	// TaskKey is the dedupe key of the letter's current to-do, TaskDue the deadline it was made for
	// (nil: make a new one), TaskSeq the counter of the keys.
	TaskKey string
	TaskDue *time.Time
	TaskSeq int

	Links []Link
	// Snap is what the links point at as the run last saw it.
	Snap Snapshot
}

// Snapshot describes the linked payment, invoice and contract for the list.
type Snapshot struct {
	PaymentOn      *time.Time
	PaymentAmount  *decimal.Decimal
	PaymentName    string
	PaymentAccount string
	// PaymentBasis is how the payment was found; PaymentCount the instalments it adds up (0: one).
	PaymentBasis string
	PaymentCount int
	InvoiceTitle string
	InvoiceDate  *time.Time
	InvoiceTotal *decimal.Decimal
	ContractName string
}

// Link is a letter's link to its invoice, contract or payment.
type Link struct {
	ToKind string
	ToID   uuid.UUID
	Role   string
	Manual bool
}

// link returns the letter's link of role (false: none).
func (l Letter) link(role string) (Link, bool) {
	for _, x := range l.Links {
		if x.Role == role {
			return x, true
		}
	}
	return Link{}, false
}

// day is when the letter counts: its date, else the day it arrived, else when it was recorded.
func (l Letter) day() time.Time {
	switch {
	case l.LetterDate != nil:
		return *l.LetterDate
	case l.ReceivedOn != nil:
		return *l.ReceivedOn
	}
	return civil(l.CreatedAt)
}

// active reports whether the letter still waits for the owner.
func (l Letter) active() bool { return l.Status == StatusOpen }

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

// SourceText is a document or an email of the caller's own that may be a dunning letter.
type SourceText struct {
	ID      uuid.UUID
	Subject string // the email's subject or the document's title
	Text    string // the transcription or the body (head)
	Issuer  string // the document's issuer or the sender's name (else domain)
	// Date is the document date the extraction read; Received when it arrived (mail) or was filed.
	Date     *time.Time
	Received *time.Time
	Total    *decimal.Decimal
	Deadline *time.Time
	// DocumentIDs are the documents made from an email's attachments (mail only): a letter read
	// from such a document is not read from its email again.
	DocumentIDs []uuid.UUID
}

// Documents lists the caller's own extracted documents that may be dunning letters (cmd adapts
// documents).
type Documents interface {
	DunningDocuments(ctx context.Context, s scope.Scope) ([]SourceText, error)
}

// Mail lists the caller's own emails since a day that may be dunning letters (cmd adapts
// mail/port.DunningMail). Mail is private (§9.11): what is read stays in the owner's private row.
type Mail interface {
	DunningMails(ctx context.Context, s scope.Scope, since time.Time) ([]SourceText, error)
}

// Invoice is an invoice, receipt or order of the caller's own (documents and mail extractions,
// the sources finance's receipt matching works on).
type Invoice struct {
	Kind        string // InvoiceDocument or InvoiceMail
	ID          uuid.UUID
	Title       string
	Issuer      string
	Date        *time.Time
	Total       decimal.Decimal
	Refs        []string // invoice and order numbers
	AccountRefs []string // customer and contract numbers
}

// Invoices lists the caller's own invoices (cmd adapts documents and mail).
type Invoices interface {
	Invoices(ctx context.Context, s scope.Scope) ([]Invoice, error)
}

// Contract is a contract of the contracts register (subscriptions) the caller sees.
type Contract struct {
	ID             uuid.UUID
	Name           string
	Merchant       string
	ContractNumber string
	CustomerNumber string
	CreditorID     string
}

// Contracts lists the caller's visible contracts (cmd adapts subscriptions).
type Contracts interface {
	Contracts(ctx context.Context, s scope.Scope) ([]Contract, error)
}

// Bookings are finance's bookings (finance/port).
type Bookings = finport.Bookings
