package calendar

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	calendarv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/calendar/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/calendar/v1/calendarv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.calendar.v1.CalendarService for the web app (ARCH-V2 §7.3, Этап 6) over
// the same use cases as the REST Server, which stays until the web app has moved over; the HiBob
// export goes up over plain HTTP (uploads.go) and ImportHiBobFile names it. Everything it answers
// is the caller's own. Request shapes are protovalidate's; errors carry the codes of REST's
// problems.
type RPCServer struct{ uc UseCases }

var _ calendarv1connect.CalendarServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds CalendarService to server.
func (s *RPCServer) Register(server *connect.Server) {
	calendarv1connect.RegisterCalendarServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := problem(err)
	if !ok || pr.body.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*pr.body.Code)
	if !ok {
		return err
	}
	msg := ""
	if pr.body.Detail != nil {
		msg = *pr.body.Detail
	}
	return apperr.New(spec.Code, msg).WithCause(err)
}

// call runs fn in the caller's scope and maps its error.
func call[R any](ctx context.Context, fn func(sc scope.Scope) (R, error)) (R, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r R
		if r, err = fn(sc); err == nil {
			return r, nil
		}
	}
	var zero R
	return zero, rpcError(err)
}

// sourceCall is call for the imported evidence (SourceUseCases).
func sourceCall[R any](ctx context.Context, uc UseCases, fn func(sc scope.Scope, src SourceUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		src, ok := uc.(SourceUseCases)
		if !ok {
			var zero R
			return zero, errors.New("calendar: imports not available")
		}
		return fn(sc, src)
	})
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func int32s(xs []int) []int32 {
	out := make([]int32, len(xs))
	for i, x := range xs {
		out[i] = int32(x)
	}
	return out
}

func settingsToProto(st Settings) *calendarv1.CalendarSettings {
	out := &calendarv1.CalendarSettings{Configured: st.Configured, Enabled: st.Enabled, OfficeDays: int32s(isoWeekdays(st.OfficeDays)),
		CommuteKm: st.CommuteKm.StringFixed(1), OfficeAddress: st.OfficeAddress, NoOtherWorkplace: st.NoOtherWorkplace,
		Status: protoconv.Of[calendarv1.SyncStatus](string(st.Status)), LastSyncAt: ts(st.LastSyncAt),
		LifeholderCalendar: st.LifeholderCalendar, Connection: protoconv.Of[calendarv1.Connection](string(st.Connection))}
	if st.LastError != "" {
		e := st.LastError
		out.LastError = &e
	}
	return out
}

func dayToProto(d Day) *calendarv1.Day {
	out := &calendarv1.Day{Date: clock.FormatDate(d.Date), Kind: protoconv.Of[calendarv1.DayKind](string(d.Kind)),
		Source: protoconv.Of[calendarv1.DaySource](string(d.Source)), HomeOffice: d.HomeOffice, SourceKey: string(d.Source)}
	if d.Reason != "" {
		r := d.Reason
		out.Reason = &r
	}
	if d.Conflict != "" {
		c := protoconv.Of[calendarv1.DayConflict](d.Conflict)
		out.Conflict = &c
	}
	return out
}

func sourcesToProto(s Sources) *calendarv1.WorkdaySources {
	out := &calendarv1.WorkdaySources{FeedConfigured: s.FeedConfigured, FeedHost: s.FeedHost,
		FeedStatus: protoconv.Of[calendarv1.FeedStatus](s.FeedStatus), FeedFetchedAt: ts(s.FeedFetchedAt), FileName: s.FileName,
		FileAt: ts(s.FileAt), MailRefreshedAt: ts(s.MailRefreshed), ApiSyncedAt: ts(s.APISyncedAt), SessionSync: s.SessionSync,
		Evidence: make([]*calendarv1.WorkdayEvidence, len(s.Evidence))}
	if s.FeedError != "" {
		e := s.FeedError
		out.FeedError = &e
	}
	for i, e := range s.Evidence {
		out.Evidence[i] = &calendarv1.WorkdayEvidence{Id: e.ID.String(), Source: protoconv.Of[calendarv1.EvidenceSource](string(e.Source)),
			Origin: protoconv.Of[calendarv1.EvidenceOrigin](e.Origin), Kind: protoconv.Of[calendarv1.DayKind](string(e.Kind)),
			From: clock.FormatDate(e.From), To: clock.FormatDate(e.To), HalfDay: e.HalfDay, Label: e.Label, Location: e.Location,
			SourceKey: string(e.Source), OriginKey: e.Origin}
	}
	return out
}

// GetCalendarSettings implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) GetCalendarSettings(ctx context.Context, _ *calendarv1.GetCalendarSettingsRequest) (*calendarv1.GetCalendarSettingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*calendarv1.GetCalendarSettingsResponse, error) {
		st, err := s.uc.Settings(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &calendarv1.GetCalendarSettingsResponse{Settings: settingsToProto(st)}, nil
	})
}

