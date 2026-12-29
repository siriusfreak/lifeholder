package finance

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CatScopeUseCases are what the HTTP adapter needs for scoped corrections (§9.66).
type CatScopeUseCases interface {
	PreviewCategoryScope(ctx context.Context, sc scope.Scope, id uuid.UUID, category string, vis scope.Visibility) (ScopePreview, error)
	CategorizeScoped(ctx context.Context, sc scope.Scope, id uuid.UUID, in ScopeInput) (ScopeResult, error)
	ListNoAuto(ctx context.Context, sc scope.Scope) ([]NoAutoEntry, error)
	AddNoAuto(ctx context.Context, sc scope.Scope, field RuleField, value, label string) (NoAutoEntry, error)
	DeleteNoAuto(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

var _ CatScopeUseCases = (*Service)(nil)

func ruleMatchesToAPI(ms []RuleMatch) []api.RuleMatch {
	out := make([]api.RuleMatch, len(ms))
	for i, m := range ms {
		am := api.RuleMatch{Id: m.ID, BookingDate: openapi_types.Date{Time: m.Date}, Amount: apicommon.NewMoney(m.Amount, m.Currency),
			Name: m.Name, AccountName: m.AccountName, Category: optional(m.Category), NeedsReview: m.Review,
			Outcome: api.RuleMatchOutcome(m.Outcome)}
		if m.Source != "" {
			cs := api.CategorySource(m.Source)
			am.CategorySource = &cs
		}
		out[i] = am
	}
	return out
}

func visOf2(v *apicommon.Visibility) scope.Visibility {
	if v == nil {
		return ""
	}
	return scope.Visibility(*v)
}

// PreviewCategoryScope implements api.StrictServerInterface.
func (s *Server) PreviewCategoryScope(ctx context.Context, req api.PreviewCategoryScopeRequestObject) (api.PreviewCategoryScopeResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.PreviewCategoryScopeResponseObject {
		return api.PreviewCategoryScopedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.PreviewCategoryScopeResponseObject, error) {
		if s.scopes == nil {
			return nil, ErrNotFound
		}
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		p, err := s.scopes.PreviewCategoryScope(ctx, sc, req.Id, req.Body.Category, visOf2(req.Body.RuleVisibility))
		if err != nil {
			return nil, err
		}
		out := api.PreviewCategoryScope200JSONResponse{NoAuto: p.NoAuto, Future: p.Future, Retro: p.Retro, Locked: p.Locked,
			Protected: p.Protected, Shadowed: p.Shadowed, Same: p.Same, Auto: p.Auto, Sample: ruleMatchesToAPI(p.Sample)}
		if p.Key != nil {
			out.Key = &api.ScopeKey{Field: api.ScopeKeyField(p.Key.Field), Value: p.Key.Value, Label: p.Key.Label,
				Intermediary: p.Key.Intermediary}
		}
		if p.ExistingRule != nil {
			r := ruleToAPI(*p.ExistingRule, sc)
			out.ExistingRule = &r
		}
		return out, nil
	})
}

// CategorizeScoped implements api.StrictServerInterface.
func (s *Server) CategorizeScoped(ctx context.Context, req api.CategorizeScopedRequestObject) (api.CategorizeScopedResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.CategorizeScopedResponseObject {
		return api.CategorizeScopeddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.CategorizeScopedResponseObject, error) {
		if s.scopes == nil {
			return nil, ErrNotFound
		}
		b := req.Body
		if b == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		in := ScopeInput{Category: b.Category, Scope: CorrectionScope(b.Scope), RuleVisibility: visOf2(b.RuleVisibility),
			NeverAuto: b.NeverAuto}
		if b.TaxTag != nil {
			tag := TaxTag(*b.TaxTag)
			in.TaxTag = &tag
		}
		r, err := s.scopes.CategorizeScoped(ctx, sc, req.Id, in)
		if err != nil {
			return nil, err
		}
		out := api.CategorizeScoped200JSONResponse{Transaction: txToAPI(r.Transaction, sc), Applied: r.Applied,
			Locked: r.Locked, NoAuto: r.NoAuto}
		if r.Rule != nil {
			rule := ruleToAPI(*r.Rule, sc)
			out.Rule = &rule
		}
		return out, nil
	})
}

func noAutoToAPI(e NoAutoEntry) api.MerchantNoAuto {
	return api.MerchantNoAuto{Id: e.ID, Field: api.MerchantNoAutoField(e.Field), Value: e.Value, Label: e.Label,
		CreatedAt: e.CreatedAt}
}

// ListMerchantNoAuto implements api.StrictServerInterface.
func (s *Server) ListMerchantNoAuto(ctx context.Context, _ api.ListMerchantNoAutoRequestObject) (api.ListMerchantNoAutoResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.ListMerchantNoAutoResponseObject {
		return api.ListMerchantNoAutodefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.ListMerchantNoAutoResponseObject, error) {
		if s.scopes == nil {
			return nil, ErrNotFound
		}
		list, err := s.scopes.ListNoAuto(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := make(api.ListMerchantNoAuto200JSONResponse, len(list))
		for i, e := range list {
			out[i] = noAutoToAPI(e)
		}
		return out, nil
	})
}

// AddMerchantNoAuto implements api.StrictServerInterface.
func (s *Server) AddMerchantNoAuto(ctx context.Context, req api.AddMerchantNoAutoRequestObject) (api.AddMerchantNoAutoResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.AddMerchantNoAutoResponseObject {
		return api.AddMerchantNoAutodefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.AddMerchantNoAutoResponseObject, error) {
		if s.scopes == nil {
			return nil, ErrNotFound
		}
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		label := ""
		if req.Body.Label != nil {
			label = *req.Body.Label
		}
		e, err := s.scopes.AddNoAuto(ctx, sc, RuleField(req.Body.Field), req.Body.Value, label)
		if err != nil {
			return nil, err
		}
		return api.AddMerchantNoAuto200JSONResponse(noAutoToAPI(e)), nil
	})
}

// DeleteMerchantNoAuto implements api.StrictServerInterface.
func (s *Server) DeleteMerchantNoAuto(ctx context.Context, req api.DeleteMerchantNoAutoRequestObject) (api.DeleteMerchantNoAutoResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.DeleteMerchantNoAutoResponseObject {
		return api.DeleteMerchantNoAutodefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.DeleteMerchantNoAutoResponseObject, error) {
		if s.scopes == nil {
			return nil, ErrNotFound
		}
		if err := s.scopes.DeleteNoAuto(ctx, sc, req.Id); err != nil {
			return nil, err
		}
		return api.DeleteMerchantNoAuto204Response{}, nil
	})
}
