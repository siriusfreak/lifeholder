package documents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Clean-up after scanning (§9.50): a proposed split of a scanned stack (parts and blank pages to
// drop), accepted or adjusted by the owner, and the manual tools — rotate, delete pages, merge two
// documents. The first change of a file keeps the file as received (the original); children of a
// split and the result of a merge link back to their source (evidence_links split_from /
// merged_from), and the source stays reachable with status split / merged.

// PagePart is one letter of a scanned stack: its pages (1-based) and what the detection read.
type PagePart struct {
	Pages  []int  `json:"pages"`
	Title  string `json:"title,omitempty"`
	Sender string `json:"sender,omitempty"`
	Date   string `json:"date,omitempty"`
}

// PageProposal is a proposed clean-up of a scan.
type PageProposal struct {
	Pages int        `json:"pages"`
	Parts []PagePart `json:"parts"`
	// Drop are the pages to leave out (blank backs); Blank the pages found blank.
	Drop  []int `json:"drop"`
	Blank []int `json:"blank"`
	// Source: "blank" (blank pages only, no model) or "llm" (letter boundaries read by a model).
	Source    string    `json:"source"`
	Provider  string    `json:"provider,omitempty"`
	Model     string    `json:"model,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Pages states.
const (
	PagesProposed  = "proposed"
	PagesAccepted  = "accepted"
	PagesDismissed = "dismissed"
)

// Relations of derived documents to their source (evidence_links role, document → document).
const (
	RoleSplitFrom  = "split_from"
	RoleMergedFrom = "merged_from"
)

// MaxParts bounds the documents one split makes.
const MaxParts = 40

// PagePlan is the clean-up the owner accepts: parts (each becomes a document) and pages to drop.
// Every page is in exactly one part or dropped.
type PagePlan struct {
	Parts []PagePart
	Drop  []int
	// SHA256 is the hex hash of the file the caller looked at ("" = do not check).
	SHA256 string
}

func (p PagePlan) check(pages int) error {
	if len(p.Parts) == 0 || len(p.Parts) > MaxParts {
		return fmt.Errorf("%w: 1..%d parts", ErrInvalid, MaxParts)
	}
	seen := make([]bool, pages+1)
	mark := func(n int) error {
		if n < 1 || n > pages {
			return fmt.Errorf("%w: page %d out of range", ErrInvalid, n)
		}
		if seen[n] {
			return fmt.Errorf("%w: page %d used twice", ErrInvalid, n)
		}
		seen[n] = true
		return nil
	}
	for _, part := range p.Parts {
		if len(part.Pages) == 0 {
			return fmt.Errorf("%w: empty part", ErrInvalid)
		}
		for _, n := range part.Pages {
			if err := mark(n); err != nil {
				return err
			}
		}
	}
	for _, n := range p.Drop {
		if err := mark(n); err != nil {
			return err
		}
	}
	for n := 1; n <= pages; n++ {
		if !seen[n] {
			return fmt.Errorf("%w: page %d neither in a part nor dropped", ErrInvalid, n)
		}
	}
	return nil
}

// SplitResult is what accepting a plan made.
type SplitResult struct {
	Source   Document
	Children []Document
}

// lockPDF reads an owned, live PDF for a page operation.
func (s *Service) lockPDF(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, wantSHA string) (Document, error) {
	d, err := s.lockOwned(ctx, tx, sc, id)
	if err != nil {
		return Document{}, err
	}
	switch {
	case d.Status == StatusSplit || d.Status == StatusMerged:
		return Document{}, ErrRetired
	case d.MIMEType != "application/pdf":
		return Document{}, ErrNotPDF
	case d.Status == StatusNeedsPassword:
		return Document{}, fmt.Errorf("%w: the PDF is still locked", ErrInvalid)
	case wantSHA != "" && !strings.EqualFold(wantSHA, hex.EncodeToString(d.SHA256)):
		return Document{}, ErrStale
	}
	return d, nil
}

func (s *Service) readBlob(ctx context.Context, key uuid.UUID) ([]byte, error) {
	body, _, err := s.blobs.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("documents: open file: %w", err)
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, pdfops.MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("documents: read file: %w", err)
	}
	return data, nil
}

// pdfErr maps pdfops errors onto the service's.
func pdfErr(err error) error {
	switch {
	case errors.Is(err, pdfops.ErrPages):
		return fmt.Errorf("%w: page selection", ErrInvalid)
	case errors.Is(err, pdfops.ErrTooLarge):
		return ErrTooLarge
	case errors.Is(err, pdfops.ErrUnreadable), errors.Is(err, pdfops.ErrNeedsPassword):
		return fmt.Errorf("%w: the PDF cannot be edited", ErrInvalid)
	}
	return err
}

// editOptions say what an edit of the working file also does.
type editOptions struct {
	reextract bool
	// pagesState sets pages_state (accepting a single-part plan); "" leaves it.
	pagesState string
}

// editPDF replaces the working file of an owned PDF with fn(file). The first edit keeps the file
// as received as the original; later edits drop the replaced working file.
func (s *Service) editPDF(ctx context.Context, sc scope.Scope, id uuid.UUID, wantSHA string, o editOptions,
	fn func([]byte) ([]byte, error)) (Document, error) {
	var d Document
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		d, err = s.lockPDF(ctx, tx, sc, id, wantSHA)
		return err
	}); err != nil {
		return Document{}, err
	}
	data, err := s.readBlob(ctx, d.BlobKey)
	if err != nil {
		return Document{}, err
	}
	out, err := fn(data)
	if err != nil {
		return Document{}, pdfErr(err)
	}
	info, err := parsebox.Inspect(ctx, out)
	if err != nil {
		return Document{}, pdfErr(err)
	}
	obj, err := s.blobs.Put(ctx, bytes.NewReader(out), "application/pdf")
	if err != nil {
		return Document{}, fmt.Errorf("documents: store file: %w", err)
	}
	sum := sha256.Sum256(out)
	var result Document
	dropOld := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := s.lockPDF(ctx, tx, sc, id, "")
		if err != nil {
			return err
		}
		if cur.BlobKey != d.BlobKey {
			return ErrStale
		}
		var dup bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE owner_id = $1 AND sha256 = $2 AND id <> $3)`,
			cur.OwnerID, sum[:], id).Scan(&dup); err != nil {
			return err
		}
		if dup {
			return fmt.Errorf("%w: the result is another document already", ErrInvalid)
		}
		dropOld = cur.originalBlob != nil
		var state any
		if o.pagesState != "" {
			state = o.pagesState
		} else {
			state = cur.PagesState
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET blob_key = $2, sha256 = $3, size_bytes = $4, page_count = $5,
				original_blob_key = COALESCE(original_blob_key, blob_key),
				original_sha256 = COALESCE(original_sha256, sha256),
				original_size = COALESCE(original_size, size_bytes),
				pages_state = $6,
				status = CASE WHEN $7 THEN 'uploaded' ELSE status END,
				epc_checked_at = CASE WHEN $7 THEN NULL ELSE epc_checked_at END
			WHERE id = $1`, id, obj.Key, sum[:], int64(len(out)), info.Pages, state, o.reextract); err != nil {
			return err
		}
		if o.reextract {
			if _, err := s.jobs.InsertTx(ctx, tx, reextractArgs(sc, id), nil); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, cur, KindUpdated, cur.Visibility); err != nil {
			return err
		}
		result, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	if err != nil {
		s.dropBlob(ctx, obj.Key)
		return Document{}, err
	}
	if dropOld {
		s.dropBlob(ctx, d.BlobKey)
	}
	return result, nil
}

// RotatePages turns pages of an owned PDF clockwise by degrees (90, 180, 270).
func (s *Service) RotatePages(ctx context.Context, sc scope.Scope, id uuid.UUID, pages []int, degrees int, wantSHA string) (Document, error) {
	if degrees != 90 && degrees != 180 && degrees != 270 {
		return Document{}, fmt.Errorf("%w: degrees must be 90, 180 or 270", ErrInvalid)
	}
	return s.editPDF(ctx, sc, id, wantSHA, editOptions{}, func(data []byte) ([]byte, error) {
		return parsebox.Rotate(ctx, data, pages, degrees)
	})
}

// DeletePages removes pages of an owned PDF; the document is read again (its content changed).
func (s *Service) DeletePages(ctx context.Context, sc scope.Scope, id uuid.UUID, pages []int, wantSHA string) (Document, error) {
	return s.editPDF(ctx, sc, id, wantSHA, editOptions{reextract: true}, func(data []byte) ([]byte, error) {
		return parsebox.Remove(ctx, data, pages)
	})
}

// RestoreOriginal makes the file as received the working file again (undoing rotations and
// deleted pages). A decrypted PDF keeps its decrypted file: the original is the locked one.
func (s *Service) RestoreOriginal(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error) {
	var drop uuid.UUID
	var out Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if d.originalBlob == nil || d.PDFUnlocked || d.Status == StatusSplit || d.Status == StatusMerged {
			return fmt.Errorf("%w: no original to restore", ErrInvalid)
		}
		drop = d.BlobKey
		if _, err := tx.Exec(ctx, `UPDATE documents SET blob_key = original_blob_key, sha256 = original_sha256,
				size_bytes = original_size, original_blob_key = NULL, original_sha256 = NULL, original_size = NULL,
				page_count = NULL, status = 'uploaded', epc_checked_at = NULL
			WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, reextractArgs(sc, id), nil); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, d, KindUpdated, d.Visibility); err != nil {
			return err
		}
		out, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	if err != nil {
		return Document{}, err
	}
	s.dropBlob(ctx, drop)
	return out, nil
}

