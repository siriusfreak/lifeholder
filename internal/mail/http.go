package mail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/mail/api"
	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// InboxUseCases is what the HTTP layer needs from Service.
type InboxUseCases interface {
	ListEmails(ctx context.Context, sc scope.Scope, view View, cursor string, before time.Time, limit int) (EmailPage, error)
	EmailMonths(ctx context.Context, sc scope.Scope, view View) ([]MonthCount, error)
	ExtractionMonths(ctx context.Context, sc scope.Scope, f ExtractionFilter) ([]MonthCount, error)
	GetEmail(ctx context.Context, sc scope.Scope, id uuid.UUID) (Email, error)
	SetDone(ctx context.Context, sc scope.Scope, id uuid.UUID, done bool) (Email, error)
	RequestAction(ctx context.Context, sc scope.Scope, emailID uuid.UUID, r ActionRequest) (ActionRef, error)
	RevertAction(ctx context.Context, sc scope.Scope, proposalID uuid.UUID) error
	ListExtractions(ctx context.Context, sc scope.Scope, f ExtractionFilter) (ExtractionPage, error)
	GetExtraction(ctx context.Context, sc scope.Scope, id uuid.UUID) (Extraction, error)
	ShareExtraction(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (Extraction, error)
	Counts(ctx context.Context, sc scope.Scope) (Counts, error)
	SyncNow(ctx context.Context, sc scope.Scope) error
	EmailHTML(ctx context.Context, sc scope.Scope, id uuid.UUID, images bool) (HTMLBody, error)
}

// Linker is what the HTTP layer needs from Google.
type Linker interface {
	Configured() bool
	ConnectURL(ctx context.Context, s scope.Scope, caps []port.Capability) (string, error)
	Callback(ctx context.Context, s scope.Scope, code, state, oauthError string) (LinkResult, error)
	Status(ctx context.Context, s scope.Scope) (Account, error)
	Disconnect(ctx context.Context, s scope.Scope) error
}

// Server implements the generated strict server.
type Server struct {
	uc     InboxUseCases
	link   Linker
	logger *slog.Logger
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc InboxUseCases, link Linker, logger *slog.Logger) *Server {
	return &Server{uc: uc, link: link, logger: logger}
}

const maxBody = 16 << 10

// Mount registers /api/mail/* and /api/google/* behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
	mux.Handle("GET "+HTMLPath, mw.Then(srv.htmlHandler(logger)))
}

// HTMLPath is the page of a message's sanitised HTML for the app's sandboxed frame
// (?images=1 keeps the images from the web).
const HTMLPath = "/api/mail/emails/{id}/html"

// htmlHandler serves EmailHTML as a page of its own under MailFrameCSP: sandboxed even when
// opened directly, framable by the app only, never cached. The mail is the caller's own (404 for
// anyone else's, and for a message without HTML). Its content is never logged.
func (s *Server) htmlHandler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sc, err := scope.Require(r.Context())
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "")
			return
		}
		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusNotFound, "not_found", "")
			return
		}
		images := r.URL.Query().Get("images") == "1"
		b, err := s.uc.EmailHTML(r.Context(), sc, id, images)
		switch {
		case errors.Is(err, ErrNotFound) || (err == nil && b.HTML == ""):
			httpx.WriteProblem(w, r, http.StatusNotFound, "not_found", "")
			return
		case err != nil:
			logger.ErrorContext(r.Context(), "mail: html body", "error_class", fmt.Sprintf("%T", err))
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", MailFrameCSP(images))
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "private, no-store")
		_, _ = io.WriteString(w, MailFramePage(b))
	})
}

type problem struct {
	status int
	body   apicommon.Problem
}

