package calendar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/calendar/api"
	"github.com/siriusfreak/lifeholder/internal/calendar/port"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Settings(ctx context.Context, sc scope.Scope) (Settings, error)
	SaveSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error)
	RequestSync(ctx context.Context, sc scope.Scope) error
	Workdays(ctx context.Context, sc scope.Scope, year int) (port.WorkdayStats, []MonthStats, error)
	Days(ctx context.Context, sc scope.Scope, from, to time.Time) ([]Day, bool, error)
	SetDay(ctx context.Context, sc scope.Scope, day time.Time, kind *Kind) (Day, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// maxBody fits a HiBob export upload (MaxExportBytes) with its multipart framing.
const maxBody = MaxExportBytes + 64<<10

// Mount registers the calendar routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{deprecatedPaths(logger), mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
	mux.Handle("POST "+UploadPath, mw.Append(httpx.MaxBody(maxBody)).Then(deprecatedPaths(logger)(srv.uploadHandler(logger))))
}

// The calendar's own export upload paths, deprecated since R2 wave 6 (X8, release note
// r2-wave6.md): POST /api/calendar/sources/hibob-file (REST) and its UploadPath (whose id
// ImportHiBobFile's upload_id names). The web sends exports to the generic upload endpoint
// (POST /api/uploads) and names its token. Both paths still work in wave 7 and go with the release
// after it (r2-wave6.md: "removed in the release after next"); meanwhile they say so (RFC 9745 Deprecation, the successor as a Link) and every use
// is logged, so a client still on them shows up before the removal.
const (
	deprecatedRESTImport = "/api/calendar/sources/hibob-file"
	// deprecatedSince is 2026-12-28 00:00 UTC, the reference deployment of wave 6.
	deprecatedSince = "@1798416000"
)

// deprecatedPaths marks the answers of the deprecated paths and logs their use (no file, no
// person: the path only). It runs inside the chain, after authentication.
func deprecatedPaths(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && (r.URL.Path == deprecatedRESTImport || r.URL.Path == UploadPath) {
				w.Header().Set("Deprecation", deprecatedSince)
				w.Header().Set("Link", `</api/uploads>; rel="successor-version"`)
				if logger != nil {
					logger.WarnContext(r.Context(), "calendar: deprecated time-off upload path used", "path", r.URL.Path)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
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
	case errors.Is(err, ErrUploadsOff):
		return p(http.StatusServiceUnavailable, "not_configured", "this import is not configured on the server")
	case errors.Is(err, ErrSessionSyncOff):
		return p(http.StatusServiceUnavailable, "not_configured", "this server has no time-off session import")
	case errors.Is(err, ErrSourceOff):
		return p(http.StatusServiceUnavailable, "not_configured", "this server has no time-off source for this import")
	case errors.Is(err, ErrNotConfigured):
		return p(http.StatusConflict, "calendar_not_configured", "save the calendar settings first")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrRateLimited):
		return p(http.StatusTooManyRequests, "rate_limited", "wait a minute before syncing again")
	}
	var he *HiBobError
	if errors.As(err, &he) {
		if he.Code == HiBobSessionExpired {
			return p(http.StatusUnprocessableEntity, "hibob_session_expired", "session expired — copy a fresh request")
		}
		return p(http.StatusBadGateway, "hibob_"+he.Code, "the time off could not be read ("+he.Code+")")
	}
	return problemResponse{}, false
}

