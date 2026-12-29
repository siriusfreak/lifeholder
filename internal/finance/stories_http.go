package finance

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTTP adapter of the stories use cases (stories_api.go).

func (s *Server) storyUseCases() (StoryUseCases, error) {
	if su, ok := s.uc.(StoryUseCases); ok {
		return su, nil
	}
	return nil, ErrNotFound
}

// storyCall resolves the scope and the use cases; problem maps an error to the response.
func storyCall[R any](ctx context.Context, s *Server, problem func(problemResponse) R,
	fn func(sc scope.Scope, su StoryUseCases) (R, error)) (R, error) {
	fail := func(err error) (R, error) {
		if pr, ok := errProblem(err); ok {
			return problem(pr), nil
		}
		var zero R
		return zero, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	su, err := s.storyUseCases()
	if err != nil {
		return fail(err)
	}
	r, err := fn(sc, su)
	if err != nil {
		return fail(err)
	}
	return r, nil
}

func storyToAPI(st Story) api.Story {
	out := api.Story{Id: st.ID, Title: st.Title, Status: api.StoryStatus(st.Status),
		Net: apicommon.NewMoney(st.Net, st.Currency), Shared: st.Shared, ClosedByHand: st.ClosedByHand,
		Members: make([]api.StoryMember, 0, len(st.Members)), Links: make([]api.StoryLink, 0, len(st.Links)),
		Expectations: make([]api.StoryExpectation, 0, len(st.Expectations))}
	if st.Anchor != uuid.Nil {
		a := st.Anchor
		out.AnchorId = &a
	}
	for i, m := range st.Members {
		d := openapi_types.Date{Time: m.Date}
		if i == 0 {
			out.FirstDate = d
		}
		out.LastDate = d
		am := api.StoryMember{Id: m.ID, BookingDate: d, Amount: apicommon.NewMoney(m.Amount, m.Currency),
			AccountName: m.AccountName, Name: m.Name, Role: api.StoryMemberRole(m.Role), PersonNamed: m.PersonNamed,
			IsMine: m.Mine, Shared: m.Shared}
		if m.Person != "" {
			p := m.Person
			am.Person = &p
		}
		out.Members = append(out.Members, am)
	}
	for _, l := range st.Links {
		out.Links = append(out.Links, api.StoryLink{FromId: l.From, ToId: l.To, Role: api.StoryRole(l.Role), Manual: l.Manual,
			Confidence: l.Confidence})
	}
	for _, e := range st.Expectations {
		x := api.StoryExpectation{Kind: api.StoryExpectationKind(e.Kind), Amount: apicommon.NewMoney(e.Amount, st.Currency),
			Counterparty: e.Counterparty, Manual: e.Manual, Overdue: e.Overdue}
		if !e.Since.IsZero() {
			x.Since = &openapi_types.Date{Time: e.Since}
		}
		out.Expectations = append(out.Expectations, x)
	}
	return out
}

func txStoryToAPI(ts TxStory) api.TxStory {
	out := api.TxStory{CanEdit: ts.CanEdit, Candidates: make([]api.StoryCandidate, 0, len(ts.Candidates))}
	if ts.Story != nil {
		st := storyToAPI(*ts.Story)
		out.Story = &st
	}
	for _, c := range ts.Candidates {
		out.Candidates = append(out.Candidates, api.StoryCandidate{Role: api.StoryRole(c.Role), Confidence: c.Confidence,
			FromId: c.From, ToId: c.To, Tx: briefToAPI(c.Tx)})
	}
	return out
}

// ListStories implements api.StrictServerInterface.
func (s *Server) ListStories(ctx context.Context, req api.ListStoriesRequestObject) (api.ListStoriesResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.ListStoriesResponseObject {
		return api.ListStoriesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.ListStoriesResponseObject, error) {
		var status StoryStatus
		if req.Params.Status != nil {
			status = StoryStatus(*req.Params.Status)
		}
		list, err := su.ListStories(ctx, sc, status)
		if err != nil {
			return nil, err
		}
		out := make(api.ListStories200JSONResponse, 0, len(list))
		for _, st := range list {
			out = append(out, storyToAPI(st))
		}
		return out, nil
	})
}

// GetTransactionStory implements api.StrictServerInterface.
func (s *Server) GetTransactionStory(ctx context.Context, req api.GetTransactionStoryRequestObject) (api.GetTransactionStoryResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.GetTransactionStoryResponseObject {
		return api.GetTransactionStorydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.GetTransactionStoryResponseObject, error) {
		ts, err := su.TransactionStory(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.GetTransactionStory200JSONResponse(txStoryToAPI(ts)), nil
	})
}

