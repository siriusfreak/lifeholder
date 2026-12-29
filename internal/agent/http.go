package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/agent/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Available() bool
	ModelID() string
	WebSearchEnabled() bool
	CreateSession(ctx context.Context, sc scope.Scope, title string) (Session, error)
	ListSessions(ctx context.Context, sc scope.Scope) ([]Session, error)
	RenameSession(ctx context.Context, sc scope.Scope, id uuid.UUID, title string) (Session, error)
	DeleteSession(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Messages(ctx context.Context, sc scope.Scope, id uuid.UUID) (Session, []View, error)
	Send(ctx context.Context, sc scope.Scope, sessionID uuid.UUID, text string) (<-chan Frame, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// maxBody bounds JSON request bodies: a message of 8000 runes is at most 32 KiB of UTF-8.
const maxBody = 64 << 10

// Heartbeat keeps proxies from closing a stream while a slow tool runs.
const Heartbeat = 15 * time.Second

// Mount registers the agent routes under /api on mux behind mw: the generated JSON API and the
// hand-written streaming turn endpoint.
func Mount(mux *http.ServeMux, mw httpx.Chain, uc UseCases, logger *slog.Logger, heartbeat time.Duration) {
	limited := mw.Append(httpx.MaxBody(maxBody))
	strict := api.NewStrictHandlerWithOptions(NewServer(uc), nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{limited.Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
	mux.Handle("POST /api/agent/sessions/{id}/messages", limited.Then(&streamHandler{uc: uc, logger: logger, heartbeat: heartbeat}))
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

// errProblem maps domain errors to problems with stable codes the UI translates; ok is false for
// unexpected errors (500, logged).
func errProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrBusy):
		return p(http.StatusConflict, "chat_busy", "a reply is still being written in this conversation")
	case errors.Is(err, ErrUnavailable):
		return p(http.StatusServiceUnavailable, "llm_unavailable", "no language model is configured")
	}
	return problemResponse{}, false
}

// GetAgentInfo implements api.StrictServerInterface.
func (s *Server) GetAgentInfo(ctx context.Context, _ api.GetAgentInfoRequestObject) (api.GetAgentInfoResponseObject, error) {
	if _, err := scope.Require(ctx); err != nil {
		pr, _ := errProblem(err)
		return api.GetAgentInfodefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return api.GetAgentInfo200JSONResponse{Available: s.uc.Available(), Model: s.uc.ModelID(), WebSearch: s.uc.WebSearchEnabled()}, nil
}

// ListSessions implements api.StrictServerInterface.
func (s *Server) ListSessions(ctx context.Context, _ api.ListSessionsRequestObject) (api.ListSessionsResponseObject, error) {
	fail := func(err error) (api.ListSessionsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListSessionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	sessions, err := s.uc.ListSessions(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := api.ListSessions200JSONResponse{Items: make([]api.Session, len(sessions))}
	for i, ss := range sessions {
		out.Items[i] = sessionAPI(ss)
	}
	return out, nil
}

// CreateSession implements api.StrictServerInterface.
func (s *Server) CreateSession(ctx context.Context, req api.CreateSessionRequestObject) (api.CreateSessionResponseObject, error) {
	fail := func(err error) (api.CreateSessionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.CreateSessiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	title := ""
	if req.Body != nil && req.Body.Title != nil {
		title = *req.Body.Title
	}
	ss, err := s.uc.CreateSession(ctx, sc, title)
	if err != nil {
		return fail(err)
	}
	return api.CreateSession201JSONResponse(sessionAPI(ss)), nil
}

// RenameSession implements api.StrictServerInterface.
func (s *Server) RenameSession(ctx context.Context, req api.RenameSessionRequestObject) (api.RenameSessionResponseObject, error) {
	fail := func(err error) (api.RenameSessionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.RenameSessiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(errors.Join(ErrInvalid, errors.New("body")))
	}
	ss, err := s.uc.RenameSession(ctx, sc, req.Id, req.Body.Title)
	if err != nil {
		return fail(err)
	}
	return api.RenameSession200JSONResponse(sessionAPI(ss)), nil
}

// DeleteSession implements api.StrictServerInterface.
func (s *Server) DeleteSession(ctx context.Context, req api.DeleteSessionRequestObject) (api.DeleteSessionResponseObject, error) {
	fail := func(err error) (api.DeleteSessionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DeleteSessiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.DeleteSession(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteSession204Response{}, nil
}

// ListMessages implements api.StrictServerInterface.
func (s *Server) ListMessages(ctx context.Context, req api.ListMessagesRequestObject) (api.ListMessagesResponseObject, error) {
	fail := func(err error) (api.ListMessagesResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListMessagesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ss, views, err := s.uc.Messages(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := api.ListMessages200JSONResponse{Session: sessionAPI(ss), Items: make([]api.Message, len(views))}
	for i, v := range views {
		out.Items[i] = messageAPI(v)
	}
	return out, nil
}

func sessionAPI(s Session) api.Session {
	return api.Session{Id: s.ID, Title: s.Title, CreatedAt: s.CreatedAt, LastMessageAt: s.LastMessageAt}
}

func messageAPI(v View) api.Message {
	m := api.Message{Id: v.ID, Seq: v.Seq, Role: api.MessageRole(v.Role), Content: v.Content, Status: api.MessageStatus(v.Status),
		CreatedAt: v.CreatedAt, ToolCalls: make([]api.ToolCall, len(v.ToolCalls)), Refs: make([]api.Ref, len(v.Refs)),
		Proposals: make([]api.ProposalCard, len(v.Proposals))}
	if m.Status == "" {
		m.Status = api.MessageStatus(StatusComplete)
	}
	if v.ErrorCode != "" {
		m.ErrorCode = &v.ErrorCode
	}
	if v.Model != "" {
		m.Model = &v.Model
	}
	for i, tc := range v.ToolCalls {
		m.ToolCalls[i] = toolCallAPI(tc)
	}
	for i, r := range v.Refs {
		m.Refs[i] = api.Ref{Id: r.ID, Kind: r.Kind, Title: r.Title, Url: r.URL, Visibility: apicommon.Visibility(r.Visibility)}
	}
	for i, p := range v.Proposals {
		m.Proposals[i] = proposalAPI(p)
	}
	return m
}

func toolCallAPI(tc ToolCall) api.ToolCall {
	out := api.ToolCall{Id: tc.ID, Name: tc.Name, Ok: tc.OK}
	if tc.Label != "" {
		out.Label = &tc.Label
	}
	return out
}

func proposalAPI(p Proposal) api.ProposalCard {
	out := api.ProposalCard{Id: p.ID, Status: api.ProposalCardStatus(p.Status)}
	if p.Status == "" {
		out.Status = "unknown"
	}
	if p.Summary != "" {
		out.Summary = &p.Summary
	}
	if p.Kind != "" {
		out.Kind = &p.Kind
	}
	var params map[string]any
	if len(p.Params) > 0 && json.Unmarshal(p.Params, &params) == nil {
		out.Params = &params
	}
	return out
}

// turnRequest is the streaming endpoint's body (api/agent.yaml TurnRequest).
type turnRequest struct {
	Content string `json:"content"`
}

// streamHandler serves POST /api/agent/sessions/{id}/messages as text/event-stream.
type streamHandler struct {
	uc        UseCases
	logger    *slog.Logger
	heartbeat time.Duration
}

func (h *streamHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sc, ok := httpx.RequireScope(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "bad_request", "invalid session id")
		return
	}
	var body turnRequest
	if err := httpx.DecodeJSON(w, r, &body); err != nil {
		httpx.RequestError(w, r, err)
		return
	}
	frames, err := h.uc.Send(r.Context(), sc, id, body.Content)
	if err != nil {
		if pr, ok := errProblem(err); ok {
			httpx.WriteProblemValue(w, r, pr.body)
			return
		}
		h.logger.ErrorContext(r.Context(), "agent: turn failed to start", "error", err)
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
		return
	}
	sse, err := httpx.NewSSE(w)
	if err != nil {
		drain(frames)
		return
	}
	tick := time.NewTicker(h.heartbeat)
	defer tick.Stop()
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				return
			}
			if err := sse.Send(frameSSE(f)); err != nil {
				// The client is gone; its context ends the turn, which stores what it has.
				drain(frames)
				return
			}
		case <-tick.C:
			if err := sse.Comment("ping"); err != nil {
				drain(frames)
				return
			}
		}
	}
}

// drain consumes the rest of a turn so its goroutine can finish storing the answer.
func drain(frames <-chan Frame) {
	for range frames {
	}
}

// frameSSE turns a frame into an SSE event named after its type (api/agent.yaml).
func frameSSE(f Frame) httpx.Event {
	e := httpx.Event{Event: string(f.Type)}
	switch f.Type {
	case FrameDelta:
		e.Data = struct {
			Text string `json:"text"`
		}{f.Text}
	case FrameToolCall, FrameToolResult:
		e.Data = toolCallAPI(*f.Tool)
	case FrameProposal:
		e.Data = proposalAPI(Proposal{ProposalRef: *f.Proposal, Status: "proposed"})
	case FrameUserMessage, FrameDone:
		e.Data = messageAPI(*f.View)
	}
	return e
}
