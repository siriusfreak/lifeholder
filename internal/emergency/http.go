package emergency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/emergency/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	Candidates(ctx context.Context, sc scope.Scope) ([]CandidateView, error)
	AddItem(ctx context.Context, sc scope.Scope, in ItemInput) (Item, error)
	UpdateItem(ctx context.Context, sc scope.Scope, id uuid.UUID, p ItemPatch) (Item, error)
	DeleteItem(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SaveSettings(ctx context.Context, sc scope.Scope, deadmanDays *int) (Settings, error)
	Presence(ctx context.Context, sc scope.Scope) error
	Review(ctx context.Context, sc scope.Scope) (Settings, error)
	Refresh(ctx context.Context, sc scope.Scope, origin string) (RefreshResult, error)
	Binder(ctx context.Context, sc scope.Scope, lang, whose string) (Binder, error)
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
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "forbidden", "")
	case errors.Is(err, ErrSecret):
		return p(http.StatusUnprocessableEntity, "secret_like", "passwords, PINs and other credentials never go into the binder")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func fieldsToAPI(fs []Field) []api.Field {
	out := make([]api.Field, 0, len(fs))
	for _, f := range fs {
		t := api.FieldType(fieldTypes[f.Key])
		out = append(out, api.Field{Key: f.Key, Value: f.Value, Type: &t})
	}
	return out
}

func fieldsFromAPI(fs *[]api.Field) []Field {
	if fs == nil {
		return nil
	}
	out := make([]Field, 0, len(*fs))
	for _, f := range *fs {
		out = append(out, Field{Key: f.Key, Value: f.Value})
	}
	return out
}

