package documents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// DB is the part of db.DB the module uses: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Blobs is the part of blob.Store the module uses.
type Blobs interface {
	Put(ctx context.Context, r io.Reader, contentType string) (blob.Object, error)
	Get(ctx context.Context, key uuid.UUID) (io.ReadCloser, blob.Object, error)
	Delete(ctx context.Context, key uuid.UUID) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Derived is implemented (and wired in main) by modules holding rows derived from documents, such
// as search chunks. §9.1: a visibility change updates derived rows in the same transaction, so a
// chunk can never be more visible than its document, and deleting a document deletes them.
type Derived interface {
	SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error
	DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error
}

// Event kinds this module publishes.
const (
	KindCreated          = "document.created"
	KindUpdated          = "document.updated"
	KindDeleted          = "document.deleted"
	KindExtracted        = "document.extracted"
	KindExtractionFailed = "document.extraction_failed"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindCreated, SubjectKind: SubjectKind, Description: "a document was uploaded or ingested"},
		{Kind: KindUpdated, SubjectKind: SubjectKind, Description: "title or visibility changed"},
		{Kind: KindDeleted, SubjectKind: SubjectKind, Description: "a document was deleted"},
		{Kind: KindExtracted, SubjectKind: SubjectKind, Description: "LLM extraction stored"},
		{Kind: KindExtractionFailed, SubjectKind: SubjectKind, Description: "LLM extraction gave up"},
		{Kind: KindNeedsPassword, SubjectKind: SubjectKind, Description: "a locked PDF waits for its owner's password"},
	}
}

// Service holds the document use cases.
type Service struct {
	db        DB
	blobs     Blobs
	publisher events.Publisher
	jobs      Inserter
	derived   []Derived
	related   []RelatedSource
	refs      RefResolver
	records   []RecordDocuments
	maxSize   int64
	logger    *slog.Logger
	// caseRefs caches the case references read per document version (§9.44).
	caseRefs refCache
	// paper holds the ports of §9.49-§9.51 (bound late by Module.UsePaper).
	paper *paperKit
	// loc is the household zone (HOUSEHOLD_TZ) import days are counted in; nil = UTC.
	loc *time.Location
	// cases puts documents into cases for documents_plan_meta (bound late by Module.UseCases).
	cases CaseLinks
	// vocab checks the sources a write stores (ADR 0002 §3; Module.UseVocabulary).
	vocab *vocab.Holder
}

// ServiceConfig configures the service.
type ServiceConfig struct {
	MaxUploadBytes int64
	Derived        []Derived
	// Related and Refs feed GET /documents/{id}/related; both optional.
	Related []RelatedSource
	Refs    RefResolver
	// Records map payslips and other records read from a document to it (get_document_file).
	Records []RecordDocuments
	// paper is shared with the workers (Module.UsePaper); nil = none.
	paper *paperKit
	// Location is the household zone (HOUSEHOLD_TZ): a document without a date of its own is on
	// the day it was imported there. nil = UTC.
	Location *time.Location
}

// DefaultMaxUploadBytes bounds an upload; scans of a few dozen pages stay well below it.
const DefaultMaxUploadBytes = 50 << 20

// NewService builds the service.
func NewService(db DB, blobs Blobs, pub events.Publisher, ins Inserter, cfg ServiceConfig, logger *slog.Logger) *Service {
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = DefaultMaxUploadBytes
	}
	if cfg.paper == nil {
		cfg.paper = &paperKit{}
	}
	return &Service{db: db, blobs: blobs, publisher: pub, jobs: ins, derived: cfg.Derived, related: cfg.Related, refs: cfg.Refs,
		records: cfg.Records, maxSize: cfg.MaxUploadBytes, logger: logger, paper: cfg.paper, loc: cfg.Location,
		vocab: newVocab()}
}

// MaxUploadBytes is the configured upload limit.
func (s *Service) MaxUploadBytes() int64 { return s.maxSize }

// Location is the household zone import days are counted in (nil = UTC).
func (s *Service) Location() *time.Location { return s.loc }

// UploadInput is one uploaded file.
type UploadInput struct {
	Filename   string
	Title      string
	Visibility scope.Visibility // default private
	Data       []byte
	Source     Source // default upload
	SourceRef  string
}

// MaxTitle bounds titles in runes (matches the column check).
const MaxTitle = 200

