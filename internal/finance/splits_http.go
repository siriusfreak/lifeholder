package finance

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTTP adapter of the split use cases (splits_service.go, §9.47).

// splitCall resolves the scope and the use cases; problem maps an error to the response.
func splitCall[R any](ctx context.Context, s *Server, problem func(problemResponse) R,
	fn func(sc scope.Scope, su SplitUseCases) (R, error)) (R, error) {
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
	if s.splits == nil {
		return fail(ErrNotFound)
	}
	r, err := fn(sc, s.splits)
	if err != nil {
		return fail(err)
	}
	return r, nil
}

func splitPartToAPI(p SplitPart, currency string) api.SplitPart {
	out := api.SplitPart{Category: p.Category, Amount: apicommon.NewMoney(p.Amount, currency), Remainder: p.Remainder}
	if p.TaxTag != "" {
		tag := api.TaxTag(p.TaxTag)
		out.TaxTag = &tag
	}
	if p.PersonID != uuid.Nil {
		id := p.PersonID
		out.PersonId = &id
	}
	if p.Label != "" {
		l := p.Label
		out.Label = &l
		if p.Source != "" {
			src := api.SplitPartSource(p.Source)
			out.Source = &src
		}
		if p.SourceID != uuid.Nil {
			id := p.SourceID
			out.SourceId = &id
		}
	}
	if p.ItemIndex >= 0 {
		i := p.ItemIndex
		out.ItemIndex = &i
	}
	return out
}

func txSplitToAPI(ts TxSplit) api.TxSplit {
	out := api.TxSplit{CanEdit: ts.CanEdit, Parts: make([]api.SplitPart, 0, len(ts.Parts)), LabelsMine: ts.LabelsMine,
		LabelsShared: ts.LabelsShared, LabelsHidden: ts.LabelsHidden, Suggestions: make([]api.SplitSuggestion, 0, len(ts.Suggestions))}
	if len(ts.Parts) > 0 {
		by := ts.ByMe
		out.ByMe = &by
	}
	if ts.PrevCategory != "" {
		c := ts.PrevCategory
		out.PreviousCategory = &c
	}
	for _, p := range ts.Parts {
		out.Parts = append(out.Parts, splitPartToAPI(p, ts.Currency))
	}
	for _, sg := range ts.Suggestions {
		mine := sg.Mine
		a := api.SplitSuggestion{Source: api.SplitSuggestionSource(sg.Source), SourceId: sg.SourceID, Merchant: sg.Merchant,
			IsMine: &mine, ItemsTotal: apicommon.NewMoney(sg.ItemsTotal, ts.Currency), Exceeds: sg.Exceeds, NetLines: sg.NetLines,
			Parts: make([]api.SplitPart, 0, len(sg.Parts))}
		for _, p := range sg.Parts {
			a.Parts = append(a.Parts, splitPartToAPI(p, ts.Currency))
		}
		out.Suggestions = append(out.Suggestions, a)
	}
	return out
}

func splitInputFromAPI(b api.SplitRequest) (SplitInput, error) {
	in := SplitInput{Parts: make([]SplitPart, 0, len(b.Parts))}
	if b.Source != nil {
		in.Source = string(*b.Source)
	}
	if b.SourceId != nil {
		in.SourceID = *b.SourceId
	}
	if b.ShareLabels != nil {
		in.ShareLabels = *b.ShareLabels
	}
	for i, p := range b.Parts {
		amt, err := decimal.NewFromString(strings.Replace(strings.TrimSpace(p.Amount), ",", ".", 1))
		if err != nil {
			return SplitInput{}, fmt.Errorf("%w: part %d: amount", ErrInvalid, i+1)
		}
		sp := SplitPart{Category: strings.TrimSpace(p.Category), Amount: amt, ItemIndex: -1}
		if p.TaxTag != nil {
			sp.TaxTag = TaxTag(*p.TaxTag)
		}
		if p.PersonId != nil {
			sp.PersonID = *p.PersonId
		}
		if p.Remainder != nil {
			sp.Remainder = *p.Remainder
		}
		if p.Label != nil {
			sp.Label = *p.Label
		}
		if p.ItemIndex != nil {
			sp.ItemIndex = *p.ItemIndex
		}
		in.Parts = append(in.Parts, sp)
	}
	return in, nil
}

// GetTransactionSplit implements api.StrictServerInterface.
func (s *Server) GetTransactionSplit(ctx context.Context, req api.GetTransactionSplitRequestObject) (api.GetTransactionSplitResponseObject, error) {
	return splitCall(ctx, s, func(pr problemResponse) api.GetTransactionSplitResponseObject {
		return api.GetTransactionSplitdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su SplitUseCases) (api.GetTransactionSplitResponseObject, error) {
		ts, err := su.TransactionSplit(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.GetTransactionSplit200JSONResponse(txSplitToAPI(ts)), nil
	})
}

// SetTransactionSplit implements api.StrictServerInterface.
func (s *Server) SetTransactionSplit(ctx context.Context, req api.SetTransactionSplitRequestObject) (api.SetTransactionSplitResponseObject, error) {
	return splitCall(ctx, s, func(pr problemResponse) api.SetTransactionSplitResponseObject {
		return api.SetTransactionSplitdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su SplitUseCases) (api.SetTransactionSplitResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		in, err := splitInputFromAPI(*req.Body)
		if err != nil {
			return nil, err
		}
		ts, err := su.SetTransactionSplit(ctx, sc, req.Id, in)
		if err != nil {
			return nil, err
		}
		return api.SetTransactionSplit200JSONResponse(txSplitToAPI(ts)), nil
	})
}

// DeleteTransactionSplit implements api.StrictServerInterface.
func (s *Server) DeleteTransactionSplit(ctx context.Context, req api.DeleteTransactionSplitRequestObject) (api.DeleteTransactionSplitResponseObject, error) {
	return splitCall(ctx, s, func(pr problemResponse) api.DeleteTransactionSplitResponseObject {
		return api.DeleteTransactionSplitdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su SplitUseCases) (api.DeleteTransactionSplitResponseObject, error) {
		ts, err := su.DeleteTransactionSplit(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.DeleteTransactionSplit200JSONResponse(txSplitToAPI(ts)), nil
	})
}

// ShareTransactionSplitLabels implements api.StrictServerInterface.
func (s *Server) ShareTransactionSplitLabels(ctx context.Context, req api.ShareTransactionSplitLabelsRequestObject) (api.ShareTransactionSplitLabelsResponseObject, error) {
	return splitCall(ctx, s, func(pr problemResponse) api.ShareTransactionSplitLabelsResponseObject {
		return api.ShareTransactionSplitLabelsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, su SplitUseCases) (api.ShareTransactionSplitLabelsResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		ts, err := su.ShareSplitLabels(ctx, sc, req.Id, req.Body.Shared)
		if err != nil {
			return nil, err
		}
		return api.ShareTransactionSplitLabels200JSONResponse(txSplitToAPI(ts)), nil
	})
}
