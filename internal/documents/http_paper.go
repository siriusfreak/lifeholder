package documents

import (
	"context"
	"errors"
	"mime"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PaperUseCases is what the HTTP layer needs for §9.49-§9.51.
type PaperUseCases interface {
	PDFPasswords(ctx context.Context, sc scope.Scope) ([]PDFPassword, error)
	PDFPasswordsConfigured() bool
	AddPDFPassword(ctx context.Context, sc scope.Scope, in NewPDFPassword) (PDFPassword, int, error)
	DeletePDFPassword(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	DetectPages(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error)
	AcceptPages(ctx context.Context, sc scope.Scope, id uuid.UUID, plan PagePlan) (SplitResult, error)
	DismissPages(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error)
	RotatePages(ctx context.Context, sc scope.Scope, id uuid.UUID, pages []int, degrees int, wantSHA string) (Document, error)
	DeletePages(ctx context.Context, sc scope.Scope, id uuid.UUID, pages []int, wantSHA string) (Document, error)
	Merge(ctx context.Context, sc scope.Scope, id, other uuid.UUID) (Document, error)
	Reactivate(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error)
	RetryExtraction(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error)
	RestoreOriginal(ctx context.Context, sc scope.Scope, id uuid.UUID) (Document, error)
	OpenOriginal(ctx context.Context, sc scope.Scope, id uuid.UUID) (Content, error)
	LineageOf(ctx context.Context, sc scope.Scope, id uuid.UUID) (Lineage, error)
}

// PDFPasswordsConfigured reports whether passwords can be stored (a sealing key is set).
func (s *Service) PDFPasswordsConfigured() bool { return s.paper != nil && s.paper.sealer != nil }

// paperProblem maps the paper work's errors; ok is false for anything else.
func paperProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, ErrStale):
		return p(http.StatusConflict, "stale", "the file changed meanwhile; reload")
	case errors.Is(err, ErrRetired):
		return p(http.StatusConflict, "retired", "the document was split or merged")
	case errors.Is(err, ErrNotPDF):
		return p(http.StatusUnprocessableEntity, "not_pdf", "only PDF documents (and photos for a merge)")
	case errors.Is(err, ErrNoSealer):
		return p(http.StatusServiceUnavailable, "not_configured", "password storage is not configured")
	}
	return errProblem(err)
}

// problemFor turns err into the operation's problem response, or returns err (500, logged).
func problemFor[R any](err error, mk func(status int, body apicommon.Problem) R) (R, error) {
	if pr, ok := paperProblem(err); ok {
		return mk(pr.status, pr.body), nil
	}
	var zero R
	return zero, err
}

func toPassword(p PDFPassword) api.PdfPassword {
	return api.PdfPassword{Id: p.ID, Label: p.Label, SenderMatch: p.SenderMatch, UsedCount: p.UsedCount,
		LastUsedAt: p.LastUsedAt, CreatedAt: p.CreatedAt}
}

