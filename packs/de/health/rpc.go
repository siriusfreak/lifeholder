package health

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	healthv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/health/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/health/v1/healthv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.health.v1.HealthService for the web app (ARCH-V2 §7.3, Этап 6) over the
// same use cases as the REST Server, which stays until the web app has moved over. Everything it
// answers is the caller's own. Request shapes are protovalidate's; errors carry the codes of REST's
// problems.
type RPCServer struct{ uc UseCases }

var _ healthv1connect.HealthServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds HealthService to server.
func (s *RPCServer) Register(server *connect.Server) {
	healthv1connect.RegisterHealthServiceHandler(server, s)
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

// parseID reads a request id; protovalidate checked its form.
func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

// parseDay reads an optional request day as REST does (a civil day); nil stays nil.
func parseDay(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := clock.ParseDate(*s)
	if err != nil {
		return nil, apperr.Under(field, err)
	}
	d = civil(d)
	return &d, nil
}

func day(t time.Time) string { return clock.FormatDate(t) }

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := day(*t)
	return &s
}

// euro is a euro amount at REST's places (two, or none for a whole-euro figure).
func euro(d decimal.Decimal, places int32) *commonv1.Money {
	return pmoney.ToProto(pmoney.New(d.Round(places), "EUR"))
}

func euroOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return euro(*d, 2)
}

func profileToProto(p Profile) *healthv1.Profile {
	return &healthv1.Profile{InsurerName: p.InsurerName, InsurerIban: p.InsurerIBAN, MemberNo: p.MemberNo, WatchZusatz: p.WatchZusatz,
		BonusProgramme: p.BonusProgramme, BonusDeadlineMonth: int32(p.BonusDeadlineMonth), BonusDeadlineDay: int32(p.BonusDeadlineDay),
		Bonusheft: p.Bonusheft, Saved: p.Saved}
}

func entryToProto(e Entry) *healthv1.Entry {
	return &healthv1.Entry{Id: e.ID.String(), Kind: protoconv.Of[healthv1.Kind](string(e.Kind)), DoneOn: day(e.DoneOn), Title: e.Title,
		Source: protoconv.Of[healthv1.EntrySource](e.Source), Status: protoconv.Of[healthv1.EntryStatus](e.Status)}
}

func yearToProto(y BonusYear) *healthv1.BonusYear {
	out := &healthv1.BonusYear{Year: int32(y.Year), SubmittedOn: dayOpt(y.SubmittedOn), PayoutAmount: euroOpt(y.PayoutAmount),
		PaidOn: dayOpt(y.PaidOn), PayoutTransactionIds: make([]string, len(y.PayoutTxIDs)), PayoutManual: y.PayoutManual}
	for i, id := range y.PayoutTxIDs {
		out.PayoutTransactionIds[i] = id.String()
	}
	return out
}

func monthToProto(m ZusatzMonth) *healthv1.ZusatzMonth {
	return &healthv1.ZusatzMonth{Period: day(m.Period), Employer: m.Employer, Kv: euro(m.KV, 2), Base: euro(m.Base, 2), Capped: m.Capped,
		EmployeeRate: m.EmployeeRate.StringFixed(3), Zusatz: m.Zusatz.StringFixed(2)}
}

func zusatzToProto(z ZusatzStatus) *healthv1.Zusatz {
	out := &healthv1.Zusatz{Months: make([]*healthv1.ZusatzMonth, len(z.Months)), Skipped: int32(z.Skipped),
		AverageYear: int32(z.AverageYear), Average: z.Average.StringFixed(2), AverageKnown: z.AverageKnown,
		AboveAverage: z.AboveAverage, Rose: z.Rose, PerYearVsAverage: euro(z.PerYearVsAverage, 0),
		PerYearChange: euro(z.PerYearChange, 0), SpecialRightUntil: dayOpt(z.SpecialRightUntil), MembershipEnds: dayOpt(z.MembershipEnds)}
	if z.Previous != nil {
		p := z.Previous.StringFixed(2)
		out.Previous = &p
	}
	for i, m := range z.Months {
		out.Months[i] = monthToProto(m)
	}
	if z.Current != nil {
		out.Current = monthToProto(*z.Current)
		out.Since = dayOpt(&z.Since)
	}
	return out
}

// GetHealthOverview implements healthv1connect.HealthServiceHandler.
func (s *RPCServer) GetHealthOverview(ctx context.Context, req *healthv1.GetHealthOverviewRequest) (*healthv1.GetHealthOverviewResponse, error) {
	return call(ctx, func(sc scope.Scope) (*healthv1.GetHealthOverviewResponse, error) {
		o, err := s.uc.Overview(ctx, sc, int(req.GetYear()))
		if err != nil {
			return nil, err
		}
		out := &healthv1.Overview{Year: int32(o.Year), Profile: profileToProto(o.Profile), Zusatz: zusatzToProto(o.Zusatz),
			Entries: make([]*healthv1.Entry, len(o.Entries)), Bonus: yearToProto(o.Bonus), Deadline: day(o.Deadline),
			DentistOn: dayOpt(o.DentistOn), Params: make([]*healthv1.YearParams, len(o.Params))}
		for i, e := range o.Entries {
			out.Entries[i] = entryToProto(e)
		}
		for i, p := range o.Params {
			out.Params[i] = &healthv1.YearParams{Year: int32(p.Year), AverageZusatz: p.AverageZusatz.StringFixed(2),
				KvBbgMonth: euro(p.KVBBGMonth, 2), Source: p.Source}
		}
		return &healthv1.GetHealthOverviewResponse{Overview: out}, nil
	})
}

