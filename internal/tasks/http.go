package tasks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/tasks/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Create(ctx context.Context, sc scope.Scope, n NewTask) (Task, bool, error)
	List(ctx context.Context, sc scope.Scope, f ListFilter) ([]Task, error)
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Task, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Task, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Deadlines(ctx context.Context, sc scope.Scope, horizonDays int) ([]DeadlineItem, time.Time, error)
	Activity(ctx context.Context, sc scope.Scope, month time.Time) (MonthActivity, error)
	Templates(ctx context.Context, sc scope.Scope) ([]TemplateState, error)
	SetTemplate(ctx context.Context, sc scope.Scope, key string, ch TemplateChange) (TemplateState, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// maxBody bounds JSON request bodies (notes are at most 4000 characters).
const maxBody = 32 << 10

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// problem maps domain errors to problems with stable codes the UI translates; ok is false for
// unexpected errors (500, logged).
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
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

// ListTasks implements api.StrictServerInterface.
func (s *Server) ListTasks(ctx context.Context, req api.ListTasksRequestObject) (api.ListTasksResponseObject, error) {
	fail := func(err error) (api.ListTasksResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.ListTasksdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	q := req.Params
	f := ListFilter{Open: true}
	if q.Scope != nil {
		if !q.Scope.Valid() {
			return fail(fmt.Errorf("%w: scope", ErrInvalid))
		}
		f.Scope = ListScope(*q.Scope)
	}
	if q.State != nil {
		if !q.State.Valid() {
			return fail(fmt.Errorf("%w: state", ErrInvalid))
		}
		f.Open = *q.State == "open"
	}
	if q.Limit != nil {
		if *q.Limit < 1 {
			return fail(fmt.Errorf("%w: limit", ErrInvalid))
		}
		f.Limit = int(*q.Limit)
	}
	items, err := s.uc.List(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListTasks200JSONResponse{Items: make([]api.Task, len(items))}
	for i, t := range items {
		out.Items[i] = toAPI(t, sc)
	}
	return out, nil
}

// CreateTask implements api.StrictServerInterface.
func (s *Server) CreateTask(ctx context.Context, req api.CreateTaskRequestObject) (api.CreateTaskResponseObject, error) {
	fail := func(err error) (api.CreateTaskResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.CreateTaskdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	b := req.Body
	n := NewTask{Title: b.Title, Origin: OriginUser}
	if b.Notes != nil {
		n.Notes = *b.Notes
	}
	if b.Due != nil {
		n.Due = &b.Due.Time
	}
	if b.Visibility != nil {
		n.Visibility = scope.Visibility(*b.Visibility)
	}
	if b.Recurrence != nil {
		n.Recurrence = recurrenceFromAPI(*b.Recurrence)
	}
	if b.RecurEvery != nil {
		n.RecurEvery = int(*b.RecurEvery)
	}
	if b.RecurUnit != nil {
		n.RecurUnit = Unit(*b.RecurUnit)
	}
	if b.RecurFrom != nil {
		n.RecurFrom = RecurFrom(*b.RecurFrom)
	}
	if b.Assignee != nil {
		n.Assign = assignFromREST(string(*b.Assignee))
	}
	if b.Rotation != nil {
		n.Rotation = Rotation(*b.Rotation)
	}
	t, _, err := s.uc.Create(ctx, sc, n)
	if err != nil {
		return fail(err)
	}
	return api.CreateTask201JSONResponse(toAPI(t, sc)), nil
}

// GetTask implements api.StrictServerInterface.
func (s *Server) GetTask(ctx context.Context, req api.GetTaskRequestObject) (api.GetTaskResponseObject, error) {
	fail := func(err error) (api.GetTaskResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.GetTaskdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	t, err := s.uc.Get(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.GetTask200JSONResponse(toAPI(t, sc)), nil
}

// UpdateTask implements api.StrictServerInterface.
func (s *Server) UpdateTask(ctx context.Context, req api.UpdateTaskRequestObject) (api.UpdateTaskResponseObject, error) {
	fail := func(err error) (api.UpdateTaskResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.UpdateTaskdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var p Patch
	if b := req.Body; b != nil {
		p.Title, p.Notes = b.Title, b.Notes
		if b.Due != nil {
			p.Due = &b.Due.Time
		}
		p.ClearDue = b.ClearDue != nil && *b.ClearDue
		if b.Status != nil {
			st := Status(*b.Status)
			p.Status = &st
		}
		if b.Visibility != nil {
			v := scope.Visibility(*b.Visibility)
			p.Visibility = &v
		}
		if b.SnoozedUntil != nil {
			p.SnoozedUntil = &b.SnoozedUntil.Time
		}
		p.ClearSnooze = b.ClearSnooze != nil && *b.ClearSnooze
		if b.Priority != nil {
			pr := Priority(*b.Priority)
			p.Priority = &pr
		}
		if b.Recurrence != nil {
			r := recurrenceFromAPI(*b.Recurrence)
			p.Recurrence = &r
		}
		if b.RecurEvery != nil {
			e := int(*b.RecurEvery)
			p.RecurEvery = &e
		}
		if b.RecurUnit != nil {
			u := Unit(*b.RecurUnit)
			p.RecurUnit = &u
		}
		if b.RecurFrom != nil {
			f := RecurFrom(*b.RecurFrom)
			p.RecurFrom = &f
		}
		if b.Assignee != nil {
			a := assignFromREST(string(*b.Assignee))
			p.Assign = &a
		}
		if b.Rotation != nil {
			r := Rotation(*b.Rotation)
			p.Rotation = &r
		}
		p.Swap = b.Swap != nil && *b.Swap
		p.Skip = b.Skip != nil && *b.Skip
	}
	t, err := s.uc.Update(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateTask200JSONResponse(toAPI(t, sc)), nil
}

// DeleteTask implements api.StrictServerInterface.
func (s *Server) DeleteTask(ctx context.Context, req api.DeleteTaskRequestObject) (api.DeleteTaskResponseObject, error) {
	fail := func(err error) (api.DeleteTaskResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.DeleteTaskdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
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
	return api.DeleteTask204Response{}, nil
}

// ListDeadlines implements api.StrictServerInterface.
func (s *Server) ListDeadlines(ctx context.Context, req api.ListDeadlinesRequestObject) (api.ListDeadlinesResponseObject, error) {
	fail := func(err error) (api.ListDeadlinesResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.ListDeadlinesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	horizon := 0
	if h := req.Params.HorizonDays; h != nil {
		if *h < 1 {
			return fail(fmt.Errorf("%w: horizon_days", ErrInvalid))
		}
		horizon = int(*h)
	}
	items, today, err := s.uc.Deadlines(ctx, sc, horizon)
	if err != nil {
		return fail(err)
	}
	out := api.ListDeadlines200JSONResponse{Today: openapi_types.Date{Time: today}, Items: make([]api.Deadline, len(items))}
	for i, it := range items {
		d := api.Deadline{Key: it.Key, Category: api.Category(it.Category), Kind: it.Kind, Label: it.Label}
		if it.Due != nil {
			d.Due = &openapi_types.Date{Time: *it.Due}
		}
		if it.Year != 0 {
			y := int32(it.Year)
			d.Year = &y
		}
		switch {
		case it.Task != nil:
			t := toAPI(*it.Task, sc)
			d.Task, d.Source, d.Visibility, d.IsMine = &t, t.Source, t.Visibility, t.IsMine
		case it.Upcoming != nil:
			u := it.Upcoming
			// No owner = the household's deadline (a tax year): shared, not another member's.
			d.Visibility, d.IsMine = apicommon.Visibility(u.Visibility), u.OwnerID == sc.UserID || u.OwnerID == uuid.Nil
			if u.SourceID != uuid.Nil {
				d.Source = &apicommon.EvidenceRef{SubjectKind: u.SourceKind, SubjectId: u.SourceID}
			}
		}
		out.Items[i] = d
	}
	return out, nil
}

func recurrenceFromAPI(r api.Recurrence) Recurrence {
	if r == "none" {
		return RecurNone
	}
	return Recurrence(r)
}

func toAPI(t Task, sc scope.Scope) api.Task {
	out := api.Task{Id: t.ID, OwnerId: t.OwnerID, IsMine: t.OwnerID == sc.UserID,
		Visibility: apicommon.Visibility(t.Visibility), Title: t.Title, Notes: t.Notes, Status: api.Status(t.Status),
		CompletedAt: t.CompletedAt, Origin: api.Origin(t.Origin), CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		Priority: api.Priority(t.Priority), EscalatedAt: t.EscalatedAt, Recurrence: "none", Category: api.Category(CategoryOf(t.SourceKind)),
		RecurFrom: api.RecurFrom(FromDue), Rotation: api.Rotation(RotationNone)}
	if t.Recurrence != RecurNone {
		out.Recurrence = api.Recurrence(t.Recurrence)
	}
	if t.RecurFrom != "" {
		out.RecurFrom = api.RecurFrom(t.RecurFrom)
	}
	if t.Rotation != "" {
		out.Rotation = api.Rotation(t.Rotation)
	}
	if t.Recurrence == RecurCustom {
		every, unit := int32(t.RecurEvery), api.RecurUnit(t.RecurUnit)
		out.RecurEvery, out.RecurUnit = &every, &unit
	}
	if t.AssigneeID != uuid.Nil {
		a := api.Assignee(AssignMember)
		if t.AssigneeID == sc.UserID {
			a = api.Assignee(AssignMe)
		}
		out.Assignee = &a
	}
	if t.CompletedBy != uuid.Nil && t.Status == StatusDone {
		me := t.CompletedBy == sc.UserID
		out.CompletedByMe = &me
	}
	if t.Due != nil {
		out.Due = &openapi_types.Date{Time: *t.Due}
	}
	if t.SnoozedUntil != nil {
		out.SnoozedUntil = &openapi_types.Date{Time: *t.SnoozedUntil}
	}
	if t.SourceKind != "" {
		out.Source = &apicommon.EvidenceRef{SubjectKind: t.SourceKind, SubjectId: t.SourceID}
	}
	return out
}

// GetActivity implements api.StrictServerInterface.
func (s *Server) GetActivity(ctx context.Context, req api.GetActivityRequestObject) (api.GetActivityResponseObject, error) {
	fail := func(err error) (api.GetActivityResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.GetActivitydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var month time.Time
	if m := req.Params.Month; m != nil {
		if month, err = time.Parse("2006-01", *m); err != nil {
			return fail(fmt.Errorf("%w: month", ErrInvalid))
		}
	}
	a, err := s.uc.Activity(ctx, sc, month)
	if err != nil {
		return fail(err)
	}
	out := api.GetActivity200JSONResponse{Month: a.Month.Format("2006-01"),
		Members: make([]api.MemberActivity, len(a.Members)), Items: make([]api.DoneItem, len(a.Items))}
	for i, m := range a.Members {
		out.Members[i] = api.MemberActivity{IsMe: m.UserID == sc.UserID, Name: m.Name, Done: int32(m.Done), Assigned: int32(m.Assigned)}
	}
	for i, it := range a.Items {
		out.Items[i] = api.DoneItem{TaskId: it.TaskID, Title: it.Title, CompletedAt: it.CompletedAt, ByMe: it.By == sc.UserID,
			Recurring: it.Recurring}
	}
	return out, nil
}

// ListTemplates implements api.StrictServerInterface.
func (s *Server) ListTemplates(ctx context.Context, _ api.ListTemplatesRequestObject) (api.ListTemplatesResponseObject, error) {
	fail := func(err error) (api.ListTemplatesResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.ListTemplatesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	items, err := s.uc.Templates(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := api.ListTemplates200JSONResponse{Items: make([]api.Template, len(items))}
	for i, it := range items {
		out.Items[i] = templateToAPI(it, sc)
	}
	return out, nil
}

// SetTemplate implements api.StrictServerInterface.
func (s *Server) SetTemplate(ctx context.Context, req api.SetTemplateRequestObject) (api.SetTemplateResponseObject, error) {
	fail := func(err error) (api.SetTemplateResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.SetTemplatedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	ch := TemplateChange{Enabled: req.Body.Enabled}
	if d := req.Body.FirstDue; d != nil {
		ch.FirstDue = &d.Time
	}
	if d := req.Body.CertExpiresOn; d != nil {
		ch.CertExpiresOn = &d.Time
	}
	st, err := s.uc.SetTemplate(ctx, sc, req.Key, ch)
	if err != nil {
		return fail(err)
	}
	return api.SetTemplate200JSONResponse(templateToAPI(st, sc)), nil
}

func templateToAPI(st TemplateState, sc scope.Scope) api.Template {
	out := api.Template{Key: st.Key, Shared: st.Shared, Enabled: st.Enabled, EnabledByMe: st.EnabledByMe,
		NeedsCertDate: st.NeedsCertDate, Recurrence: "none", RecurFrom: api.RecurFrom(FromDue)}
	if st.Every > 0 {
		r, every, unit, err := Interval(st.Every, st.Unit)
		if err == nil {
			out.Recurrence, out.RecurFrom = api.Recurrence(r), api.RecurFrom(st.From)
			if r == RecurCustom {
				e, u := int32(every), api.RecurUnit(unit)
				out.RecurEvery, out.RecurUnit = &e, &u
			}
		}
	}
	if st.CertExpiresOn != nil {
		out.CertExpiresOn = &openapi_types.Date{Time: *st.CertExpiresOn}
	}
	if st.Next != nil {
		t := toAPI(*st.Next, sc)
		out.Next = &t
	}
	if f := st.Rundfunk; f != nil {
		out.Rundfunk = &api.RundfunkFinding{Since: openapi_types.Date{Time: f.Since}, Debits: int32(f.Debits),
			Accounts: int32(f.Accounts), Numbers: append([]string{}, f.Numbers...), Double: f.Double}
	}
	return out
}

// assignFromREST reads a REST assignee. The Go-only AssignPartner is no value of the API: sent
// anyway, it stays unknown (invalid input) instead of choosing the first other member.
func assignFromREST(s string) AssignTo {
	if AssignTo(s) == AssignPartner {
		return AssignTo("rest:" + s)
	}
	return AssignTo(s)
}
