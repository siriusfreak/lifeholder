package cases

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/cases/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	List(ctx context.Context, sc scope.Scope, status Status) ([]Case, error)
	Create(ctx context.Context, sc scope.Scope, in Input) (Detail, error)
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Detail, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (Detail, error)
	SetVisibility(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (Detail, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	AddItem(ctx context.Context, sc scope.Scope, caseID uuid.UUID, in ItemInput) (Detail, error)
	RemoveItem(ctx context.Context, sc scope.Scope, caseID, itemID uuid.UUID) error
	ForSubject(ctx context.Context, sc scope.Scope, kind string, id uuid.UUID) ([]Case, error)
	AddTask(ctx context.Context, sc scope.Scope, caseID uuid.UUID, t NewTask) (Detail, error)
	Steps(ctx context.Context, sc scope.Scope, caseID uuid.UUID) ([]Step, error)
	Suggestions(ctx context.Context, sc scope.Scope) ([]Suggestion, error)
	AcceptSuggestion(ctx context.Context, sc scope.Scope, in AcceptInput) (Detail, error)
	DismissSuggestion(ctx context.Context, sc scope.Scope, key string) error
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(64 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// problem maps domain errors; ok is false for unexpected ones (500, logged).
func problem(err error) (int, apicommon.Problem, bool) {
	p := func(status int, code, detail string) (int, apicommon.Problem, bool) {
		return status, apicommon.NewProblem(status, code, detail), true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may do this")
	case errors.Is(err, ErrConflict):
		return p(http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

func day(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := d.Time
	return &t
}

func apiDate(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func toCase(c Case, sc scope.Scope) api.Case {
	return api.Case{Id: c.ID, IsMine: c.OwnerID == sc.UserID, Visibility: apicommon.Visibility(c.Visibility), Title: c.Title,
		Kind: api.Kind(c.Kind), Status: api.Status(c.Status), Reference: c.Reference, Notes: c.Notes,
		OpenedOn: openapi_types.Date{Time: c.OpenedOn}, ClosedOn: apiDate(c.ClosedOn), Items: c.Items,
		LastActivity: c.LastActivity, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
}

func toDetail(d Detail, sc scope.Scope) api.CaseDetail {
	c := toCase(d.Case, sc)
	c.LastActivity = d.lastActivity()
	out := api.CaseDetail{Id: c.Id, IsMine: c.IsMine, Visibility: c.Visibility, Title: c.Title, Kind: c.Kind,
		Status: c.Status, Reference: c.Reference, Notes: c.Notes, OpenedOn: c.OpenedOn, ClosedOn: c.ClosedOn,
		Items: c.Items, LastActivity: c.LastActivity, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		Timeline: make([]api.Item, len(d.Items))}
	for i, it := range d.Items {
		out.Timeline[i] = api.Item{Id: it.ID, Kind: api.ItemKind(it.Kind), SubjectId: it.SubjectID,
			IsMine: it.OwnerID == sc.UserID, Visibility: apicommon.Visibility(it.Visibility), Title: it.Title, Url: it.URL,
			Note: it.Note, OccurredOn: apiDate(it.OccurredOn), Origin: api.ItemOrigin(it.Origin), CreatedAt: it.CreatedAt,
			Unavailable: it.Unavailable}
	}
	return out
}

func toCases(cs []Case, sc scope.Scope) []api.Case {
	out := make([]api.Case, len(cs))
	for i, c := range cs {
		out[i] = toCase(c, sc)
	}
	return out
}

// ListCases implements api.StrictServerInterface.
func (s *Server) ListCases(ctx context.Context, req api.ListCasesRequestObject) (api.ListCasesResponseObject, error) {
	fail := func(err error) (api.ListCasesResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.ListCasesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var st Status
	if req.Params.Status != nil {
		st = Status(*req.Params.Status)
	}
	cs, err := s.uc.List(ctx, sc, st)
	if err != nil {
		return fail(err)
	}
	return api.ListCases200JSONResponse{Items: toCases(cs, sc)}, nil
}

func input(title *string, kind *api.Kind, status *api.Status, ref, notes *string, opened *openapi_types.Date) Input {
	in := Input{Title: title, Reference: ref, Notes: notes, OpenedOn: day(opened)}
	if kind != nil {
		k := Kind(*kind)
		in.Kind = &k
	}
	if status != nil {
		st := Status(*status)
		in.Status = &st
	}
	return in
}

// CreateCase implements api.StrictServerInterface.
func (s *Server) CreateCase(ctx context.Context, req api.CreateCaseRequestObject) (api.CreateCaseResponseObject, error) {
	fail := func(err error) (api.CreateCaseResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.CreateCasedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(ErrInvalid)
	}
	b := req.Body
	in := input(&b.Title, b.Kind, b.Status, b.Reference, b.Notes, b.OpenedOn)
	if b.Visibility != nil {
		v := scope.Visibility(*b.Visibility)
		in.Visibility = &v
	}
	d, err := s.uc.Create(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	return api.CreateCase201JSONResponse(toDetail(d, sc)), nil
}

// CasesForSubject implements api.StrictServerInterface.
func (s *Server) CasesForSubject(ctx context.Context, req api.CasesForSubjectRequestObject) (api.CasesForSubjectResponseObject, error) {
	fail := func(err error) (api.CasesForSubjectResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.CasesForSubjectdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	cs, err := s.uc.ForSubject(ctx, sc, string(req.Params.Kind), req.Params.Id)
	if err != nil {
		return fail(err)
	}
	return api.CasesForSubject200JSONResponse{Items: toCases(cs, sc)}, nil
}

// ListCaseSuggestions implements api.StrictServerInterface.
func (s *Server) ListCaseSuggestions(ctx context.Context, _ api.ListCaseSuggestionsRequestObject) (api.ListCaseSuggestionsResponseObject, error) {
	fail := func(err error) (api.ListCaseSuggestionsResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.ListCaseSuggestionsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	list, err := s.uc.Suggestions(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := api.ListCaseSuggestions200JSONResponse{Items: make([]api.Suggestion, len(list))}
	for i, sg := range list {
		recs := make([]api.SuggestedRecord, len(sg.Records))
		for j, r := range sg.Records {
			recs[j] = api.SuggestedRecord{Kind: api.ItemKind(r.Kind), Id: r.ID, Title: r.Title, Date: apiDate(r.Date),
				Visibility: apicommon.Visibility(r.Visibility)}
			if r.URL != "" {
				u := r.URL
				recs[j].Url = &u
			}
		}
		out.Items[i] = api.Suggestion{Key: sg.Key, Title: sg.Title, Kind: api.Kind(sg.Kind), Reference: sg.Reference,
			RefKind: api.SuggestionRefKind(sg.RefKind), CaseId: sg.CaseID, Records: recs}
		if sg.Issuer != "" {
			issuer := sg.Issuer
			out.Items[i].Issuer = &issuer
		}
		if sg.Year != 0 {
			year := sg.Year
			out.Items[i].Year = &year
		}
		if sg.CaseID != nil {
			t := sg.CaseTitle
			out.Items[i].CaseTitle = &t
		}
	}
	return out, nil
}

// AcceptCaseSuggestion implements api.StrictServerInterface.
func (s *Server) AcceptCaseSuggestion(ctx context.Context, req api.AcceptCaseSuggestionRequestObject) (api.AcceptCaseSuggestionResponseObject, error) {
	fail := func(err error) (api.AcceptCaseSuggestionResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.AcceptCaseSuggestiondefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(ErrInvalid)
	}
	in := AcceptInput{Key: req.Body.Key}
	if req.Body.Title != nil {
		in.Title = *req.Body.Title
	}
	if req.Body.Kind != nil {
		k := Kind(*req.Body.Kind)
		in.Kind = &k
	}
	if req.Body.Visibility != nil {
		in.Visibility = scope.Visibility(*req.Body.Visibility)
	}
	d, err := s.uc.AcceptSuggestion(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	return api.AcceptCaseSuggestion200JSONResponse(toDetail(d, sc)), nil
}

// DismissCaseSuggestion implements api.StrictServerInterface.
func (s *Server) DismissCaseSuggestion(ctx context.Context, req api.DismissCaseSuggestionRequestObject) (api.DismissCaseSuggestionResponseObject, error) {
	fail := func(err error) (api.DismissCaseSuggestionResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.DismissCaseSuggestiondefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(ErrInvalid)
	}
	if err := s.uc.DismissSuggestion(ctx, sc, req.Body.Key); err != nil {
		return fail(err)
	}
	return api.DismissCaseSuggestion204Response{}, nil
}

// GetCase implements api.StrictServerInterface.
func (s *Server) GetCase(ctx context.Context, req api.GetCaseRequestObject) (api.GetCaseResponseObject, error) {
	fail := func(err error) (api.GetCaseResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.GetCasedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	d, err := s.uc.Get(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.GetCase200JSONResponse(toDetail(d, sc)), nil
}

// UpdateCase implements api.StrictServerInterface.
func (s *Server) UpdateCase(ctx context.Context, req api.UpdateCaseRequestObject) (api.UpdateCaseResponseObject, error) {
	fail := func(err error) (api.UpdateCaseResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.UpdateCasedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(ErrInvalid)
	}
	b := req.Body
	d, err := s.uc.Update(ctx, sc, req.Id, input(b.Title, b.Kind, b.Status, b.Reference, b.Notes, b.OpenedOn))
	if err != nil {
		return fail(err)
	}
	return api.UpdateCase200JSONResponse(toDetail(d, sc)), nil
}

// DeleteCase implements api.StrictServerInterface.
func (s *Server) DeleteCase(ctx context.Context, req api.DeleteCaseRequestObject) (api.DeleteCaseResponseObject, error) {
	fail := func(err error) (api.DeleteCaseResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.DeleteCasedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.Delete(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteCase204Response{}, nil
}

// SetCaseVisibility implements api.StrictServerInterface.
func (s *Server) SetCaseVisibility(ctx context.Context, req api.SetCaseVisibilityRequestObject) (api.SetCaseVisibilityResponseObject, error) {
	fail := func(err error) (api.SetCaseVisibilityResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.SetCaseVisibilitydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(ErrInvalid)
	}
	d, err := s.uc.SetVisibility(ctx, sc, req.Id, scope.Visibility(req.Body.Visibility))
	if err != nil {
		return fail(err)
	}
	return api.SetCaseVisibility200JSONResponse(toDetail(d, sc)), nil
}

// AddCaseItem implements api.StrictServerInterface.
func (s *Server) AddCaseItem(ctx context.Context, req api.AddCaseItemRequestObject) (api.AddCaseItemResponseObject, error) {
	fail := func(err error) (api.AddCaseItemResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.AddCaseItemdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(ErrInvalid)
	}
	in := ItemInput{Kind: string(req.Body.Kind), SubjectID: req.Body.SubjectId, OccurredOn: day(req.Body.OccurredOn)}
	if req.Body.Note != nil {
		in.Note = *req.Body.Note
	}
	d, err := s.uc.AddItem(ctx, sc, req.Id, in)
	if err != nil {
		return fail(err)
	}
	return api.AddCaseItem200JSONResponse(toDetail(d, sc)), nil
}

// RemoveCaseItem implements api.StrictServerInterface.
func (s *Server) RemoveCaseItem(ctx context.Context, req api.RemoveCaseItemRequestObject) (api.RemoveCaseItemResponseObject, error) {
	fail := func(err error) (api.RemoveCaseItemResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.RemoveCaseItemdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.RemoveItem(ctx, sc, req.Id, req.ItemId); err != nil {
		return fail(err)
	}
	return api.RemoveCaseItem204Response{}, nil
}

// AddCaseTask implements api.StrictServerInterface.
func (s *Server) AddCaseTask(ctx context.Context, req api.AddCaseTaskRequestObject) (api.AddCaseTaskResponseObject, error) {
	fail := func(err error) (api.AddCaseTaskResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.AddCaseTaskdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(ErrInvalid)
	}
	t := NewTask{Title: req.Body.Title, Due: day(req.Body.DueOn)}
	if req.Body.Notes != nil {
		t.Notes = *req.Body.Notes
	}
	d, err := s.uc.AddTask(ctx, sc, req.Id, t)
	if err != nil {
		return fail(err)
	}
	return api.AddCaseTask200JSONResponse(toDetail(d, sc)), nil
}

// CaseSteps implements api.StrictServerInterface.
func (s *Server) CaseSteps(ctx context.Context, req api.CaseStepsRequestObject) (api.CaseStepsResponseObject, error) {
	fail := func(err error) (api.CaseStepsResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.CaseStepsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	steps, err := s.uc.Steps(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := api.CaseSteps200JSONResponse{Items: make([]api.Step, len(steps))}
	for i, st := range steps {
		out.Items[i] = api.Step{Key: st.Key, Title: st.Title, Notes: st.Notes, Law: st.Law, Url: st.URL, DueOn: apiDate(st.Due)}
	}
	return out, nil
}