// GetCalendarSettings implements api.StrictServerInterface.
func (s *Server) GetCalendarSettings(ctx context.Context, _ api.GetCalendarSettingsRequestObject) (api.GetCalendarSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var st Settings
		if st, err = s.uc.Settings(ctx, sc); err == nil {
			return api.GetCalendarSettings200JSONResponse(settingsToAPI(st)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetCalendarSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SaveCalendarSettings implements api.StrictServerInterface.
func (s *Server) SaveCalendarSettings(ctx context.Context, req api.SaveCalendarSettingsRequestObject) (api.SaveCalendarSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	var in SettingsInput
	if err == nil {
		in, err = settingsFromAPI(req.Body)
	}
	if err == nil {
		var st Settings
		if st, err = s.uc.SaveSettings(ctx, sc, in); err == nil {
			return api.SaveCalendarSettings200JSONResponse(settingsToAPI(st)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SaveCalendarSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func settingsFromAPI(b *api.CalendarSettingsInput) (SettingsInput, error) {
	if b == nil {
		return SettingsInput{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	return settingsInput(b.Enabled, b.OfficeDays, b.CommuteKm, deref(b.OfficeAddress), b.NoOtherWorkplace != nil && *b.NoOtherWorkplace)
}

func settingsToAPI(st Settings) api.CalendarSettings {
	out := api.CalendarSettings{Configured: st.Configured, Enabled: st.Enabled, OfficeDays: isoWeekdays(st.OfficeDays),
		CommuteKm: st.CommuteKm.StringFixed(1), OfficeAddress: st.OfficeAddress, NoOtherWorkplace: st.NoOtherWorkplace,
		Status: api.SyncStatus(st.Status), LastSyncAt: st.LastSyncAt,
		LifeholderCalendar: st.LifeholderCalendar, Connection: api.Connection(st.Connection)}
	if st.LastError != "" {
		out.LastError = &st.LastError
	}
	return out
}

// SyncCalendar implements api.StrictServerInterface.
func (s *Server) SyncCalendar(ctx context.Context, _ api.SyncCalendarRequestObject) (api.SyncCalendarResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestSync(ctx, sc); err == nil {
			return api.SyncCalendar202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SyncCalendardefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetWorkdays implements api.StrictServerInterface.
func (s *Server) GetWorkdays(ctx context.Context, req api.GetWorkdaysRequestObject) (api.GetWorkdaysResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var st port.WorkdayStats
		var months []MonthStats
		if st, months, err = s.uc.Workdays(ctx, sc, req.Params.Year); err == nil {
			out := api.GetWorkdays200JSONResponse{Year: st.Year, Through: openapi_types.Date{Time: st.Through},
				Configured: st.Configured, OfficeDays: st.OfficeDays, HomeOfficeDays: st.HomeOfficeDays,
				BusinessTripDays: st.BusinessTripDays, VacationDays: st.VacationDays, SickDays: st.SickDays,
				HolidayDays: st.HolidayDays, OffDays: st.OffDays, DistanceKm: st.DistanceKm.StringFixed(1),
				CommuteKm: st.CommuteKm.StringFixed(1), ConflictDays: st.ConflictDays, NoOtherWorkplace: st.NoOtherWorkplace,
				Trips: make([]api.Trip, len(st.Trips)), Months: make([]api.MonthCounts, len(months))}
			for i, tr := range st.Trips {
				out.Trips[i] = api.Trip{From: openapi_types.Date{Time: tr.From}, To: openapi_types.Date{Time: tr.To}, Days: tr.Days()}
			}
			for i, m := range months {
				out.Months[i] = api.MonthCounts{Month: int(m.Month), Office: m.Office, HomeOffice: m.HomeOffice,
					BusinessTrip: m.BusinessTrip, Vacation: m.Vacation, Sick: m.Sick, Holiday: m.Holiday, Off: m.Off,
					Conflicts: m.Conflicts, Counted: m.CountedThrough}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetWorkdaysdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListDays implements api.StrictServerInterface.
func (s *Server) ListDays(ctx context.Context, req api.ListDaysRequestObject) (api.ListDaysResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var month time.Time
		if month, err = time.Parse("2006-01", req.Params.Month); err != nil {
			err = fmt.Errorf("%w: month", ErrInvalid)
		} else {
			var days []Day
			if days, _, err = s.uc.Days(ctx, sc, month, month.AddDate(0, 1, 0)); err == nil {
				out := make(api.ListDays200JSONResponse, len(days))
				for i, d := range days {
					out[i] = dayToAPI(d)
				}
				return out, nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListDaysdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetDay implements api.StrictServerInterface.
func (s *Server) SetDay(ctx context.Context, req api.SetDayRequestObject) (api.SetDayResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = fmt.Errorf("%w: body", ErrInvalid)
	}
	if err == nil {
		k := Kind(req.Body.Kind)
		var d Day
		if d, err = s.uc.SetDay(ctx, sc, req.Date.Time, &k); err == nil {
			return api.SetDay200JSONResponse(dayToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetDaydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ResetDay implements api.StrictServerInterface.
func (s *Server) ResetDay(ctx context.Context, req api.ResetDayRequestObject) (api.ResetDayResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var d Day
		if d, err = s.uc.SetDay(ctx, sc, req.Date.Time, nil); err == nil {
			return api.ResetDay200JSONResponse(dayToAPI(d)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ResetDaydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func dayToAPI(d Day) api.Day {
	out := api.Day{Date: openapi_types.Date{Time: d.Date}, Kind: api.DayKind(d.Kind), Source: api.DaySource(d.Source),
		HomeOffice: d.HomeOffice}
	if d.Reason != "" {
		out.Reason = &d.Reason
	}
	if d.Conflict != "" {
		c := api.DayConflict(d.Conflict)
		out.Conflict = &c
	}
	return out
}
