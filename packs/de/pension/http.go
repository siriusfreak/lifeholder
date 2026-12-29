package pension

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/packs/de/pension/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	SaveProfile(ctx context.Context, sc scope.Scope, p Profile) (Profile, error)
	AddStatement(ctx context.Context, sc scope.Scope, v StatementValues) (Statement, error)
	UpdateStatement(ctx context.Context, sc scope.Scope, id uuid.UUID, p StatementPatch) (Statement, error)
	DeleteStatement(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	AddProduct(ctx context.Context, sc scope.Scope, v ProductValues) (Product, error)
	UpdateProduct(ctx context.Context, sc scope.Scope, id uuid.UUID, p ProductPatch) (Product, error)
	DeleteProduct(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	RequestCheck(ctx context.Context, sc scope.Scope) error
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the pension routes under /api on mux behind mw plus a body limit.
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
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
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
	t := civil(d.Time)
	return &t
}

func amt(v decimal.Decimal, places int32) string { return v.StringFixed(places) }

func amtPtr(v *decimal.Decimal, places int32) *string {
	if v == nil {
		return nil
	}
	s := v.StringFixed(places)
	return &s
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func profileToAPI(p Profile) api.Profile {
	return api.Profile{BirthDate: datePtr(p.BirthDate), RetirementOn: datePtr(p.RetirementOn),
		TargetMode: api.ProfileTargetMode(p.TargetMode), TargetShare: amt(p.TargetShare, 3), TargetAmount: amtPtr(p.TargetAmount, 2),
		FutureMode: api.ProfileFutureMode(p.FutureMode), FutureEp: amtPtr(p.FutureEP, 4), ForeignCountries: p.ForeignCountries,
		ForeignReported: p.ForeignReported, InfoReminder: p.InfoReminder, Saved: p.Saved}
}

func statementToAPI(s Statement, delta *decimal.Decimal) api.Statement {
	out := api.Statement{Id: s.ID, Kind: api.StatementKind(s.Kind), IssuedOn: date(s.IssuedOn),
		Entitlement: amtPtr(s.Entitlement, 2), Projected: amtPtr(s.Projected, 2), Disability: amtPtr(s.Disability, 2),
		Entgeltpunkte: amtPtr(s.Entgeltpunkte, 4), EpDelta: amtPtr(delta, 4), RetirementOn: datePtr(s.RetirementOn),
		Contributions: make([]api.Contribution, 0, len(s.Contributions)), Status: api.StatementStatus(s.Status),
		Edited: s.Edited, OtherPerson: boolPtrIf(s.otherPerson), FromDocument: s.DocumentID != nil, DocumentId: s.DocumentID, PeriodsCount: len(s.Periods)}
	for _, c := range s.Contributions {
		out.Contributions = append(out.Contributions, api.Contribution{Year: c.Year, Employee: amt(c.Employee, 2),
			Employer: amt(c.Employer, 2)})
	}
	return out
}

func productToAPI(p Product) api.Product {
	return api.Product{Id: p.ID, Kind: api.ProductKind(p.Kind), Name: p.Name, Provider: p.Provider,
		Source: api.ProductSource(p.Source), MonthlyContribution: amtPtr(p.MonthlyContribution, 2),
		ExpectedMonthly: amtPtr(p.ExpectedMonthly, 2), Capital: amtPtr(p.Capital, 2), AsOf: datePtr(p.AsOf),
		Status: api.ProductStatus(p.Status)}
}

func findingToAPI(f Finding) api.Finding {
	out := api.Finding{Kind: api.FindingKind(f.Kind), Months: f.Months, From: datePtr(f.From), To: datePtr(f.To),
		Drv: amtPtr(f.DRV, 2), Payroll: amtPtr(f.Payroll, 2), Country: strPtr(f.Country)}
	if f.Year > 0 {
		y := f.Year
		out.Year = &y
	}
	if f.Regime != "" {
		r := api.Regime(f.Regime)
		out.Regime = &r
	}
	return out
}

func projectionToAPI(p Projection) api.Projection {
	out := api.Projection{RetirementOn: datePtr(p.RetirementOn), YearsLeft: amt(p.YearsLeft, 2), EpNow: amtPtr(p.EPNow, 4), EpNowUnknown: p.EPNowUnknown,
		EpPerYear: amt(p.EPPerYear, 4), EpPerYearFrom: api.ProjectionEpPerYearFrom(p.EPPerYearFrom),
		EpAtRetirement: amtPtr(p.EPAtRetirement, 4), Rentenwert: amt(p.Rentenwert, 2), Gross: amtPtr(p.Gross, 2),
		Net: amtPtr(p.Net, 2), Products: make([]api.ProductProjection, 0, len(p.Products)),
		ProductsTotal: amt(p.ProductsTotal, 2), Target: amtPtr(p.Target, 2), NetPayMedian: amtPtr(p.NetPayMedian, 2),
		Total: amtPtr(p.Total, 2), Gap: amtPtr(p.Gap, 2), StatementProjected: amtPtr(p.StatementProjected, 2)}
	if p.RetirementFrom != "" {
		v := api.ProjectionRetirementFrom(p.RetirementFrom)
		out.RetirementFrom = &v
	}
	if p.EPNowFrom != "" {
		v := api.ProjectionEpNowFrom(p.EPNowFrom)
		out.EpNowFrom = &v
	}
	if p.TargetFrom != "" {
		v := api.ProjectionTargetFrom(p.TargetFrom)
		out.TargetFrom = &v
	}
	for _, pp := range p.Products {
		out.Products = append(out.Products, api.ProductProjection{ProductId: pp.Product.ID, Monthly: amtPtr(pp.Monthly, 2),
			Estimated: pp.Estimated})
	}
	return out
}

func overviewToAPI(o Overview) api.Overview {
	out := api.Overview{Profile: profileToAPI(o.Profile), Statements: make([]api.Statement, 0, len(o.Statements)),
		Periods: make([]api.Period, 0, len(o.Periods)), Products: make([]api.Product, 0, len(o.Products)),
		Countries: make([]api.Country, 0, len(o.Profile.ForeignCountries)), Projection: projectionToAPI(o.Projection)}
	for _, s := range statementsNewestFirst(o) {
		out.Statements = append(out.Statements, statementToAPI(s.Statement, s.Delta))
	}
	for _, p := range o.Periods {
		out.Periods = append(out.Periods, api.Period{From: date(p.From), To: date(p.To), Kind: api.PeriodKind(p.Kind),
			Label: p.Label, Earnings: amtPtr(p.Earnings, 2), Country: p.Country})
	}
	for _, p := range o.Products {
		out.Products = append(out.Products, productToAPI(p))
	}
	for _, c := range o.Profile.ForeignCountries {
		out.Countries = append(out.Countries, api.Country{Code: c, Regime: api.Regime(RegimeOf(c))})
	}
	out.Gaps = api.Gaps{Findings: make([]api.Finding, 0, len(o.Gaps.Findings)), HasVerlauf: o.Gaps.HasVerlauf,
		Cutoff: datePtr(o.Cutoff), WaitingMonths: o.Gaps.WaitingMonths, WaitingNeeded: waitingMonths,
		ContributionMonths: o.Gaps.ContributionMonths}
	for _, f := range o.Gaps.Findings {
		out.Gaps.Findings = append(out.Gaps.Findings, findingToAPI(f))
	}
	out.Info = api.Info{Status: api.InfoStatus(o.Info.Status), LatestOn: datePtr(o.Info.LatestOn), NextDue: datePtr(o.Info.NextDue),
		EligibleOn: datePtr(o.Info.EligibleOn), Age: o.Info.Age, IntervalMonths: o.Info.IntervalMonths}
	if o.Info.Kind != "" {
		k := api.StatementKind(o.Info.Kind)
		out.Info.Kind = &k
	}
	pp := paramsOn(o.Today)
	rw, yp := pp.Rentenwert, pp.Year
	src := yp.Source
	out.Params = api.Params{Rentenwert: amt(rw.Value, 2), RentenwertFrom: date(rw.From), RentenwertSource: rw.Source,
		AverageWage: amt(yp.AverageWage, 0), AverageWageYear: yp.Year, AverageWageProvisional: yp.Provisional,
		AverageWageSource: &src, BbgYear: amt(yp.RVBBGYear, 0), EmployeeRate: amt(pp.EmployeeRate, 3),
		Deductions: amt(pp.Deductions, 4), RealReturn: amt(pp.RealReturn, 3), PayoutRate: amt(pp.PayoutRate, 3)}
	return out
}

// GetPensionOverview implements api.StrictServerInterface.
func (s *Server) GetPensionOverview(ctx context.Context, _ api.GetPensionOverviewRequestObject) (api.GetPensionOverviewResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			return api.GetPensionOverview200JSONResponse(overviewToAPI(o)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetPensionOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SavePensionProfile implements api.StrictServerInterface.
func (s *Server) SavePensionProfile(ctx context.Context, req api.SavePensionProfileRequestObject) (api.SavePensionProfileResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var p Profile
		if p, err = (ProfileInput{BirthDate: fromDate(b.BirthDate), RetirementOn: fromDate(b.RetirementOn),
			TargetMode: string(b.TargetMode), TargetShare: b.TargetShare, TargetAmount: b.TargetAmount, FutureMode: string(b.FutureMode),
			FutureEP: b.FutureEp, ForeignCountries: b.ForeignCountries, ForeignReported: b.ForeignReported,
			Reminds: b.InfoReminder}).profile(); err == nil {
			if p, err = s.uc.SaveProfile(ctx, sc, p); err == nil {
				return api.SavePensionProfile200JSONResponse(profileToAPI(p)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SavePensionProfiledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddPensionStatement implements api.StrictServerInterface.
func (s *Server) AddPensionStatement(ctx context.Context, req api.AddPensionStatementRequestObject) (api.AddPensionStatementResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var v StatementValues
		if v, err = statementValues(string(b.Kind), b.IssuedOn.Time, fromDate(b.RetirementOn), b.Entitlement, b.Projected,
			b.Disability, b.Entgeltpunkte); err == nil {
			var st Statement
			if st, err = s.uc.AddStatement(ctx, sc, v); err == nil {
				return api.AddPensionStatement201JSONResponse(statementToAPI(st, nil)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddPensionStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdatePensionStatement implements api.StrictServerInterface.
func (s *Server) UpdatePensionStatement(ctx context.Context, req api.UpdatePensionStatementRequestObject) (api.UpdatePensionStatementResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var p StatementPatch
		if p, err = statementPatch(fromDate(b.IssuedOn), fromDate(b.RetirementOn), b.Dismissed, b.Entitlement, b.Projected,
			b.Disability, b.Entgeltpunkte); err == nil {
			var st Statement
			if st, err = s.uc.UpdateStatement(ctx, sc, req.Id, p); err == nil {
				return api.UpdatePensionStatement200JSONResponse(statementToAPI(st, nil)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdatePensionStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeletePensionStatement implements api.StrictServerInterface.
func (s *Server) DeletePensionStatement(ctx context.Context, req api.DeletePensionStatementRequestObject) (api.DeletePensionStatementResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteStatement(ctx, sc, req.Id); err == nil {
			return api.DeletePensionStatement204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeletePensionStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddPensionProduct implements api.StrictServerInterface.
func (s *Server) AddPensionProduct(ctx context.Context, req api.AddPensionProductRequestObject) (api.AddPensionProductResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var v ProductValues
		if v, err = productValues(string(b.Kind), b.Name, b.Provider, fromDate(b.AsOf), b.MonthlyContribution, b.ExpectedMonthly,
			b.Capital); err == nil {
			var p Product
			if p, err = s.uc.AddProduct(ctx, sc, v); err == nil {
				return api.AddPensionProduct201JSONResponse(productToAPI(p)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddPensionProductdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdatePensionProduct implements api.StrictServerInterface.
func (s *Server) UpdatePensionProduct(ctx context.Context, req api.UpdatePensionProductRequestObject) (api.UpdatePensionProductResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var kind *string
		if b.Kind != nil {
			k := string(*b.Kind)
			kind = &k
		}
		var p ProductPatch
		if p, err = productPatch(kind, b.Name, b.Provider, fromDate(b.AsOf), b.Dismissed, b.MonthlyContribution, b.ExpectedMonthly,
			b.Capital); err == nil {
			var out Product
			if out, err = s.uc.UpdateProduct(ctx, sc, req.Id, p); err == nil {
				return api.UpdatePensionProduct200JSONResponse(productToAPI(out)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdatePensionProductdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeletePensionProduct implements api.StrictServerInterface.
func (s *Server) DeletePensionProduct(ctx context.Context, req api.DeletePensionProductRequestObject) (api.DeletePensionProductResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteProduct(ctx, sc, req.Id); err == nil {
			return api.DeletePensionProduct204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeletePensionProductdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckPension implements api.StrictServerInterface.
func (s *Server) CheckPension(ctx context.Context, _ api.CheckPensionRequestObject) (api.CheckPensionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestCheck(ctx, sc); err == nil {
			return api.CheckPension202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckPensiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func boolPtrIf(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}
