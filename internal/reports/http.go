package reports

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/reports/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Review(ctx context.Context, sc scope.Scope, ls ListScope, p Period) (Review, error)
	Prefs(ctx context.Context, sc scope.Scope) (Prefs, error)
	SetPrefs(ctx context.Context, sc scope.Scope, p Prefs) (Prefs, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the reports routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(1 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

func problem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func amt(d decimal.Decimal) string { return d.StringFixed(2) }

func amtPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := amt(*d)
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

// GetReview implements api.StrictServerInterface.
func (s *Server) GetReview(ctx context.Context, req api.GetReviewRequestObject) (api.GetReviewResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		ls := ListAll
		if req.Params.Scope != nil {
			ls = ListScope(*req.Params.Scope)
		}
		var p Period
		if p, err = ParsePeriod(req.Params.Period); err == nil {
			var r Review
			if r, err = s.uc.Review(ctx, sc, ls, p); err == nil {
				return api.GetReview200JSONResponse(reviewToAPI(r, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetReviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetReportPrefs implements api.StrictServerInterface.
func (s *Server) GetReportPrefs(ctx context.Context, _ api.GetReportPrefsRequestObject) (api.GetReportPrefsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var p Prefs
		if p, err = s.uc.Prefs(ctx, sc); err == nil {
			return api.GetReportPrefs200JSONResponse{MonthlyTask: p.MonthlyTask}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetReportPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetReportPrefs implements api.StrictServerInterface.
func (s *Server) SetReportPrefs(ctx context.Context, req api.SetReportPrefsRequestObject) (api.SetReportPrefsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = errors.Join(ErrInvalid, errors.New("body"))
	}
	if err == nil {
		var p Prefs
		if p, err = s.uc.SetPrefs(ctx, sc, Prefs{MonthlyTask: req.Body.MonthlyTask}); err == nil {
			return api.SetReportPrefs200JSONResponse{MonthlyTask: p.MonthlyTask}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetReportPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func totalsToAPI(t Totals) api.Totals {
	return api.Totals{Income: amt(t.Income), Spending: amt(t.Spending), Invested: amt(t.Invested), Saved: amt(t.Saved),
		Rate: rateToAPI(t.Rate), Covered: t.Covered}
}

func rateToAPI(r *float64) *float32 {
	if r == nil {
		return nil
	}
	f := float32(*r)
	return &f
}

func reviewToAPI(r Review, sc scope.Scope) api.Review {
	out := api.Review{Period: r.Period.String(), Kind: api.ReviewKind(r.Period.Kind), From: date(r.Period.From),
		To: date(r.Period.To), Scope: api.ReviewScope(r.Scope), Partial: r.Partial, Totals: totalsToAPI(r.Totals),
		Previous: totalsToAPI(r.Previous), Income: []api.IncomeLine{}, Spending: []api.CategoryLine{},
		Changes: []api.Change{}, Unusual: []api.Unusual{}, Merchants: []api.Merchant{}, Months: []api.MonthTotals{},
		Payroll: []api.PayrollLine{}, Sankey: api.Sankey{Nodes: []api.SankeyNode{}, Links: []api.SankeyLink{}},
		Subscriptions: api.Subscriptions{New: subsToAPI(r.Subs.New, sc), Changed: subsToAPI(r.Subs.Changed, sc),
			Cancelled: subsToAPI(r.Subs.Cancelled, sc), Monthly: amt(r.Subs.Monthly), Active: r.Subs.Active}}
	if r.LastYear != nil {
		t := totalsToAPI(*r.LastYear)
		out.LastYear = &t
	}
	for _, l := range r.Income {
		out.Income = append(out.Income, api.IncomeLine{Key: l.Key, Amount: amt(l.Amount), Count: l.Count})
	}
	for _, l := range r.Spending {
		out.Spending = append(out.Spending, api.CategoryLine{Key: l.Key, Amount: amt(l.Amount), Count: l.Count,
			Previous: amtPtr(l.Previous), LastYear: amtPtr(l.LastYear)})
	}
	for _, c := range r.Changes {
		out.Changes = append(out.Changes, api.Change{Key: c.Key, Against: api.ChangeAgainst(c.Against), Amount: amt(c.Amount),
			Base: amt(c.Base), Delta: amt(c.Delta)})
	}
	for _, u := range r.Unusual {
		x := api.Unusual{Kind: api.UnusualKind(u.Kind), Key: u.Key, Amount: amt(u.Amount), Baseline: amt(u.Baseline)}
		if u.Kind == UnusualBooking {
			id, name := u.TxID, u.Name
			x.TransactionId, x.Name, x.Date = &id, &name, datePtr(&u.Date)
		}
		out.Unusual = append(out.Unusual, x)
	}
	for _, m := range r.Merchant {
		out.Merchants = append(out.Merchants, api.Merchant{Name: m.Name, Amount: amt(m.Amount), Count: m.Count})
	}
	for _, m := range r.Months {
		out.Months = append(out.Months, api.MonthTotals{Month: date(m.Month), Income: amt(m.Income), Spending: amt(m.Spending),
			Invested: amt(m.Invested)})
	}
	for _, p := range r.Payroll {
		out.Payroll = append(out.Payroll, api.PayrollLine{IsMine: p.PersonID == sc.UserID, Gross: amt(p.Gross),
			Taxes: amt(p.Taxes), Social: amt(p.Social), Bav: amt(p.BAV), Net: amt(p.Net), Shares: amt(p.Shares), Plan: p.Plan})
	}
	for _, n := range r.Sankey.Nodes {
		node := api.SankeyNode{Id: n.ID, Kind: api.SankeyNodeKind(n.Kind), Key: n.Key, Column: n.Column, Value: amt(n.Value)}
		if n.PersonID != uuid.Nil {
			mine := n.PersonID == sc.UserID
			node.IsMine = &mine
		}
		out.Sankey.Nodes = append(out.Sankey.Nodes, node)
	}
	for _, l := range r.Sankey.Links {
		out.Sankey.Links = append(out.Sankey.Links, api.SankeyLink{Source: l.Source, Target: l.Target, Value: amt(l.Value)})
	}
	return out
}

func subsToAPI(items []SubItem, sc scope.Scope) []api.SubItem {
	out := []api.SubItem{}
	for _, s := range items {
		out = append(out, api.SubItem{Id: s.ID, Name: s.Name, Category: s.Category, Cadence: s.Cadence, Status: s.Status,
			Amount: amt(s.Amount), OldAmount: amtPtr(s.OldAmount), On: datePtr(s.On), IsMine: s.OwnerID == sc.UserID,
			IsShared: s.Shared})
	}
	return out
}
