package health

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/packs/de/health/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope, year int) (Overview, error)
	SaveProfile(ctx context.Context, sc scope.Scope, p Profile) (Profile, error)
	AddEntry(ctx context.Context, sc scope.Scope, in EntryInput) (Entry, error)
	UpdateEntry(ctx context.Context, sc scope.Scope, id uuid.UUID, p EntryPatch) (Entry, error)
	DeleteEntry(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SaveYear(ctx context.Context, sc scope.Scope, year int, in YearInput) (BonusYear, error)
	RequestCheck(ctx context.Context, sc scope.Scope) error
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the health routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(4 << 10)).Generated()},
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

func amountPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func profileToAPI(p Profile) api.Profile {
	return api.Profile{InsurerName: p.InsurerName, InsurerIban: p.InsurerIBAN, MemberNo: p.MemberNo, WatchZusatz: p.WatchZusatz,
		BonusProgramme: p.BonusProgramme, BonusDeadlineMonth: p.BonusDeadlineMonth, BonusDeadlineDay: p.BonusDeadlineDay,
		Bonusheft: p.Bonusheft, Saved: p.Saved}
}

func entryToAPI(e Entry) api.Entry {
	return api.Entry{Id: e.ID, Kind: api.Kind(e.Kind), DoneOn: date(e.DoneOn), Title: e.Title,
		Source: api.EntrySource(e.Source), Status: api.EntryStatus(e.Status)}
}

func yearToAPI(y BonusYear) api.BonusYear {
	ids := y.PayoutTxIDs
	if ids == nil {
		ids = []uuid.UUID{}
	}
	return api.BonusYear{Year: y.Year, SubmittedOn: datePtr(y.SubmittedOn), PayoutAmount: amountPtr(y.PayoutAmount),
		PaidOn: datePtr(y.PaidOn), PayoutTransactionIds: ids, PayoutManual: y.PayoutManual}
}

func monthToAPI(m ZusatzMonth) api.ZusatzMonth {
	return api.ZusatzMonth{Period: date(m.Period), Employer: m.Employer, Kv: m.KV.StringFixed(2), Base: m.Base.StringFixed(2),
		Capped: m.Capped, EmployeeRate: m.EmployeeRate.StringFixed(3), Zusatz: m.Zusatz.StringFixed(2)}
}

func zusatzToAPI(z ZusatzStatus) api.Zusatz {
	out := api.Zusatz{Months: make([]api.ZusatzMonth, 0, len(z.Months)), Skipped: z.Skipped, AverageYear: z.AverageYear,
		Average: z.Average.StringFixed(2), AverageKnown: z.AverageKnown, AboveAverage: z.AboveAverage, Rose: z.Rose,
		PerYearVsAverage: z.PerYearVsAverage.StringFixed(0), PerYearChange: z.PerYearChange.StringFixed(0),
		Previous: amountPtr(z.Previous), SpecialRightUntil: datePtr(z.SpecialRightUntil), MembershipEnds: datePtr(z.MembershipEnds)}
	for _, m := range z.Months {
		out.Months = append(out.Months, monthToAPI(m))
	}
	if z.Current != nil {
		c := monthToAPI(*z.Current)
		out.Current = &c
		out.Since = datePtr(&z.Since)
	}
	return out
}

