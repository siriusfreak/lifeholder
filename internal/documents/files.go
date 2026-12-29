package documents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Handing a document's file to its owner (get_document_file): the owner fills an online form and
// needs the PDF or scan itself. The tool never carries the file; it returns links to the app's own
// download routes, which sit behind the owner's sign-in and read the row under RLS again
// (DownloadDocument, CombineDocuments). A link is therefore no credential: in a transcript, a log
// or another person's hands it opens nothing without the owner's session.

// RecordDocuments maps records read from a document (a payslip, a wage certificate) to that
// document. It runs in the caller's transaction, so records the caller may not see are absent.
type RecordDocuments interface {
	Kinds() []string
	DocumentsOf(ctx context.Context, tx pgx.Tx, keys []refs.Key) (map[refs.Key]RecordDocument, error)
}

// RecordDocument is the document a record was read from.
type RecordDocument struct {
	ID uuid.UUID
	// Month is the month the record covers (a payslip's period), nil for others: get_document_file
	// selects that month's own pages from a print that carries Rückrechnungen of earlier months.
	Month *time.Time
}

// MaxFileRefs bounds the documents of one get_document_file call and of one combined PDF.
const MaxFileRefs = 10

// FileRef is one document a ref named, as far as the caller sees it.
type FileRef struct {
	Ref      refs.Key // as asked
	Document Document
	// Month is the month of the record the ref names (a payslip's period), nil otherwise.
	Month *time.Time
}

// FilesOf resolves refs (document:<id>, a record kind a RecordDocuments knows, or a bare document
// id) to the documents behind them, in order and without repeats. Refs that name nothing the
// caller sees come back in missing; an unknown kind is ErrInvalid.
func (s *Service) FilesOf(ctx context.Context, sc scope.Scope, keys []refs.Key) (found []FileRef, missing []refs.Key, err error) {
	if len(keys) == 0 || len(keys) > MaxFileRefs {
		return nil, nil, fmt.Errorf("%w: name 1..%d documents", ErrInvalid, MaxFileRefs)
	}
	byKind := map[string][]refs.Key{}
	for _, k := range keys {
		if k.Kind == SubjectKind {
			continue
		}
		if s.recordsFor(k.Kind) == nil {
			return nil, nil, fmt.Errorf("%w: %s is not a document or a record read from one", ErrInvalid, k.Kind)
		}
		byKind[k.Kind] = append(byKind[k.Kind], k)
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		docOf := map[refs.Key]RecordDocument{}
		for kind, ks := range byKind {
			m, err := s.recordsFor(kind).DocumentsOf(ctx, tx, ks)
			if err != nil {
				return err
			}
			for k, id := range m {
				docOf[k] = id
			}
		}
		seen := map[uuid.UUID]bool{}
		for _, k := range keys {
			rd, ok := RecordDocument{ID: k.ID}, k.Kind == SubjectKind
			if !ok {
				rd, ok = docOf[k]
			}
			id := rd.ID
			if !ok {
				missing = append(missing, k)
				continue
			}
			if seen[id] {
				continue
			}
			d, err := getDocument(ctx, tx, id, false, false)
			if errors.Is(err, ErrNotFound) {
				missing = append(missing, k)
				continue
			}
			if err != nil {
				return err
			}
			seen[id] = true
			found = append(found, FileRef{Ref: k, Document: d, Month: rd.Month})
		}
		return nil
	})
	return found, missing, err
}

func (s *Service) recordsFor(kind string) RecordDocuments {
	for _, r := range s.records {
		for _, k := range r.Kinds() {
			if k == kind {
				return r
			}
		}
	}
	return nil
}

// FileOptions say how a document's file is handed out.
type FileOptions struct {
	// Pages keeps only these pages (1-based), in this order; nil keeps all. An image has page 1 only.
	Pages []int
	// Compress re-encodes scans (pdfops.ShrinkPDF / ShrinkImage): with MaxBytes, the mildest
	// step of pdfops.Ladder that fits (none when the file fits already); without, DefaultShrink.
	Compress bool
	MaxBytes int64
}

// Rendered is a document's file after page selection and compression.
type Rendered struct {
	Data     []byte
	MIMEType string
	Filename string
	// Before is the size before compression (after the page selection).
	Before int64
	// Compressed: scans were re-encoded.
	Compressed bool
}

