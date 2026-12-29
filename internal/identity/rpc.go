package identity

import (
	"context"

	"connectrpc.com/connect/v2"

	identityv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1/identityv1connect"
	"github.com/siriusfreak/lifeholder/internal/identity/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
)

// RPCServer is lifeholder.identity.v1.IdentityService for the web app (ARCH-V2 §7.3, Этап 8),
// generated once from api/identity.yaml and kept by hand. Every RPC fills its REST operation's
// request object, runs the REST handler and answers with what it returned (restbridge), so both
// APIs answer alike, with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ identityv1connect.IdentityServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds IdentityService to server.
func (s *RPCServer) Register(server *connect.Server) {
	identityv1connect.RegisterIdentityServiceHandler(server, s)
}

// GetMe implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) GetMe(ctx context.Context, req *identityv1.GetMeRequest) (*identityv1.GetMeResponse, error) {
	out, err := s.rest.GetMe(ctx, api.GetMeRequestObject{})
	return restbridge.Answer(out, err, "me", &identityv1.GetMeResponse{})
}

// UpdateMe implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) UpdateMe(ctx context.Context, req *identityv1.UpdateMeRequest) (*identityv1.UpdateMeResponse, error) {
	in := api.UpdateMeRequestObject{Body: new(api.UpdateMeJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.UpdateMe(ctx, in)
	return restbridge.Answer(out, err, "me", &identityv1.UpdateMeResponse{})
}

// UpdateHousehold implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) UpdateHousehold(ctx context.Context, req *identityv1.UpdateHouseholdRequest) (*identityv1.UpdateHouseholdResponse, error) {
	in := api.UpdateHouseholdRequestObject{Body: new(api.UpdateHouseholdJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.UpdateHousehold(ctx, in)
	return restbridge.Answer(out, err, "me", &identityv1.UpdateHouseholdResponse{})
}

// GetShellPrefs implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) GetShellPrefs(ctx context.Context, req *identityv1.GetShellPrefsRequest) (*identityv1.GetShellPrefsResponse, error) {
	out, err := s.rest.GetShellPrefs(ctx, api.GetShellPrefsRequestObject{})
	return restbridge.Answer(out, err, "shell_prefs", &identityv1.GetShellPrefsResponse{})
}

// SaveShellPrefs implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) SaveShellPrefs(ctx context.Context, req *identityv1.SaveShellPrefsRequest) (*identityv1.SaveShellPrefsResponse, error) {
	in := api.SaveShellPrefsRequestObject{Body: new(api.SaveShellPrefsJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.SaveShellPrefs(ctx, in)
	return restbridge.Answer(out, err, "shell_prefs", &identityv1.SaveShellPrefsResponse{})
}