// OpenOriginal returns the file as first received (the locked PDF, the scan before edits).
func (s *Service) OpenOriginal(ctx context.Context, sc scope.Scope, id uuid.UUID) (Content, error) {
	var d Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		d, err = getDocument(ctx, tx, id, false, false)
		return err
	})
	if err != nil {
		return Content{}, err
	}
	if d.originalBlob == nil {
		return Content{}, ErrNotFound
	}
	body, obj, err := s.blobs.Get(ctx, *d.originalBlob)
	if err != nil {
		return Content{}, fmt.Errorf("documents: open file: %w", err)
	}
	name := strings.TrimSuffix(d.Filename, path.Ext(d.Filename)) + "-original" + path.Ext(d.Filename)
	return Content{Body: body, MIMEType: d.MIMEType, Size: obj.Size, Filename: name}, nil
}

// DetectPages queues the clean-up proposal of an owned PDF on request (the model runs even when
// the automatic detection would not, e.g. for an upload).
func (s *Service) DetectPages(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error) {
	var out Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockPDF(ctx, tx, sc, id, "")
		if err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, PagesArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: id, Manual: true}, nil); err != nil {
			return err
		}
		out = d
		return nil
	})
	return out, err
}

// DismissPages rejects the proposal; the detection never proposes for this document again.
func (s *Service) DismissPages(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error) {
	return s.markPages(ctx, sc, id, PagesDismissed)
}