// SaveCalendarSettings implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) SaveCalendarSettings(ctx context.Context, req *calendarv1.SaveCalendarSettingsRequest) (*calendarv1.SaveCalendarSettingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*calendarv1.SaveCalendarSettingsResponse, error) {
		days := make([]int, len(req.GetOfficeDays()))
		for i, d := range req.GetOfficeDays() {
			days[i] = int(d)
		}
		in, err := settingsInput(req.GetEnabled(), days, req.GetCommuteKm(), req.GetOfficeAddress(), req.GetNoOtherWorkplace())
		if err != nil {
			return nil, err
		}
		st, err := s.uc.SaveSettings(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &calendarv1.SaveCalendarSettingsResponse{Settings: settingsToProto(st)}, nil
	})
}

// SyncCalendar implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) SyncCalendar(ctx context.Context, _ *calendarv1.SyncCalendarRequest) (*calendarv1.SyncCalendarResponse, error) {
	return call(ctx, func(sc scope.Scope) (*calendarv1.SyncCalendarResponse, error) {
		return &calendarv1.SyncCalendarResponse{}, s.uc.RequestSync(ctx, sc)
	})
}

// GetWorkdays implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) GetWorkdays(ctx context.Context, req *calendarv1.GetWorkdaysRequest) (*calendarv1.GetWorkdaysResponse, error) {
	return call(ctx, func(sc scope.Scope) (*calendarv1.GetWorkdaysResponse, error) {
		st, months, err := s.uc.Workdays(ctx, sc, int(req.GetYear()))
		if err != nil {
			return nil, err
		}
		out := &calendarv1.WorkdaySummary{Year: int32(st.Year), Through: clock.FormatDate(st.Through), Configured: st.Configured,
			OfficeDays: int32(st.OfficeDays), HomeOfficeDays: int32(st.HomeOfficeDays), BusinessTripDays: int32(st.BusinessTripDays),
			VacationDays: int32(st.VacationDays), SickDays: int32(st.SickDays), HolidayDays: int32(st.HolidayDays),
			OffDays: int32(st.OffDays), DistanceKm: st.DistanceKm.StringFixed(1), CommuteKm: st.CommuteKm.StringFixed(1),
			ConflictDays: int32(st.ConflictDays), NoOtherWorkplace: st.NoOtherWorkplace, Trips: make([]*calendarv1.Trip, len(st.Trips)),
			Months: make([]*calendarv1.MonthCounts, len(months))}
		for i, tr := range st.Trips {
			out.Trips[i] = &calendarv1.Trip{From: clock.FormatDate(tr.From), To: clock.FormatDate(tr.To), Days: int32(tr.Days())}
		}
		for i, m := range months {
			out.Months[i] = &calendarv1.MonthCounts{Month: int32(m.Month), Office: int32(m.Office), HomeOffice: int32(m.HomeOffice),
				BusinessTrip: int32(m.BusinessTrip), Vacation: int32(m.Vacation), Sick: int32(m.Sick), Holiday: int32(m.Holiday),
				Off: int32(m.Off), Conflicts: int32(m.Conflicts), Counted: m.CountedThrough}
		}
		return &calendarv1.GetWorkdaysResponse{Summary: out}, nil
	})
}

// ListDays implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) ListDays(ctx context.Context, req *calendarv1.ListDaysRequest) (*calendarv1.ListDaysResponse, error) {
	return call(ctx, func(sc scope.Scope) (*calendarv1.ListDaysResponse, error) {
		month, err := clock.ParseMonth(req.GetMonth())
		if err != nil {
			return nil, apperr.Under("month", err)
		}
		days, _, err := s.uc.Days(ctx, sc, month, month.AddDate(0, 1, 0))
		if err != nil {
			return nil, err
		}
		out := &calendarv1.ListDaysResponse{Items: make([]*calendarv1.Day, len(days))}
		for i, d := range days {
			out.Items[i] = dayToProto(d)
		}
		return out, nil
	})
}

// setDay runs SetDay for a request day (nil kind: back to the calendar).
func (s *RPCServer) setDay(ctx context.Context, date string, kind *Kind) (*calendarv1.Day, error) {
	return call(ctx, func(sc scope.Scope) (*calendarv1.Day, error) {
		d, err := clock.ParseDate(date)
		if err != nil {
			return nil, apperr.Under("date", err)
		}
		day, err := s.uc.SetDay(ctx, sc, d, kind)
		if err != nil {
			return nil, err
		}
		return dayToProto(day), nil
	})
}

// SetDay implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) SetDay(ctx context.Context, req *calendarv1.SetDayRequest) (*calendarv1.SetDayResponse, error) {
	k := Kind(protoconv.Short(req.GetKind()))
	d, err := s.setDay(ctx, req.GetDate(), &k)
	if err != nil {
		return nil, err
	}
	return &calendarv1.SetDayResponse{Day: d}, nil
}

// ResetDay implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) ResetDay(ctx context.Context, req *calendarv1.ResetDayRequest) (*calendarv1.ResetDayResponse, error) {
	d, err := s.setDay(ctx, req.GetDate(), nil)
	if err != nil {
		return nil, err
	}
	return &calendarv1.ResetDayResponse{Day: d}, nil
}

