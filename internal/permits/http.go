package permits

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/permits/api"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	InitialReadiness(ctx context.Context, sc scope.Scope) Readiness
	AddHolder(ctx context.Context, sc scope.Scope, in HolderInput) (Holder, error)
	SaveHolder(ctx context.Context, sc scope.Scope, id uuid.UUID, in HolderInput) (Holder, error)
	DeleteHolder(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	AddDocument(ctx context.Context, sc scope.Scope, in DocumentInput) (DocumentView, error)
	SaveDocument(ctx context.Context, sc scope.Scope, id uuid.UUID, in DocumentInput) (DocumentView, error)
	DeleteDocument(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SetStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, in StatusInput) (DocumentView, error)
	SetVisibility(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (DocumentView, error)
	AddTrip(ctx context.Context, sc scope.Scope, in TripInput) (Trip, error)
	SaveTrip(ctx context.Context, sc scope.Scope, id uuid.UUID, in TripInput) (Trip, error)
	DeleteTrip(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	RequestCheck(ctx context.Context, sc scope.Scope) error
}

// Server implements the generated strict server.
type Server struct {
	uc  UseCases
	now func() time.Time
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc, now: time.Now} }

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

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := civil(d.Time)
	return &t
}

func deref[T any](s *T) T {
	var zero T
	if s == nil {
		return zero
	}
	return *s
}

func checksToAPI(cs []Check) []api.Check {
	out := make([]api.Check, 0, len(cs))
	for _, c := range cs {
		a := api.Check{Key: c.Key, Ok: c.OK, Have: c.Have, Need: c.Need}
		if c.Level != "" {
			l := c.Level
			a.Level = &l
		}
		out = append(out, a)
	}
	return out
}

func readinessToAPI(r Readiness) api.Readiness {
	out := api.Readiness{Settled: r.Settled, Abroad: api.Abroad{LimitMonths: r.Abroad.LimitMonths, LimitBasis: r.Abroad.LimitBasis,
		DaysLast12Months: r.Abroad.DaysLast12Months, DaysSinceStart: r.Abroad.DaysSinceStart, LongestDays: r.Abroad.LongestDays,
		TripsCounted: r.Abroad.TripsCounted, Proposed: r.Abroad.Proposed, CurrentTripId: r.Abroad.CurrentTripID,
		ReturnBy: datePtr(r.Abroad.ReturnBy)}}
	if c := r.Current; c != nil {
		k := api.DocKind(c.Kind)
		id := c.ID
		out.CurrentKind, out.CurrentDocumentId, out.CurrentValidUntil = &k, &id, datePtr(c.ValidUntil())
	}
	if s := r.NE; s != nil {
		out.Ne = &api.SettlementReadiness{Track: api.SettlementReadinessTrack(s.Track), Basis: s.Basis, Since: datePtr(s.Since),
			RequiredMonths: s.RequiredMonths, TitleMonths: s.TitleMonths, RvMonths: s.RVMonths, RvFromPayslips: s.RVFromPayslips,
			ReadyOn: datePtr(s.ReadyOn), Checks: checksToAPI(s.Checks), Ready: s.Ready}
	}
	if n := r.Naturalisation; n != nil {
		out.Naturalisation = &api.NaturalisationReadiness{ResidenceStart: datePtr(n.ResidenceStart), InterruptedBy: n.InterruptedBy,
			ResidenceMonths: n.ResidenceMonths, RequiredMonths: n.RequiredMonths, ReadyOn: datePtr(n.ReadyOn),
			Checks: checksToAPI(n.Checks), Ready: n.Ready}
	}
	return out
}

func holderToAPI(h Holder, r Readiness) api.Holder {
	aliases := h.Aliases
	if aliases == nil {
		aliases = []string{}
	}
	return api.Holder{Id: h.ID, Name: h.Name, IsSelf: h.IsSelf, Aliases: aliases, ResidentSince: datePtr(h.ResidentSince),
		BlueCardSince: datePtr(h.BlueCardSince), GermanLevel: api.GermanLevel(h.GermanLevel), TestPassedOn: datePtr(h.TestPassedOn),
		LivelihoodOk: h.LivelihoodOK, RvMonthsManual: h.RVMonthsManual, RvManualThrough: datePtr(h.RVManualThrough),
		Readiness: readinessToAPI(r)}
}