// Part is one document of a combined PDF, with its pages in their order (nil = all).
type Part struct {
	ID    uuid.UUID
	Pages []int
}

// Combined is a PDF made of several documents.
type Combined struct {
	Data     []byte
	Filename string
	// Before is the size before compression; Compressed says scans were re-encoded.
	Before     int64
	Compressed bool
}

// visible reads documents under RLS, in order and without repeats.
func (s *Service) visible(ctx context.Context, sc scope.Scope, ids []uuid.UUID, withExtraction bool) ([]Document, error) {
	docs := make([]Document, 0, len(ids))
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		seen := map[uuid.UUID]bool{}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			d, err := getDocument(ctx, tx, id, withExtraction, false)
			if err != nil {
				return err
			}
			docs = append(docs, d)
		}
		return nil
	})
	return docs, err
}

// pagesOf reads a document's file and keeps the given pages, as a PDF; an image stays an image
// (its only page is 1). A locked PDF is ErrInvalid.
// n is the pages it has.
func (s *Service) pagesOf(ctx context.Context, d Document, pages []int) (data []byte, mime string, n int, err error) {
	if !combinable(d.MIMEType) {
		return nil, "", 0, fmt.Errorf("%w: %s is %s, only PDF, JPEG and PNG files have pages to select or compress", ErrInvalid, d.ID, d.MIMEType)
	}
	data, err = s.readBlob(ctx, d.BlobKey)
	if err != nil {
		return nil, "", 0, err
	}
	if d.MIMEType != "application/pdf" {
		if len(pages) > 0 && (len(pages) != 1 || pages[0] != 1) {
			return nil, "", 0, fmt.Errorf("%w: an image has page 1 only", ErrInvalid)
		}
		return data, d.MIMEType, 1, nil
	}
	if len(pages) == 0 {
		info, err := parsebox.Inspect(ctx, data)
		if err != nil {
			return nil, "", 0, combineErr(err)
		}
		return data, d.MIMEType, info.Pages, nil
	}
	out, err := selectOrdered(ctx, data, pages)
	if errors.Is(err, pdfops.ErrPages) {
		return nil, "", 0, fmt.Errorf("%w: pages %s: %s has %s", ErrInvalid, FormatPages(pages), d.ID, pageCountText(d))
	}
	if err != nil {
		return nil, "", 0, combineErr(err)
	}
	return out, d.MIMEType, len(pages), nil
}

// selectOrdered keeps the pages in the given order: pdfops.Select keeps document order, so an
// out-of-order selection is collected in one pass (shared resources copied once).
func selectOrdered(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	if slices.IsSorted(pages) {
		return parsebox.Select(ctx, data, pages)
	}
	return parsebox.Collect(ctx, data, pages)
}

func pageCountText(d Document) string {
	if d.PageCount != nil {
		return fmt.Sprintf("%d pages", *d.PageCount)
	}
	return "fewer pages"
}

// shrink re-encodes the scans of a PDF or image (see FileOptions.Compress). It returns the
// smallest result and its media type; a text PDF comes back as it was.
func shrink(ctx context.Context, data []byte, mime string, limit int64) ([]byte, string, error) {
	if limit > 0 && int64(len(data)) <= limit {
		return data, mime, nil
	}
	steps := []pdfops.Shrink{pdfops.DefaultShrink}
	if limit > 0 {
		steps = pdfops.Ladder // the ladder stops at the first result within limit
	}
	// Each scan is decoded once for all the steps, within the request's budget of decoded images
	// (unless the request set one already).
	ctx = pdfops.WithDecodeBudget(ctx, pdfops.RequestDecodedImages)
	if mime == "application/pdf" {
		out, _, err := parsebox.ShrinkPDFSteps(ctx, data, steps, limit)
		if err != nil {
			return nil, "", combineErr(err)
		}
		return out, mime, nil // data itself when nothing raster was re-encoded smaller
	}
	if out, ok := parsebox.ShrinkImageSteps(ctx, data, steps, limit); ok && len(out) < len(data) {
		return out, "image/jpeg", nil
	}
	return data, mime, nil
}

