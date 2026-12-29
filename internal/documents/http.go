package documents

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/documents/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Upload(ctx context.Context, sc scope.Scope, in UploadInput) (Document, bool, error)
	List(ctx context.Context, sc scope.Scope, f ListFilter) (Page, error)
	Facets(ctx context.Context, sc scope.Scope, ls ListScope) (Facets, error)
	Detail(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, []Document, error)
	Related(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]Related, error)
	Open(ctx context.Context, sc scope.Scope, id uuid.UUID) (Content, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Document, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Versions(ctx context.Context, sc scope.Scope, id uuid.UUID) (VersionsView, error)
	SetSupersedes(ctx context.Context, sc scope.Scope, id uuid.UUID, older *uuid.UUID) (Document, error)
	DetectVersions(ctx context.Context, sc scope.Scope) (int, error)
	Combine(ctx context.Context, sc scope.Scope, parts []Part, filename string, o FileOptions) (Combined, error)
	Render(ctx context.Context, sc scope.Scope, id uuid.UUID, o FileOptions) (Rendered, error)
}

// Server implements the generated strict server.
type Server struct {
	uc      UseCases
	paper   PaperUseCases
	duplex  DuplexUseCases
	maxSize int64
	// loc is the household zone a document's import day is counted in (nil = UTC).
	loc *time.Location
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter; maxSize bounds the uploaded file. Import days are counted in
// the household zone when uc has one (the Service does), else in UTC.
// The paper work (§9.49-§9.51) is served when uc implements PaperUseCases (the Service does).
func NewServer(uc UseCases, maxSize int64) *Server {
	paper, _ := uc.(PaperUseCases)
	duplex, _ := uc.(DuplexUseCases)
	srv := &Server{uc: uc, paper: paper, duplex: duplex, maxSize: maxSize}
	if z, ok := uc.(interface{ Location() *time.Location }); ok {
		srv.loc = z.Location()
	}
	return srv
}

// multipartSlack is room for the form fields and part headers around the file.
const multipartSlack = 1 << 20

// Mount registers the documents routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(srv.maxSize + multipartSlack)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

// errProblem maps domain errors to problems; ok is false for unexpected errors (500, logged).
func errProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may change this document")
	case errors.Is(err, ErrTooLarge), errors.As(err, &tooLarge):
		return p(http.StatusRequestEntityTooLarge, "too_large", "file too large")
	case errors.Is(err, ErrUnsupportedType):
		return p(http.StatusUnsupportedMediaType, "unsupported_type", "PDF, JPEG, PNG, GIF, WebP, text, CSV or XML only")
	case errors.Is(err, ErrEmpty):
		return p(http.StatusUnprocessableEntity, "empty_file", "the file is empty")
	case errors.Is(err, ErrConflict):
		return p(http.StatusConflict, "version_conflict", err.Error())
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrBadCursor):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