// ListPdfPasswords implements api.StrictServerInterface.
func (s *Server) ListPdfPasswords(ctx context.Context, _ api.ListPdfPasswordsRequestObject) (api.ListPdfPasswordsResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.ListPdfPasswordsResponseObject {
		return api.ListPdfPasswordsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	ps, err := s.paper.PDFPasswords(ctx, sc)
	if err != nil {
		return problemFor(err, mk)
	}
	out := api.ListPdfPasswords200JSONResponse{Items: make([]api.PdfPassword, len(ps)), Configured: s.paper.PDFPasswordsConfigured()}
	for i, p := range ps {
		out.Items[i] = toPassword(p)
	}
	return out, nil
}

// AddPdfPassword implements api.StrictServerInterface.
func (s *Server) AddPdfPassword(ctx context.Context, req api.AddPdfPasswordRequestObject) (api.AddPdfPasswordResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.AddPdfPasswordResponseObject {
		return api.AddPdfPassworddefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	if req.Body == nil {
		return problemFor(ErrInvalid, mk)
	}
	in := NewPDFPassword{Label: req.Body.Label, Password: req.Body.Password}
	if req.Body.SenderMatch != nil {
		in.SenderMatch = *req.Body.SenderMatch
	}
	p, n, err := s.paper.AddPDFPassword(ctx, sc, in)
	if err != nil {
		return problemFor(err, mk)
	}
	return api.AddPdfPassword201JSONResponse{Password: toPassword(p), Retried: n}, nil
}

// DeletePdfPassword implements api.StrictServerInterface.
func (s *Server) DeletePdfPassword(ctx context.Context, req api.DeletePdfPasswordRequestObject) (api.DeletePdfPasswordResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DeletePdfPasswordResponseObject {
		return api.DeletePdfPassworddefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	if err := s.paper.DeletePDFPassword(ctx, sc, req.Pid); err != nil {
		return problemFor(err, mk)
	}
	return api.DeletePdfPassword204Response{}, nil
}

// DetectDocumentPages implements api.StrictServerInterface.
func (s *Server) DetectDocumentPages(ctx context.Context, req api.DetectDocumentPagesRequestObject) (api.DetectDocumentPagesResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DetectDocumentPagesResponseObject {
		return api.DetectDocumentPagesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	d, err := s.paper.DetectPages(ctx, sc, req.Id)
	if err != nil {
		return problemFor(err, mk)
	}
	return api.DetectDocumentPages202JSONResponse(toAPI(d, sc, s.loc)), nil
}

// AcceptDocumentPages implements api.StrictServerInterface.
func (s *Server) AcceptDocumentPages(ctx context.Context, req api.AcceptDocumentPagesRequestObject) (api.AcceptDocumentPagesResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.AcceptDocumentPagesResponseObject {
		return api.AcceptDocumentPagesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	if req.Body == nil {
		return problemFor(ErrInvalid, mk)
	}
	plan := PagePlan{Parts: make([]PagePart, len(req.Body.Parts))}
	for i, p := range req.Body.Parts {
		plan.Parts[i] = PagePart{Pages: p.Pages, Title: deref(p.Title)}
	}
	if req.Body.Drop != nil {
		plan.Drop = *req.Body.Drop
	}
	if req.Body.Sha256 != nil {
		plan.SHA256 = *req.Body.Sha256
	}
	res, err := s.paper.AcceptPages(ctx, sc, req.Id, plan)
	if err != nil {
		return problemFor(err, mk)
	}
	out := api.AcceptDocumentPages200JSONResponse{Source: toAPI(res.Source, sc, s.loc), Documents: make([]api.Document, len(res.Children))}
	for i, c := range res.Children {
		out.Documents[i] = toAPI(c, sc, s.loc)
	}
	return out, nil
}

// DismissDocumentPages implements api.StrictServerInterface.
func (s *Server) DismissDocumentPages(ctx context.Context, req api.DismissDocumentPagesRequestObject) (api.DismissDocumentPagesResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DismissDocumentPagesResponseObject {
		return api.DismissDocumentPagesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	d, err := s.paper.DismissPages(ctx, sc, req.Id)
	if err != nil {
		return problemFor(err, mk)
	}
	return api.DismissDocumentPages200JSONResponse(toAPI(d, sc, s.loc)), nil
}

// RotateDocumentPages implements api.StrictServerInterface.
func (s *Server) RotateDocumentPages(ctx context.Context, req api.RotateDocumentPagesRequestObject) (api.RotateDocumentPagesResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.RotateDocumentPagesResponseObject {
		return api.RotateDocumentPagesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	if req.Body == nil {
		return problemFor(ErrInvalid, mk)
	}
	d, err := s.paper.RotatePages(ctx, sc, req.Id, req.Body.Pages, int(req.Body.Degrees), deref(req.Body.Sha256))
	if err != nil {
		return problemFor(err, mk)
	}
	return api.RotateDocumentPages200JSONResponse(toAPI(d, sc, s.loc)), nil
}

// DeleteDocumentPages implements api.StrictServerInterface.
func (s *Server) DeleteDocumentPages(ctx context.Context, req api.DeleteDocumentPagesRequestObject) (api.DeleteDocumentPagesResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DeleteDocumentPagesResponseObject {
		return api.DeleteDocumentPagesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	if req.Body == nil {
		return problemFor(ErrInvalid, mk)
	}
	d, err := s.paper.DeletePages(ctx, sc, req.Id, req.Body.Pages, deref(req.Body.Sha256))
	if err != nil {
		return problemFor(err, mk)
	}
	return api.DeleteDocumentPages200JSONResponse(toAPI(d, sc, s.loc)), nil
}

// MergeDocuments implements api.StrictServerInterface.
func (s *Server) MergeDocuments(ctx context.Context, req api.MergeDocumentsRequestObject) (api.MergeDocumentsResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.MergeDocumentsResponseObject {
		return api.MergeDocumentsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	if req.Body == nil {
		return problemFor(ErrInvalid, mk)
	}
	d, err := s.paper.Merge(ctx, sc, req.Id, req.Body.OtherId)
	if err != nil {
		return problemFor(err, mk)
	}
	return api.MergeDocuments201JSONResponse(toAPI(d, sc, s.loc)), nil
}

// ReactivateDocument implements api.StrictServerInterface.
func (s *Server) ReactivateDocument(ctx context.Context, req api.ReactivateDocumentRequestObject) (api.ReactivateDocumentResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.ReactivateDocumentResponseObject {
		return api.ReactivateDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	d, err := s.paper.Reactivate(ctx, sc, req.Id)
	if err != nil {
		return problemFor(err, mk)
	}
	return api.ReactivateDocument200JSONResponse(toAPI(d, sc, s.loc)), nil
}

// RestoreDocumentOriginal implements api.StrictServerInterface.
func (s *Server) RestoreDocumentOriginal(ctx context.Context, req api.RestoreDocumentOriginalRequestObject) (api.RestoreDocumentOriginalResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.RestoreDocumentOriginalResponseObject {
		return api.RestoreDocumentOriginaldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	d, err := s.paper.RestoreOriginal(ctx, sc, req.Id)
	if err != nil {
		return problemFor(err, mk)
	}
	return api.RestoreDocumentOriginal200JSONResponse(toAPI(d, sc, s.loc)), nil
}

// DocumentLineage implements api.StrictServerInterface.
func (s *Server) DocumentLineage(ctx context.Context, req api.DocumentLineageRequestObject) (api.DocumentLineageResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DocumentLineageResponseObject {
		return api.DocumentLineagedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	l, err := s.paper.LineageOf(ctx, sc, req.Id)
	if err != nil {
		return problemFor(err, mk)
	}
	conv := func(ls []LineageLink) []api.LineageLink {
		out := make([]api.LineageLink, len(ls))
		for i, x := range ls {
			out[i] = api.LineageLink{Id: x.ID, Title: x.Title, Role: api.LineageLinkRole(x.Role), Status: api.Status(x.Status),
				PageCount: x.Pages}
		}
		return out
	}
	return api.DocumentLineage200JSONResponse{From: conv(l.From), Made: conv(l.Made)}, nil
}

// DownloadDocumentOriginal implements api.StrictServerInterface.
func (s *Server) DownloadDocumentOriginal(ctx context.Context, req api.DownloadDocumentOriginalRequestObject) (api.DownloadDocumentOriginalResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DownloadDocumentOriginalResponseObject {
		return api.DownloadDocumentOriginaldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return problemFor(err, mk)
	}
	c, err := s.paper.OpenOriginal(ctx, sc, req.Id)
	if err != nil {
		return problemFor(err, mk)
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": c.Filename})
	return originalDownload{api.DownloadDocumentOriginal200AsteriskResponse{Body: c.Body, ContentType: c.MIMEType,
		ContentLength: c.Size, Headers: api.DownloadDocumentOriginal200ResponseHeaders{ContentDisposition: &disposition}}}, nil
}

// originalDownload adds the same protective headers as download.
type originalDownload struct {
	api.DownloadDocumentOriginal200AsteriskResponse
}

func (d originalDownload) VisitDownloadDocumentOriginalResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
	return d.DownloadDocumentOriginal200AsteriskResponse.VisitDownloadDocumentOriginalResponse(w)
}

// paperAPI fills the §9.49-§9.51 fields of a document.
func paperAPI(out *api.Document, d Document, v docView) {
	out.HasOriginal, out.PdfUnlocked = &v.HasOriginal, &v.Unlocked
	out.PageCount = d.PageCount
	if d.PagesState != nil {
		st := api.DocumentPagesState(*d.PagesState)
		out.PagesState = &st
	}
	if p := v.Proposal; p != nil {
		ap := api.PageProposal{Pages: p.Pages, Drop: p.Drop, Blank: p.Blank, Source: api.PageProposalSource(p.Source),
			CreatedAt: p.CreatedAt, Parts: make([]api.PagePart, len(p.Parts))}
		if p.Provider != "" {
			ap.Provider, ap.Model = &p.Provider, &p.Model
		}
		for i, part := range p.Parts {
			ap.Parts[i] = api.PagePart{Pages: part.Pages, Title: nonEmptyPtr(part.Title), Sender: nonEmptyPtr(part.Sender),
				Date: nonEmptyPtr(part.Date)}
		}
		out.PagesProposal = &ap
	}
	if f := v.EPC; f != nil {
		e := api.Epc{Version: f.Version, Name: f.Name, Iban: f.IBAN, FoundIn: api.EpcFoundIn(f.Source),
			Bic: nonEmptyPtr(f.BIC), Purpose: nonEmptyPtr(f.Purpose), Reference: nonEmptyPtr(f.Reference),
			Text: nonEmptyPtr(f.Text), Info: nonEmptyPtr(f.Info)}
		if f.Amount != nil {
			a := f.Amount.StringFixed(2)
			e.Amount = &a
		}
		if f.Page > 0 {
			e.Page = &f.Page
		}
		out.Epc = &e
	}
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
