package documents

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectKind is how documents appear in events, chunks, citations and evidence links.
const SubjectKind = "document"

// Source says where a document came from.
type Source string

const (
	SourceUpload Source = "upload"
	SourceGmail  Source = "gmail"
	SourceDrive  Source = "drive"
	SourceBroker Source = "broker"
)

// Valid reports whether s is one of the module's own sources (a plugin's are in the vocabulary,
// Service.checkSource).
func (s Source) Valid() bool {
	switch s {
	case SourceUpload, SourceGmail, SourceDrive, SourceBroker:
		return true
	}
	return false
}

// Status is the extraction state.
type Status string

const (
	StatusUploaded   Status = "uploaded"
	StatusExtracting Status = "extracting"
	StatusExtracted  Status = "extracted"
	StatusFailed     Status = "failed"
	// StatusNeedsPassword: a locked PDF none of the owner's stored passwords opens (§9.49).
	StatusNeedsPassword Status = "needs_password"
	// StatusSplit and StatusMerged: the source of a split or a merge (§9.50), kept and reachable
	// but read by no module any more.
	StatusSplit  Status = "split"
	StatusMerged Status = "merged"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusUploaded, StatusExtracting, StatusExtracted, StatusFailed, StatusNeedsPassword, StatusSplit, StatusMerged:
		return true
	}
	return false
}

// Document is one row of the documents table. The extraction's facts (Issuer, DocumentDate, Total,
// Currency, TaxCategory) come from generated columns for list views; Extracted itself is loaded
// only by Get.
type Document struct {
	ID                 uuid.UUID
	OwnerID            uuid.UUID
	HouseholdID        uuid.UUID
	Visibility         scope.Visibility
	BlobKey            uuid.UUID
	SHA256             []byte
	MIMEType           string
	SizeBytes          int64
	Filename           string
	Title              string
	Source             Source
	Status             Status
	DocType            *string
	Issuer             *string
	DocumentDate       *time.Time
	Summary            *string
	ExtractedTitle     *string
	Total              *decimal.Decimal
	Currency           *string
	TaxCategory        *string
	Extracted          json.RawMessage
	ExtractionProvider *string
	ExtractionModel    *string
	ExtractedAt        *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time

	// SupersedesID is the older version this document replaces (§9.44); SupersededBy the newer one
	// that replaces it (set by List and Detail). OriginalLocation is where the paper original is kept.
	SupersedesID     *uuid.UUID
	SupersededBy     *uuid.UUID
	OriginalLocation *string

	// The paper work of §9.49-§9.51: originalBlob is the file as first received when the working
	// file was changed (decrypted, rotated, pages removed); PDFUnlocked says it was decrypted with a
	// stored password; PageCount the pages of a PDF; PagesState/PagesProposal a proposed clean-up
	// of a scan; EPC the decoded GiroCode (JSON of girocode.Found).
	originalBlob  *uuid.UUID
	PDFUnlocked   bool
	PageCount     *int
	PagesState    *string
	PagesProposal json.RawMessage
	EPC           json.RawMessage

	// dupKey groups one owner's copies of the same purchase (migration documents_search).
	dupKey *string
	// Copies is how many documents of the same owner share dupKey (1 = no duplicates); set by List.
	Copies int
	// Snippet is the matching passage of the transcription for a search; set by List.
	Snippet []SnippetPart
	// Duplex is the caller's open or merged duplex pair of the document (§9.69); set by Detail.
	Duplex *DuplexRef
}

// SnippetPart is a piece of a search snippet; Hit marks the matched words.
type SnippetPart struct {
	Text string
	Hit  bool
}

// ListScope narrows a list to own, shared or all visible documents (the UI's Мои/Общие/Все).
type ListScope string

const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Sort orders a list.
type Sort string

const (
	// SortRelevance is the default while searching: best match first.
	SortRelevance Sort = "relevance"
	// SortDate is the default otherwise: the document's own date (import date when unknown), newest first.
	SortDate       Sort = "date"
	SortAmountDesc Sort = "amount_desc"
	SortAmountAsc  Sort = "amount_asc"
	// SortAdded is recently added first.
	SortAdded Sort = "added"
)

// Valid reports whether s is a known sort.
func (s Sort) Valid() bool {
	switch s {
	case SortRelevance, SortDate, SortAmountDesc, SortAmountAsc, SortAdded:
		return true
	}
	return false
}

// DocTypeUnknown filters documents without an extraction type.
const DocTypeUnknown = "unknown"

// TaxRelevant filters documents with any tax category.
const TaxRelevant = "relevant"

// ListFilter selects one page of documents.
type ListFilter struct {
	Scope      ListScope
	Source     Source           // "" = any
	Status     Status           // "" = any
	Visibility scope.Visibility // "" = any
	// Query is the search text: title, file name, sender, transcription.
	Query string
	// DocType is an extraction doc_type, DocTypeUnknown, or "" for any.
	DocType string
	// Merchant matches the sender exactly, ignoring case.
	Merchant string
	// From and To bound the effective date (document date, else import date), inclusive.
	From, To *time.Time
	// AmountMin and AmountMax bound the extracted total, inclusive.
	AmountMin, AmountMax *decimal.Decimal
	// TaxCategory is an extraction tax category, TaxRelevant, or "" for any.
	TaxCategory string
	// CurrentOnly leaves out documents a newer version replaces (§9.44).
	CurrentOnly bool
	Sort        Sort
	Cursor      string
	Limit       int
}

