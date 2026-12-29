package mcp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/mcp/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Create(ctx context.Context, sc scope.Scope, name string, access Access) (Token, string, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Token, error)
	List(ctx context.Context, sc scope.Scope) ([]Token, error)
	Revoke(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

// Server implements the generated strict server.
type Server struct {
	uc     UseCases
	tools  Tools
	ops    Tools
	policy Policy
	// oauthClient is the OAuth client MCP clients sign in with, empty while OAuth is off (§9.70).
	oauthClient func() string
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases, tools, ops Tools, policy Policy) *Server {
	return &Server{uc: uc, tools: tools, ops: ops, policy: policy, oauthClient: func() string { return "" }}
}

// WithOAuthClient reports the OAuth client id in the token list (read per request: OAuth is
// enabled after the routes are built).
func (s *Server) WithOAuthClient(f func() string) *Server {
	s.oauthClient = f
	return s
}

const maxBody = 4 << 10

// Mount registers the token routes under /api on mux behind mw plus a body limit.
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
}

// problem maps domain errors to problems with stable codes the UI translates; ok is false for
// unexpected errors (500, logged).
func problem(err error) (int, apicommon.Problem, bool) {
	p := func(status int, code, detail string) (int, apicommon.Problem, bool) {
		return status, apicommon.NewProblem(status, code, detail), true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrTooMany):
		return p(http.StatusConflict, "mcp_too_many_tokens", "revoke a token first")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

func toAPI(t Token) api.McpToken {
	out := api.McpToken{Id: t.ID, Kind: api.Personal, Name: t.Name, Hint: t.Hint, AllowMail: t.AllowMail, AllowWrite: t.AllowWrite,
		Scopes: t.Scopes, Mode: api.McpTokenMode(t.Mode), CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt, RevokedAt: t.RevokedAt}
	if out.Scopes == nil {
		out.Scopes = []string{}
	}
	out.Mask = []string{}
	if t.Mask != nil {
		out.Mask = t.Mask
	}
	if t.Kind == KindOAuth {
		out.Kind, out.ClientId = api.Oauth, &t.ClientID
	}
	return out
}

// ListMcpTokens implements api.StrictServerInterface.
func (s *Server) ListMcpTokens(ctx context.Context, _ api.ListMcpTokensRequestObject) (api.ListMcpTokensResponseObject, error) {
	fail := func(err error) (api.ListMcpTokensResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.ListMcpTokensdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ts, err := s.uc.List(ctx, sc)
	if err != nil {
		return fail(err)
	}
	plain, mail, write := ToolNames(s.tools, s.ops, s.policy)
	out := api.ListMcpTokens200JSONResponse{Items: make([]api.McpToken, len(ts)), Path: Path, Tools: plain, MailTools: mail,
		WriteTools: write}
	for i, t := range ts {
		out.Items[i] = toAPI(t)
	}
	if c := s.oauthClient(); c != "" {
		out.OauthClientId = &c
	}
	return out, nil
}

// CreateMcpToken implements api.StrictServerInterface.
func (s *Server) CreateMcpToken(ctx context.Context, req api.CreateMcpTokenRequestObject) (api.CreateMcpTokenResponseObject, error) {
	fail := func(err error) (api.CreateMcpTokenResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.CreateMcpTokendefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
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
	access := Access{Mail: req.Body.AllowMail != nil && *req.Body.AllowMail,
		Write: req.Body.AllowWrite != nil && *req.Body.AllowWrite}
	if req.Body.Scopes != nil && len(*req.Body.Scopes) > 0 {
		access.Scopes = *req.Body.Scopes
	}
	if req.Body.Mode != nil {
		access.Mode = string(*req.Body.Mode)
	}
	if req.Body.Masking != nil {
		access.Mask = maskOf(*req.Body.Masking)
	}
	t, secret, err := s.uc.Create(ctx, sc, req.Body.Name, access)
	if err != nil {
		return fail(err)
	}
	return api.CreateMcpToken201JSONResponse{Token: toAPI(t), Secret: secret}, nil
}

// UpdateMcpToken implements api.StrictServerInterface: the owner changes a token's access, or
// blocks and re-enables an OAuth client.
func (s *Server) UpdateMcpToken(ctx context.Context, req api.UpdateMcpTokenRequestObject) (api.UpdateMcpTokenResponseObject, error) {
	fail := func(err error) (api.UpdateMcpTokenResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.UpdateMcpTokendefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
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
	patch := Patch{AllowWrite: req.Body.AllowWrite, AllowMail: req.Body.AllowMail, Enabled: req.Body.Enabled}
	if req.Body.Scopes != nil && len(*req.Body.Scopes) > 0 {
		patch.Scopes = req.Body.Scopes
	}
	if req.Body.Mode != nil {
		m := string(*req.Body.Mode)
		patch.Mode = &m
	}
	if req.Body.Masking != nil {
		patch.Mask = maskOf(*req.Body.Masking)
	}
	t, err := s.uc.Update(ctx, sc, req.Id, patch)
	if err != nil {
		return fail(err)
	}
	return api.UpdateMcpToken200JSONResponse(toAPI(t)), nil
}

// RevokeMcpToken implements api.StrictServerInterface.
func (s *Server) RevokeMcpToken(ctx context.Context, req api.RevokeMcpTokenRequestObject) (api.RevokeMcpTokenResponseObject, error) {
	fail := func(err error) (api.RevokeMcpTokenResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.RevokeMcpTokendefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.Revoke(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.RevokeMcpToken204Response{}, nil
}

func maskOf(m api.McpTokenMasking) *[]string {
	out := make([]string, len(m.Classes))
	for i, c := range m.Classes {
		out[i] = string(c)
	}
	return &out
}
