package identity

import (
	"context"
	"errors"

	identityv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1"
	"github.com/siriusfreak/lifeholder/internal/identity/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The first-run setup RPCs (setup.go): RPC only, no REST twin, over Service's use cases, reached through the REST
// server RPCServer adapts as the administration RPCs are (invites_rpc.go).

// SetupCases is the part of Service the setup RPCs need.
type SetupCases interface {
	GetSetup(ctx context.Context, sc scope.Scope) (Setup, error)
	CompleteSetup(ctx context.Context, sc scope.Scope, in SetupChoice) (SetupResult, error)
}

var _ SetupCases = (*Service)(nil)

func (s *RPCServer) setupCases(ctx context.Context) (SetupCases, scope.Scope, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, scope.Scope{}, apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	}
	if srv, ok := s.rest.(*Server); ok {
		if c, ok := srv.profiles.(SetupCases); ok {
			return c, sc, nil
		}
	}
	return nil, sc, apperr.New(commonv1.AppError_APP_ERROR_UNAVAILABLE, "the first-run setup is not available")
}

func setupError(err error) error {
	if errors.Is(err, ErrSetupClosed) {
		return apperr.Conflict.WithMessage("no first-run setup is pending").WithCause(err)
	}
	return adminError(err)
}

func setupProto(v Setup) *identityv1.Setup {
	out := &identityv1.Setup{Pending: v.Pending, CanComplete: v.CanComplete, EnabledPacks: v.Enabled, Restarts: v.Restarts,
		Country: v.Country, Timezone: v.Timezone, Currency: v.Currency}
	for _, p := range v.Packs {
		out.Packs = append(out.Packs, &identityv1.SetupPack{Id: p.ID, Country: p.Country, Region: p.Region,
			Timezone: p.Timezone, Currency: p.Currency})
	}
	return out
}

// GetSetup implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) GetSetup(ctx context.Context, _ *identityv1.GetSetupRequest) (*identityv1.GetSetupResponse, error) {
	c, sc, err := s.setupCases(ctx)
	if err != nil {
		return nil, err
	}
	v, err := c.GetSetup(ctx, sc)
	if err != nil {
		return nil, setupError(err)
	}
	return &identityv1.GetSetupResponse{Setup: setupProto(v)}, nil
}

// CompleteSetup implements identityv1connect.IdentityServiceHandler.
func (s *RPCServer) CompleteSetup(ctx context.Context, req *identityv1.CompleteSetupRequest) (*identityv1.CompleteSetupResponse, error) {
	c, sc, err := s.setupCases(ctx)
	if err != nil {
		return nil, err
	}
	res, err := c.CompleteSetup(ctx, sc, SetupChoice{Pack: req.GetPack(), Country: req.GetCountry(),
		Timezone: req.GetTimezone(), Currency: req.GetCurrency()})
	if err != nil {
		return nil, setupError(err)
	}
	// The profile as GetMe answers it first: the bridge fills the whole message.
	out, err := restbridge.Answer(api.GetMe200JSONResponse(toAPI(res.Me)), nil, "me", &identityv1.CompleteSetupResponse{})
	if err != nil {
		return nil, err
	}
	out.Setup, out.RestartNeeded, out.Restarting = setupProto(res.Setup), res.RestartNeeded, res.Restarting
	return out, nil
}