// Page is one page of a list.
type Page struct {
	Items      []Document
	NextCursor string // "" on the last page
	// Total counts the matching cards (copies of one purchase count once) over all pages.
	Total int
}

// validDocType are the extraction schema's doc_type values.
var validDocType = map[string]bool{"receipt": true, "invoice": true, "bank_letter": true, "tax_notice": true,
	"insurance": true, "contract": true, "payslip": true, "broker_statement": true, "other": true}

// validTaxCategory are the extraction schema's tax_relevance.category values except "none".
var validTaxCategory = map[string]bool{"Werbungskosten": true, "Handwerkerleistung_35a": true,
	"haushaltsnahe_DL_35a": true, "Sonderausgaben": true, "Vorsorge": true, "Krankheitskosten": true,
	"Kapitalertraege": true}

// MaxQuery bounds the search text in runes.
const MaxQuery = 200

// Limits of list pages.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// Errors returned by the service.
var (
	ErrNotFound        = errors.New("documents: not found")
	ErrForbidden       = errors.New("documents: only the owner may change this document")
	ErrUnsupportedType = errors.New("documents: unsupported file type")
	ErrTooLarge        = errors.New("documents: file too large")
	ErrEmpty           = errors.New("documents: empty file")
	ErrInvalid         = errors.New("documents: invalid input")
	ErrBadCursor       = errors.New("documents: invalid cursor")
	// ErrStale: the file changed since the caller looked at it (another edit came first).
	ErrStale = errors.New("documents: the file changed meanwhile")
	// ErrNotPDF: a page operation on a file that is not a PDF.
	ErrNotPDF = errors.New("documents: not a PDF")
	// ErrRetired: the document was split or merged; work on its successors (or reactivate it).
	ErrRetired = errors.New("documents: document was split or merged")
)

// cursor is the offset of the next page. Lists sort by computed values (relevance, document date,
// amount) and fold copies together, so an offset is the honest position; the list is a household's
// documents, a few thousand at most.
type cursor struct {
	Offset int
}

func (c cursor) encode() string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(c.Offset)))
}

func decodeCursor(s string) (cursor, error) {
	if s == "" {
		return cursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursor{}, ErrBadCursor
	}
	n, ok := strings.CutPrefix(string(raw), "o:")
	if !ok {
		return cursor{}, ErrBadCursor
	}
	off, err := strconv.Atoi(n)
	if err != nil || off < 0 || off > maxOffset {
		return cursor{}, ErrBadCursor
	}
	return cursor{Offset: off}, nil
}

// maxOffset bounds a decoded cursor.
const maxOffset = 1_000_000

// normalize checks the filter; known tells the sources a document may have (the vocabulary).
func (f ListFilter) normalize(known func(Source) bool) (ListFilter, error) {
	f.Query = strings.TrimSpace(f.Query)
	if f.Scope == "" {
		f.Scope = ListAll
	}
	switch f.Scope {
	case ListMine, ListHousehold, ListAll:
	default:
		return f, fmt.Errorf("%w: scope", ErrInvalid)
	}
	if f.Source != "" && !known(f.Source) {
		return f, fmt.Errorf("%w: source", ErrInvalid)
	}
	if f.Status != "" && !f.Status.Valid() {
		return f, fmt.Errorf("%w: status", ErrInvalid)
	}
	if f.Visibility != "" && !f.Visibility.Valid() {
		return f, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if f.Sort == "" {
		f.Sort = SortDate
		if f.Query != "" {
			f.Sort = SortRelevance
		}
	}
	if !f.Sort.Valid() {
		return f, fmt.Errorf("%w: sort", ErrInvalid)
	}
	if f.DocType != "" && f.DocType != DocTypeUnknown && !validDocType[f.DocType] {
		return f, fmt.Errorf("%w: type", ErrInvalid)
	}
	if f.TaxCategory != "" && f.TaxCategory != TaxRelevant && !validTaxCategory[f.TaxCategory] {
		return f, fmt.Errorf("%w: tax category", ErrInvalid)
	}
	if f.From != nil && f.To != nil && f.From.After(*f.To) {
		return f, fmt.Errorf("%w: from after to", ErrInvalid)
	}
	if f.AmountMin != nil && f.AmountMax != nil && f.AmountMin.GreaterThan(*f.AmountMax) {
		return f, fmt.Errorf("%w: amount_min above amount_max", ErrInvalid)
	}
	if utf8.RuneCountInString(f.Query) > MaxQuery {
		return f, fmt.Errorf("%w: query too long", ErrInvalid)
	}
	f.Merchant = strings.TrimSpace(f.Merchant)
	if f.Limit <= 0 {
		f.Limit = DefaultLimit
	}
	f.Limit = min(f.Limit, MaxLimit)
	return f, nil
}