func (s *Service) markPages(ctx context.Context, sc scope.Scope, id uuid.UUID, state string) (Document, error) {
	var out Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET pages_state = $2 WHERE id = $1`, id, state); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, d, KindUpdated, d.Visibility); err != nil {
			return err
		}
		out, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	return out, err
}

// AcceptPages applies a clean-up plan. One part: the dropped pages are removed in place. Several
// parts: each becomes a document of the owner with the source's visibility and source, linked to
// the source (split_from) and read on its own; the source keeps its file and becomes «split».
func (s *Service) AcceptPages(ctx context.Context, sc scope.Scope, id uuid.UUID, plan PagePlan) (SplitResult, error) {
	var d Document
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		d, err = s.lockPDF(ctx, tx, sc, id, plan.SHA256)
		return err
	}); err != nil {
		return SplitResult{}, err
	}
	data, err := s.readBlob(ctx, d.BlobKey)
	if err != nil {
		return SplitResult{}, err
	}
	info, err := parsebox.Inspect(ctx, data)
	if err != nil {
		return SplitResult{}, pdfErr(err)
	}
	if err := plan.check(info.Pages); err != nil {
		return SplitResult{}, err
	}
	if len(plan.Parts) == 1 {
		if len(plan.Drop) == 0 {
			// Nothing to change: the scan is one letter without blank pages.
			out, err := s.markPages(ctx, sc, id, PagesAccepted)
			return SplitResult{Source: out}, err
		}
		out, err := s.editPDF(ctx, sc, id, plan.SHA256, editOptions{pagesState: PagesAccepted}, func(data []byte) ([]byte, error) {
			return parsebox.Remove(ctx, data, plan.Drop)
		})
		return SplitResult{Source: out}, err
	}

	type made struct {
		data  []byte
		key   uuid.UUID
		sum   [32]byte
		title string
	}
	parts := make([]made, 0, len(plan.Parts))
	cleanup := func() {
		for _, p := range parts {
			s.dropBlob(ctx, p.key)
		}
	}
	base := strings.TrimSuffix(d.Filename, path.Ext(d.Filename))
	if base == "" {
		base = "scan"
	}
	for i, part := range plan.Parts {
		out, err := parsebox.Select(ctx, data, part.Pages)
		if err != nil {
			cleanup()
			return SplitResult{}, pdfErr(err)
		}
		obj, err := s.blobs.Put(ctx, bytes.NewReader(out), "application/pdf")
		if err != nil {
			cleanup()
			return SplitResult{}, fmt.Errorf("documents: store file: %w", err)
		}
		title := cleanTitle(part.Title)
		if title == "" {
			title = cleanTitle(fmt.Sprintf("%s (%d/%d)", d.Title, i+1, len(plan.Parts)))
		}
		parts = append(parts, made{data: out, key: obj.Key, sum: sha256.Sum256(out), title: title})
	}
	var res SplitResult
	var unused []uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := s.lockPDF(ctx, tx, sc, id, "")
		if err != nil {
			return err
		}
		if cur.BlobKey != d.BlobKey {
			return ErrStale
		}
		for i, p := range parts {
			child, created, err := insertDocument(ctx, tx, newRow{scope: sc, visibility: cur.Visibility, blobKey: p.key,
				sha256: p.sum[:], mimeType: "application/pdf", size: int64(len(p.data)),
				filename: cleanFilename(fmt.Sprintf("%s-%d.pdf", base, i+1)), title: p.title, source: cur.Source})
			if err != nil {
				return err
			}
			if !created {
				// The same pages were split off before: that document stands.
				unused = append(unused, p.key)
				if child, err = getBySHA(ctx, tx, sc.UserID, p.sum[:]); err != nil {
					return err
				}
			} else {
				// The paper original stays where the scanned stack was kept: the part inherits the place, so
				// the retention schedule (§9.52) lists it with its paper once the source is retired.
				if _, err := tx.Exec(ctx, `UPDATE documents SET page_count = $2, original_location = $3 WHERE id = $1`,
					child.ID, len(plan.Parts[i].Pages), cur.OriginalLocation); err != nil {
					return err
				}
				if err := s.publish(ctx, tx, child, KindCreated, child.Visibility); err != nil {
					return err
				}
				if _, err := s.jobs.InsertTx(ctx, tx, ExtractArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: child.ID}, nil); err != nil {
					return err
				}
			}
			if err := linkDocuments(ctx, tx, sc, child, cur.ID, RoleSplitFrom); err != nil {
				return err
			}
			res.Children = append(res.Children, child)
		}
		if err := s.retire(ctx, tx, cur, StatusSplit); err != nil {
			return err
		}
		res.Source, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	if err != nil {
		cleanup()
		return SplitResult{}, err
	}
	for _, k := range unused {
		s.dropBlob(ctx, k)
	}
	return res, nil
}

// linkDocuments records that from was made from to (evidence_links, the from side's visibility).
func linkDocuments(ctx context.Context, tx pgx.Tx, sc scope.Scope, from Document, to uuid.UUID, role string) error {
	_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role, confidence)
		VALUES ($1, $2, $3, $4, $5, $4, $6, $7, 1)
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO NOTHING`,
		sc.UserID, sc.HouseholdID, string(from.Visibility), SubjectKind, from.ID, to, role)
	return err
}