// Upload stores the file and its row, publishes document.created and queues extraction, all in one
// transaction after the blob is written. created is false when the owner already had the same
// bytes; the existing document is returned and nothing is published.
func (s *Service) Upload(ctx context.Context, sc scope.Scope, in UploadInput) (Document, bool, error) {
	if len(in.Data) == 0 {
		return Document{}, false, ErrEmpty
	}
	if int64(len(in.Data)) > s.maxSize {
		return Document{}, false, ErrTooLarge
	}
	if in.Visibility == "" {
		in.Visibility = scope.Private
	}
	if !in.Visibility.Valid() {
		return Document{}, false, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if in.Source == "" {
		in.Source = SourceUpload
	}
	if err := s.checkSource(in.Source); err != nil {
		return Document{}, false, err
	}
	mime, err := SniffMIME(in.Data, in.Filename)
	if err != nil {
		return Document{}, false, err
	}
	filename := cleanFilename(in.Filename)
	title := cleanTitle(in.Title)
	if title == "" {
		title = titleFromFilename(filename)
	}
	sum := sha256.Sum256(in.Data)

	var existing Document
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		existing, err = getBySHA(ctx, tx, sc.UserID, sum[:])
		return err
	})
	switch {
	case err == nil:
		return existing, false, nil
	case !errors.Is(err, ErrNotFound):
		return Document{}, false, err
	}

	obj, err := s.blobs.Put(ctx, bytes.NewReader(in.Data), mime)
	if err != nil {
		return Document{}, false, fmt.Errorf("documents: store file: %w", err)
	}
	var doc Document
	created := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		doc, created, err = insertDocument(ctx, tx, newRow{scope: sc, visibility: in.Visibility, blobKey: obj.Key,
			sha256: sum[:], mimeType: mime, size: int64(len(in.Data)), filename: filename, title: title,
			source: in.Source, sourceRef: in.SourceRef})
		if err != nil {
			return err
		}
		if !created {
			// A concurrent upload of the same bytes won the insert.
			doc, err = getBySHA(ctx, tx, sc.UserID, sum[:])
			return err
		}
		if err := s.publish(ctx, tx, doc, KindCreated, doc.Visibility); err != nil {
			return err
		}
		if _, err = s.jobs.InsertTx(ctx, tx, ExtractArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: doc.ID}, nil); err != nil {
			return err
		}
		if in.Source == SourceDrive && mime == "application/pdf" {
			// A scan from the scanner folder: propose splitting the stack and dropping blank backs (§9.50).
			_, err = s.jobs.InsertTx(ctx, tx, PagesArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: doc.ID}, nil)
		}
		return err
	})
	if err != nil || !created {
		s.dropBlob(ctx, obj.Key)
	}
	if err != nil {
		return Document{}, false, err
	}
	return doc, created, nil
}

func (s *Service) dropBlob(ctx context.Context, key uuid.UUID) {
	if err := s.blobs.Delete(context.WithoutCancel(ctx), key); err != nil && !errors.Is(err, blob.ErrNotFound) {
		s.logger.WarnContext(ctx, "documents: orphan blob not deleted", "blob_key", key, "error", err)
	}
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, d Document, kind string, v scope.Visibility) error {
	return s.publishFrom(ctx, tx, d, kind, v, "user")
}

// publishFrom is publish with the change's origin (action:<proposal> for an applied plan).
func (s *Service) publishFrom(ctx context.Context, tx pgx.Tx, d Document, kind string, v scope.Visibility, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{
		Kind: kind, SubjectKind: SubjectKind, SubjectID: d.ID,
		OwnerID: d.OwnerID, HouseholdID: d.HouseholdID, Visibility: v, Origin: origin,
	})
}

// List returns one page of documents visible in sc.
func (s *Service) List(ctx context.Context, sc scope.Scope, f ListFilter) (Page, error) {
	f, err := f.normalize(s.knownSource)
	if err != nil {
		return Page{}, err
	}
	at, err := decodeCursor(f.Cursor)
	if err != nil {
		return Page{}, err
	}
	var docs []Document
	var total int
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		docs, total, err = listDocuments(ctx, tx, f, at.Offset, zoneName(s.loc))
		return err
	})
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: docs, Total: total}
	if len(docs) > f.Limit {
		page.Items = docs[:f.Limit]
		page.NextCursor = cursor{Offset: at.Offset + f.Limit}.encode()
	}
	if page.Items == nil {
		page.Items = []Document{}
	}
	return page, nil
}