// errProblem maps domain errors to problems with stable codes (error.<code> in the UI).
func errProblem(err error) (problem, bool) {
	p := func(status int, code, detail string) (problem, bool) {
		return problem{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound), errors.Is(err, actions.ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may change this")
	case errors.Is(err, ErrNotConfigured), errors.Is(err, errNoProposer):
		return p(http.StatusServiceUnavailable, "google_not_configured", "Google is not configured on this server")
	case errors.Is(err, ErrLabelNotAllowed):
		return p(http.StatusUnprocessableEntity, "label_not_allowed", "only lh/* labels may be changed")
	case errors.Is(err, actions.ErrConflict):
		return p(http.StatusConflict, "conflict", "")
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrBadCursor), errors.Is(err, actions.ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problem{}, false
}

// failWith turns err into the operation's problem response, or returns it as unexpected.
func failWith[R any](err error, mk func(problem) R) (R, error) {
	if pr, ok := errProblem(err); ok {
		return mk(pr), nil
	}
	var zero R
	return zero, err
}

// ---- Google ----

// GetGoogleAccount implements api.StrictServerInterface.
func (s *Server) GetGoogleAccount(ctx context.Context, _ api.GetGoogleAccountRequestObject) (api.GetGoogleAccountResponseObject, error) {
	mk := func(p problem) api.GetGoogleAccountResponseObject {
		return api.GetGoogleAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	out := api.GetGoogleAccount200JSONResponse{Configured: s.link.Configured(), Capabilities: []api.Capability{}}
	acc, err := s.link.Status(ctx, sc)
	if errors.Is(err, ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return failWith(err, mk)
	}
	out.Linked, out.Email = true, &acc.Email
	st, bs := api.AccountStatus(acc.Status), api.BackfillStatus(acc.BackfillStatus)
	out.Status, out.BackfillStatus, out.BackfillCount, out.LastSyncAt = &st, &bs, &acc.BackfillCount, acc.LastSyncAt
	if acc.LastError != "" {
		out.LastError = &acc.LastError
	}
	for _, c := range grantedCapabilities(acc.Scopes) {
		out.Capabilities = append(out.Capabilities, api.Capability(c))
	}
	return out, nil
}

// DisconnectGoogle implements api.StrictServerInterface.
func (s *Server) DisconnectGoogle(ctx context.Context, _ api.DisconnectGoogleRequestObject) (api.DisconnectGoogleResponseObject, error) {
	mk := func(p problem) api.DisconnectGoogleResponseObject {
		return api.DisconnectGoogledefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	if err := s.link.Disconnect(ctx, sc); err != nil {
		return failWith(err, mk)
	}
	return api.DisconnectGoogle204Response{}, nil
}

// ConnectGoogle implements api.StrictServerInterface.
func (s *Server) ConnectGoogle(ctx context.Context, req api.ConnectGoogleRequestObject) (api.ConnectGoogleResponseObject, error) {
	mk := func(p problem) api.ConnectGoogleResponseObject {
		return api.ConnectGoogledefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	var caps []port.Capability
	for _, part := range strings.Split(req.Params.Scopes, ",") {
		c, ok := ParseCapability(strings.TrimSpace(part))
		if !ok {
			return failWith(fmt.Errorf("%w: scopes", ErrInvalid), mk)
		}
		caps = append(caps, c)
	}
	u, err := s.link.ConnectURL(ctx, sc, caps)
	if err != nil {
		return failWith(err, mk)
	}
	return api.ConnectGoogle302Response{Headers: api.ConnectGoogle302ResponseHeaders{Location: &u}}, nil
}

// settingsPath is where the callback sends the browser back.
const settingsPath = "/settings"

// callbackCode is the stable outcome code the Settings card translates (google_error=<code>).
func callbackCode(err error) string {
	switch {
	case errors.Is(err, ErrBadState):
		return "bad_state"
	case errors.Is(err, ErrStateExpired):
		return "state_expired"
	case errors.Is(err, ErrStateUser):
		return "wrong_user"
	case errors.Is(err, ErrConsentDenied):
		return "denied"
	case errors.Is(err, ErrLinkedToOther):
		return "linked_to_other"
	case errors.Is(err, ErrDifferentAccount):
		return "different_account"
	case errors.Is(err, ErrNotConfigured):
		return "not_configured"
	case errors.Is(err, ErrBadIDToken):
		return "bad_id_token"
	}
	return "failed"
}

// GoogleCallback implements api.StrictServerInterface. It always redirects: the browser arrives
// here from Google, so a JSON problem would strand the user on a blank page.
func (s *Server) GoogleCallback(ctx context.Context, req api.GoogleCallbackRequestObject) (api.GoogleCallbackResponseObject, error) {
	redirect := func(q url.Values) (api.GoogleCallbackResponseObject, error) {
		loc := settingsPath + "?" + q.Encode()
		return api.GoogleCallback302Response{Headers: api.GoogleCallback302ResponseHeaders{Location: &loc}}, nil
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return redirect(url.Values{"google_error": {"unauthenticated"}})
	}
	p := req.Params
	res, err := s.link.Callback(ctx, sc, deref(p.Code), deref(p.State), deref(p.Error))
	if err != nil {
		code := callbackCode(err)
		if code == "failed" {
			s.logger.WarnContext(ctx, "mail: google link failed", "error", err.Error())
		}
		return redirect(url.Values{"google_error": {code}})
	}
	q := url.Values{"google": {"linked"}}
	if len(res.Missing) > 0 {
		missing := make([]string, len(res.Missing))
		for i, c := range res.Missing {
			missing[i] = string(c)
		}
		q = url.Values{"google": {"partial"}, "missing": {strings.Join(missing, ",")}}
	}
	return redirect(q)
}

// SyncGoogle implements api.StrictServerInterface.
func (s *Server) SyncGoogle(ctx context.Context, _ api.SyncGoogleRequestObject) (api.SyncGoogleResponseObject, error) {
	mk := func(p problem) api.SyncGoogleResponseObject {
		return api.SyncGoogledefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	if err := s.uc.SyncNow(ctx, sc); err != nil {
		return failWith(err, mk)
	}
	return api.SyncGoogle202Response{}, nil
}

// ---- inbox ----

// GetMailSummary implements api.StrictServerInterface.
func (s *Server) GetMailSummary(ctx context.Context, _ api.GetMailSummaryRequestObject) (api.GetMailSummaryResponseObject, error) {
	mk := func(p problem) api.GetMailSummaryResponseObject {
		return api.GetMailSummarydefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	c, err := s.uc.Counts(ctx, sc)
	if err != nil {
		return failWith(err, mk)
	}
	return api.GetMailSummary200JSONResponse{Triage: c.Triage, Receipts: c.Receipts, Orders: c.Orders,
		Offers: c.Offers, Invoices: c.Invoices}, nil
}

func limitOf(l *apicommon.Limit) (int, error) {
	if l == nil {
		return 0, nil
	}
	if *l < 1 || *l > 500 {
		return 0, fmt.Errorf("%w: limit", ErrInvalid)
	}
	return int(*l), nil
}

func viewOf(v *api.EmailView) (View, error) {
	view := ViewTriage
	if v != nil {
		view = View(*v)
	}
	if view != ViewTriage && view != ViewAll {
		return "", fmt.Errorf("%w: view", ErrInvalid)
	}
	return view, nil
}

// dateOf is an optional date parameter; zero when absent.
func dateOf(d *openapi_types.Date) time.Time {
	if d == nil {
		return time.Time{}
	}
	return d.Time
}

func monthList(ms []MonthCount) api.MonthList {
	out := api.MonthList{Items: make([]api.MonthCount, len(ms))}
	for i, m := range ms {
		out.Items[i] = api.MonthCount{Month: m.Month, Count: m.Count}
	}
	return out
}

// ListEmailMonths implements api.StrictServerInterface.
func (s *Server) ListEmailMonths(ctx context.Context, req api.ListEmailMonthsRequestObject) (api.ListEmailMonthsResponseObject, error) {
	mk := func(p problem) api.ListEmailMonthsResponseObject {
		return api.ListEmailMonthsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	view, err := viewOf(req.Params.View)
	if err != nil {
		return failWith(err, mk)
	}
	ms, err := s.uc.EmailMonths(ctx, sc, view)
	if err != nil {
		return failWith(err, mk)
	}
	return api.ListEmailMonths200JSONResponse(monthList(ms)), nil
}

// ListExtractionMonths implements api.StrictServerInterface.
func (s *Server) ListExtractionMonths(ctx context.Context, req api.ListExtractionMonthsRequestObject) (api.ListExtractionMonthsResponseObject, error) {
	mk := func(p problem) api.ListExtractionMonthsResponseObject {
		return api.ListExtractionMonthsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	var f ExtractionFilter
	if req.Params.Kind != nil {
		f.Kind = ExtractionKind(*req.Params.Kind)
	}
	if req.Params.Scope != nil {
		f.Scope = ListScope(*req.Params.Scope)
	}
	ms, err := s.uc.ExtractionMonths(ctx, sc, f)
	if err != nil {
		return failWith(err, mk)
	}
	return api.ListExtractionMonths200JSONResponse(monthList(ms)), nil
}

// ListEmails implements api.StrictServerInterface.
func (s *Server) ListEmails(ctx context.Context, req api.ListEmailsRequestObject) (api.ListEmailsResponseObject, error) {
	mk := func(p problem) api.ListEmailsResponseObject {
		return api.ListEmailsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	view, err := viewOf(req.Params.View)
	if err != nil {
		return failWith(err, mk)
	}
	limit, err := limitOf(req.Params.Limit)
	if err != nil {
		return failWith(err, mk)
	}
	page, err := s.uc.ListEmails(ctx, sc, view, deref(req.Params.Cursor), dateOf(req.Params.Before), limit)
	if err != nil {
		return failWith(err, mk)
	}
	out := api.ListEmails200JSONResponse{Items: make([]api.EmailSummary, len(page.Items))}
	for i, e := range page.Items {
		out.Items[i] = emailSummary(e, sc)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return out, nil
}

// GetEmail implements api.StrictServerInterface.
func (s *Server) GetEmail(ctx context.Context, req api.GetEmailRequestObject) (api.GetEmailResponseObject, error) {
	mk := func(p problem) api.GetEmailResponseObject {
		return api.GetEmaildefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	e, err := s.uc.GetEmail(ctx, sc, req.Id)
	if err != nil {
		return failWith(err, mk)
	}
	return api.GetEmail200JSONResponse(emailDetail(e, sc)), nil
}

// SetEmailDone implements api.StrictServerInterface.
func (s *Server) SetEmailDone(ctx context.Context, req api.SetEmailDoneRequestObject) (api.SetEmailDoneResponseObject, error) {
	mk := func(p problem) api.SetEmailDoneResponseObject {
		return api.SetEmailDonedefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	if req.Body == nil {
		return failWith(fmt.Errorf("%w: body", ErrInvalid), mk)
	}
	e, err := s.uc.SetDone(ctx, sc, req.Id, req.Body.Done)
	if err != nil {
		return failWith(err, mk)
	}
	return api.SetEmailDone200JSONResponse(emailDetail(e, sc)), nil
}

// RequestEmailAction implements api.StrictServerInterface.
func (s *Server) RequestEmailAction(ctx context.Context, req api.RequestEmailActionRequestObject) (api.RequestEmailActionResponseObject, error) {
	mk := func(p problem) api.RequestEmailActionResponseObject {
		return api.RequestEmailActiondefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	if req.Body == nil {
		return failWith(fmt.Errorf("%w: body", ErrInvalid), mk)
	}
	r, err := actionRequest(string(req.Body.Kind), derefSlice(req.Body.Add), derefSlice(req.Body.Remove),
		req.Body.Approve != nil && *req.Body.Approve)
	if err != nil {
		return failWith(err, mk)
	}
	a, err := s.uc.RequestAction(ctx, sc, req.Id, r)
	if err != nil {
		return failWith(err, mk)
	}
	return api.RequestEmailAction201JSONResponse(mailAction(a)), nil
}

// RevertEmailAction implements api.StrictServerInterface.
func (s *Server) RevertEmailAction(ctx context.Context, req api.RevertEmailActionRequestObject) (api.RevertEmailActionResponseObject, error) {
	mk := func(p problem) api.RevertEmailActionResponseObject {
		return api.RevertEmailActiondefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	if err := s.uc.RevertAction(ctx, sc, req.Id); err != nil {
		return failWith(err, mk)
	}
	return api.RevertEmailAction202Response{}, nil
}

// ListExtractions implements api.StrictServerInterface.
func (s *Server) ListExtractions(ctx context.Context, req api.ListExtractionsRequestObject) (api.ListExtractionsResponseObject, error) {
	mk := func(p problem) api.ListExtractionsResponseObject {
		return api.ListExtractionsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	f := ExtractionFilter{Cursor: deref(req.Params.Cursor), Before: dateOf(req.Params.Before)}
	if req.Params.Kind != nil {
		f.Kind = ExtractionKind(*req.Params.Kind)
	}
	if req.Params.Scope != nil {
		f.Scope = ListScope(*req.Params.Scope)
	}
	if f.Limit, err = limitOf(req.Params.Limit); err != nil {
		return failWith(err, mk)
	}
	page, err := s.uc.ListExtractions(ctx, sc, f)
	if err != nil {
		return failWith(err, mk)
	}
	out := api.ListExtractions200JSONResponse{Items: make([]api.Extraction, len(page.Items))}
	for i, x := range page.Items {
		out.Items[i] = extraction(x, sc)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return out, nil
}

// GetExtraction implements api.StrictServerInterface.
func (s *Server) GetExtraction(ctx context.Context, req api.GetExtractionRequestObject) (api.GetExtractionResponseObject, error) {
	mk := func(p problem) api.GetExtractionResponseObject {
		return api.GetExtractiondefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	x, err := s.uc.GetExtraction(ctx, sc, req.Id)
	if err != nil {
		return failWith(err, mk)
	}
	return api.GetExtraction200JSONResponse(extraction(x, sc)), nil
}

// UpdateExtraction implements api.StrictServerInterface.
func (s *Server) UpdateExtraction(ctx context.Context, req api.UpdateExtractionRequestObject) (api.UpdateExtractionResponseObject, error) {
	mk := func(p problem) api.UpdateExtractionResponseObject {
		return api.UpdateExtractiondefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return failWith(err, mk)
	}
	if req.Body == nil {
		return failWith(fmt.Errorf("%w: body", ErrInvalid), mk)
	}
	x, err := s.uc.ShareExtraction(ctx, sc, req.Id, scope.Visibility(req.Body.Visibility))
	if err != nil {
		return failWith(err, mk)
	}
	return api.UpdateExtraction200JSONResponse(extraction(x, sc)), nil
}

// ---- mapping ----

func emailSummary(e Email, sc scope.Scope) api.EmailSummary {
	out := api.EmailSummary{Id: e.ID, AccountEmail: e.AccountEmail, GmailUrl: gmailURL(e.AccountEmail, e.GmailID),
		FromName: e.FromName, FromAddr: e.FromAddr, Subject: e.Subject, Snippet: e.Snippet, ReceivedAt: e.InternalAt,
		Labels: nonNil(e.Labels), InInbox: e.inInbox(), Done: e.DoneAt != nil, Extractions: make([]api.Extraction, len(e.Extractions))}
	if e.Kind != nil {
		k := api.EmailKind(*e.Kind)
		out.Kind = &k
	}
	if e.ClassifiedBy != nil {
		b := api.EmailSummaryClassifiedBy(*e.ClassifiedBy)
		out.ClassifiedBy = &b
	}
	for i, x := range e.Extractions {
		out.Extractions[i] = extraction(x, sc)
	}
	return out
}

func emailDetail(e Email, sc scope.Scope) api.EmailDetail {
	s := emailSummary(e, sc)
	out := api.EmailDetail{AccountEmail: s.AccountEmail, GmailUrl: s.GmailUrl, FromName: s.FromName, FromAddr: s.FromAddr,
		Subject: s.Subject, Snippet: s.Snippet, ReceivedAt: s.ReceivedAt, Labels: s.Labels, InInbox: s.InInbox,
		Done: s.Done, Extractions: s.Extractions, Id: s.Id, Kind: s.Kind, BodyText: e.BodyText, To: e.ToAddrs,
		LlmModel: e.LLMModel, Attachments: make([]api.Attachment, len(e.Attachments)), Actions: make([]api.MailAction, len(e.Actions))}
	if s.ClassifiedBy != nil {
		b := api.EmailDetailClassifiedBy(*s.ClassifiedBy)
		out.ClassifiedBy = &b
	}
	for i, a := range e.Attachments {
		out.Attachments[i] = api.Attachment{Id: a.ID, Filename: a.Filename, MimeType: a.MIMEType, SizeBytes: a.SizeBytes,
			DocumentId: a.DocumentID}
	}
	for i, a := range e.Actions {
		out.Actions[i] = mailAction(a)
	}
	return out
}

func mailAction(a ActionRef) api.MailAction {
	out := api.MailAction{Id: a.ID, Kind: api.MailActionKind(a.Kind), Status: api.MailActionStatus(a.Status), CreatedAt: a.CreatedAt}
	add, remove := a.labels()
	if len(add) > 0 {
		out.Add = &add
	}
	if len(remove) > 0 {
		out.Remove = &remove
	}
	return out
}

func extraction(x Extraction, sc scope.Scope) api.Extraction {
	out := api.Extraction{Id: x.ID, Kind: api.ExtractionKind(x.Kind), Merchant: x.Merchant, Total: x.Total,
		Currency: x.Currency, OrderRef: x.OrderRef, Items: make([]api.Item, len(x.Items)), DiscountCode: x.DiscountCode,
		DiscountText: x.DiscountText, Visibility: apicommon.Visibility(x.Visibility), IsMine: x.OwnerID == sc.UserID,
		OwnerName: x.OwnerName, LlmModel: x.LLMModel, CreatedAt: x.CreatedAt}
	if x.OccurredOn != nil {
		out.OccurredOn = &openapi_types.Date{Time: *x.OccurredOn}
	}
	if x.ValidUntil != nil {
		out.ValidUntil = &openapi_types.Date{Time: *x.ValidUntil}
	}
	for i, it := range x.Items {
		out.Items[i] = api.Item{Desc: it.Desc, Amount: it.Amount}
		if it.Qty != nil {
			q := float32(*it.Qty)
			out.Items[i].Qty = &q
		}
	}
	if src := x.sourceFor(sc); src != nil {
		out.Source = &api.EmailSource{EmailId: src.EmailID, Subject: src.Subject, From: src.from(),
			ReceivedAt: src.InternalAt, Documents: make([]api.SourceDocument, len(src.Documents))}
		for i, d := range src.Documents {
			out.Source.Documents[i] = api.SourceDocument{Id: d.ID, Filename: d.Filename}
		}
	}
	return out
}