// retire turns a split or merged source into a kept record no module reads: its derived rows
// (search passages, to-dos, matches) go, its file and extraction stay.
func (s *Service) retire(ctx context.Context, tx pgx.Tx, d Document, status Status) error {
	for _, h := range s.derived {
		if err := h.DeleteSubject(ctx, tx, SubjectKind, d.ID); err != nil {
			return fmt.Errorf("documents: derived delete: %w", err)
		}
	}
	state := any(nil)
	if status == StatusSplit {
		state = PagesAccepted
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET status = $2, pages_state = COALESCE($3, pages_state) WHERE id = $1`,
		d.ID, string(status), state); err != nil {
		return err
	}
	return s.publish(ctx, tx, d, KindUpdated, d.Visibility)
}

// Merge appends other's pages to id's into a new document (photos become PDF pages). Both must be
// the caller's: a merge across owners is refused. The result is household only when both were;
// both sources stay as «merged», linked from the result (merged_from).
func (s *Service) Merge(ctx context.Context, sc scope.Scope, id, other uuid.UUID) (Document, error) {
	if id == other {
		return Document{}, fmt.Errorf("%w: merge a document with another one", ErrInvalid)
	}
	var a, b Document
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if a, err = s.lockMergeable(ctx, tx, sc, id); err != nil {
			return err
		}
		b, err = s.lockMergeable(ctx, tx, sc, other)
		return err
	}); err != nil {
		return Document{}, err
	}
	var parts [][]byte
	for _, d := range []Document{a, b} {
		data, err := s.readBlob(ctx, d.BlobKey)
		if err != nil {
			return Document{}, err
		}
		if d.MIMEType != "application/pdf" {
			if data, err = parsebox.ImageToPDF(ctx, data); err != nil {
				return Document{}, pdfErr(err)
			}
		}
		parts = append(parts, data)
	}
	out, err := parsebox.Merge(ctx, parts...)
	if err != nil {
		return Document{}, pdfErr(err)
	}
	if int64(len(out)) > s.maxSize*2 {
		return Document{}, ErrTooLarge
	}
	info, err := parsebox.Inspect(ctx, out)
	if err != nil {
		return Document{}, pdfErr(err)
	}
	obj, err := s.blobs.Put(ctx, bytes.NewReader(out), "application/pdf")
	if err != nil {
		return Document{}, fmt.Errorf("documents: store file: %w", err)
	}
	sum := sha256.Sum256(out)
	vis := scope.Private
	if a.Visibility == scope.Household && b.Visibility == scope.Household {
		vis = scope.Household
	}
	var res Document
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ca, err := s.lockMergeable(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		cb, err := s.lockMergeable(ctx, tx, sc, other)
		if err != nil {
			return err
		}
		if ca.BlobKey != a.BlobKey || cb.BlobKey != b.BlobKey {
			return ErrStale
		}
		base := strings.TrimSuffix(a.Filename, path.Ext(a.Filename))
		if base == "" {
			base = "document"
		}
		doc, created, err := insertDocument(ctx, tx, newRow{scope: sc, visibility: vis, blobKey: obj.Key, sha256: sum[:],
			mimeType: "application/pdf", size: int64(len(out)), filename: cleanFilename(base + "+.pdf"), title: a.Title,
			source: a.Source})
		if err != nil {
			return err
		}
		if !created {
			return fmt.Errorf("%w: these documents were merged before", ErrInvalid)
		}
		// The merged document's paper is where its first source's (else the second's) was kept (§9.52).
		place := ca.OriginalLocation
		if place == nil || *place == "" {
			place = cb.OriginalLocation
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET page_count = $2, original_location = $3 WHERE id = $1`,
			doc.ID, info.Pages, place); err != nil {
			return err
		}
		for _, src := range []Document{ca, cb} {
			if err := linkDocuments(ctx, tx, sc, doc, src.ID, RoleMergedFrom); err != nil {
				return err
			}
			if err := s.retire(ctx, tx, src, StatusMerged); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, doc, KindCreated, doc.Visibility); err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, ExtractArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: doc.ID}, nil); err != nil {
			return err
		}
		res, err = getDocument(ctx, tx, doc.ID, true, false)
		return err
	})
	if err != nil {
		s.dropBlob(ctx, obj.Key)
		return Document{}, err
	}
	return res, nil
}