// Facets returns the senders, types and tax categories present among the documents visible in sc
// (narrowed by the list scope), for the filter chips.
func (s *Service) Facets(ctx context.Context, sc scope.Scope, ls ListScope) (Facets, error) {
	if ls == "" {
		ls = ListAll
	}
	switch ls {
	case ListMine, ListHousehold, ListAll:
	default:
		return Facets{}, fmt.Errorf("%w: scope", ErrInvalid)
	}
	var out Facets
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listFacets(ctx, tx, ls)
		return err
	})
	return out, err
}

// Get returns one document with its extraction.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error) {
	var d Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		d, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	return d, err
}

// Detail returns one document with its extraction and the other copies of the same purchase its
// owner holds (as far as visible in sc).
func (s *Service) Detail(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, []Document, error) {
	var d Document
	var copies []Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if d, err = getDocument(ctx, tx, id, true, false); err != nil {
			return err
		}
		if d.SupersededBy, err = supersededBy(ctx, tx, id); err != nil {
			return err
		}
		if d.OwnerID == sc.UserID {
			if d.Duplex, err = duplexRefOf(ctx, tx, id); err != nil {
				return err
			}
		}
		copies, err = listCopies(ctx, tx, d)
		return err
	})
	d.Copies = len(copies) + 1
	return d, copies, err
}

// Content is an opened file.
type Content struct {
	Body     io.ReadCloser
	MIMEType string
	Size     int64
	Filename string
}

// Open returns the file of a document visible in sc. The row is read under RLS first; the blob key
// never leaves the server, so a file is reachable only through a visible row (§9.5).
func (s *Service) Open(ctx context.Context, sc scope.Scope, id uuid.UUID) (Content, error) {
	var d Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		d, err = getDocument(ctx, tx, id, false, false)
		return err
	})
	if err != nil {
		return Content{}, err
	}
	body, obj, err := s.blobs.Get(ctx, d.BlobKey)
	if err != nil {
		return Content{}, fmt.Errorf("documents: open file: %w", err)
	}
	return Content{Body: body, MIMEType: d.MIMEType, Size: obj.Size, Filename: d.Filename}, nil
}

// Patch changes a document; nil fields stay.
type Patch struct {
	Title      *string
	Visibility *scope.Visibility
	// OriginalLocation: where the paper original is kept; "" clears it (§9.44).
	OriginalLocation *string
}

