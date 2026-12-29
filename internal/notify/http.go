package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/notify/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Server implements the generated strict server.
type Server struct{ svc *Service }

var _ api.StrictServerInterface = (*Server)(nil)

// maxBody bounds JSON request bodies.
const maxBody = 16 << 10

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, svc *Service, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(&Server{svc: svc}, nil, api.StrictHTTPServerOptions{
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

// problem maps domain errors to problems with stable codes the UI translates.
func problem(err error) (int, apicommon.Problem, bool) {
	p := func(status int, code, detail string) (int, apicommon.Problem, bool) {
		return status, apicommon.NewProblem(status, code, detail), true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrHostNotAllowed):
		return p(http.StatusBadRequest, "host_not_allowed", err.Error())
	case errors.Is(err, ErrTooMany):
		return p(http.StatusConflict, "too_many", err.Error())
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

// fail is the shared error path of every operation: a known error becomes a problem response.
func fail[R any](err error, wrap func(int, apicommon.Problem) R) (R, error) {
	if st, p, ok := problem(err); ok {
		return wrap(st, p), nil
	}
	var zero R
	return zero, err
}

func quietFrom(start, end *int32) (*Quiet, error) {
	switch {
	case start == nil && end == nil:
		return nil, nil
	case start == nil || end == nil:
		return nil, fmt.Errorf("%w: quiet hours need a start and an end", ErrInvalid)
	}
	return &Quiet{Start: int(*start), End: int(*end)}, nil
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func toAPIChannel(c Channel) api.NotifyChannel {
	out := api.NotifyChannel{Id: c.ID, Kind: api.ChannelKind(c.Kind), Label: c.Label, TargetHint: c.TargetHint,
		Enabled: c.Enabled, Detail: api.Detail(c.Detail), LastSentAt: c.LastSentAt, CreatedAt: c.CreatedAt}
	if c.Quiet != nil {
		s, e := int32(c.Quiet.Start), int32(c.Quiet.End)
		out.QuietStart, out.QuietEnd = &s, &e
	}
	if c.LastError != "" {
		e := c.LastError
		out.LastError = &e
	}
	return out
}

func toAPIFeed(f Feed) api.NotifyFeed {
	return api.NotifyFeed{Id: f.ID, Feed: api.FeedKind(f.Feed), TokenHint: f.TokenHint, CreatedAt: f.CreatedAt,
		LastUsedAt: f.LastUsedAt}
}

func toAPIPrefs(p Prefs) api.NotifyPrefs {
	return api.NotifyPrefs{Events: p.Events, Due: p.Due, LeadDays: int32(p.LeadDays), Digest: p.Digest}
}

func toAPIDelivery(d Delivery) api.NotifyDelivery {
	out := api.NotifyDelivery{Id: d.ID, ChannelId: d.ChannelID, Reason: api.NotifyDeliveryReason(d.Reason),
		Status: api.NotifyDeliveryStatus(d.Status), SendAfter: d.SendAfter, SentAt: d.SentAt, CreatedAt: d.CreatedAt}
	if d.EventKind != "" {
		k := d.EventKind
		out.EventKind = &k
	}
	if d.StatusCode != "" {
		c := d.StatusCode
		out.StatusCode = &c
	}
	if d.DueOn != nil {
		out.DueOn = &openapi_types.Date{Time: *d.DueOn}
	}
	if d.Topic != "" {
		t := d.Topic
		out.Topic = &t
	}
	if d.MergedInto != uuid.Nil {
		m := d.MergedInto
		out.MergedInto = &m
	}
	return out
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toAPIMute(m Mute) api.NotifyMute {
	return api.NotifyMute{Topic: m.Topic, State: api.NotifyMuteState(m.State), Example: optStr(m.Example), UpdatedAt: m.UpdatedAt}
}

// GetNotifySettings implements api.StrictServerInterface.
func (s *Server) GetNotifySettings(ctx context.Context, _ api.GetNotifySettingsRequestObject) (api.GetNotifySettingsResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.GetNotifySettingsResponseObject {
		return api.GetNotifySettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	st, err := s.svc.Settings(ctx, sc)
	if err != nil {
		return fail(err, wrap)
	}
	calm, err := s.svc.CalmSettings(ctx, sc)
	if err != nil {
		return fail(err, wrap)
	}
	hosts := s.svc.policy.Hosts()
	slices.Sort(hosts)
	out := api.GetNotifySettings200JSONResponse{Prefs: toAPIPrefs(st.Prefs), Channels: []api.NotifyChannel{},
		Feeds: []api.NotifyFeed{}, Deliveries: []api.NotifyDelivery{}, AllowedHosts: hosts, NtfyDefaultServer: DefaultNtfyServer,
		Mutes: []api.NotifyMute{}, MuteSuggestions: []api.NotifyMuteSuggestion{}}
	for _, m := range calm.Mutes {
		out.Mutes = append(out.Mutes, toAPIMute(m))
	}
	for _, x := range calm.Suggestions {
		out.MuteSuggestions = append(out.MuteSuggestions, api.NotifyMuteSuggestion{Topic: x.Topic,
			Dismissed: int32(x.Dismissed), Example: optStr(x.Example)})
	}
	for _, c := range st.Channels {
		out.Channels = append(out.Channels, toAPIChannel(c))
	}
	for _, f := range st.Feeds {
		out.Feeds = append(out.Feeds, toAPIFeed(f))
	}
	for _, d := range st.Deliveries {
		out.Deliveries = append(out.Deliveries, toAPIDelivery(d))
	}
	return out, nil
}

// SaveNotifyPrefs implements api.StrictServerInterface.
func (s *Server) SaveNotifyPrefs(ctx context.Context, req api.SaveNotifyPrefsRequestObject) (api.SaveNotifyPrefsResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.SaveNotifyPrefsResponseObject {
		return api.SaveNotifyPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid), wrap)
	}
	b := req.Body
	p, err := s.svc.SavePrefs(ctx, sc, Prefs{Events: b.Events, Due: b.Due, LeadDays: int(b.LeadDays), Digest: b.Digest})
	if err != nil {
		return fail(err, wrap)
	}
	return api.SaveNotifyPrefs200JSONResponse(toAPIPrefs(p)), nil
}

// CreateNotifyChannel implements api.StrictServerInterface.
func (s *Server) CreateNotifyChannel(ctx context.Context, req api.CreateNotifyChannelRequestObject) (api.CreateNotifyChannelResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.CreateNotifyChannelResponseObject {
		return api.CreateNotifyChanneldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid), wrap)
	}
	b := req.Body
	q, err := quietFrom(b.QuietStart, b.QuietEnd)
	if err != nil {
		return fail(err, wrap)
	}
	n := NewChannel{Kind: ChannelKind(b.Kind), Label: b.Label, Quiet: q, Target: Target{Server: str(b.NtfyServer),
		Topic: str(b.NtfyTopic), Token: str(b.NtfyToken), URL: str(b.WebhookUrl), Secret: str(b.WebhookSecret)}}
	if b.Detail != nil {
		n.Detail = Detail(*b.Detail)
	}
	c, err := s.svc.CreateChannel(ctx, sc, n)
	if err != nil {
		return fail(err, wrap)
	}
	return api.CreateNotifyChannel201JSONResponse(toAPIChannel(c)), nil
}

// UpdateNotifyChannel implements api.StrictServerInterface.
func (s *Server) UpdateNotifyChannel(ctx context.Context, req api.UpdateNotifyChannelRequestObject) (api.UpdateNotifyChannelResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.UpdateNotifyChannelResponseObject {
		return api.UpdateNotifyChanneldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid), wrap)
	}
	b := req.Body
	q, err := quietFrom(b.QuietStart, b.QuietEnd)
	if err != nil {
		return fail(err, wrap)
	}
	c, err := s.svc.UpdateChannel(ctx, sc, req.Id, ChannelPatch{Label: b.Label, Enabled: b.Enabled, Detail: Detail(b.Detail), Quiet: q})
	if err != nil {
		return fail(err, wrap)
	}
	return api.UpdateNotifyChannel200JSONResponse(toAPIChannel(c)), nil
}

