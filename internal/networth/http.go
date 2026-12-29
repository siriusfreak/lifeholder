package networth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/networth/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope, view View) (Overview, error)
	RequestRebuild(ctx context.Context, sc scope.Scope, full bool) error
	SetShares(ctx context.Context, sc scope.Scope, key ItemKey, shares []Share) error
	SetOptIn(ctx context.Context, sc scope.Scope, key ItemKey, include bool) error
	CreateAsset(ctx context.Context, sc scope.Scope, a Asset) (Asset, error)
	UpdateAsset(ctx context.Context, sc scope.Scope, id uuid.UUID, a Asset) (Asset, error)
	DeleteAsset(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	CreateLiability(ctx context.Context, sc scope.Scope, l Liability) (Liability, error)
	UpdateLiability(ctx context.Context, sc scope.Scope, id uuid.UUID, l Liability) (Liability, error)
	DeleteLiability(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Schedule(ctx context.Context, sc scope.Scope, id uuid.UUID) (LiabilityDetail, error)
	SaveTerm(ctx context.Context, sc scope.Scope, t SavingsTerm) (SavingsTerm, error)
	DeleteTerm(ctx context.Context, sc scope.Scope, accountID uuid.UUID) error
}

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
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(8 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// problemFor maps a domain error to a problem response (false: an internal error).
func problemFor(err error) (int, apicommon.Problem, bool) {
	p := func(status int, code, detail string) (int, apicommon.Problem, bool) {
		return status, apicommon.NewProblem(status, code, detail), true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

// respond turns err into the operation's problem response, or passes it on.
func respond[T any](err error, mk func(int, apicommon.Problem) T) (T, error) {
	var zero T
	if status, body, ok := problemFor(err); ok {
		return mk(status, body), nil
	}
	return zero, err
}

func amt(d decimal.Decimal) string { return d.StringFixed(2) }

func amtPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	d := date(*t)
	return &d
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := day(d.Time)
	return &t
}

func totalsToAPI(t Totals) api.Totals {
	return api.Totals{Cash: amt(t.Cash), Savings: amt(t.Savings), Broker: amt(t.Broker), Assets: amt(t.Assets),
		Receivables: amt(t.Receivables), Liabilities: amt(t.Liabilities), AssetsTotal: amt(t.AssetsTotal()), Net: amt(t.Net())}
}

func sharesToAPI(ss []Share) []api.Share {
	out := make([]api.Share, 0, len(ss))
	for _, s := range ss {
		out = append(out, api.Share{UserId: s.UserID, Pct: amt(s.Pct)})
	}
	return out
}

func termToAPI(t SavingsTerm) api.SavingsTerm {
	return api.SavingsTerm{AccountId: t.AccountID, Rate: t.Rate.StringFixed(2), PromoUntil: datePtr(t.PromoUntil),
		FollowRate: rate(t.FollowRate), MaturesOn: datePtr(t.MaturesOn), Note: t.Note, Shared: t.Shared}
}

func rate(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func itemToAPI(iv ItemView) api.Item {
	out := api.Item{Kind: api.ItemKind(iv.Key.Kind), Id: iv.Key.ID, Name: iv.Name, Detail: iv.Detail, SubKind: iv.SubKind,
		Mine: iv.Mine, Shared: iv.Shared, IncludeHousehold: iv.IncludeHousehold, Covered: iv.Covered, Estimated: iv.Estimated,
		Unreliable: iv.Unreliable, Held: iv.Held, Value: amt(iv.Value), Class: api.Class(classOf(iv)), MyPct: amt(iv.MyPct),
		MyValue: amt(iv.MyValue), Shares: sharesToAPI(iv.Shares)}
	if iv.CashUnknown {
		unknown := true
		out.CashUnknown = &unknown
	}
	if iv.Plan != nil {
		paid, behind, n := iv.Paid, iv.Behind, len(iv.Plan.Rows)
		out.Paid, out.Behind, out.Installments = &paid, &behind, &n
		dfo := iv.Plan.DebtFreeOn
		out.DebtFreeOn = datePtr(&dfo)
		out.EffectiveRate = amtPtr(&iv.Plan.EffectiveRate)
		out.Installment = amtPtr(&iv.Plan.Installment)
	}
	if iv.Currency != "" {
		c := iv.Currency
		out.Currency = &c
		out.NativeValue = amtPtr(iv.Native)
		if iv.Rate != nil && !iv.Rate.Day.IsZero() {
			r := iv.Rate.PerEUR.String()
			out.FxRate, out.FxDay = &r, datePtr(&iv.Rate.Day)
		}
	}
	return out
}

// GetNetWorth implements api.StrictServerInterface.
func (s *Server) GetNetWorth(ctx context.Context, req api.GetNetWorthRequestObject) (api.GetNetWorthResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		view := ViewMine
		if req.Params.View != nil {
			view = viewOr(string(*req.Params.View))
		}
		var o Overview
		if o, err = s.uc.Overview(ctx, sc, view); err == nil {
			out := api.Overview{View: api.View(o.View), AsOf: date(o.AsOf), Totals: totalsToAPI(o.Totals), OptIn: totalsToAPI(o.OptIn),
				PartnerOptIn: amt(o.PartnerOptIn), Members: []api.MemberNet{}, Household: []api.Member{}, Items: []api.Item{},
				History: []api.HistoryPoint{}, Terms: []api.TermView{}, Suggestions: []api.Suggestion{}, Excluded: o.Excluded,
				Estimated: o.Estimated, Pending: o.Pending}
			for _, m := range o.Household {
				out.Household = append(out.Household, api.Member{UserId: m.ID, Name: m.Name, Me: m.Me})
			}
			for _, m := range o.Members {
				out.Members = append(out.Members, api.MemberNet{UserId: m.ID, Name: m.Name, Me: m.Me, Shared: amt(m.Shared),
					OptIn: amt(m.OptIn), OptInKnown: m.OptInKnown, Net: amt(m.Net)})
			}
			for _, it := range o.Items {
				out.Items = append(out.Items, itemToAPI(it))
			}
			exp := make([]api.Exposure, 0, len(o.Exposure))
			for _, e := range o.Exposure {
				exp = append(exp, api.Exposure{Currency: e.Currency, Value: amt(e.Value), Pct: e.Pct.StringFixed(1)})
			}
			out.Exposure = &exp
			for _, h := range o.History {
				out.History = append(out.History, api.HistoryPoint{Month: date(h.Month), AsOf: date(h.AsOf), Assets: amt(h.Assets),
					Liabilities: amt(h.Liabilities), Net: amt(h.Net), Estimated: h.Estimated})
			}
			for _, t := range o.Terms {
				out.Terms = append(out.Terms, api.TermView{Term: termToAPI(t.SavingsTerm), AccountName: t.AccountName,
					Balance: amt(t.Balance), YearlyInterest: amt(t.YearlyInterest), PromoDrop: amtPtr(t.PromoDrop),
					PromoTaskDue: datePtr(t.PromoTaskDue), MatureTaskDue: datePtr(t.MatureTaskDue), Mine: t.Mine})
			}
			for _, sg := range o.Suggestions {
				out.Suggestions = append(out.Suggestions, api.Suggestion{Creditor: sg.Creditor, MatchText: sg.MatchText,
					Installment: amt(sg.Installment), FirstPaid: date(sg.FirstPaid), LastPaid: date(sg.LastPaid), Paid: sg.Paid,
					AccountId: sg.AccountID, Shared: sg.Shared, CoveredBy: sg.CoveredBy})
			}
			return api.GetNetWorth200JSONResponse(out), nil
		}
	}
	return respond[api.GetNetWorthResponseObject](err, func(st int, p apicommon.Problem) api.GetNetWorthResponseObject {
		return api.GetNetWorthdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// RebuildNetWorth implements api.StrictServerInterface.
func (s *Server) RebuildNetWorth(ctx context.Context, _ api.RebuildNetWorthRequestObject) (api.RebuildNetWorthResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestRebuild(ctx, sc, true); err == nil {
			return api.RebuildNetWorth202Response{}, nil
		}
	}
	return respond[api.RebuildNetWorthResponseObject](err, func(st int, p apicommon.Problem) api.RebuildNetWorthResponseObject {
		return api.RebuildNetWorthdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// SetNetWorthShares implements api.StrictServerInterface.
func (s *Server) SetNetWorthShares(ctx context.Context, req api.SetNetWorthSharesRequestObject) (api.SetNetWorthSharesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		in := make([]ShareInput, len(req.Body.Shares))
		for i, sh := range req.Body.Shares {
			in[i] = ShareInput{UserID: sh.UserId, Pct: sh.Pct}
		}
		var shares []Share
		if shares, err = sharesOf(in); err == nil {
			if err = s.uc.SetShares(ctx, sc, ItemKey{ItemKind(req.Kind), req.Id}, shares); err == nil {
				return api.SetNetWorthShares204Response{}, nil
			}
		}
	}
	return respond[api.SetNetWorthSharesResponseObject](err, func(st int, p apicommon.Problem) api.SetNetWorthSharesResponseObject {
		return api.SetNetWorthSharesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// ResetNetWorthShares implements api.StrictServerInterface.
func (s *Server) ResetNetWorthShares(ctx context.Context, req api.ResetNetWorthSharesRequestObject) (api.ResetNetWorthSharesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.SetShares(ctx, sc, ItemKey{ItemKind(req.Kind), req.Id}, nil); err == nil {
			return api.ResetNetWorthShares204Response{}, nil
		}
	}
	return respond[api.ResetNetWorthSharesResponseObject](err, func(st int, p apicommon.Problem) api.ResetNetWorthSharesResponseObject {
		return api.ResetNetWorthSharesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// SetNetWorthOptIn implements api.StrictServerInterface.
func (s *Server) SetNetWorthOptIn(ctx context.Context, req api.SetNetWorthOptInRequestObject) (api.SetNetWorthOptInResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		if err = s.uc.SetOptIn(ctx, sc, ItemKey{ItemKind(req.Kind), req.Id}, req.Body.IncludeHousehold); err == nil {
			return api.SetNetWorthOptIn204Response{}, nil
		}
	}
	return respond[api.SetNetWorthOptInResponseObject](err, func(st int, p apicommon.Problem) api.SetNetWorthOptInResponseObject {
		return api.SetNetWorthOptIndefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// ---- assets ----

func assetFromAPI(in *api.AssetInput) (Asset, error) {
	if in == nil {
		return Asset{}, ErrInvalid
	}
	return AssetFields{Kind: string(in.Kind), Name: in.Name, Value: in.Value, Shared: in.Shared, AcquiredOn: fromDate(in.AcquiredOn),
		DisposedOn: fromDate(in.DisposedOn), Linear: in.Depreciation != nil && *in.Depreciation == api.AssetInputDepreciationLinear,
		PurchasePrice: in.PurchasePrice, ResidualValue: in.ResidualValue, Years: in.DepreciationYears,
		IncludeHousehold: deref(in.IncludeHousehold), Note: deref(in.Note)}.asset()
}

func assetToAPI(a Asset, me uuid.UUID) api.Asset {
	dep := api.AssetDepreciationNone
	var years *int
	if a.Linear {
		dep = api.AssetDepreciationLinear
		y := a.DepreciationYrs
		years = &y
	}
	note := a.Note
	inc := a.IncludeHousehold
	return api.Asset{Id: a.ID, Mine: a.OwnerID == me, Kind: api.AssetKind(a.Kind), Name: a.Name, Value: amt(a.Value), Shared: a.Shared,
		AcquiredOn: datePtr(a.AcquiredOn), DisposedOn: datePtr(a.DisposedOn), Depreciation: &dep, PurchasePrice: amtPtr(a.PurchasePrice),
		DepreciationYears: years, ResidualValue: amtPtr(&a.ResidualValue), IncludeHousehold: &inc, Note: &note}
}

// CreateNetWorthAsset implements api.StrictServerInterface.
func (s *Server) CreateNetWorthAsset(ctx context.Context, req api.CreateNetWorthAssetRequestObject) (api.CreateNetWorthAssetResponseObject, error) {
	sc, err := scope.Require(ctx)
	var a Asset
	if err == nil {
		a, err = assetFromAPI(req.Body)
	}
	if err == nil {
		if a, err = s.uc.CreateAsset(ctx, sc, a); err == nil {
			return api.CreateNetWorthAsset201JSONResponse(assetToAPI(a, sc.UserID)), nil
		}
	}
	return respond[api.CreateNetWorthAssetResponseObject](err, func(st int, p apicommon.Problem) api.CreateNetWorthAssetResponseObject {
		return api.CreateNetWorthAssetdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// UpdateNetWorthAsset implements api.StrictServerInterface.
func (s *Server) UpdateNetWorthAsset(ctx context.Context, req api.UpdateNetWorthAssetRequestObject) (api.UpdateNetWorthAssetResponseObject, error) {
	sc, err := scope.Require(ctx)
	var a Asset
	if err == nil {
		a, err = assetFromAPI(req.Body)
	}
	if err == nil {
		if a, err = s.uc.UpdateAsset(ctx, sc, req.Id, a); err == nil {
			return api.UpdateNetWorthAsset200JSONResponse(assetToAPI(a, sc.UserID)), nil
		}
	}
	return respond[api.UpdateNetWorthAssetResponseObject](err, func(st int, p apicommon.Problem) api.UpdateNetWorthAssetResponseObject {
		return api.UpdateNetWorthAssetdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// DeleteNetWorthAsset implements api.StrictServerInterface.
func (s *Server) DeleteNetWorthAsset(ctx context.Context, req api.DeleteNetWorthAssetRequestObject) (api.DeleteNetWorthAssetResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteAsset(ctx, sc, req.Id); err == nil {
			return api.DeleteNetWorthAsset204Response{}, nil
		}
	}
	return respond[api.DeleteNetWorthAssetResponseObject](err, func(st int, p apicommon.Problem) api.DeleteNetWorthAssetResponseObject {
		return api.DeleteNetWorthAssetdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// ---- liabilities ----

func liabilityFromAPI(in *api.LiabilityInput) (Liability, error) {
	if in == nil {
		return Liability{}, ErrInvalid
	}
	return LiabilityFields{Kind: string(in.Kind), Name: in.Name, Creditor: deref(in.Creditor), MatchText: deref(in.MatchText),
		Principal: in.Principal, AnnualRate: in.AnnualRate, InstallmentAmount: in.InstallmentAmount, Installments: in.Installments,
		FirstDue: in.FirstDue.Time, OpenedOn: fromDate(in.OpenedOn), ClosedOn: fromDate(in.ClosedOn), AccountID: in.AccountId,
		Shared: in.Shared, IncludeHousehold: deref(in.IncludeHousehold), Note: deref(in.Note)}.liability()
}

func liabilityToAPI(l Liability, me uuid.UUID) api.Liability {
	creditor, match, note, inc := l.Creditor, l.MatchText, l.Note, l.IncludeHousehold
	var ar *string
	if l.AnnualRate != nil {
		s := l.AnnualRate.StringFixed(3)
		ar = &s
	}
	return api.Liability{Id: l.ID, Mine: l.OwnerID == me, Kind: api.LiabilityKind(l.Kind), Name: l.Name, Creditor: &creditor,
		MatchText: &match, Principal: amt(l.Principal), AnnualRate: ar, Installments: l.Installments,
		InstallmentAmount: amtPtr(l.InstallmentAmount), FirstDue: date(l.FirstDue), OpenedOn: datePtr(l.OpenedOn),
		ClosedOn: datePtr(l.ClosedOn), AccountId: l.AccountID, Shared: l.Shared, IncludeHousehold: &inc, Note: &note}
}

// CreateNetWorthLiability implements api.StrictServerInterface.
func (s *Server) CreateNetWorthLiability(ctx context.Context, req api.CreateNetWorthLiabilityRequestObject) (api.CreateNetWorthLiabilityResponseObject, error) {
	sc, err := scope.Require(ctx)
	var l Liability
	if err == nil {
		l, err = liabilityFromAPI(req.Body)
	}
	if err == nil {
		if l, err = s.uc.CreateLiability(ctx, sc, l); err == nil {
			return api.CreateNetWorthLiability201JSONResponse(liabilityToAPI(l, sc.UserID)), nil
		}
	}
	return respond[api.CreateNetWorthLiabilityResponseObject](err, func(st int, p apicommon.Problem) api.CreateNetWorthLiabilityResponseObject {
		return api.CreateNetWorthLiabilitydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// UpdateNetWorthLiability implements api.StrictServerInterface.
func (s *Server) UpdateNetWorthLiability(ctx context.Context, req api.UpdateNetWorthLiabilityRequestObject) (api.UpdateNetWorthLiabilityResponseObject, error) {
	sc, err := scope.Require(ctx)
	var l Liability
	if err == nil {
		l, err = liabilityFromAPI(req.Body)
	}
	if err == nil {
		if l, err = s.uc.UpdateLiability(ctx, sc, req.Id, l); err == nil {
			return api.UpdateNetWorthLiability200JSONResponse(liabilityToAPI(l, sc.UserID)), nil
		}
	}
	return respond[api.UpdateNetWorthLiabilityResponseObject](err, func(st int, p apicommon.Problem) api.UpdateNetWorthLiabilityResponseObject {
		return api.UpdateNetWorthLiabilitydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// DeleteNetWorthLiability implements api.StrictServerInterface.
func (s *Server) DeleteNetWorthLiability(ctx context.Context, req api.DeleteNetWorthLiabilityRequestObject) (api.DeleteNetWorthLiabilityResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteLiability(ctx, sc, req.Id); err == nil {
			return api.DeleteNetWorthLiability204Response{}, nil
		}
	}
	return respond[api.DeleteNetWorthLiabilityResponseObject](err, func(st int, p apicommon.Problem) api.DeleteNetWorthLiabilityResponseObject {
		return api.DeleteNetWorthLiabilitydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// GetNetWorthLiability implements api.StrictServerInterface.
func (s *Server) GetNetWorthLiability(ctx context.Context, req api.GetNetWorthLiabilityRequestObject) (api.GetNetWorthLiabilityResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var d LiabilityDetail
		if d, err = s.uc.Schedule(ctx, sc, req.Id); err == nil {
			out := api.LiabilityDetail{Liability: liabilityToAPI(d.Liability, sc.UserID), Installment: amt(d.Plan.Installment),
				EffectiveRate: amt(d.Plan.EffectiveRate), TotalInterest: amt(d.Plan.TotalInterest), DebtFreeOn: date(d.Plan.DebtFreeOn),
				Matched: d.Liability.MatchText != "", Rows: make([]api.ScheduleRow, 0, len(d.Plan.Rows))}
			for _, r := range d.Plan.Rows {
				out.Rows = append(out.Rows, api.ScheduleRow{N: r.N, Due: date(r.Due), Payment: amt(r.Payment), Interest: amt(r.Interest),
					Principal: amt(r.Principal), Balance: amt(r.Balance), PaidOn: datePtr(r.PaidOn)})
			}
			return api.GetNetWorthLiability200JSONResponse(out), nil
		}
	}
	return respond[api.GetNetWorthLiabilityResponseObject](err, func(st int, p apicommon.Problem) api.GetNetWorthLiabilityResponseObject {
		return api.GetNetWorthLiabilitydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// ---- savings terms ----

// SaveNetWorthSavingsTerm implements api.StrictServerInterface.
func (s *Server) SaveNetWorthSavingsTerm(ctx context.Context, req api.SaveNetWorthSavingsTermRequestObject) (api.SaveNetWorthSavingsTermResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var t SavingsTerm
	if err == nil {
		t, err = termOf(req.AccountId, req.Body.Rate, req.Body.FollowRate, fromDate(req.Body.PromoUntil), fromDate(req.Body.MaturesOn),
			deref(req.Body.Note))
	}
	if err == nil {
		if t, err = s.uc.SaveTerm(ctx, sc, t); err == nil {
			return api.SaveNetWorthSavingsTerm200JSONResponse(termToAPI(t)), nil
		}
	}
	return respond[api.SaveNetWorthSavingsTermResponseObject](err, func(st int, p apicommon.Problem) api.SaveNetWorthSavingsTermResponseObject {
		return api.SaveNetWorthSavingsTermdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}

// DeleteNetWorthSavingsTerm implements api.StrictServerInterface.
func (s *Server) DeleteNetWorthSavingsTerm(ctx context.Context, req api.DeleteNetWorthSavingsTermRequestObject) (api.DeleteNetWorthSavingsTermResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteTerm(ctx, sc, req.AccountId); err == nil {
			return api.DeleteNetWorthSavingsTerm204Response{}, nil
		}
	}
	return respond[api.DeleteNetWorthSavingsTermResponseObject](err, func(st int, p apicommon.Problem) api.DeleteNetWorthSavingsTermResponseObject {
		return api.DeleteNetWorthSavingsTermdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	})
}