// Update renames and/or re-shares a document. Only the owner may; the spouse gets ErrForbidden
// for a shared document and ErrNotFound for a private one.
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Document, error) {
	var title string
	if p.Title != nil {
		title = cleanTitle(*p.Title)
		if title == "" {
			return Document{}, fmt.Errorf("%w: title", ErrInvalid)
		}
	}
	if p.Visibility != nil && !p.Visibility.Valid() {
		return Document{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var location *string
	if p.OriginalLocation != nil {
		l := strings.TrimSpace(strings.ToValidUTF8(*p.OriginalLocation, ""))
		if utf8.RuneCountInString(l) > MaxOriginalLocation {
			return Document{}, fmt.Errorf("%w: original location too long", ErrInvalid)
		}
		location = &l
	}
	var out Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		changed := false
		eventVis := d.Visibility
		if p.Title != nil && title != d.Title {
			if err := setTitle(ctx, tx, id, title); err != nil {
				return err
			}
			changed = true
		}
		if location != nil && *location != deref(d.OriginalLocation) {
			var v any
			if *location != "" {
				v = *location
			}
			if _, err := tx.Exec(ctx, `UPDATE documents SET original_location = $2 WHERE id = $1`, id, v); err != nil {
				return err
			}
			changed = true
		}
		if p.Visibility != nil && *p.Visibility != d.Visibility {
			if err := s.setVisibilityTx(ctx, tx, d, *p.Visibility); err != nil {
				return err
			}
			// Announce a share/unshare to the household either way: the spouse's UI must drop a
			// document that just became private. The notice carries only the id they already saw.
			eventVis = scope.Household
			changed = true
		}
		if changed {
			if err := s.publish(ctx, tx, d, KindUpdated, eventVis); err != nil {
				return err
			}
		}
		out, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	return out, err
}

// SetVisibility is the §9.1 use case: the document and every derived row change together.
func (s *Service) SetVisibility(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (Document, error) {
	return s.Update(ctx, sc, id, Patch{Visibility: &v})
}

func (s *Service) setVisibilityTx(ctx context.Context, tx pgx.Tx, d Document, v scope.Visibility) error {
	if err := setVisibility(ctx, tx, d.ID, v); err != nil {
		return err
	}
	for _, h := range s.derived {
		if err := h.SetSubjectVisibility(ctx, tx, SubjectKind, d.ID, v); err != nil {
			return fmt.Errorf("documents: derived visibility: %w", err)
		}
	}
	return nil
}

// Delete removes a document, its derived rows and (after commit) its files.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var keys []uuid.UUID
	var locked bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		locked = d.Status == StatusNeedsPassword
		// The merged document of a duplex pair goes like «Разъединить»: what the merge moved
		// (links, case items, version links) and dismissed (to-dos, the backs' blank-pages
		// proposal) returns to the two scans, which become live again (§9.69).
		pair, err := mergedPairOf(ctx, tx, d.ID)
		if err != nil {
			return err
		}
		if pair != nil {
			undone, deleted, err := s.undoTx(ctx, tx, sc, *pair, true)
			switch {
			case errors.Is(err, ErrPairState):
				// A source gone meanwhile (refused before anything changed): a plain delete.
			case err != nil:
				return err
			case deleted:
				keys = undone
				return nil
			default:
				// The merge reused a document the owner held already: the undo kept it, the
				// owner asked for it to go.
				keys = undone
				if d, err = s.lockOwned(ctx, tx, sc, id); err != nil {
					return err
				}
			}
		}
		// A retired source of a merged pair holds the undo record (cascading with it): the merge
		// is undone first («Разъединить»), then the scan can go.
		var source bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM document_duplex_pairs WHERE state = 'merged'
			AND (fronts_id = $1 OR backs_id = $1))`, d.ID).Scan(&source); err != nil {
			return err
		}
		if source {
			return ErrDuplexSource
		}
		more, err := s.deleteTx(ctx, tx, sc, d)
		keys = append(keys, more...)
		return err
	})
	if err != nil {
		return err
	}
	for _, k := range keys {
		s.dropBlob(ctx, k)
	}
	if locked {
		if err := s.paper.closeTask(ctx, sc, passwordTaskKey(id)); err != nil {
			s.logger.WarnContext(ctx, "documents: password to-do not closed", "document_id", id, "error", err)
		}
	}
	return nil
}

func (s *Service) lockOwned(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Document, error) {
	// Read first without a lock: FOR UPDATE also applies the UPDATE policy (owner only), which would
	// turn the spouse's "not yours" into a misleading "not found" for a shared document.
	d, err := getDocument(ctx, tx, id, false, false)
	if err != nil {
		return Document{}, err
	}
	if d.OwnerID != sc.UserID {
		return Document{}, ErrForbidden
	}
	return getDocument(ctx, tx, id, false, true)
}

// allowedMIME are the types the upload accepts, decided by content sniffing, never by the client's
// Content-Type or extension: the download handler serves this value back.
var allowedMIME = map[string]bool{
	"application/pdf": true,
	"image/jpeg":      true,
	"image/png":       true,
	"image/gif":       true,
	"image/webp":      true,
	"text/plain":      true,
	"text/csv":        true,
	"text/xml":        true,
}

// SniffMIME detects the media type from content. Text is refined by extension (CSV, XML bank
// statements) because sniffing cannot tell them from plain text.
func SniffMIME(data []byte, filename string) (string, error) {
	mt := http.DetectContentType(data)
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	if mt == "application/xml" {
		mt = "text/xml"
	}
	if mt == "text/plain" {
		switch strings.ToLower(path.Ext(filename)) {
		case ".csv":
			mt = "text/csv"
		case ".xml":
			mt = "text/xml"
		}
	}
	if !allowedMIME[mt] {
		return "", fmt.Errorf("%w: %s", ErrUnsupportedType, mt)
	}
	return mt, nil
}

func cleanFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	if name == "." || name == "/" {
		name = ""
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	return truncate(strings.TrimSpace(name), 255)
}

func cleanTitle(t string) string {
	return truncate(strings.Join(strings.Fields(t), " "), MaxTitle)
}

func titleFromFilename(name string) string {
	t := cleanTitle(strings.TrimSuffix(name, path.Ext(name)))
	if t == "" {
		return "Document"
	}
	return t
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