func documentToAPI(v DocumentView) api.Document {
	d := v.shown()
	return api.Document{Id: d.ID, HolderId: d.HolderID, HolderName: d.HolderName, HolderHint: d.HolderHint, Kind: api.DocKind(d.Kind),
		Title: d.Title, Country: d.Country, NumberTail: d.NumberTail, IssuedOn: datePtr(d.IssuedOn), ExpiresOn: datePtr(d.ExpiresOn),
		TitleValidUntil: datePtr(d.TitleValidUntil), Unlimited: d.Unlimited, LegalBasis: d.LegalBasis, DocumentId: d.DocumentID,
		Source: api.DocumentSource(d.Source), Status: api.ItemStatus(d.Status), Notes: d.Notes,
		Visibility: apicommon.Visibility(d.Visibility), IsMine: v.Mine, State: api.DocState(v.State), DueOn: datePtr(v.DueOn)}
}

func tripToAPI(t Trip, today time.Time) api.Trip {
	return api.Trip{Id: t.ID, HolderId: t.HolderID, LeftOn: openapi_types.Date{Time: t.LeftOn}, ReturnedOn: datePtr(t.ReturnedOn),
		Destination: t.Destination, Source: api.TripSource(t.Source), Status: api.ItemStatus(t.Status), Days: t.Days(today)}
}

func holderInput(b *api.HolderInput) HolderInput {
	return HolderInput{Name: b.Name, ResidentSince: fromDate(b.ResidentSince), BlueCardSince: fromDate(b.BlueCardSince),
		GermanLevel: string(b.GermanLevel), TestPassedOn: fromDate(b.TestPassedOn), LivelihoodOK: b.LivelihoodOk,
		RVMonthsManual: b.RvMonthsManual, RVManualThrough: fromDate(b.RvManualThrough)}
}

func documentInput(b *api.DocumentInput) DocumentInput {
	return DocumentInput{HolderID: b.HolderId, Kind: Kind(b.Kind), Title: deref(b.Title), Country: deref(b.Country),
		NumberTail: deref(b.NumberTail), IssuedOn: fromDate(b.IssuedOn), ExpiresOn: fromDate(b.ExpiresOn),
		TitleValidUntil: fromDate(b.TitleValidUntil), Unlimited: b.Unlimited != nil && *b.Unlimited,
		LegalBasis: deref(b.LegalBasis), DocumentID: b.DocumentId, Notes: deref(b.Notes)}
}

func tripInput(b *api.TripInput) TripInput {
	return TripInput{HolderID: b.HolderId, LeftOn: b.LeftOn.Time, ReturnedOn: fromDate(b.ReturnedOn), Destination: deref(b.Destination),
		StillAbroad: deref(b.StillAbroad)}
}