// Render hands out one visible document's file with only the asked pages and, if asked, its
// scans compressed. It is read under RLS like a download; nothing is stored.
func (s *Service) Render(ctx context.Context, sc scope.Scope, id uuid.UUID, o FileOptions) (Rendered, error) {
	docs, err := s.visible(ctx, sc, []uuid.UUID{id}, false)
	if err != nil {
		return Rendered{}, err
	}
	d := docs[0]
	data, mime, _, err := s.pagesOf(ctx, d, o.Pages)
	if err != nil {
		return Rendered{}, err
	}
	out := Rendered{Data: data, MIMEType: mime, Before: int64(len(data))}
	if o.Compress {
		if out.Data, out.MIMEType, err = shrink(ctx, data, mime, o.MaxBytes); err != nil {
			return Rendered{}, err
		}
		out.Compressed = len(out.Data) < len(data)
	}
	out.Filename = renderedName(d.Filename, o.Pages, out.MIMEType != mime)
	return out, nil
}

// renderedName marks the selected pages in the file name ("Abrechnung_S1-2.pdf") and gives an
// image re-encoded as JPEG its extension.
func renderedName(name string, pages []int, toJPEG bool) string {
	name = cleanFilename(name)
	if strings.TrimSpace(name) == "" {
		name = "document"
	}
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if len(pages) > 0 {
		base += "_S" + FormatPages(pages)
	}
	if toJPEG {
		ext = ".jpg"
	}
	return truncate(base, 120) + ext
}

// Combine puts the parts, in this order and with only their asked pages in their order, into one
// PDF for an upload form (a document may come twice with different pages): PDFs as they are, JPEG and PNG scans as A4 pages; with o.Compress the result's scans
// are re-encoded (o.Pages is ignored). Every document is read under RLS (the spouse's private ones
// are not found); nothing is stored. A locked PDF or another file type is ErrInvalid.
func (s *Service) Combine(ctx context.Context, sc scope.Scope, parts []Part, filename string, o FileOptions) (Combined, error) {
	if len(parts) == 0 || len(parts) > MaxFileRefs {
		return Combined{}, fmt.Errorf("%w: combine 1..%d documents", ErrInvalid, MaxFileRefs)
	}
	ids := make([]uuid.UUID, len(parts))
	for i, p := range parts {
		ids[i] = p.ID
	}
	docs, err := s.visible(ctx, sc, ids, false)
	if err != nil {
		return Combined{}, err
	}
	byID := map[uuid.UUID]Document{}
	for _, d := range docs {
		byID[d.ID] = d
	}
	var pdfs [][]byte
	total, pages := 0, 0
	for _, p := range parts {
		// The next file is not read when the stored size already says the result is too large.
		if d := byID[p.ID]; d.SizeBytes > 0 && int64(total)+d.SizeBytes > pdfops.MaxBytes && len(p.Pages) == 0 {
			return Combined{}, ErrTooLarge
		}
		data, mime, n, err := s.pagesOf(ctx, byID[p.ID], p.Pages)
		if err != nil {
			return Combined{}, err
		}
		if pages += n; pages > pdfops.MaxPages {
			return Combined{}, fmt.Errorf("%w: at most %d pages in all", ErrTooLarge, pdfops.MaxPages)
		}
		if mime != "application/pdf" {
			if data, err = parsebox.ImageToPDF(ctx, data); err != nil {
				return Combined{}, combineErr(err)
			}
		}
		if total += len(data); total > pdfops.MaxBytes {
			return Combined{}, ErrTooLarge
		}
		pdfs = append(pdfs, data)
	}
	out := pdfs[0]
	if len(pdfs) > 1 {
		if out, err = parsebox.Merge(ctx, pdfs...); err != nil {
			return Combined{}, combineErr(err)
		}
	}
	c := Combined{Data: out, Filename: combinedName(filename), Before: int64(len(out))}
	if o.Compress {
		if c.Data, _, err = shrink(ctx, out, "application/pdf", o.MaxBytes); err != nil {
			return Combined{}, err
		}
		c.Compressed = len(c.Data) < len(out)
	}
	return c, nil
}

