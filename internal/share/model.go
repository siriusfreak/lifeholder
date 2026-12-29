package share

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors the HTTP layers map.
var (
	ErrNotFound = errors.New("share: not found")
	ErrInvalid  = errors.New("share: invalid input")
	// ErrMailConfirm: a mail-derived document is in the bundle without its explicit confirmation.
	ErrMailConfirm = errors.New("share: mail-derived documents need an explicit confirmation")
	// ErrMailForeign: a mail-derived document of the other member (§9.11: only the mailbox owner shares it).
	ErrMailForeign = errors.New("share: a mail-derived document can only be shared by its mailbox owner")
	// ErrActive: an active bundle cannot be deleted (revoke it first).
	ErrActive = errors.New("share: the link is still active")
	// ErrEnded: the bundle is expired, revoked or locked.
	ErrEnded = errors.New("share: the link has ended")
	// ErrPINRequired / ErrBadPIN: the recipient has to (re)enter the PIN.
	ErrPINRequired = errors.New("share: pin required")
	ErrBadPIN      = errors.New("share: wrong pin")
)

// Purposes, languages, statuses, item kinds, summary kinds and log actions (CHECKs in the migration).
const (
	PurposeFlat     = "flat_application"
	PurposeTax      = "tax_advisor"
	PurposeInsurer  = "insurance"
	PurposeAuthorit = "authority"
	PurposeOther    = "other"

	StatusActive  = "active"
	StatusExpired = "expired"
	StatusRevoked = "revoked"
	StatusLocked  = "locked"

	ReasonManual  = "manual"
	ReasonExpired = "expired"
	ReasonLocked  = "pin_locked"

	KindDocument = "document"
	KindSummary  = "summary"

	SummaryBinder   = "emergency_binder"
	SummaryTaxSheet = "tax_sheet"

	ActionView        = "view"
	ActionDownload    = "download"
	ActionDownloadAll = "download_all"
	ActionPINFailed   = "pin_failed"
	ActionLocked      = "locked"
	ActionRefused     = "refused"
)

// Purposes are the allowed purposes.
var Purposes = []string{PurposeFlat, PurposeTax, PurposeInsurer, PurposeAuthorit, PurposeOther}

// Limits.
const (
	DefaultDays = 14
	MaxDays     = 90
	MaxItems    = 40
	MaxSummary  = 5
	// MaxPINFailures wrong PINs lock the link for good (an online guess of a 4-digit PIN needs ~5000).
	MaxPINFailures = 10
	minPIN, maxPIN = 4, 32
	// maxSnapshot is the largest summary snapshot kept (CHECK in the migration).
	maxSnapshot = 4 << 20
	// maxLogRows: the log stops growing past this many rows per bundle (counters still count).
	maxLogRows = 2000
	// retention: an ended bundle and its log are removed this long after it ended.
	retention = 365 * 24 * time.Hour
)

// DocInfo is a document as the share module sees it (documents adapter, caller's scope).
type DocInfo struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Shared   bool // visibility household
	Title    string
	Filename string
	MIMEType string
	Size     int64
	DocType  string
	Issuer   string
	Date     *time.Time
	// FromMail: created from a mail attachment (documents source gmail, §9.11).
	FromMail bool
}

// DocFilter narrows the picker.
type DocFilter struct {
	Query   string
	DocType string
	TaxYear int // 0 = any
	Limit   int
}

// Documents reads documents in the caller's scope (server adapts documents.Service). Get and
// Open return ErrNotFound for a document the caller does not see.
type Documents interface {
	Find(ctx context.Context, sc scope.Scope, f DocFilter) ([]DocInfo, error)
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (DocInfo, error)
	Open(ctx context.Context, sc scope.Scope, id uuid.UUID) (io.ReadCloser, error)
}

// SummaryOption is one summary the caller may add.
type SummaryOption struct {
	Kind  string
	Key   string
	Label string
}

// Rendered is a summary rendered to self-contained HTML in the caller's scope.
type Rendered struct {
	Title    string
	Filename string
	HTML     []byte
}

// Summaries renders one kind of generated summary (server adapts emergency and tax).
type Summaries interface {
	Kind() string
	Options(ctx context.Context, sc scope.Scope, locale string) ([]SummaryOption, error)
	Render(ctx context.Context, sc scope.Scope, key, lang string) (Rendered, error)
}

// Tasks creates the expiry and lock to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
}