func itemToAPI(it Item) api.Item {
	return api.Item{Id: it.ID, OwnerId: it.OwnerID, OwnerName: it.OwnerName, Mine: it.Mine,
		Visibility: apicommon.Visibility(it.Visibility), SourceKey: it.SourceKey, Section: api.Section(it.Section),
		Title: it.Title, Fields: fieldsToAPI(it.Fields), Note: it.Note, Location: it.Location, Manual: it.Manual,
		Gone: it.Gone, AsOf: it.AsOf}
}

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func settingsToAPI(s Settings) api.Settings {
	return api.Settings{DeadmanDays: s.DeadmanDays, LastSeenAt: s.LastSeenAt, ReleasedAt: s.ReleasedAt,
		ReleaseAt: s.ReleaseAt(), WarnAt: s.WarnAt(), ReviewedOn: datePtr(s.ReviewedOn), Armed: s.Armed(),
		Released: s.ReleasedAt != nil}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// GetEmergencyOverview implements api.StrictServerInterface.
func (s *Server) GetEmergencyOverview(ctx context.Context, _ api.GetEmergencyOverviewRequestObject) (api.GetEmergencyOverviewResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			out := api.Overview{Settings: settingsToAPI(o.Settings), Items: make([]api.Item, 0, len(o.Items)),
				Releases: make([]api.Release, 0, len(o.Releases)), Partners: make([]api.Partner, 0, len(o.Partners)),
				ReviewDue: datePtr(o.ReviewDue), DeadmanChoices: DeadmanChoices}
			for _, it := range o.Items {
				out.Items = append(out.Items, itemToAPI(it))
			}
			for _, r := range o.Releases {
				out.Releases = append(out.Releases, api.Release{Id: r.ID, OwnerId: r.OwnerID, OwnerName: r.OwnerName,
					Mine: r.OwnerID == sc.UserID, ReleasedAt: r.ReleasedAt, LastSeenAt: r.LastSeenAt, Days: r.Days})
			}
			for _, m := range o.Partners {
				out.Partners = append(out.Partners, api.Partner{Id: m.ID, Name: m.Name})
			}
			return api.GetEmergencyOverview200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetEmergencyOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListEmergencyCandidates implements api.StrictServerInterface.
func (s *Server) ListEmergencyCandidates(ctx context.Context, _ api.ListEmergencyCandidatesRequestObject) (api.ListEmergencyCandidatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var cs []CandidateView
		if cs, err = s.uc.Candidates(ctx, sc); err == nil {
			out := api.CandidateList{Items: make([]api.Candidate, 0, len(cs))}
			for _, c := range cs {
				out.Items = append(out.Items, api.Candidate{SourceKey: c.SourceKey, Section: api.Section(c.Section),
					Title: c.Title, Fields: fieldsToAPI(c.Fields), Shared: c.Shared, Mine: c.OwnerID == sc.UserID, ItemId: c.ItemID})
			}
			return api.ListEmergencyCandidates200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListEmergencyCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddEmergencyItem implements api.StrictServerInterface.
func (s *Server) AddEmergencyItem(ctx context.Context, req api.AddEmergencyItemRequestObject) (api.AddEmergencyItemResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		in := ItemInput{SourceKey: deref(b.SourceKey), Note: deref(b.Note), Location: deref(b.Location)}
		if b.Manual != nil {
			in.Manual = &ManualInput{Section: Section(b.Manual.Section), Title: b.Manual.Title, Fields: fieldsFromAPI(b.Manual.Fields)}
		}
		var it Item
		if it, err = s.uc.AddItem(ctx, sc, in); err == nil {
			return api.AddEmergencyItem201JSONResponse(itemToAPI(it)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddEmergencyItemdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateEmergencyItem implements api.StrictServerInterface.
func (s *Server) UpdateEmergencyItem(ctx context.Context, req api.UpdateEmergencyItemRequestObject) (api.UpdateEmergencyItemResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		p := ItemPatch{Note: b.Note, Location: b.Location, Title: b.Title}
		if b.Section != nil {
			sec := Section(*b.Section)
			p.Section = &sec
		}
		if b.Fields != nil {
			fs := fieldsFromAPI(b.Fields)
			p.Fields = &fs
		}
		var it Item
		if it, err = s.uc.UpdateItem(ctx, sc, req.Id, p); err == nil {
			return api.UpdateEmergencyItem200JSONResponse(itemToAPI(it)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateEmergencyItemdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteEmergencyItem implements api.StrictServerInterface.
func (s *Server) DeleteEmergencyItem(ctx context.Context, req api.DeleteEmergencyItemRequestObject) (api.DeleteEmergencyItemResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteItem(ctx, sc, req.Id); err == nil {
			return api.DeleteEmergencyItem204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteEmergencyItemdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SaveEmergencySettings implements api.StrictServerInterface.
func (s *Server) SaveEmergencySettings(ctx context.Context, req api.SaveEmergencySettingsRequestObject) (api.SaveEmergencySettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var st Settings
		if st, err = s.uc.SaveSettings(ctx, sc, req.Body.DeadmanDays); err == nil {
			return api.SaveEmergencySettings200JSONResponse(settingsToAPI(st)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SaveEmergencySettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// EmergencyPresence implements api.StrictServerInterface.
func (s *Server) EmergencyPresence(ctx context.Context, _ api.EmergencyPresenceRequestObject) (api.EmergencyPresenceResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Presence(ctx, sc); err == nil {
			return api.EmergencyPresence204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.EmergencyPresencedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ReviewEmergencyBinder implements api.StrictServerInterface.
func (s *Server) ReviewEmergencyBinder(ctx context.Context, _ api.ReviewEmergencyBinderRequestObject) (api.ReviewEmergencyBinderResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var st Settings
		if st, err = s.uc.Review(ctx, sc); err == nil {
			return api.ReviewEmergencyBinder200JSONResponse(settingsToAPI(st)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ReviewEmergencyBinderdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// RefreshEmergencyBinder implements api.StrictServerInterface.
func (s *Server) RefreshEmergencyBinder(ctx context.Context, _ api.RefreshEmergencyBinderRequestObject) (api.RefreshEmergencyBinderResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r RefreshResult
		if r, err = s.uc.Refresh(ctx, sc, "user"); err == nil {
			return api.RefreshEmergencyBinder200JSONResponse(api.RefreshResult{Updated: r.Updated, Gone: r.Gone}), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.RefreshEmergencyBinderdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// binderCSP: the page has inline styles only; no script, image, font, form or frame may load.
const binderCSP = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

type binderHTML struct {
	body     []byte
	filename string // set: a download
}

// VisitEmergencyBinderHtmlResponse implements api.EmergencyBinderHtmlResponseObject.
func (b binderHTML) VisitEmergencyBinderHtmlResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", binderCSP)
	if b.filename != "" {
		h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, b.filename))
	}
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(b.body)
	return err
}

// EmergencyBinderHtml implements api.StrictServerInterface.
func (s *Server) EmergencyBinderHtml(ctx context.Context, req api.EmergencyBinderHtmlRequestObject) (api.EmergencyBinderHtmlResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		whose := ""
		if req.Params.Whose != nil {
			whose = string(*req.Params.Whose)
		}
		var b Binder
		if b, err = s.uc.Binder(ctx, sc, string(req.Params.Lang), whose); err == nil {
			var buf bytes.Buffer
			if err := WriteBinderHTML(&buf, b); err != nil {
				return nil, err
			}
			out := binderHTML{body: buf.Bytes()}
			if req.Params.Download != nil && *req.Params.Download {
				out.filename = fmt.Sprintf("notfallordner-%s-%s.html", b.GeneratedAt.Format("2006-01-02"), b.Lang)
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.EmergencyBinderHtmldefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