// ListDocuments implements api.StrictServerInterface.
func (s *Server) ListDocuments(ctx context.Context, req api.ListDocumentsRequestObject) (api.ListDocumentsResponseObject, error) {
	fail := func(err error) (api.ListDocumentsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListDocumentsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	f, err := listFilter(req.Params)
	if err != nil {
		return fail(err)
	}
	page, err := s.uc.List(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListDocuments200JSONResponse{Items: make([]api.Document, len(page.Items)), Total: page.Total}
	for i, d := range page.Items {
		out.Items[i] = toAPI(d, sc, s.loc)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return out, nil
}

// listFilter checks the enums and the limit the generated binder does not, and rejects with a 400
// rather than silently falling back to defaults; listParams checks the rest.
func listFilter(q api.ListDocumentsParams) (ListFilter, error) {
	if (q.Scope != nil && !q.Scope.Valid()) || (q.Source != nil && !q.Source.Valid()) ||
		(q.Status != nil && !q.Status.Valid()) || (q.Limit != nil && (*q.Limit < 1 || *q.Limit > 500)) ||
		(q.Type != nil && !q.Type.Valid()) || (q.Sort != nil && !q.Sort.Valid()) ||
		(q.Visibility != nil && !scope.Visibility(*q.Visibility).Valid()) {
		return ListFilter{}, fmt.Errorf("%w: query parameter out of range", ErrInvalid)
	}
	p := listParams{Query: deref(q.Q), Merchant: deref(q.Merchant), Tax: deref(q.Tax), AmountMin: q.AmountMin, AmountMax: q.AmountMax,
		CurrentOnly: q.CurrentOnly != nil && *q.CurrentOnly, Cursor: deref(q.Cursor)}
	if q.Scope != nil {
		p.Scope = string(*q.Scope)
	}
	if q.Source != nil {
		p.Source = string(*q.Source)
	}
	if q.Status != nil {
		p.Status = string(*q.Status)
	}
	if q.Visibility != nil {
		p.Visibility = string(*q.Visibility)
	}
	if q.Type != nil {
		p.DocType = string(*q.Type)
	}
	if q.Sort != nil {
		p.Sort = string(*q.Sort)
	}
	if q.From != nil {
		p.From = &q.From.Time
	}
	if q.To != nil {
		p.To = &q.To.Time
	}
	if q.Limit != nil {
		p.Limit = int(*q.Limit)
	}
	return p.filter()
}

// DocumentFacets implements api.StrictServerInterface.
func (s *Server) DocumentFacets(ctx context.Context, req api.DocumentFacetsRequestObject) (api.DocumentFacetsResponseObject, error) {
	fail := func(err error) (api.DocumentFacetsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DocumentFacetsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var ls ListScope
	if req.Params.Scope != nil {
		if !req.Params.Scope.Valid() {
			return fail(fmt.Errorf("%w: scope", ErrInvalid))
		}
		ls = ListScope(*req.Params.Scope)
	}
	f, err := s.uc.Facets(ctx, sc, ls)
	if err != nil {
		return fail(err)
	}
	conv := func(in []Facet) []api.Facet {
		out := make([]api.Facet, len(in))
		for i, v := range in {
			out[i] = api.Facet{Value: v.Value, Count: v.Count}
		}
		return out
	}
	return api.DocumentFacets200JSONResponse{Merchants: conv(f.Merchants), Types: conv(f.DocTypes),
		TaxCategories: conv(f.TaxCategories)}, nil
}

// RelatedDocumentRecords implements api.StrictServerInterface.
func (s *Server) RelatedDocumentRecords(ctx context.Context, req api.RelatedDocumentRecordsRequestObject) (api.RelatedDocumentRecordsResponseObject, error) {
	fail := func(err error) (api.RelatedDocumentRecordsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.RelatedDocumentRecordsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	rel, err := s.uc.Related(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := api.RelatedDocumentRecords200JSONResponse{Items: make([]api.Related, len(rel))}
	for i, r := range rel {
		out.Items[i] = api.Related{Kind: r.Kind, Id: r.ID, Title: r.Title, Url: r.URL,
			Visibility: apicommon.Visibility(r.Visibility), Role: relatedRole(r)}
	}
	return out, nil
}

// UploadDocument implements api.StrictServerInterface.
func (s *Server) UploadDocument(ctx context.Context, req api.UploadDocumentRequestObject) (api.UploadDocumentResponseObject, error) {
	fail := func(err error) (api.UploadDocumentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.UploadDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	in, err := s.readForm(req.Body)
	if err != nil {
		return fail(err)
	}
	doc, created, err := s.uc.Upload(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	if created {
		return api.UploadDocument201JSONResponse(toAPI(doc, sc, s.loc)), nil
	}
	return api.UploadDocument200JSONResponse(toAPI(doc, sc, s.loc)), nil
}

// readForm reads the multipart parts. The file is read whole (bounded): it is hashed, sniffed and
// envelope-encrypted in memory anyway.
func (s *Server) readForm(mr *multipart.Reader) (UploadInput, error) {
	var in UploadInput
	gotFile := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return in, errors.Join(ErrInvalid, err)
		}
		switch part.FormName() {
		case "file":
			if gotFile {
				return in, errors.Join(ErrInvalid, errors.New("one file per upload"))
			}
			gotFile = true
			in.Filename = part.FileName()
			in.Data, err = io.ReadAll(io.LimitReader(part, s.maxSize+1))
			if err != nil {
				return in, err
			}
			if int64(len(in.Data)) > s.maxSize {
				return in, ErrTooLarge
			}
		case "visibility":
			v, err := readField(part)
			if err != nil {
				return in, err
			}
			in.Visibility = scope.Visibility(v)
		case "title":
			if in.Title, err = readField(part); err != nil {
				return in, err
			}
		}
		_ = part.Close()
	}
	if !gotFile {
		return in, errors.Join(ErrInvalid, errors.New("file part missing"))
	}
	return in, nil
}

func readField(p *multipart.Part) (string, error) {
	b, err := io.ReadAll(io.LimitReader(p, 4<<10+1))
	if err != nil {
		return "", err
	}
	if len(b) > 4<<10 {
		return "", errors.Join(ErrInvalid, errors.New("form field too long"))
	}
	return string(b), nil
}

// GetDocument implements api.StrictServerInterface.
func (s *Server) GetDocument(ctx context.Context, req api.GetDocumentRequestObject) (api.GetDocumentResponseObject, error) {
	fail := func(err error) (api.GetDocumentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	d, copies, err := s.uc.Detail(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := toAPI(d, sc, s.loc)
	dups := make([]api.DocumentCopy, len(copies))
	for i, c := range copies {
		dups[i] = api.DocumentCopy{Id: c.ID, Title: c.Title, Filename: c.Filename, Source: api.Source(c.Source),
			SizeBytes: c.SizeBytes, CreatedAt: c.CreatedAt}
	}
	out.Duplicates = &dups
	return api.GetDocument200JSONResponse(out), nil
}

// UpdateDocument implements api.StrictServerInterface.
func (s *Server) UpdateDocument(ctx context.Context, req api.UpdateDocumentRequestObject) (api.UpdateDocumentResponseObject, error) {
	fail := func(err error) (api.UpdateDocumentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.UpdateDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var p Patch
	if req.Body != nil {
		p.Title = req.Body.Title
		p.OriginalLocation = req.Body.OriginalLocation
		if req.Body.Visibility != nil {
			v := scope.Visibility(*req.Body.Visibility)
			p.Visibility = &v
		}
	}
	d, err := s.uc.Update(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateDocument200JSONResponse(toAPI(d, sc, s.loc)), nil
}

// DeleteDocument implements api.StrictServerInterface.
func (s *Server) DeleteDocument(ctx context.Context, req api.DeleteDocumentRequestObject) (api.DeleteDocumentResponseObject, error) {
	fail := func(err error) (api.DeleteDocumentResponseObject, error) {
		if pr, ok := duplexProblem(err); ok {
			return api.DeleteDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.Delete(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteDocument204Response{}, nil
}

// DownloadDocument implements api.StrictServerInterface.
func (s *Server) DownloadDocument(ctx context.Context, req api.DownloadDocumentRequestObject) (api.DownloadDocumentResponseObject, error) {
	fail := func(err error) (api.DownloadDocumentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DownloadDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if d := req.Params.Disposition; d != nil && !d.Valid() {
		return fail(fmt.Errorf("%w: disposition", ErrInvalid))
	}
	o, err := fileOptions(req.Params.Pages, req.Params.Compress, req.Params.MaxMb)
	if err != nil {
		return fail(err)
	}
	// inline is for the in-app viewer (pdf.js draws the PDF on a canvas; nothing frames the file:
	// X-Frame-Options DENY and frame-ancestors 'none' stay). The sandbox CSP below applies either way.
	kind := "attachment"
	if req.Params.Disposition != nil && *req.Params.Disposition == api.Inline {
		kind = "inline"
	}
	if o.Pages != nil || o.Compress {
		// Some pages or compressed scans (get_document_file links): built in memory, under the same
		// RLS lookup.
		r, err := s.uc.Render(ctx, sc, req.Id, o)
		if err != nil {
			return fail(err)
		}
		disposition := mime.FormatMediaType(kind, map[string]string{"filename": r.Filename})
		return download{api.DownloadDocument200AsteriskResponse{
			Body: bytes.NewReader(r.Data), ContentType: r.MIMEType, ContentLength: int64(len(r.Data)),
			Headers: api.DownloadDocument200ResponseHeaders{ContentDisposition: &disposition},
		}}, nil
	}
	c, err := s.uc.Open(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	name := c.Filename
	if name == "" {
		name = "document"
	}
	disposition := mime.FormatMediaType(kind, map[string]string{"filename": name})
	return download{api.DownloadDocument200AsteriskResponse{
		Body: c.Body, ContentType: c.MIMEType, ContentLength: c.Size,
		Headers: api.DownloadDocument200ResponseHeaders{ContentDisposition: &disposition},
	}}, nil
}

// fileOptions reads the pages / compress / max_mb parameters of a download.
func fileOptions(pages *string, compress *bool, maxMB *float64) (FileOptions, error) {
	var o FileOptions
	if pages != nil {
		p, err := ParsePages(*pages)
		if err != nil {
			return o, err
		}
		o.Pages = p
	}
	o.Compress = compress != nil && *compress
	if maxMB != nil {
		if *maxMB <= 0 {
			return o, fmt.Errorf("%w: max_mb", ErrInvalid)
		}
		o.MaxBytes = int64(*maxMB * (1 << 20))
	}
	return o, nil
}

// CombineDocuments implements api.StrictServerInterface: several documents as one PDF, for an
// upload form (get_document_file links here). Same RLS lookup and safety headers as a download.
func (s *Server) CombineDocuments(ctx context.Context, req api.CombineDocumentsRequestObject) (api.CombineDocumentsResponseObject, error) {
	fail := func(err error) (api.CombineDocumentsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.CombineDocumentsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	name := ""
	if req.Params.Filename != nil {
		name = *req.Params.Filename
	}
	pages := ""
	if req.Params.Pages != nil {
		pages = *req.Params.Pages
	}
	parts, err := CombinedParts(req.Params.Ids, pages)
	if err != nil {
		return fail(err)
	}
	o, err := fileOptions(nil, req.Params.Compress, req.Params.MaxMb)
	if err != nil {
		return fail(err)
	}
	c, err := s.uc.Combine(ctx, sc, parts, name, o)
	if err != nil {
		return fail(err)
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": c.Filename})
	return combined{api.CombineDocuments200ApplicationpdfResponse{Body: bytes.NewReader(c.Data), ContentLength: int64(len(c.Data)),
		Headers: api.CombineDocuments200ResponseHeaders{ContentDisposition: &disposition}}}, nil
}

type combined struct {
	api.CombineDocuments200ApplicationpdfResponse
}

func (c combined) VisitCombineDocumentsResponse(w http.ResponseWriter) error {
	safeDownloadHeaders(w)
	return c.CombineDocuments200ApplicationpdfResponse.VisitCombineDocumentsResponse(w)
}

// download adds the headers that keep a user file from ever executing in the app's origin:
// no sniffing (an "image" that is HTML), a sandbox CSP, and no caching of private content.
type download struct {
	api.DownloadDocument200AsteriskResponse
}

func (d download) VisitDownloadDocumentResponse(w http.ResponseWriter) error {
	safeDownloadHeaders(w)
	return d.DownloadDocument200AsteriskResponse.VisitDownloadDocumentResponse(w)
}

func safeDownloadHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
}

// toAPI is the wire form of d (viewOf says what it shows to the caller).
func toAPI(d Document, sc scope.Scope, loc *time.Location) api.Document {
	v := viewOf(d, sc, loc)
	out := api.Document{
		Id: d.ID, OwnerId: d.OwnerID, IsMine: d.OwnerID == sc.UserID,
		Visibility: apicommon.Visibility(d.Visibility), Title: d.Title, Filename: d.Filename,
		MimeType: d.MIMEType, SizeBytes: d.SizeBytes, Sha256: hex.EncodeToString(d.SHA256),
		Source: api.Source(d.Source), Status: api.Status(d.Status),
		DocType: d.DocType, Issuer: d.Issuer, Summary: d.Summary, Label: d.Label(),
		Currency: d.Currency, TaxCategory: d.TaxCategory, Copies: v.Copies, Total: v.Total,
		DateSource: api.DocumentDateSourceDocument, EffectiveDate: openapi_types.Date{Time: v.Effective},
		ExtractionProvider: d.ExtractionProvider, ExtractionModel: d.ExtractionModel, ExtractedAt: d.ExtractedAt,
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if v.Imported {
		out.DateSource = api.DocumentDateSourceImported
	}
	if d.DocumentDate != nil {
		out.DocumentDate = &openapi_types.Date{Time: *d.DocumentDate}
	}
	out.SupersedesId, out.SupersededBy, out.OriginalLocation = d.SupersedesID, d.SupersededBy, d.OriginalLocation
	if d.Snippet != nil {
		parts := make([]api.SnippetPart, len(d.Snippet))
		for i, p := range d.Snippet {
			parts[i] = api.SnippetPart{Text: p.Text, Hit: p.Hit}
		}
		out.Snippet = &parts
	}
	if v.Extracted != nil {
		out.Extracted = &v.Extracted
	}
	paperAPI(&out, d, v)
	if v.Duplex != nil {
		out.Duplex = &api.DocumentDuplex{PairId: v.Duplex.PairID, Role: api.DocumentDuplexRole(v.Duplex.Role),
			State: api.DuplexState(v.Duplex.State)}
	}
	return out
}

// DetectDocumentVersions implements api.StrictServerInterface.
func (s *Server) DetectDocumentVersions(ctx context.Context, _ api.DetectDocumentVersionsRequestObject) (api.DetectDocumentVersionsResponseObject, error) {
	fail := func(err error) (api.DetectDocumentVersionsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DetectDocumentVersionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	n, err := s.uc.DetectVersions(ctx, sc)
	if err != nil {
		return fail(err)
	}
	return api.DetectDocumentVersions200JSONResponse{Changed: n}, nil
}

// DocumentVersions implements api.StrictServerInterface.
func (s *Server) DocumentVersions(ctx context.Context, req api.DocumentVersionsRequestObject) (api.DocumentVersionsResponseObject, error) {
	fail := func(err error) (api.DocumentVersionsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DocumentVersionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	v, err := s.uc.Versions(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := api.DocumentVersions200JSONResponse{Chain: versionsAPI(v.Chain), Candidates: versionsAPI(v.Candidates)}
	if v.KeepOriginal != "" {
		k := api.VersionsKeepOriginal(v.KeepOriginal)
		out.KeepOriginal = &k
	}
	return out, nil
}

func versionsAPI(vs []Version) []api.Version {
	out := make([]api.Version, len(vs))
	for i, v := range vs {
		out[i] = api.Version{Id: v.ID, Title: v.Title, Issuer: v.Issuer, DocType: v.DocType, CreatedAt: v.CreatedAt,
			OriginalLocation: v.OriginalLocation, Source: api.VersionSource(v.Source), Current: v.Current}
		if v.Date != nil {
			out[i].DocumentDate = &openapi_types.Date{Time: *v.Date}
		}
	}
	return out
}

// SetDocumentSupersedes implements api.StrictServerInterface.
func (s *Server) SetDocumentSupersedes(ctx context.Context, req api.SetDocumentSupersedesRequestObject) (api.SetDocumentSupersedesResponseObject, error) {
	fail := func(err error) (api.SetDocumentSupersedesResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SetDocumentSupersedesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var older *uuid.UUID
	if req.Body != nil {
		older = req.Body.OlderId
	}
	d, err := s.uc.SetSupersedes(ctx, sc, req.Id, older)
	if err != nil {
		return fail(err)
	}
	return api.SetDocumentSupersedes200JSONResponse(toAPI(d, sc, s.loc)), nil
}