// SaveHealthProfile implements healthv1connect.HealthServiceHandler.
func (s *RPCServer) SaveHealthProfile(ctx context.Context, req *healthv1.SaveHealthProfileRequest) (*healthv1.SaveHealthProfileResponse, error) {
	return call(ctx, func(sc scope.Scope) (*healthv1.SaveHealthProfileResponse, error) {
		p, err := s.uc.SaveProfile(ctx, sc, Profile{InsurerName: req.GetInsurerName(), InsurerIBAN: req.GetInsurerIban(),
			MemberNo: req.GetMemberNo(), WatchZusatz: req.GetWatchZusatz(), BonusProgramme: req.GetBonusProgramme(),
			BonusDeadlineMonth: int(req.GetBonusDeadlineMonth()), BonusDeadlineDay: int(req.GetBonusDeadlineDay()),
			Bonusheft: req.GetBonusheft()})
		if err != nil {
			return nil, err
		}
		return &healthv1.SaveHealthProfileResponse{Profile: profileToProto(p)}, nil
	})
}

// AddHealthEntry implements healthv1connect.HealthServiceHandler.
func (s *RPCServer) AddHealthEntry(ctx context.Context, req *healthv1.AddHealthEntryRequest) (*healthv1.AddHealthEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*healthv1.AddHealthEntryResponse, error) {
		on, err := parseDay("done_on", &req.DoneOn)
		if err != nil {
			return nil, err
		}
		e, err := s.uc.AddEntry(ctx, sc, EntryInput{Kind: Kind(protoconv.Short(req.GetKind())), DoneOn: *on, Title: req.GetTitle()})
		if err != nil {
			return nil, err
		}
		return &healthv1.AddHealthEntryResponse{Entry: entryToProto(e)}, nil
	})
}

// UpdateHealthEntry implements healthv1connect.HealthServiceHandler.
func (s *RPCServer) UpdateHealthEntry(ctx context.Context, req *healthv1.UpdateHealthEntryRequest) (*healthv1.UpdateHealthEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*healthv1.UpdateHealthEntryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		on, err := parseDay("done_on", req.DoneOn)
		if err != nil {
			return nil, err
		}
		p := EntryPatch{Title: req.Title, DoneOn: on}
		if req.Kind != nil {
			k := Kind(protoconv.Short(req.GetKind()))
			p.Kind = &k
		}
		if req.Status != nil {
			st := protoconv.Short(req.GetStatus())
			p.Status = &st
		}
		e, err := s.uc.UpdateEntry(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &healthv1.UpdateHealthEntryResponse{Entry: entryToProto(e)}, nil
	})
}

// DeleteHealthEntry implements healthv1connect.HealthServiceHandler.
func (s *RPCServer) DeleteHealthEntry(ctx context.Context, req *healthv1.DeleteHealthEntryRequest) (*healthv1.DeleteHealthEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*healthv1.DeleteHealthEntryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &healthv1.DeleteHealthEntryResponse{}, s.uc.DeleteEntry(ctx, sc, id)
	})
}

// SaveHealthBonusYear implements healthv1connect.HealthServiceHandler.
func (s *RPCServer) SaveHealthBonusYear(ctx context.Context, req *healthv1.SaveHealthBonusYearRequest) (*healthv1.SaveHealthBonusYearResponse, error) {
	return call(ctx, func(sc scope.Scope) (*healthv1.SaveHealthBonusYearResponse, error) {
		submitted, err := parseDay("submitted_on", req.SubmittedOn)
		if err != nil {
			return nil, err
		}
		paid, err := parseDay("paid_on", req.PaidOn)
		if err != nil {
			return nil, err
		}
		in := YearInput{SubmittedOn: submitted, ManualPayout: req.GetManualPayout(), PaidOn: paid}
		if req.PayoutAmount != nil {
			a, err := decimal.NewFromString(req.GetPayoutAmount())
			if err != nil {
				return nil, apperr.Field("payout_amount", "string.pattern", "must be a decimal like 12.34")
			}
			in.Amount = &a
		}
		y, err := s.uc.SaveYear(ctx, sc, int(req.GetYear()), in)
		if err != nil {
			return nil, err
		}
		return &healthv1.SaveHealthBonusYearResponse{Bonus: yearToProto(y)}, nil
	})
}

// CheckHealth implements healthv1connect.HealthServiceHandler.
func (s *RPCServer) CheckHealth(ctx context.Context, _ *healthv1.CheckHealthRequest) (*healthv1.CheckHealthResponse, error) {
	return call(ctx, func(sc scope.Scope) (*healthv1.CheckHealthResponse, error) {
		return &healthv1.CheckHealthResponse{}, s.uc.RequestCheck(ctx, sc)
	})
}
