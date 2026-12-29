package finance

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// LinkUseCases is what the HTTP layer needs for the review queue of links (review.go).
type LinkUseCases interface {
	LinkSuggestions(ctx context.Context, sc scope.Scope) ([]LinkSuggestion, error)
	ConfirmLink(ctx context.Context, sc scope.Scope, kind LinkKind, a, b uuid.UUID) error
	RejectLink(ctx context.Context, sc scope.Scope, kind LinkKind, a, b uuid.UUID) error
}

// linkProblem maps the review queue's own errors, then the shared ones.
func linkProblem(err error) (problemResponse, bool) {
	if errors.Is(err, ErrAlreadyLinked) {
		return problemResponse{http.StatusConflict, apicommon.NewProblem(http.StatusConflict, "already_linked",
			"one of the bookings is already paired or linked")}, true
	}
	if errors.Is(err, ErrRejectedByOther) {
		return problemResponse{http.StatusConflict, apicommon.NewProblem(http.StatusConflict, "rejected_by_other",
			"the other household member said these are not linked")}, true
	}
	return errProblem(err)
}

func (s *Server) linkUseCases() (LinkUseCases, error) {
	if lu, ok := s.uc.(LinkUseCases); ok {
		return lu, nil
	}
	return nil, ErrNotFound
}

// ListLinkSuggestions implements api.StrictServerInterface.
func (s *Server) ListLinkSuggestions(ctx context.Context, _ api.ListLinkSuggestionsRequestObject) (api.ListLinkSuggestionsResponseObject, error) {
	fail := func(err error) (api.ListLinkSuggestionsResponseObject, error) {
		if pr, ok := linkProblem(err); ok {
			return api.ListLinkSuggestionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	lu, err := s.linkUseCases()
	if err != nil {
		return fail(err)
	}
	items, err := lu.LinkSuggestions(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := make(api.ListLinkSuggestions200JSONResponse, 0, len(items))
	for _, it := range items {
		out = append(out, suggestionToAPI(it))
	}
	return out, nil
}

// ConfirmLink implements api.StrictServerInterface.
func (s *Server) ConfirmLink(ctx context.Context, req api.ConfirmLinkRequestObject) (api.ConfirmLinkResponseObject, error) {
	fail := func(err error) (api.ConfirmLinkResponseObject, error) {
		if pr, ok := linkProblem(err); ok {
			return api.ConfirmLinkdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	lu, err := s.linkUseCases()
	if err != nil {
		return fail(err)
	}
	if req.Body == nil || !LinkKind(req.Body.Kind).Valid() {
		return fail(fmt.Errorf("%w: kind", ErrInvalid))
	}
	if err := lu.ConfirmLink(ctx, sc, LinkKind(req.Body.Kind), req.Body.AId, req.Body.BId); err != nil {
		return fail(err)
	}
	return api.ConfirmLink204Response{}, nil
}

// RejectLink implements api.StrictServerInterface.
func (s *Server) RejectLink(ctx context.Context, req api.RejectLinkRequestObject) (api.RejectLinkResponseObject, error) {
	fail := func(err error) (api.RejectLinkResponseObject, error) {
		if pr, ok := linkProblem(err); ok {
			return api.RejectLinkdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	lu, err := s.linkUseCases()
	if err != nil {
		return fail(err)
	}
	if req.Body == nil || !LinkKind(req.Body.Kind).Valid() {
		return fail(fmt.Errorf("%w: kind", ErrInvalid))
	}
	if err := lu.RejectLink(ctx, sc, LinkKind(req.Body.Kind), req.Body.AId, req.Body.BId); err != nil {
		return fail(err)
	}
	return api.RejectLink204Response{}, nil
}

func briefToAPI(b TxBrief) api.TxBrief {
	return api.TxBrief{Id: b.ID, AccountId: b.AccountID, AccountName: b.AccountName,
		BookingDate: openapi_types.Date{Time: b.Date}, Amount: apicommon.NewMoney(b.Amount, b.Currency), Name: b.Name,
		Source: api.TxBriefSource(b.Source), Shared: b.Shared}
}

func suggestionToAPI(l LinkSuggestion) api.LinkSuggestion {
	out := api.LinkSuggestion{Kind: api.LinkKind(l.Kind), Reason: api.LinkSuggestionReason(l.Reason),
		Confidence: l.Confidence, A: briefToAPI(l.A)}
	if l.Kind != LinkBroker && l.PairKind != "" {
		k := api.PairKind(l.PairKind)
		out.PairKind = &k
	}
	if l.B != nil {
		b := briefToAPI(*l.B)
		out.B = &b
	}
	if e := l.Event; e != nil {
		out.Event = &api.BrokerBrief{Id: e.ID, AccountId: e.AccountID, Broker: api.BrokerBriefBroker(e.Broker),
			AccountLabel: e.AccountLabel, Date: openapi_types.Date{Time: e.Date}, Amount: apicommon.NewMoney(e.Amount, e.Currency),
			Description: e.Description}
	}
	return out
}

func brokerLinkToAPI(l *TxBrokerLink) *api.TxBrokerLink {
	if l == nil {
		return nil
	}
	out := &api.TxBrokerLink{Id: l.ID, EventId: l.EventID, Manual: l.Manual}
	if l.Broker != "" {
		b := api.TxBrokerLinkBroker(l.Broker)
		out.Broker = &b
		out.AccountLabel = &l.AccountLabel
	}
	if l.Date != nil {
		out.Date = &openapi_types.Date{Time: *l.Date}
		m := apicommon.NewMoney(l.Amount, l.Currency)
		out.Amount = &m
	}
	return out
}
