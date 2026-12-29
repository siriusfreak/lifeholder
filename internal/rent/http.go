package rent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/rent/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	CreateLease(ctx context.Context, sc scope.Scope, in LeaseInput) (LeaseView, error)
	UpdateLease(ctx context.Context, sc scope.Scope, id uuid.UUID, in LeaseInput) (LeaseView, error)
	DeleteLease(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SetLeaseStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, action string) (LeaseView, error)
	AddStep(ctx context.Context, sc scope.Scope, leaseID uuid.UUID, in StepInput) (Step, error)
	UpdateStep(ctx context.Context, sc scope.Scope, id uuid.UUID, in StepInput) (Step, error)
	DeleteStep(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	AddRequest(ctx context.Context, sc scope.Scope, leaseID uuid.UUID, in RequestInput) (RequestView, error)
	UpdateRequest(ctx context.Context, sc scope.Scope, id uuid.UUID, in RequestInput) (RequestView, error)
	DeleteRequest(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	RequestLetter(ctx context.Context, sc scope.Scope, id uuid.UUID, kind string) (Letter, error)
	RuegeLetter(ctx context.Context, sc scope.Scope, leaseID uuid.UUID) (Letter, error)
	CreateStatement(ctx context.Context, sc scope.Scope, in StatementInput) (StatementView, error)
	UpdateStatement(ctx context.Context, sc scope.Scope, id uuid.UUID, in StatementInput) (StatementView, error)
	DeleteStatement(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	StatementLetter(ctx context.Context, sc scope.Scope, id uuid.UUID) (Letter, error)
	RequestCheck(ctx context.Context, sc scope.Scope) error
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(svc UseCases) *Server { return &Server{uc: svc} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(32 << 10)).Generated()},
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
	case err == nil:
		return problemResponse{}, false
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "forbidden", "only the owner may do that")
	case errors.Is(err, ErrConflict):
		return p(http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

// ---- conversions ----

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil || t.IsZero() {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := civil(d.Time)
	return &t
}

func amt(v decimal.Decimal) string { return v.StringFixed(2) }

func amtPtr(v *decimal.Decimal) *string {
	if v == nil {
		return nil
	}
	s := v.StringFixed(2)
	return &s
}

func parseAmt(s *string, field string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, field)
	}
	return &v, nil
}