// parseStoryAmount reads «58,40» or «58.40» (empty: none).
func parseStoryAmount(p *string) (decimal.Decimal, error) {
	if p == nil || strings.TrimSpace(*p) == "" {
		return decimal.Zero, nil
	}
	d, err := decimal.NewFromString(strings.Replace(strings.TrimSpace(*p), ",", ".", 1))
	if err != nil || d.Sign() <= 0 {
		return decimal.Zero, fmt.Errorf("%w: amount", ErrInvalid)
	}
	return d, nil
}

// SetStoryExpectation implements api.StrictServerInterface.
func (s *Server) SetStoryExpectation(ctx context.Context, req api.SetStoryExpectationRequestObject) (api.SetStoryExpectationResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.SetStoryExpectationResponseObject {
		return api.SetStoryExpectationdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.SetStoryExpectationResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		amount, err := parseStoryAmount(req.Body.Amount)
		if err != nil {
			return nil, err
		}
		in := StoryExpectationInput{Kind: string(req.Body.Kind), Amount: amount}
		if req.Body.Counterparty != nil {
			in.Counterparty = *req.Body.Counterparty
		}
		if req.Body.Note != nil {
			in.Note = *req.Body.Note
		}
		ts, err := su.SetStoryExpectation(ctx, sc, req.Id, in)
		if err != nil {
			return nil, err
		}
		return api.SetStoryExpectation200JSONResponse(txStoryToAPI(ts)), nil
	})
}

// ClearStoryExpectation implements api.StrictServerInterface.
func (s *Server) ClearStoryExpectation(ctx context.Context, req api.ClearStoryExpectationRequestObject) (api.ClearStoryExpectationResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.ClearStoryExpectationResponseObject {
		return api.ClearStoryExpectationdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.ClearStoryExpectationResponseObject, error) {
		ts, err := su.ClearStoryExpectation(ctx, sc, req.Id, string(req.Params.Kind))
		if err != nil {
			return nil, err
		}
		return api.ClearStoryExpectation200JSONResponse(txStoryToAPI(ts)), nil
	})
}

// CloseStory implements api.StrictServerInterface.
func (s *Server) CloseStory(ctx context.Context, req api.CloseStoryRequestObject) (api.CloseStoryResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.CloseStoryResponseObject {
		return api.CloseStorydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.CloseStoryResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		ts, err := su.CloseStory(ctx, sc, req.Id, req.Body.Closed)
		if err != nil {
			return nil, err
		}
		return api.CloseStory200JSONResponse(txStoryToAPI(ts)), nil
	})
}

// LinkStory implements api.StrictServerInterface.
func (s *Server) LinkStory(ctx context.Context, req api.LinkStoryRequestObject) (api.LinkStoryResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.LinkStoryResponseObject {
		return api.LinkStorydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.LinkStoryResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		role := ""
		if req.Body.Role != nil {
			role = string(*req.Body.Role)
		}
		ts, err := su.LinkStoryTxs(ctx, sc, req.Body.AId, req.Body.BId, role)
		if err != nil {
			return nil, err
		}
		return api.LinkStory200JSONResponse(txStoryToAPI(ts)), nil
	})
}

// RemoveFromStory implements api.StrictServerInterface.
func (s *Server) RemoveFromStory(ctx context.Context, req api.RemoveFromStoryRequestObject) (api.RemoveFromStoryResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.RemoveFromStoryResponseObject {
		return api.RemoveFromStorydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.RemoveFromStoryResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		if err := su.RemoveFromStory(ctx, sc, req.Body.TxId); err != nil {
			return nil, err
		}
		return api.RemoveFromStory204Response{}, nil
	})
}

// NamePerson implements api.StrictServerInterface.
func (s *Server) NamePerson(ctx context.Context, req api.NamePersonRequestObject) (api.NamePersonResponseObject, error) {
	return storyCall(ctx, s, func(pr problemResponse) api.NamePersonResponseObject {
		return api.NamePersondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su StoryUseCases) (api.NamePersonResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		if err := su.NamePerson(ctx, sc, req.Body.TxId, req.Body.Name); err != nil {
			return nil, err
		}
		return api.NamePerson204Response{}, nil
	})
}