// GetHealthOverview implements api.StrictServerInterface.
func (s *Server) GetHealthOverview(ctx context.Context, req api.GetHealthOverviewRequestObject) (api.GetHealthOverviewResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc, req.Params.Year); err == nil {
			out := api.Overview{Year: o.Year, Profile: profileToAPI(o.Profile), Zusatz: zusatzToAPI(o.Zusatz),
				Entries: make([]api.Entry, 0, len(o.Entries)), Bonus: yearToAPI(o.Bonus), Deadline: date(o.Deadline),
				DentistOn: datePtr(o.DentistOn), Params: make([]api.YearParams, 0, len(o.Params))}
			for _, e := range o.Entries {
				out.Entries = append(out.Entries, entryToAPI(e))
			}
			for _, p := range o.Params {
				out.Params = append(out.Params, api.YearParams{Year: p.Year, AverageZusatz: p.AverageZusatz.StringFixed(2),
					KvBbgMonth: p.KVBBGMonth.StringFixed(2), Source: p.Source})
			}
			return api.GetHealthOverview200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetHealthOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SaveHealthProfile implements api.StrictServerInterface.
func (s *Server) SaveHealthProfile(ctx context.Context, req api.SaveHealthProfileRequestObject) (api.SaveHealthProfileResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var p Profile
		if p, err = s.uc.SaveProfile(ctx, sc, Profile{InsurerName: b.InsurerName, InsurerIBAN: b.InsurerIban, MemberNo: deref(b.MemberNo),
			WatchZusatz: b.WatchZusatz, BonusProgramme: b.BonusProgramme, BonusDeadlineMonth: b.BonusDeadlineMonth,
			BonusDeadlineDay: b.BonusDeadlineDay, Bonusheft: b.Bonusheft}); err == nil {
			return api.SaveHealthProfile200JSONResponse(profileToAPI(p)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SaveHealthProfiledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddHealthEntry implements api.StrictServerInterface.
func (s *Server) AddHealthEntry(ctx context.Context, req api.AddHealthEntryRequestObject) (api.AddHealthEntryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		in := EntryInput{Kind: Kind(req.Body.Kind), DoneOn: req.Body.DoneOn.Time}
		if req.Body.Title != nil {
			in.Title = *req.Body.Title
		}
		var e Entry
		if e, err = s.uc.AddEntry(ctx, sc, in); err == nil {
			return api.AddHealthEntry201JSONResponse(entryToAPI(e)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddHealthEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateHealthEntry implements api.StrictServerInterface.
func (s *Server) UpdateHealthEntry(ctx context.Context, req api.UpdateHealthEntryRequestObject) (api.UpdateHealthEntryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		p := EntryPatch{Title: b.Title, DoneOn: fromDate(b.DoneOn)}
		if b.Kind != nil {
			k := Kind(*b.Kind)
			p.Kind = &k
		}
		if b.Status != nil {
			st := string(*b.Status)
			p.Status = &st
		}
		var e Entry
		if e, err = s.uc.UpdateEntry(ctx, sc, req.Id, p); err == nil {
			return api.UpdateHealthEntry200JSONResponse(entryToAPI(e)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateHealthEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteHealthEntry implements api.StrictServerInterface.
func (s *Server) DeleteHealthEntry(ctx context.Context, req api.DeleteHealthEntryRequestObject) (api.DeleteHealthEntryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteEntry(ctx, sc, req.Id); err == nil {
			return api.DeleteHealthEntry204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteHealthEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SaveHealthBonusYear implements api.StrictServerInterface.
func (s *Server) SaveHealthBonusYear(ctx context.Context, req api.SaveHealthBonusYearRequestObject) (api.SaveHealthBonusYearResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		in := YearInput{SubmittedOn: fromDate(b.SubmittedOn), ManualPayout: b.ManualPayout != nil && *b.ManualPayout,
			PaidOn: fromDate(b.PaidOn)}
		if b.PayoutAmount != nil {
			a, perr := decimal.NewFromString(*b.PayoutAmount)
			if perr != nil {
				err = ErrInvalid
			}
			in.Amount = &a
		}
		if err == nil {
			var y BonusYear
			if y, err = s.uc.SaveYear(ctx, sc, req.Year, in); err == nil {
				return api.SaveHealthBonusYear200JSONResponse(yearToAPI(y)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SaveHealthBonusYeardefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckHealth implements api.StrictServerInterface.
func (s *Server) CheckHealth(ctx context.Context, _ api.CheckHealthRequestObject) (api.CheckHealthResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestCheck(ctx, sc); err == nil {
			return api.CheckHealth202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckHealthdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