// GetWorkdaySources implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) GetWorkdaySources(ctx context.Context, _ *calendarv1.GetWorkdaySourcesRequest) (*calendarv1.GetWorkdaySourcesResponse, error) {
	return sourceCall(ctx, s.uc, func(sc scope.Scope, src SourceUseCases) (*calendarv1.GetWorkdaySourcesResponse, error) {
		out, err := src.Sources(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &calendarv1.GetWorkdaySourcesResponse{Sources: sourcesToProto(out)}, nil
	})
}

// RefreshWorkdaySources implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) RefreshWorkdaySources(ctx context.Context, _ *calendarv1.RefreshWorkdaySourcesRequest) (*calendarv1.RefreshWorkdaySourcesResponse, error) {
	return sourceCall(ctx, s.uc, func(sc scope.Scope, src SourceUseCases) (*calendarv1.RefreshWorkdaySourcesResponse, error) {
		return &calendarv1.RefreshWorkdaySourcesResponse{}, src.RequestEvidenceRefresh(ctx, sc)
	})
}

// SetHiBobFeed implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) SetHiBobFeed(ctx context.Context, req *calendarv1.SetHiBobFeedRequest) (*calendarv1.SetHiBobFeedResponse, error) {
	return sourceCall(ctx, s.uc, func(sc scope.Scope, src SourceUseCases) (*calendarv1.SetHiBobFeedResponse, error) {
		out, err := src.SetHiBobFeed(ctx, sc, req.GetUrl())
		if err != nil {
			return nil, err
		}
		return &calendarv1.SetHiBobFeedResponse{Sources: sourcesToProto(out)}, nil
	})
}

// RemoveHiBobFeed implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) RemoveHiBobFeed(ctx context.Context, _ *calendarv1.RemoveHiBobFeedRequest) (*calendarv1.RemoveHiBobFeedResponse, error) {
	return sourceCall(ctx, s.uc, func(sc scope.Scope, src SourceUseCases) (*calendarv1.RemoveHiBobFeedResponse, error) {
		out, err := src.SetHiBobFeed(ctx, sc, "")
		if err != nil {
			return nil, err
		}
		return &calendarv1.RemoveHiBobFeedResponse{Sources: sourcesToProto(out)}, nil
	})
}

// ImportHiBobFile implements calendarv1connect.CalendarServiceHandler.
func (s *RPCServer) ImportHiBobFile(ctx context.Context, req *calendarv1.ImportHiBobFileRequest) (*calendarv1.ImportHiBobFileResponse, error) {
	return call(ctx, func(sc scope.Scope) (*calendarv1.ImportHiBobFileResponse, error) {
		var r ImportResult
		switch {
		case req.GetUploadToken() != "" && req.GetUploadId() != "":
			return nil, apperr.Field("upload_token", "oneof", "name either upload_id or upload_token")
		case req.GetUploadToken() != "":
			// The generic upload endpoint (POST /api/uploads, ADR 0001 §9).
			uc, ok := s.uc.(TimeOffUploadUseCases)
			if !ok {
				return nil, ErrUploadsOff
			}
			var err error
			if r, err = uc.ImportTimeOffUpload(ctx, sc, req.GetSource(), req.GetUploadToken()); err != nil {
				return nil, err
			}
		default:
			// The calendar's own upload path (deprecated, one release).
			id, err := uuid.Parse(req.GetUploadId())
			if err != nil {
				return nil, apperr.Field("upload_id", "string.uuid", "must be a UUID")
			}
			uc, err := uploads(s.uc)
			if err != nil {
				return nil, err
			}
			if r, err = uc.ImportHiBobUpload(ctx, sc, req.GetSource(), id); err != nil {
				return nil, err
			}
		}
		return &calendarv1.ImportHiBobFileResponse{Rows: int32(r.Rows), Imported: int32(r.Imported), Skipped: int32(r.Skipped),
			Removed: int32(r.Removed), From: dayOpt(r.From), To: dayOpt(r.To)}, nil
	})
}

// ImportHiBobCurl implements calendarv1connect.CalendarServiceHandler: the time-off session sync.
// The pasted text carries session cookies: it goes to the service and nowhere else (no log, no
// error, no response).
func (s *RPCServer) ImportHiBobCurl(ctx context.Context, req *calendarv1.ImportHiBobCurlRequest) (*calendarv1.ImportHiBobCurlResponse, error) {
	return sourceCall(ctx, s.uc, func(sc scope.Scope, src SourceUseCases) (*calendarv1.ImportHiBobCurlResponse, error) {
		r, err := src.ImportSession(ctx, sc, req.GetCurl())
		if err != nil {
			return nil, err
		}
		return &calendarv1.ImportHiBobCurlResponse{Pages: int32(r.Pages), Policies: r.Policies, Requests: int32(r.Requests),
			Imported: int32(r.Imported), Removed: int32(r.Removed), Skipped: int32(r.Skipped), Years: int32s(r.Years),
			From: dayOpt(r.From), To: dayOpt(r.To)}, nil
	})
}