// DeleteNotifyChannel implements api.StrictServerInterface.
func (s *Server) DeleteNotifyChannel(ctx context.Context, req api.DeleteNotifyChannelRequestObject) (api.DeleteNotifyChannelResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.DeleteNotifyChannelResponseObject {
		return api.DeleteNotifyChanneldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if err := s.svc.DeleteChannel(ctx, sc, req.Id); err != nil {
		return fail(err, wrap)
	}
	return api.DeleteNotifyChannel204Response{}, nil
}

// TestNotifyChannel implements api.StrictServerInterface.
func (s *Server) TestNotifyChannel(ctx context.Context, req api.TestNotifyChannelRequestObject) (api.TestNotifyChannelResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.TestNotifyChannelResponseObject {
		return api.TestNotifyChanneldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	res, err := s.svc.TestChannel(ctx, sc, req.Id)
	if err != nil {
		return fail(err, wrap)
	}
	out := api.TestNotifyChannel200JSONResponse{Sent: res.Sent}
	if res.Code != "" {
		out.Code = &res.Code
	}
	return out, nil
}

// CreateNotifyFeed implements api.StrictServerInterface.
func (s *Server) CreateNotifyFeed(ctx context.Context, req api.CreateNotifyFeedRequestObject) (api.CreateNotifyFeedResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.CreateNotifyFeedResponseObject {
		return api.CreateNotifyFeeddefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid), wrap)
	}
	f, err := s.svc.CreateFeed(ctx, sc, string(req.Body.Feed))
	if err != nil {
		return fail(err, wrap)
	}
	return api.CreateNotifyFeed201JSONResponse{Feed: toAPIFeed(f.Feed), Url: f.URL}, nil
}

// RevokeNotifyFeed implements api.StrictServerInterface.
func (s *Server) RevokeNotifyFeed(ctx context.Context, req api.RevokeNotifyFeedRequestObject) (api.RevokeNotifyFeedResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.RevokeNotifyFeedResponseObject {
		return api.RevokeNotifyFeeddefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if err := s.svc.RevokeFeed(ctx, sc, req.Id); err != nil {
		return fail(err, wrap)
	}
	return api.RevokeNotifyFeed204Response{}, nil
}

// SetNotifyMute implements api.StrictServerInterface.
func (s *Server) SetNotifyMute(ctx context.Context, req api.SetNotifyMuteRequestObject) (api.SetNotifyMuteResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.SetNotifyMuteResponseObject {
		return api.SetNotifyMutedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid), wrap)
	}
	m, err := s.svc.SetMute(ctx, sc, req.Topic, string(req.Body.State))
	if err != nil {
		return fail(err, wrap)
	}
	return api.SetNotifyMute200JSONResponse(toAPIMute(m)), nil
}

// ClearNotifyMute implements api.StrictServerInterface.
func (s *Server) ClearNotifyMute(ctx context.Context, req api.ClearNotifyMuteRequestObject) (api.ClearNotifyMuteResponseObject, error) {
	wrap := func(st int, p apicommon.Problem) api.ClearNotifyMuteResponseObject {
		return api.ClearNotifyMutedefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err, wrap)
	}
	if err := s.svc.ClearMute(ctx, sc, req.Topic); err != nil {
		return fail(err, wrap)
	}
	return api.ClearNotifyMute204Response{}, nil
}