func (s *Service) lockMergeable(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Document, error) {
	d, err := s.lockOwned(ctx, tx, sc, id)
	if err != nil {
		return Document{}, err
	}
	switch {
	case d.Status == StatusSplit || d.Status == StatusMerged:
		return Document{}, ErrRetired
	case d.Status == StatusNeedsPassword:
		return Document{}, fmt.Errorf("%w: the PDF is still locked", ErrInvalid)
	case d.MIMEType != "application/pdf" && d.MIMEType != "image/jpeg" && d.MIMEType != "image/png":
		return Document{}, ErrNotPDF
	}
	return d, nil
}

// Reactivate makes a split or merged source a live document again (after its children were
// deleted, say): it is announced as extracted so every module reads it again, without a new
// extraction.
func (s *Service) Reactivate(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error) {
	var out Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if d.Status != StatusSplit && d.Status != StatusMerged {
			return fmt.Errorf("%w: only a split or merged document can be reactivated", ErrInvalid)
		}
		if err := s.reactivateTx(ctx, tx, sc, d); err != nil {
			return err
		}
		out, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	return out, err
}

// RetryExtraction reads an own document whose reading failed once more («Входящие → Не
// распознано», «Повторить»): it goes back to uploaded with a fresh extraction job (a new nonce, so
// the first job's uniqueness does not swallow it). Only a failed document; a locked PDF waits for
// its password instead.
func (s *Service) RetryExtraction(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error) {
	var out Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if d.Status != StatusFailed {
			return fmt.Errorf("%w: only a document whose reading failed can be read again", ErrInvalid)
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET status = 'uploaded' WHERE id = $1`, d.ID); err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, reextractArgs(sc, d.ID), nil); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, d, KindUpdated, d.Visibility); err != nil {
			return err
		}
		out, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	return out, err
}

// reactivateTx makes the locked, retired source d live again (see Reactivate).
func (s *Service) reactivateTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, d Document) error {
	var hasExtraction bool
	if err := tx.QueryRow(ctx, `SELECT extracted IS NOT NULL FROM documents WHERE id = $1`, d.ID).Scan(&hasExtraction); err != nil {
		return err
	}
	if hasExtraction {
		if _, err := tx.Exec(ctx, `UPDATE documents SET status = 'extracted', pages_state = 'dismissed' WHERE id = $1`, d.ID); err != nil {
			return err
		}
		return s.publish(ctx, tx, d, KindExtracted, d.Visibility)
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET status = 'uploaded', pages_state = 'dismissed' WHERE id = $1`, d.ID); err != nil {
		return err
	}
	if _, err := s.jobs.InsertTx(ctx, tx, reextractArgs(sc, d.ID), nil); err != nil {
		return err
	}
	return s.publish(ctx, tx, d, KindUpdated, d.Visibility)
}

