package invest

import (
	"context"
	"fmt"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/invest/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// GetIBKRConnection implements api.StrictServerInterface.
func (s *Server) GetIBKRConnection(ctx context.Context, _ api.GetIBKRConnectionRequestObject) (api.GetIBKRConnectionResponseObject, error) {
	fail := func(err error) (api.GetIBKRConnectionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetIBKRConnectiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	cs, err := s.uc.IBKRConnections(ctx, sc)
	if err != nil {
		return fail(err)
	}
	return api.GetIBKRConnection200JSONResponse(s.overviewAPI(cs)), nil
}

// AddIBKRConnection implements api.StrictServerInterface.
func (s *Server) AddIBKRConnection(ctx context.Context, req api.AddIBKRConnectionRequestObject) (api.AddIBKRConnectionResponseObject, error) {
	fail := func(err error) (api.AddIBKRConnectionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.AddIBKRConnectiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil || req.Body.Token == nil {
		return fail(fmt.Errorf("%w: token and query id", ErrInvalid))
	}
	c, err := s.uc.AddIBKR(ctx, sc, deref(req.Body.Label), *req.Body.Token, req.Body.QueryId)
	if err != nil {
		return fail(err)
	}
	return api.AddIBKRConnection201JSONResponse(connectionItemAPI(c)), nil
}

// UpdateIBKRConnection implements api.StrictServerInterface.
func (s *Server) UpdateIBKRConnection(ctx context.Context, req api.UpdateIBKRConnectionRequestObject) (api.UpdateIBKRConnectionResponseObject, error) {
	fail := func(err error) (api.UpdateIBKRConnectionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.UpdateIBKRConnectiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	c, err := s.uc.UpdateIBKR(ctx, sc, req.Id, IBKRPatch{Label: req.Body.Label, Token: req.Body.Token, QueryID: req.Body.QueryId})
	if err != nil {
		return fail(err)
	}
	return api.UpdateIBKRConnection200JSONResponse(connectionItemAPI(c)), nil
}

// DeleteIBKRConnection implements api.StrictServerInterface.
func (s *Server) DeleteIBKRConnection(ctx context.Context, req api.DeleteIBKRConnectionRequestObject) (api.DeleteIBKRConnectionResponseObject, error) {
	fail := func(err error) (api.DeleteIBKRConnectionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DeleteIBKRConnectiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.DeleteIBKR(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteIBKRConnection204Response{}, nil
}

// SyncIBKRConnection implements api.StrictServerInterface.
func (s *Server) SyncIBKRConnection(ctx context.Context, req api.SyncIBKRConnectionRequestObject) (api.SyncIBKRConnectionResponseObject, error) {
	fail := func(err error) (api.SyncIBKRConnectionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SyncIBKRConnectiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	im, err := s.uc.SyncIBKR(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.SyncIBKRConnection202JSONResponse(importAPI(im, sc)), nil
}

// BackfillIBKRConnection implements api.StrictServerInterface.
func (s *Server) BackfillIBKRConnection(ctx context.Context, req api.BackfillIBKRConnectionRequestObject) (api.BackfillIBKRConnectionResponseObject, error) {
	fail := func(err error) (api.BackfillIBKRConnectionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.BackfillIBKRConnectiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	im, err := s.uc.BackfillIBKR(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.BackfillIBKRConnection202JSONResponse(importAPI(im, sc)), nil
}

// SyncIBKR implements api.StrictServerInterface.
func (s *Server) SyncIBKR(ctx context.Context, _ api.SyncIBKRRequestObject) (api.SyncIBKRResponseObject, error) {
	fail := func(err error) (api.SyncIBKRResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SyncIBKRdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ims, err := s.uc.SyncAllIBKR(ctx, sc)
	if err != nil {
		return fail(err)
	}
	return api.SyncIBKR202JSONResponse(importListAPI(ims, sc)), nil
}

// BackfillIBKR implements api.StrictServerInterface.
func (s *Server) BackfillIBKR(ctx context.Context, _ api.BackfillIBKRRequestObject) (api.BackfillIBKRResponseObject, error) {
	fail := func(err error) (api.BackfillIBKRResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.BackfillIBKRdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ims, err := s.uc.BackfillAllIBKR(ctx, sc)
	if err != nil {
		return fail(err)
	}
	return api.BackfillIBKR202JSONResponse(importListAPI(ims, sc)), nil
}

func importListAPI(ims []Import, sc scope.Scope) api.ImportList {
	out := api.ImportList{Items: make([]api.Import, len(ims))}
	for i, im := range ims {
		out.Items[i] = importAPI(im, sc)
	}
	return out
}

func dateAPI(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func connectionItemAPI(c IBKRConnection) api.IBKRConnectionItem {
	out := api.IBKRConnectionItem{Id: c.ID, Label: c.Label, QueryId: c.QueryID, Status: api.IBKRConnectionItemStatus(c.Status),
		LastSyncAt: c.LastSyncAt, CreatedAt: c.CreatedAt, Accounts: []api.IBKRAccountRef{}}
	from, to := coveredRange(c)
	out.CoveredFrom, out.CoveredTo = dateAPI(from), dateAPI(to)
	if c.ErrorCode != "" {
		code := c.ErrorCode
		out.ErrorCode = &code
	}
	for _, r := range connectionAccounts(c) {
		ref := api.IBKRAccountRef{AccountRef: r.Ref}
		if a := r.Account; a != nil {
			id, label := a.ID, a.Label
			ref.AccountId, ref.Label = &id, &label
		}
		out.Accounts = append(out.Accounts, ref)
	}
	if c.LastRun != nil {
		im := importAPI(*c.LastRun, scope.Scope{UserID: c.OwnerID})
		out.LastRun = &im
	}
	return out
}

// overviewAPI sums the connections up for one-line displays (overviewOf).
func (s *Server) overviewAPI(cs []IBKRConnection) api.IBKRConnection {
	out := api.IBKRConnection{Connected: len(cs) > 0, Schedule: s.schedule, Connections: &[]api.IBKRConnectionItem{}}
	ov := overviewOf(cs)
	if ov.Lead == nil {
		return out
	}
	items := make([]api.IBKRConnectionItem, len(cs))
	for i, c := range cs {
		items[i] = connectionItemAPI(c)
	}
	out.Connections = &items
	item := connectionItemAPI(*ov.Lead)
	q := ov.Lead.QueryID
	st := api.IBKRConnectionStatus(ov.Lead.Status)
	out.QueryId, out.Status, out.ErrorCode, out.LastSyncAt, out.LastRun = &q, &st, item.ErrorCode, ov.Lead.LastSyncAt, item.LastRun
	out.CoveredFrom, out.CoveredTo = dateAPI(ov.From), dateAPI(ov.To)
	return out
}