// Input makes a bundle.
type Input struct {
	Title     string
	Recipient string
	Purpose   string
	Note      string
	// Lang is the page's language, a BCP 47 tag the page has texts in (Langs); "" is DefaultLang.
	Lang string
	// langEnum is the deprecated enum's value when a request sent both it and the tag: they must
	// agree.
	langEnum    string
	Days        int
	PIN         string
	Watermark   bool
	Documents   []uuid.UUID
	ConfirmMail []uuid.UUID
	Summaries   []SummaryRef
}

// SummaryRef names a summary to add.
type SummaryRef struct {
	Kind string
	Key  string
}

// Bundle is one share link as its creator sees it.
type Bundle struct {
	ID           uuid.UUID
	Title        string
	Recipient    string
	Purpose      string
	Note         string
	Lang         string
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	RevokeReason string
	HasPIN       bool
	Watermark    bool
	TokenHint    string
	Views        int
	Downloads    int
	LastAccessAt *time.Time
	Items        int
	CreatedAt    time.Time
	// State is Status at the time the service read it.
	State string

	pinSalt, pinHash []byte
	pinFailures      int
}

// Status is active, expired, revoked or locked at now.
func (b Bundle) Status(now time.Time) string {
	switch {
	case b.RevokeReason == ReasonLocked:
		return StatusLocked
	case b.RevokeReason == ReasonExpired:
		return StatusExpired
	case b.RevokedAt != nil:
		return StatusRevoked
	case !now.Before(b.ExpiresAt):
		return StatusExpired
	}
	return StatusActive
}

// Item is one entry of a bundle.
type Item struct {
	ID          uuid.UUID
	Position    int
	Kind        string
	DocumentID  *uuid.UUID
	SummaryKind string
	SummaryKey  string
	Title       string
	Filename    string
	MIMEType    string
	Size        int64
	FromMail    bool
	Downloads   int
	// Available: the recipient can still get it (set by the service).
	Available bool

	snapshot []byte
}

// Access is one log row.
type Access struct {
	At          time.Time
	Action      string
	ItemTitle   string
	IPPrefix    string
	Watermarked *bool
}

// Detail is a bundle with its items and log.
type Detail struct {
	Bundle
	Entries []Item
	Log     []Access
}

// Created is a new bundle and its link (the token is in URL only, once).
type Created struct {
	Detail Detail
	URL    string
}

func (in *Input) normalize() error {
	in.Recipient = cleanLine(in.Recipient)
	in.Title = cleanLine(in.Title)
	in.Note = strings.TrimSpace(in.Note)
	if in.Recipient == "" || utf8.RuneCountInString(in.Recipient) > 120 {
		return fmt.Errorf("%w: recipient", ErrInvalid)
	}
	if !slices.Contains(Purposes, in.Purpose) {
		return fmt.Errorf("%w: purpose", ErrInvalid)
	}
	lang, err := ParseLang(in.Lang)
	if err != nil {
		return err
	}
	if in.langEnum != "" && in.langEnum != lang {
		return fmt.Errorf("%w: lang_tag must name the same language as lang", ErrInvalid)
	}
	in.Lang, in.langEnum = lang, ""
	if in.Title == "" {
		in.Title = defaultTitle(in.Purpose, in.Lang)
	}
	if utf8.RuneCountInString(in.Title) > 120 {
		return fmt.Errorf("%w: title", ErrInvalid)
	}
	if utf8.RuneCountInString(in.Note) > 1000 {
		return fmt.Errorf("%w: note", ErrInvalid)
	}
	if in.Days == 0 {
		in.Days = DefaultDays
	}
	if in.Days < 1 || in.Days > MaxDays {
		return fmt.Errorf("%w: days", ErrInvalid)
	}
	if in.PIN != "" {
		n := utf8.RuneCountInString(in.PIN)
		if n < minPIN || n > maxPIN || strings.TrimSpace(in.PIN) != in.PIN {
			return fmt.Errorf("%w: pin", ErrInvalid)
		}
	}
	seen := map[uuid.UUID]bool{}
	docs := in.Documents[:0:0]
	for _, id := range in.Documents {
		if !seen[id] {
			seen[id] = true
			docs = append(docs, id)
		}
	}
	in.Documents = docs
	if len(in.Summaries) > MaxSummary {
		return fmt.Errorf("%w: summaries", ErrInvalid)
	}
	for _, s := range in.Summaries {
		if s.Kind != SummaryBinder && s.Kind != SummaryTaxSheet || s.Key == "" || len(s.Key) > 40 {
			return fmt.Errorf("%w: summary", ErrInvalid)
		}
	}
	if n := len(in.Documents) + len(in.Summaries); n == 0 || n > MaxItems {
		return fmt.Errorf("%w: a bundle holds 1 to %d items", ErrInvalid, MaxItems)
	}
	return nil
}

// cleanLine folds whitespace and drops control characters.
func cleanLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