// retiredSources lists the split or merged sources a document was made from (§9.50).
func retiredSources(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT d.id FROM evidence_links l JOIN documents d ON d.id = l.to_id
		WHERE l.from_kind = $2 AND l.from_id = $1 AND l.to_kind = $2 AND l.role = ANY($3)
		  AND d.status IN ('split', 'merged')`, id, SubjectKind, []string{RoleSplitFrom, RoleMergedFrom})
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// reactivateOrphans makes the caller's retired sources live again once no document made from
// them is left (after their last child was deleted): otherwise they would be hidden from the list
// and search for good, with the child's lineage link gone.
func (s *Service) reactivateOrphans(ctx context.Context, tx pgx.Tx, sc scope.Scope, sources []uuid.UUID) error {
	for _, src := range sources {
		var children bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM evidence_links l JOIN documents d ON d.id = l.from_id
			WHERE l.to_kind = $2 AND l.to_id = $1 AND l.from_kind = $2 AND l.role = ANY($3))`,
			src, SubjectKind, []string{RoleSplitFrom, RoleMergedFrom}).Scan(&children); err != nil {
			return err
		}
		if children {
			continue
		}
		d, err := s.lockOwned(ctx, tx, sc, src)
		if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if d.Status != StatusSplit && d.Status != StatusMerged {
			continue
		}
		if err := s.reactivateTx(ctx, tx, sc, d); err != nil {
			return err
		}
	}
	return nil
}

