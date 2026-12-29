package comments

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/comments/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Inbox(ctx context.Context, sc scope.Scope) (Inbox, error)
	Summary(ctx context.Context, sc scope.Scope) (Summary, error)
	View(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID) (SubjectView, error)
	Post(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID, in PostInput) (Comment, error)
	Request(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID, in RequestInput) (Request, error)
	MarkRead(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID) error
	EditComment(ctx context.Context, sc scope.Scope, id uuid.UUID, in PostInput) (Comment, error)
	DeleteComment(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	CloseRequest(ctx context.Context, sc scope.Scope, id uuid.UUID, status string) (Request, error)
	Resolve(ctx context.Context, sc scope.Scope, threadID uuid.UUID, resolved bool) (Thread, error)
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(32 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

func problem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "forbidden", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func ptrID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func membersToAPI(ms []Member, me uuid.UUID) []api.Member {
	out := make([]api.Member, 0, len(ms))
	for _, m := range ms {
		out = append(out, api.Member{Id: m.ID, Name: m.Name, Me: m.ID == me})
	}
	return out
}

func commentToAPI(c Comment, me uuid.UUID) api.Comment {
	mentions := c.Mentions
	if mentions == nil {
		mentions = []uuid.UUID{}
	}
	return api.Comment{Id: c.ID, ThreadId: c.ThreadID, AuthorId: c.AuthorID, Mine: c.AuthorID == me, Body: c.Body,
		Mentions: mentions, EditedAt: c.EditedAt, CreatedAt: c.CreatedAt}
}

func requestToAPI(q Request, me uuid.UUID) api.Request {
	return api.Request{Id: q.ID, ThreadId: q.ThreadID, Kind: api.RequestKind(q.Kind), AskerId: q.AskerID, AssigneeId: q.AssigneeID,
		CommentId: ptrID(q.CommentID), Status: api.RequestStatus(q.Status), ClosedAt: q.ClosedAt, ClosedBy: ptrID(q.ClosedBy),
		CreatedAt: q.CreatedAt, ForMe: q.AssigneeID == me, Mine: q.AskerID == me}
}

func requestsToAPI(qs []Request, me uuid.UUID) []api.Request {
	out := make([]api.Request, 0, len(qs))
	for _, q := range qs {
		out = append(out, requestToAPI(q, me))
	}
	return out
}

func headToAPI(t Thread, me uuid.UUID) api.ThreadHead {
	return api.ThreadHead{Id: t.ID, Visibility: apicommon.Visibility(t.Visibility), ResolvedAt: t.ResolvedAt,
		ResolvedBy: ptrID(t.ResolvedBy), ReadAt: t.ReadAt, Unread: t.Unread, Mine: t.OwnerID == me}
}

func subjectToAPI(s Subject) api.Subject {
	return api.Subject{Kind: api.SubjectKind(s.Kind), Id: s.ID, Title: s.Title, Url: s.URL,
		Visibility: apicommon.Visibility(s.Visibility)}
}

func viewToAPI(v SubjectView, me uuid.UUID) api.SubjectView {
	out := api.SubjectView{Subject: subjectToAPI(v.Subject), Audience: apicommon.Visibility(v.Audience),
		Members: membersToAPI(v.Members, me), Threads: make([]api.Thread, 0, len(v.Threads))}
	for _, t := range v.Threads {
		h := headToAPI(t, me)
		at := api.Thread{Id: h.Id, Visibility: h.Visibility, ResolvedAt: h.ResolvedAt, ResolvedBy: h.ResolvedBy, ReadAt: h.ReadAt,
			Unread: h.Unread, Mine: h.Mine, Active: t.Visibility == v.Audience, Comments: make([]api.Comment, 0, len(t.Comments)),
			Requests: requestsToAPI(t.Requests, me)}
		for _, c := range t.Comments {
			at.Comments = append(at.Comments, commentToAPI(c, me))
		}
		out.Threads = append(out.Threads, at)
	}
	return out
}

func inboxToAPI(in Inbox, me uuid.UUID) api.Inbox {
	out := api.Inbox{Items: make([]api.InboxItem, 0, len(in.Items)), Members: membersToAPI(in.Members, me)}
	for _, it := range in.Items {
		ai := api.InboxItem{Thread: headToAPI(it.Thread, me), Subject: subjectToAPI(it.Subject), Count: it.Count, Unread: it.Unread,
			Mentioned: it.Mentioned, ForMe: requestsToAPI(it.ForMe, me), ByMe: requestsToAPI(it.ByMe, me)}
		if it.Last != nil {
			c := commentToAPI(*it.Last, me)
			ai.Last = &c
		}
		out.Items = append(out.Items, ai)
	}
	return out
}

func postInput(b *api.CommentInput) (PostInput, error) {
	if b == nil {
		return PostInput{}, ErrInvalid
	}
	in := PostInput{Body: b.Body}
	if b.Mentions != nil {
		in.Mentions = append([]uuid.UUID{}, *b.Mentions...)
	}
	return in, nil
}

// GetCommentsInbox implements api.StrictServerInterface.
func (s *Server) GetCommentsInbox(ctx context.Context, _ api.GetCommentsInboxRequestObject) (api.GetCommentsInboxResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in Inbox
		if in, err = s.uc.Inbox(ctx, sc); err == nil {
			return api.GetCommentsInbox200JSONResponse(inboxToAPI(in, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetCommentsInboxdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetCommentsSummary implements api.StrictServerInterface.
func (s *Server) GetCommentsSummary(ctx context.Context, _ api.GetCommentsSummaryRequestObject) (api.GetCommentsSummaryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var sm Summary
		if sm, err = s.uc.Summary(ctx, sc); err == nil {
			return api.GetCommentsSummary200JSONResponse{Threads: sm.Threads, Unread: sm.Unread, ForMe: sm.ForMe,
				Mentioned: sm.Mentioned}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetCommentsSummarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetSubjectComments implements api.StrictServerInterface.
func (s *Server) GetSubjectComments(ctx context.Context, req api.GetSubjectCommentsRequestObject) (api.GetSubjectCommentsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var v SubjectView
		if v, err = s.uc.View(ctx, sc, string(req.Kind), req.Id); err == nil {
			return api.GetSubjectComments200JSONResponse(viewToAPI(v, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetSubjectCommentsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// PostComment implements api.StrictServerInterface.
func (s *Server) PostComment(ctx context.Context, req api.PostCommentRequestObject) (api.PostCommentResponseObject, error) {
	sc, err := scope.Require(ctx)
	var in PostInput
	if err == nil {
		in, err = postInput(req.Body)
	}
	if err == nil {
		var c Comment
		if c, err = s.uc.Post(ctx, sc, string(req.Kind), req.Id, in); err == nil {
			return api.PostComment201JSONResponse(commentToAPI(c, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.PostCommentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// PostCommentRequest implements api.StrictServerInterface.
func (s *Server) PostCommentRequest(ctx context.Context, req api.PostCommentRequestRequestObject) (api.PostCommentRequestResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		in := RequestInput{Kind: string(req.Body.Kind), AssigneeID: req.Body.AssigneeId}
		if req.Body.Body != nil {
			in.Body = *req.Body.Body
		}
		var q Request
		if q, err = s.uc.Request(ctx, sc, string(req.Kind), req.Id, in); err == nil {
			return api.PostCommentRequest201JSONResponse(requestToAPI(q, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.PostCommentRequestdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ReadSubjectComments implements api.StrictServerInterface.
func (s *Server) ReadSubjectComments(ctx context.Context, req api.ReadSubjectCommentsRequestObject) (api.ReadSubjectCommentsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.MarkRead(ctx, sc, string(req.Kind), req.Id); err == nil {
			return api.ReadSubjectComments204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ReadSubjectCommentsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// EditComment implements api.StrictServerInterface.
func (s *Server) EditComment(ctx context.Context, req api.EditCommentRequestObject) (api.EditCommentResponseObject, error) {
	sc, err := scope.Require(ctx)
	var in PostInput
	if err == nil {
		in, err = postInput(req.Body)
	}
	if err == nil {
		var c Comment
		if c, err = s.uc.EditComment(ctx, sc, req.Id, in); err == nil {
			return api.EditComment200JSONResponse(commentToAPI(c, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.EditCommentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteComment implements api.StrictServerInterface.
func (s *Server) DeleteComment(ctx context.Context, req api.DeleteCommentRequestObject) (api.DeleteCommentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteComment(ctx, sc, req.Id); err == nil {
			return api.DeleteComment204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteCommentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CloseCommentRequest implements api.StrictServerInterface.
func (s *Server) CloseCommentRequest(ctx context.Context, req api.CloseCommentRequestRequestObject) (api.CloseCommentRequestResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var q Request
		if q, err = s.uc.CloseRequest(ctx, sc, req.Id, string(req.Body.Status)); err == nil {
			return api.CloseCommentRequest200JSONResponse(requestToAPI(q, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CloseCommentRequestdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ResolveCommentThread implements api.StrictServerInterface.
func (s *Server) ResolveCommentThread(ctx context.Context, req api.ResolveCommentThreadRequestObject) (api.ResolveCommentThreadResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var t Thread
		if t, err = s.uc.Resolve(ctx, sc, req.Id, req.Body.Resolved); err == nil {
			return api.ResolveCommentThread200JSONResponse(headToAPI(t, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ResolveCommentThreaddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
