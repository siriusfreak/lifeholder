package mail

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds in events, chunks and citations.
const (
	SubjectEmail         = "email"
	SubjectExtraction    = "mail_extraction"
	SubjectGoogleAccount = "google_account"
)

// AccountStatus is the state of the Google grant.
type AccountStatus string

const (
	AccountActive      AccountStatus = "active"
	AccountNeedsReauth AccountStatus = "needs_reauth"
)

// Backfill states.
const (
	BackfillPending = "pending"
	BackfillRunning = "running"
	BackfillDone    = "done"
)

// Account is the caller's linked Google account. SealedRefresh never leaves the module.
type Account struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	HouseholdID    uuid.UUID
	GoogleSub      string
	Email          string
	Scopes         []string
	SealedRefresh  string
	Status         AccountStatus
	HistoryID      uint64 // 0 = not recorded yet (backfill not started)
	LastSeenAt     *time.Time
	BackfillStatus string
	BackfillCursor string
	BackfillAfter  *time.Time
	BackfillCount  int
	LastSyncAt     *time.Time
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Kind is the classification of one email.
type Kind string

const (
	KindReceipt       Kind = "receipt"
	KindOrder         Kind = "order"
	KindShipping      Kind = "shipping"
	KindOffer         Kind = "offer"
	KindDiscount      Kind = "discount"
	KindInvoice       Kind = "invoice"
	KindNewsletter    Kind = "newsletter"
	KindPersonal      Kind = "personal"
	KindBank          Kind = "bank"
	KindPayslipNotice Kind = "payslip_notice"
	KindOther         Kind = "other"
)

// AllKinds lists the classification kinds.
var AllKinds = []Kind{KindReceipt, KindOrder, KindShipping, KindOffer, KindDiscount, KindInvoice,
	KindNewsletter, KindPersonal, KindBank, KindPayslipNotice, KindOther}

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	for _, x := range AllKinds {
		if x == k {
			return true
		}
	}
	return false
}

// ClassifiedBy says which stage decided the kind.
type ClassifiedBy string

const (
	ByRule ClassifiedBy = "rule"
	ByLLM  ClassifiedBy = "llm"
)

// Email is one synced Gmail message. Always private to its owner (§9.11).
type Email struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	HouseholdID     uuid.UUID
	AccountID       uuid.UUID
	AccountEmail    string
	GmailID         string
	ThreadID        string
	InternalAt      time.Time
	FromAddr        string
	FromName        string
	ToAddrs         string
	Subject         string
	Snippet         string
	BodyText        string // loaded by Get only
	Labels          []string
	ListUnsubscribe bool
	SenderVerified  bool
	RawBlobKey      *uuid.UUID
	SizeBytes       int
	Kind            *Kind
	ClassifiedBy    *ClassifiedBy
	ClassifiedAt    *time.Time
	LLMProvider     *string
	LLMModel        *string
	DoneAt          *time.Time
	CreatedAt       time.Time
	Attachments     []Attachment
	// Parts are the messages inside the email (.eml/.msg attachments, §9.85); loaded by Get only.
	Parts       []Part
	Extractions []Extraction
	Actions     []ActionRef
}

// Attachment is one attachment of an email; PDFs become private documents.
type Attachment struct {
	ID      uuid.UUID
	EmailID uuid.UUID
	// MessagePath is the inner message the attachment belongs to ("" = the email itself, "3" = the
	// message attached as attachment 3, §9.85); PartIndex counts within that message.
	MessagePath string
	PartIndex   int
	Filename    string
	MIMEType    string
	SizeBytes   int
	DocumentID  *uuid.UUID
}

// Part is a message inside an email: a forwarded .eml or Outlook .msg attachment, parsed (§9.85).
// Strictly private to the mailbox owner, like the email.
type Part struct {
	// Path is the attachment path from the email ("3", "3/1").
	Path     string
	Format   string // "eml" or "msg"
	FromAddr string
	FromName string
	Subject  string
	SentAt   *time.Time
	BodyText string
}

// ExtractionKind is the kind of a shareable entity extracted from mail.
type ExtractionKind string

const (
	ExtractReceipt ExtractionKind = "receipt"
	ExtractOrder   ExtractionKind = "order"
	ExtractOffer   ExtractionKind = "offer"
	ExtractInvoice ExtractionKind = "invoice"
)

// Valid reports whether k is a known extraction kind.
func (k ExtractionKind) Valid() bool {
	switch k {
	case ExtractReceipt, ExtractOrder, ExtractOffer, ExtractInvoice:
		return true
	}
	return false
}

// Item is one line of a receipt or order.
type Item struct {
	Desc   string   `json:"desc"`
	Qty    *float64 `json:"qty"`
	Amount *string  `json:"amount"`
}

// Extraction is a receipt, order, offer or invoice found in mail. It may be shared with the
// household by its owner; Source is filled only when the viewer can see the email.
type Extraction struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	HouseholdID  uuid.UUID
	Visibility   scope.Visibility
	EmailID      *uuid.UUID
	Kind         ExtractionKind
	Merchant     string
	Total        *string // decimal string
	Currency     *string
	OccurredOn   *time.Time
	OrderRef     string
	Items        []Item
	DiscountCode string
	DiscountText string
	ValidUntil   *time.Time
	LLMProvider  *string
	LLMModel     *string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	Source       *EmailSource
	OwnerName    string
}

// EmailSource is what an extraction shows about its email, only to the mailbox owner.
type EmailSource struct {
	EmailID    uuid.UUID
	Subject    string
	FromName   string
	FromAddr   string
	InternalAt time.Time
	// Documents made from the email's attachments (PDF receipts and invoices), to open in the viewer.
	Documents []SourceDocument
}

// SourceDocument is a document created from an attachment of the source email.
type SourceDocument struct {
	ID       uuid.UUID `json:"id"`
	Filename string    `json:"filename"`
}

// ActionRef is a Gmail mutation proposed for an email (proposed_actions row).
type ActionRef struct {
	ID        uuid.UUID
	Kind      string
	Status    string
	Params    json.RawMessage
	CreatedAt time.Time
}

// View selects the email list: triage = classified, not done and not personal mail.
type View string

const (
	ViewTriage View = "triage"
	ViewAll    View = "all"
)

// ListScope narrows extraction lists: mine, household (shared) or all visible.
type ListScope string

const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Valid reports whether s is a known list scope.
func (s ListScope) Valid() bool { return s == ListMine || s == ListHousehold || s == ListAll }

// Page limits.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// Errors returned by the service.
var (
	ErrNotFound         = errors.New("mail: not found")
	ErrForbidden        = errors.New("mail: only the owner may change this")
	ErrInvalid          = errors.New("mail: invalid input")
	ErrBadCursor        = errors.New("mail: invalid cursor")
	ErrNotConfigured    = errors.New("mail: Google linking is not configured")
	ErrLinkedToOther    = errors.New("mail: this Google account is linked to another household member")
	ErrDifferentAccount = errors.New("mail: another Google account is linked; disconnect it first")
	ErrConsentDenied    = errors.New("mail: Google consent was denied")
	ErrLabelNotAllowed  = errors.New("mail: only lh/* labels may be changed")
)