// Lineage is how a document relates to others through page work (§9.50): the source it was split
// or merged from, and the documents made from it. Only documents the caller sees are listed.
type Lineage struct {
	From []LineageLink
	Made []LineageLink
}

// LineageLink is one related document.
type LineageLink struct {
	ID     uuid.UUID
	Title  string
	Role   string
	Status Status
	Pages  *int
}

// LineageOf lists the page-work relations of a document.
func (s *Service) LineageOf(ctx context.Context, sc scope.Scope, id uuid.UUID) (Lineage, error) {
	var out Lineage
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := getDocument(ctx, tx, id, false, false); err != nil {
			return err
		}
		read := func(q string) ([]LineageLink, error) {
			rows, err := tx.Query(ctx, q, id, SubjectKind, []string{RoleSplitFrom, RoleMergedFrom})
			if err != nil {
				return nil, err
			}
			return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LineageLink, error) {
				var l LineageLink
				var st string
				err := r.Scan(&l.ID, &l.Title, &l.Role, &st, &l.Pages)
				l.Status = Status(st)
				return l, err
			})
		}
		var err error
		// The links are the owner's; RLS on documents drops what the caller may not see.
		if out.From, err = read(`SELECT DISTINCT ON (d.id) d.id, d.title, l.role, d.status, d.page_count
			FROM evidence_links l JOIN documents d ON d.id = l.to_id
			WHERE l.from_kind = $2 AND l.from_id = $1 AND l.to_kind = $2 AND l.role = ANY($3) ORDER BY d.id`); err != nil {
			return err
		}
		out.Made, err = read(`SELECT DISTINCT ON (d.id) d.id, d.title, l.role, d.status, d.page_count
			FROM evidence_links l JOIN documents d ON d.id = l.from_id
			WHERE l.to_kind = $2 AND l.to_id = $1 AND l.from_kind = $2 AND l.role = ANY($3) ORDER BY d.id`)
		return err
	})
	slices.SortFunc(out.Made, func(a, b LineageLink) int { return strings.Compare(a.Title, b.Title) })
	return out, err
}

// proposalOf decodes a stored proposal (nil when none or unreadable).
func proposalOf(raw json.RawMessage) *PageProposal {
	if len(raw) == 0 {
		return nil
	}
	var p PageProposal
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return &p
}

// publishSystem announces a change a job made.
func publishSystem(ctx context.Context, pub events.Publisher, tx pgx.Tx, d Document, kind string) error {
	return pub.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectKind, SubjectID: d.ID,
		OwnerID: d.OwnerID, HouseholdID: d.HouseholdID, Visibility: d.Visibility, Origin: "system"})
}