// GetPermitsOverview implements api.StrictServerInterface.
func (s *Server) GetPermitsOverview(ctx context.Context, _ api.GetPermitsOverviewRequestObject) (api.GetPermitsOverviewResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			out := api.Overview{Today: openapi_types.Date{Time: o.Today}, Holders: make([]api.Holder, 0, len(o.Holders)),
				Documents: make([]api.Document, 0, len(o.Documents)), Shared: make([]api.Document, 0, len(o.Shared)),
				Trips: make([]api.Trip, 0, len(o.Trips)), Sources: sourcesToAPI(o.Sources)}
			for _, h := range o.Holders {
				out.Holders = append(out.Holders, holderToAPI(h.Holder, h.Readiness))
			}
			for _, d := range o.Documents {
				out.Documents = append(out.Documents, documentToAPI(d))
			}
			for _, d := range o.Shared {
				out.Shared = append(out.Shared, documentToAPI(d))
			}
			for _, t := range o.Trips {
				out.Trips = append(out.Trips, tripToAPI(t, o.Today))
			}
			return api.GetPermitsOverview200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetPermitsOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddPermitHolder implements api.StrictServerInterface.
func (s *Server) AddPermitHolder(ctx context.Context, req api.AddPermitHolderRequestObject) (api.AddPermitHolderResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var h Holder
		if h, err = s.uc.AddHolder(ctx, sc, holderInput(req.Body)); err == nil {
			return api.AddPermitHolder201JSONResponse(holderToAPI(h, s.uc.InitialReadiness(ctx, sc))), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddPermitHolderdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SavePermitHolder implements api.StrictServerInterface.
func (s *Server) SavePermitHolder(ctx context.Context, req api.SavePermitHolderRequestObject) (api.SavePermitHolderResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var h Holder
		if h, err = s.uc.SaveHolder(ctx, sc, req.Id, holderInput(req.Body)); err == nil {
			return api.SavePermitHolder200JSONResponse(holderToAPI(h, s.uc.InitialReadiness(ctx, sc))), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SavePermitHolderdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeletePermitHolder implements api.StrictServerInterface.
func (s *Server) DeletePermitHolder(ctx context.Context, req api.DeletePermitHolderRequestObject) (api.DeletePermitHolderResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteHolder(ctx, sc, req.Id); err == nil {
			return api.DeletePermitHolder204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeletePermitHolderdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddPermitDocument implements api.StrictServerInterface.
func (s *Server) AddPermitDocument(ctx context.Context, req api.AddPermitDocumentRequestObject) (api.AddPermitDocumentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var d DocumentView
		if d, err = s.uc.AddDocument(ctx, sc, documentInput(req.Body)); err == nil {
			return api.AddPermitDocument201JSONResponse(documentToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddPermitDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SavePermitDocument implements api.StrictServerInterface.
func (s *Server) SavePermitDocument(ctx context.Context, req api.SavePermitDocumentRequestObject) (api.SavePermitDocumentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var d DocumentView
		if d, err = s.uc.SaveDocument(ctx, sc, req.Id, documentInput(req.Body)); err == nil {
			return api.SavePermitDocument200JSONResponse(documentToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SavePermitDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeletePermitDocument implements api.StrictServerInterface.
func (s *Server) DeletePermitDocument(ctx context.Context, req api.DeletePermitDocumentRequestObject) (api.DeletePermitDocumentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteDocument(ctx, sc, req.Id); err == nil {
			return api.DeletePermitDocument204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeletePermitDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetPermitDocumentStatus implements api.StrictServerInterface.
func (s *Server) SetPermitDocumentStatus(ctx context.Context, req api.SetPermitDocumentStatusRequestObject) (api.SetPermitDocumentStatusResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var d DocumentView
		if d, err = s.uc.SetStatus(ctx, sc, req.Id, StatusInput{Status: string(b.Status), HolderID: b.HolderId,
			NewHolderName: deref(b.NewHolderName)}); err == nil {
			return api.SetPermitDocumentStatus200JSONResponse(documentToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetPermitDocumentStatusdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetPermitDocumentVisibility implements api.StrictServerInterface.
func (s *Server) SetPermitDocumentVisibility(ctx context.Context, req api.SetPermitDocumentVisibilityRequestObject) (api.SetPermitDocumentVisibilityResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var d DocumentView
		if d, err = s.uc.SetVisibility(ctx, sc, req.Id, scope.Visibility(req.Body.Visibility)); err == nil {
			return api.SetPermitDocumentVisibility200JSONResponse(documentToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetPermitDocumentVisibilitydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddPermitTrip implements api.StrictServerInterface.
func (s *Server) AddPermitTrip(ctx context.Context, req api.AddPermitTripRequestObject) (api.AddPermitTripResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var t Trip
		if t, err = s.uc.AddTrip(ctx, sc, tripInput(req.Body)); err == nil {
			return api.AddPermitTrip201JSONResponse(tripToAPI(t, civil(s.now()))), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddPermitTripdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SavePermitTrip implements api.StrictServerInterface.
func (s *Server) SavePermitTrip(ctx context.Context, req api.SavePermitTripRequestObject) (api.SavePermitTripResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var t Trip
		if t, err = s.uc.SaveTrip(ctx, sc, req.Id, tripInput(req.Body)); err == nil {
			return api.SavePermitTrip200JSONResponse(tripToAPI(t, civil(s.now()))), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SavePermitTripdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeletePermitTrip implements api.StrictServerInterface.
func (s *Server) DeletePermitTrip(ctx context.Context, req api.DeletePermitTripRequestObject) (api.DeletePermitTripResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteTrip(ctx, sc, req.Id); err == nil {
			return api.DeletePermitTrip204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeletePermitTripdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckPermits implements api.StrictServerInterface.
func (s *Server) CheckPermits(ctx context.Context, _ api.CheckPermitsRequestObject) (api.CheckPermitsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestCheck(ctx, sc); err == nil {
			return api.CheckPermits202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckPermitsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// sourcesToAPI are the page's citations (the household's law's; none without one).
func sourcesToAPI(ss []residencelaw.Source) []api.Source {
	out := make([]api.Source, len(ss))
	for i, src := range ss {
		out[i] = api.Source{Key: src.Key, Label: src.Label, Url: src.URL}
	}
	return out
}