// PageMonths tells which month each page of a visible PDF is for, by the payslip titles of its
// text layer (or, for a scan without one, a guess from the transcription). Read-only.
func (s *Service) PageMonths(ctx context.Context, sc scope.Scope, id uuid.UUID) (PageMap, error) {
	docs, err := s.visible(ctx, sc, []uuid.UUID{id}, true)
	if err != nil {
		return PageMap{}, err
	}
	d := docs[0]
	if d.MIMEType != "application/pdf" {
		return PageMap{}, ErrNotPDF
	}
	data, err := s.readBlob(ctx, d.BlobKey)
	if err != nil {
		return PageMap{}, err
	}
	texts, err := parsebox.PageTexts(ctx, data)
	if err != nil {
		return PageMap{}, combineErr(err)
	}
	var ex struct {
		FullText string `json:"full_text"`
	}
	_ = json.Unmarshal(d.Extracted, &ex)
	return monthsFromTexts(texts, ex.FullText), nil
}

// PDFPageTexts reads the text layer of an uploaded PDF, one string per page, in the limited parse
// worker (a file not yet stored, e.g. a broker confirmation another module reads before filing it).
func (s *Service) PDFPageTexts(ctx context.Context, data []byte) ([]string, error) {
	return parsebox.PageTexts(ctx, data)
}

func combinable(mime string) bool {
	return mime == "application/pdf" || mime == "image/jpeg" || mime == "image/png"
}

func combineErr(err error) error {
	if errors.Is(err, pdfops.ErrUnreadable) || errors.Is(err, pdfops.ErrNeedsPassword) {
		return fmt.Errorf("%w: a PDF is locked or unreadable; unlock it in the app or download it on its own", ErrInvalid)
	}
	return pdfErr(err)
}

// combinedName is the download name of a combined PDF: the asked name with .pdf, or documents.pdf.
func combinedName(name string) string {
	name = cleanFilename(name)
	name = strings.TrimSuffix(name, ".pdf")
	name = strings.TrimSuffix(name, ".PDF")
	if strings.TrimSpace(name) == "" {
		name = "documents"
	}
	return truncate(name, 120) + ".pdf"
}

// LinkOptions are the page selection and compression a download link asks for.
type LinkOptions struct {
	Compress bool
	// MaxMB is the size the compression aims at (0 = DefaultShrink).
	MaxMB float64
}

func (o LinkOptions) query(q url.Values) {
	if o.Compress {
		q.Set("compress", "true")
		if o.MaxMB > 0 {
			q.Set("max_mb", strconv.FormatFloat(o.MaxMB, 'f', -1, 64))
		}
	}
}

// FileURL is the app's download link of a document (behind the owner's sign-in), with only the
// given pages (nil = all) and compressed if asked.
func FileURL(origin string, id uuid.UUID, pages []int, o LinkOptions) string {
	q := url.Values{}
	if len(pages) > 0 {
		q.Set("pages", FormatPages(pages))
	}
	o.query(q)
	u := strings.TrimRight(origin, "/") + "/api/documents/" + id.String() + "/content"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// CombinedURL is the app's link that combines documents into one PDF (behind the sign-in). The
// pages of each part go in one parameter, "|" between parts, empty for all pages.
func CombinedURL(origin string, parts []Part, filename string, o LinkOptions) string {
	ids := make([]string, len(parts))
	pages := make([]string, len(parts))
	anyPages := false
	for i, p := range parts {
		ids[i] = p.ID.String()
		pages[i] = FormatPages(p.Pages)
		anyPages = anyPages || len(p.Pages) > 0
	}
	q := url.Values{"ids": {strings.Join(ids, ",")}}
	if anyPages {
		q.Set("pages", strings.Join(pages, "|"))
	}
	if filename != "" {
		q.Set("filename", filename)
	}
	o.query(q)
	return strings.TrimRight(origin, "/") + "/api/documents/combined?" + q.Encode()
}

// CombinedParts reads the combine endpoint's ids and pages parameters.
func CombinedParts(ids []uuid.UUID, pages string) ([]Part, error) {
	parts := make([]Part, len(ids))
	var specs []string
	if pages != "" {
		specs = strings.Split(pages, "|")
		if len(specs) != len(ids) {
			return nil, fmt.Errorf("%w: pages has %d parts for %d ids (separate them with |)", ErrInvalid, len(specs), len(ids))
		}
	}
	for i, id := range ids {
		parts[i].ID = id
		if specs != nil {
			p, err := ParsePages(specs[i])
			if err != nil {
				return nil, err
			}
			parts[i].Pages = p
		}
	}
	return parts, nil
}