func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func issues(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

func stepToAPI(s Step, viewer uuid.UUID) api.Step {
	return api.Step{Id: s.ID, LeaseId: s.LeaseID, From: date(s.From), Net: amtPtr(s.Net), Gross: amtPtr(s.Gross),
		Kind: api.StepKind(s.Kind), Status: api.StepStatus(s.Status), Source: api.StepSource(s.Source), Note: s.Note,
		IsShared: s.Visibility == scope.Household, IsMine: s.OwnerID == viewer}
}

func checkToAPI(c RequestCheck) api.RequestCheck {
	return api.RequestCheck{Kind: api.RequestKind(c.Kind), Current: amtPtr(c.Current), Requested: amt(c.Requested),
		Increase: amtPtr(c.Increase), IncreasePct: amtPtr(c.IncreasePct), ReplyBy: datePtr(c.ReplyBy), SueBy: datePtr(c.SueBy),
		OwedFrom: date(c.OwedFrom), LastChange: datePtr(c.LastChange), CapPct: c.CapPct.String(), CapReduced: c.CapReduced,
		CapBase: amtPtr(c.CapBase), CapBaseDate: date(c.CapBaseDate), CapLimit: amtPtr(c.CapLimit),
		RequestedPerM2: amtPtr(c.RequestedPerM2), RefPerM2: amtPtr(c.RefPerM2), RefSource: api.RequestCheckRefSource(c.RefSource),
		RefLimit: amtPtr(c.RefLimit), UpperLimit: amtPtr(c.UpperLimit), IndexLimit: amtPtr(c.IndexLimit), Allowed: amt(c.Allowed),
		Void: c.Void, Issues: issues(c.Issues)}
}

func requestToAPI(r Request, c RequestCheck, viewer uuid.UUID) api.Request {
	return api.Request{Id: r.ID, LeaseId: r.LeaseID, Kind: api.RequestKind(r.Kind), ReceivedOn: date(r.ReceivedOn),
		LetterDate: datePtr(r.LetterDate), RequestedRent: amt(r.RequestedRent), RequestedFrom: datePtr(r.RequestedFrom),
		Basis: api.Basis(r.Basis), LandlordRef: amtPtr(r.LandlordRef), IndexOld: amtPtr(r.IndexOld), IndexNew: amtPtr(r.IndexNew),
		Decision: api.Decision(r.Decision), DecidedOn: datePtr(r.DecidedOn), AgreedRent: amtPtr(r.AgreedRent), Note: r.Note,
		IsMine: r.OwnerID == viewer, Check: checkToAPI(c)}
}

func seriesToAPI(s *Series) api.Series {
	out := api.Series{Iban: s.IBAN, Name: s.Name, Shared: s.Shared, First: date(s.First), Last: date(s.Last),
		Points: make([]api.SeriesPoint, 0, len(s.Points)), Steps: make([]api.SeriesStep, 0, len(s.Steps))}
	for _, p := range s.Points {
		out.Points = append(out.Points, api.SeriesPoint{Month: date(p.Month), Amount: amt(p.Amount), Count: p.Count})
	}
	for _, x := range s.Steps {
		out.Steps = append(out.Steps, api.SeriesStep{From: date(x.From), Old: amt(x.Old), New: amt(x.New)})
	}
	return out
}

func leaseToAPI(v LeaseView, viewer uuid.UUID) api.Lease {
	l := v.Lease
	out := api.Lease{Id: l.ID, Status: api.LeaseStatus(l.Status), Title: l.Title, Landlord: l.Landlord,
		LandlordAddress: l.LandlordAddress, LandlordIban: l.LandlordIBAN, TenantNames: l.TenantNames,
		PropertyAddress: l.PropertyAddress, ContractId: l.ContractID, DocumentId: l.DocumentID, City: api.City(l.City),
		StartOn: datePtr(l.StartOn), EndOn: datePtr(l.EndOn), AreaM2: amtPtr(l.AreaM2), RentKind: api.RentKind(l.RentKind),
		PrepayOperating: amtPtr(l.PrepayOperating), PrepayHeating: amtPtr(l.PrepayHeating),
		Mietspiegel: api.Mietspiegel{Edition: l.MS.Edition, Field: l.MS.Field, Lower: amtPtr(l.MS.Lower), Mid: amtPtr(l.MS.Mid),
			Upper: amtPtr(l.MS.Upper), Own: amtPtr(l.MS.Own)},
		StartRef: amtPtr(l.StartRef), PrevRent: amtPtr(l.PrevRent), NewBuild: l.NewBuild, Modernised: l.Modernised,
		IndexBaseMonth: datePtr(l.IndexBaseMonth), IndexBaseValue: amtPtr(l.IndexBaseValue), Source: api.LeaseSource(l.Source),
		Note: l.Note, IsShared: l.Visibility == scope.Household, IsMine: l.OwnerID == viewer,
		Steps: make([]api.Step, 0, len(l.Steps)), Requests: make([]api.Request, 0, len(l.Requests))}
	for _, s := range v.shownSteps() {
		out.Steps = append(out.Steps, stepToAPI(s, viewer))
	}
	for _, r := range v.shownRequests() {
		out.Requests = append(out.Requests, requestToAPI(r.Request, r.Check, viewer))
	}
	o := v.Outlook
	out.Outlook = api.Outlook{Current: amtPtr(o.Current), PerM2: amtPtr(o.PerM2), EarliestRequest: datePtr(o.EarliestRequest),
		EarliestEffective: datePtr(o.EarliestEffective), CapLimit: amtPtr(o.CapLimit), CapPct: o.CapPct.String(),
		RefLimit: amtPtr(o.RefLimit), Issues: issues(o.Issues)}
	if o.NextStaffel != nil {
		out.Outlook.NextStaffelFrom, out.Outlook.NextStaffelNet = datePtr(&o.NextStaffel.From), amtPtr(o.NextStaffel.Net)
	}
	m := v.MPB
	out.Mpb = api.MPB{Applies: m.Applies, Reason: api.MPBReason(m.Reason), StartRent: amtPtr(m.StartRent), Limit: amtPtr(m.Limit),
		RefLimit: amtPtr(m.RefLimit), Over: m.Over, Excess: amtPtr(m.Excess), RuegeBy: datePtr(m.RuegeBy), Issues: issues(m.Issues)}
	if v.Series != nil {
		se := seriesToAPI(v.Series)
		out.Series = &se
	}
	if v.Contract != nil {
		out.Contract = &api.ContractRef{Id: v.Contract.ID, Name: v.Contract.Name, Amount: amt(v.Contract.Amount)}
	}
	return out
}

func statementToAPI(v StatementView) api.Statement {
	st, c := v.Statement, v.Check
	out := api.Statement{Id: st.ID, LeaseId: st.LeaseID, DocumentId: st.DocumentID, Source: api.StatementSource(st.Source),
		Title: st.Title, PeriodFrom: datePtr(st.PeriodFrom), PeriodTo: datePtr(st.PeriodTo), ReceivedOn: datePtr(st.ReceivedOn),
		AreaM2: amtPtr(st.AreaM2), Lines: make([]api.CostLine, 0, len(st.Lines)), LinesManual: st.LinesManual,
		HeatingMode: api.HeatingMode(st.HeatingMode), HeatingManual: st.HeatingManual,
		RemoteReadable: api.TriState(st.RemoteReadable), MonthlyInfo: api.TriState(st.MonthlyInfo), Balance: amtPtr(st.Balance),
		Advances: amtPtr(st.Advances), IsShared: st.Visibility == scope.Household, IsMine: v.Mine}
	for _, l := range st.Lines {
		out.Lines = append(out.Lines, api.CostLine{Cat: api.Category(l.Cat), Label: l.Label, Amount: amt(l.Amount)})
	}
	out.Check = api.StatementCheck{Months: c.Months, Area: amtPtr(c.Area), Benchmark: c.Benchmark,
		Cats: make([]api.CatCheck, 0, len(c.Cats)), Total: amt(c.Total), ColdPerM2: amtPtr(c.ColdPerM2),
		WarmPerM2: amtPtr(c.WarmPerM2), HeatingTotal: amt(c.HeatingTotal), HeatCutPct: c.HeatCutPct.String(),
		HeatCut: amt(c.HeatCut), HeatCutMaybe: c.HeatCutMaybe, NotAllowed: amt(c.NotAllowed),
		ObjectionBy: datePtr(c.ObjectionBy), Flags: issues(c.Flags)}
	for _, cc := range c.Cats {
		out.Check.Cats = append(out.Check.Cats, api.CatCheck{Cat: api.Category(cc.Cat), Amount: amt(cc.Amount),
			PerM2Month: amtPtr(cc.PerM2Month), Mean: amtPtr(cc.Mean), Upper: amtPtr(cc.Upper), Flag: api.CatCheckFlag(cc.Flag)})
	}
	return out
}

func letterToAPI(l Letter) api.Letter {
	return api.Letter{Kind: l.Kind, Subject: l.Subject, Body: l.Body, Explanation: l.Explanation}
}

func leaseInput(b *api.LeaseInput) (LeaseInput, error) {
	if b == nil {
		return LeaseInput{}, ErrInvalid
	}
	in := LeaseInput{Title: str(b.Title), Landlord: str(b.Landlord), LandlordAddress: str(b.LandlordAddress),
		LandlordIBAN: str(b.LandlordIban), TenantNames: str(b.TenantNames), PropertyAddress: str(b.PropertyAddress),
		ContractID: b.ContractId, DocumentID: b.DocumentId, StartOn: fromDate(b.StartOn), EndOn: fromDate(b.EndOn),
		IndexBaseMonth: fromDate(b.IndexBaseMonth), Note: str(b.Note), Shared: b.IsShared}
	if b.City != nil {
		in.City = string(*b.City)
	}
	if b.RentKind != nil {
		in.RentKind = string(*b.RentKind)
	}
	in.NewBuild = b.NewBuild != nil && *b.NewBuild
	in.Modernised = b.Modernised != nil && *b.Modernised
	var err error
	set := func(dst **decimal.Decimal, src *string, field string) {
		if err == nil {
			*dst, err = parseAmt(src, field)
		}
	}
	set(&in.AreaM2, b.AreaM2, "area_m2")
	set(&in.PrepayOperating, b.PrepayOperating, "prepay_operating")
	set(&in.PrepayHeating, b.PrepayHeating, "prepay_heating")
	set(&in.StartRef, b.StartRef, "start_ref")
	set(&in.PrevRent, b.PrevRent, "prev_rent")
	set(&in.IndexBaseValue, b.IndexBaseValue, "index_base_value")
	set(&in.StartRent, b.StartRent, "start_rent")
	if b.Mietspiegel != nil {
		in.MS.Edition, in.MS.Field = b.Mietspiegel.Edition, b.Mietspiegel.Field
		set(&in.MS.Lower, b.Mietspiegel.Lower, "mietspiegel.lower")
		set(&in.MS.Mid, b.Mietspiegel.Mid, "mietspiegel.mid")
		set(&in.MS.Upper, b.Mietspiegel.Upper, "mietspiegel.upper")
		set(&in.MS.Own, b.Mietspiegel.Own, "mietspiegel.own")
	}
	return in, err
}

func stepInput(b *api.StepInput) (StepInput, error) {
	if b == nil {
		return StepInput{}, ErrInvalid
	}
	in := StepInput{From: b.From.Time, Kind: string(b.Kind), Note: str(b.Note)}
	var err error
	if in.Net, err = parseAmt(b.Net, "net"); err != nil {
		return in, err
	}
	in.Gross, err = parseAmt(b.Gross, "gross")
	return in, err
}

func requestInput(b *api.RequestInput) (RequestInput, error) {
	if b == nil {
		return RequestInput{}, ErrInvalid
	}
	in := RequestInput{Kind: string(b.Kind), ReceivedOn: b.ReceivedOn.Time, LetterDate: fromDate(b.LetterDate),
		RequestedFrom: fromDate(b.RequestedFrom), DecidedOn: fromDate(b.DecidedOn), Note: str(b.Note)}
	if b.Basis != nil {
		in.Basis = string(*b.Basis)
	}
	if b.Decision != nil {
		in.Decision = string(*b.Decision)
	}
	req, err := parseAmt(&b.RequestedRent, "requested_rent")
	if err != nil || req == nil {
		return in, fmt.Errorf("%w: requested_rent", ErrInvalid)
	}
	in.RequestedRent = *req
	for _, f := range []struct {
		dst   **decimal.Decimal
		src   *string
		field string
	}{{&in.LandlordRef, b.LandlordRef, "landlord_ref"}, {&in.IndexOld, b.IndexOld, "index_old"},
		{&in.IndexNew, b.IndexNew, "index_new"}, {&in.AgreedRent, b.AgreedRent, "agreed_rent"}} {
		if *f.dst, err = parseAmt(f.src, f.field); err != nil {
			return in, err
		}
	}
	return in, nil
}

func statementInput(b *api.StatementInput) (StatementInput, error) {
	if b == nil {
		return StatementInput{}, ErrInvalid
	}
	in := StatementInput{LeaseID: b.LeaseId, Title: str(b.Title), PeriodFrom: fromDate(b.PeriodFrom),
		PeriodTo: fromDate(b.PeriodTo), ReceivedOn: fromDate(b.ReceivedOn), Shared: b.IsShared}
	if b.HeatingMode != nil {
		in.HeatingMode = string(*b.HeatingMode)
	}
	if b.RemoteReadable != nil {
		in.RemoteReadable = string(*b.RemoteReadable)
	}
	if b.MonthlyInfo != nil {
		in.MonthlyInfo = string(*b.MonthlyInfo)
	}
	var err error
	if in.AreaM2, err = parseAmt(b.AreaM2, "area_m2"); err != nil {
		return in, err
	}
	if in.Balance, err = parseAmt(b.Balance, "balance"); err != nil {
		return in, err
	}
	if in.Advances, err = parseAmt(b.Advances, "advances"); err != nil {
		return in, err
	}
	if b.Lines != nil {
		in.Lines = make([]CostLine, 0, len(*b.Lines))
		for _, l := range *b.Lines {
			a, err := parseAmt(&l.Amount, "line amount")
			if err != nil || a == nil {
				return in, fmt.Errorf("%w: line amount", ErrInvalid)
			}
			in.Lines = append(in.Lines, CostLine{Cat: string(l.Cat), Label: l.Label, Amount: *a})
		}
	}
	return in, nil
}

// ---- handlers ----

// GetRent implements api.StrictServerInterface.
func (s *Server) GetRent(ctx context.Context, _ api.GetRentRequestObject) (api.GetRentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			out := api.Overview{Leases: make([]api.Lease, 0, len(o.Leases)), Statements: make([]api.Statement, 0, len(o.Statements)),
				Unmatched: make([]api.Series, 0, len(o.Unmatched))}
			for _, l := range o.Leases {
				out.Leases = append(out.Leases, leaseToAPI(l, sc.UserID))
			}
			for _, st := range o.Statements {
				out.Statements = append(out.Statements, statementToAPI(st))
			}
			for _, se := range o.Unmatched {
				out.Unmatched = append(out.Unmatched, seriesToAPI(se))
			}
			return api.GetRent200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetRentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckRent implements api.StrictServerInterface.
func (s *Server) CheckRent(ctx context.Context, _ api.CheckRentRequestObject) (api.CheckRentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestCheck(ctx, sc); err == nil {
			return api.CheckRent202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckRentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateLease implements api.StrictServerInterface.
func (s *Server) CreateLease(ctx context.Context, req api.CreateLeaseRequestObject) (api.CreateLeaseResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in LeaseInput
		if in, err = leaseInput(req.Body); err == nil {
			var v LeaseView
			if v, err = s.uc.CreateLease(ctx, sc, in); err == nil {
				return api.CreateLease201JSONResponse(leaseToAPI(v, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateLeasedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateLease implements api.StrictServerInterface.
func (s *Server) UpdateLease(ctx context.Context, req api.UpdateLeaseRequestObject) (api.UpdateLeaseResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in LeaseInput
		if in, err = leaseInput(req.Body); err == nil {
			var v LeaseView
			if v, err = s.uc.UpdateLease(ctx, sc, req.Id, in); err == nil {
				return api.UpdateLease200JSONResponse(leaseToAPI(v, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateLeasedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteLease implements api.StrictServerInterface.
func (s *Server) DeleteLease(ctx context.Context, req api.DeleteLeaseRequestObject) (api.DeleteLeaseResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteLease(ctx, sc, req.Id); err == nil {
			return api.DeleteLease204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteLeasedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetLeaseStatus implements api.StrictServerInterface.
func (s *Server) SetLeaseStatus(ctx context.Context, req api.SetLeaseStatusRequestObject) (api.SetLeaseStatusResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var v LeaseView
		if v, err = s.uc.SetLeaseStatus(ctx, sc, req.Id, string(req.Body.Action)); err == nil {
			return api.SetLeaseStatus200JSONResponse(leaseToAPI(v, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetLeaseStatusdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddStep implements api.StrictServerInterface.
func (s *Server) AddStep(ctx context.Context, req api.AddStepRequestObject) (api.AddStepResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in StepInput
		if in, err = stepInput(req.Body); err == nil {
			var st Step
			if st, err = s.uc.AddStep(ctx, sc, req.Id, in); err == nil {
				return api.AddStep201JSONResponse(stepToAPI(st, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddStepdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateStep implements api.StrictServerInterface.
func (s *Server) UpdateStep(ctx context.Context, req api.UpdateStepRequestObject) (api.UpdateStepResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in StepInput
		if in, err = stepInput(req.Body); err == nil {
			var st Step
			if st, err = s.uc.UpdateStep(ctx, sc, req.Id, in); err == nil {
				return api.UpdateStep200JSONResponse(stepToAPI(st, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateStepdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteStep implements api.StrictServerInterface.
func (s *Server) DeleteStep(ctx context.Context, req api.DeleteStepRequestObject) (api.DeleteStepResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteStep(ctx, sc, req.Id); err == nil {
			return api.DeleteStep204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteStepdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddRequest implements api.StrictServerInterface.
func (s *Server) AddRequest(ctx context.Context, req api.AddRequestRequestObject) (api.AddRequestResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in RequestInput
		if in, err = requestInput(req.Body); err == nil {
			var v RequestView
			if v, err = s.uc.AddRequest(ctx, sc, req.Id, in); err == nil {
				return api.AddRequest201JSONResponse(requestToAPI(v.Request, v.Check, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddRequestdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateRequest implements api.StrictServerInterface.
func (s *Server) UpdateRequest(ctx context.Context, req api.UpdateRequestRequestObject) (api.UpdateRequestResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in RequestInput
		if in, err = requestInput(req.Body); err == nil {
			var v RequestView
			if v, err = s.uc.UpdateRequest(ctx, sc, req.Id, in); err == nil {
				return api.UpdateRequest200JSONResponse(requestToAPI(v.Request, v.Check, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateRequestdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteRequest implements api.StrictServerInterface.
func (s *Server) DeleteRequest(ctx context.Context, req api.DeleteRequestRequestObject) (api.DeleteRequestResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteRequest(ctx, sc, req.Id); err == nil {
			return api.DeleteRequest204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteRequestdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// RequestLetter implements api.StrictServerInterface.
func (s *Server) RequestLetter(ctx context.Context, req api.RequestLetterRequestObject) (api.RequestLetterResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var l Letter
		if l, err = s.uc.RequestLetter(ctx, sc, req.Id, req.Params.Kind); err == nil {
			return api.RequestLetter200JSONResponse(letterToAPI(l)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.RequestLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// RuegeLetter implements api.StrictServerInterface.
func (s *Server) RuegeLetter(ctx context.Context, req api.RuegeLetterRequestObject) (api.RuegeLetterResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var l Letter
		if l, err = s.uc.RuegeLetter(ctx, sc, req.Id); err == nil {
			return api.RuegeLetter200JSONResponse(letterToAPI(l)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.RuegeLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateStatement implements api.StrictServerInterface.
func (s *Server) CreateStatement(ctx context.Context, req api.CreateStatementRequestObject) (api.CreateStatementResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in StatementInput
		if in, err = statementInput(req.Body); err == nil {
			var v StatementView
			if v, err = s.uc.CreateStatement(ctx, sc, in); err == nil {
				return api.CreateStatement201JSONResponse(statementToAPI(v)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateStatement implements api.StrictServerInterface.
func (s *Server) UpdateStatement(ctx context.Context, req api.UpdateStatementRequestObject) (api.UpdateStatementResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in StatementInput
		if in, err = statementInput(req.Body); err == nil {
			var v StatementView
			if v, err = s.uc.UpdateStatement(ctx, sc, req.Id, in); err == nil {
				return api.UpdateStatement200JSONResponse(statementToAPI(v)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteStatement implements api.StrictServerInterface.
func (s *Server) DeleteStatement(ctx context.Context, req api.DeleteStatementRequestObject) (api.DeleteStatementResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteStatement(ctx, sc, req.Id); err == nil {
			return api.DeleteStatement204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// StatementLetter implements api.StrictServerInterface.
func (s *Server) StatementLetter(ctx context.Context, req api.StatementLetterRequestObject) (api.StatementLetterResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var l Letter
		if l, err = s.uc.StatementLetter(ctx, sc, req.Id); err == nil {
			return api.StatementLetter200JSONResponse(letterToAPI(l)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.StatementLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
