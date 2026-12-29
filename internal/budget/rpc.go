package budget

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	budgetv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1/budgetv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.budget.v1.BudgetService for the web app (ARCH-V2 §7.3, Этап 5) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ budgetv1connect.BudgetServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds BudgetService to server.
func (s *RPCServer) Register(server *connect.Server) {
	budgetv1connect.RegisterBudgetServiceHandler(server, s)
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

func parseOptionalID(field string, s *string) (*uuid.UUID, error) {
	if s == nil {
		return nil, nil
	}
	id, err := parseID(field, *s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func parseOptionalDay(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := clock.ParseOptionalDate(*s)
	if err != nil {
		return nil, apperr.Under(field, err)
	}
	return d, nil
}

func eur(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func eurOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return eur(*d)
}

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func settingsToProto(sc scope.Scope, s Settings) *budgetv1.Settings {
	out := &budgetv1.Settings{PeriodMode: protoconv.Of[budgetv1.PeriodMode](s.Mode), AnchorDay: int32(s.AnchorDay),
		LearnedOn: dayOpt(s.LearnedOn), Saved: s.Saved}
	if p := personOf(sc, s.PaydayPerson); p != "" {
		out.PaydayPerson = protoconv.Of[budgetv1.Person](p).Enum()
	}
	return out
}

func envelopeToProto(sc scope.Scope, e EnvelopeStatus) *budgetv1.Envelope {
	return &budgetv1.Envelope{Id: e.ID.String(), CategoryKey: e.CategoryKey, Amount: eur(e.Amount), Rollover: e.Rollover,
		Source: protoconv.Of[budgetv1.EnvelopeSource](e.Source), IsShared: e.Visibility == scope.Household, IsMine: e.OwnerID == sc.UserID,
		Carry: eur(e.Carry), Limit: eur(e.Limit), Spent: eur(e.Spent), Remaining: eur(e.Remaining), Percent: int32(e.Percent),
		Level: protoconv.Of[budgetv1.Level](e.Level)}
}

func moveToProto(sc scope.Scope, m Move) *budgetv1.Move {
	return &budgetv1.Move{Id: m.ID.String(), Day: clock.FormatDate(m.Day), Amount: eur(m.Amount), Note: m.Note, IsMine: m.OwnerID == sc.UserID}
}

func potToProto(sc scope.Scope, p PotStatus) *budgetv1.Pot {
	out := &budgetv1.Pot{Id: p.ID.String(), Name: p.Name, Target: eur(p.Target), TargetDate: dayOpt(p.TargetDate), Monthly: eurOpt(p.Monthly),
		IsShared: p.Visibility == scope.Household, IsMine: p.OwnerID == sc.UserID, Archived: p.Archived, SavedKnown: p.SavedKnown,
		Saved: eur(p.Saved), Progress: int32(p.Progress), MonthlyNeed: eur(p.MonthlyNeed), Done: p.Done}
	if p.AccountID != nil {
		id := p.AccountID.String()
		out.AccountId = &id
	}
	if p.AccountName != "" {
		n := p.AccountName
		out.AccountName = &n
	}
	if p.MonthsLeft != nil {
		m := int32(*p.MonthsLeft)
		out.MonthsLeft = &m
	}
	for _, m := range p.Moves {
		out.Moves = append(out.Moves, moveToProto(sc, m))
	}
	return out
}

func allowanceToProto(a AllowanceStatus) *budgetv1.Allowance {
	out := &budgetv1.Allowance{Amount: eur(a.Amount), ShareTotal: a.ShareTotal, Spent: eur(a.Spent), Remaining: eur(a.Remaining),
		Percent: int32(a.Percent), Level: protoconv.Of[budgetv1.Level](a.Level)}
	for _, id := range a.AccountIDs {
		out.AccountIds = append(out.AccountIds, id.String())
	}
	return out
}

func overviewToProto(sc scope.Scope, o Overview) *budgetv1.GetBudgetOverviewResponse {
	p := periodOf(o)
	out := &budgetv1.GetBudgetOverviewResponse{Settings: settingsToProto(sc, o.Settings), Today: clock.FormatDate(o.Today),
		Period: &budgetv1.Period{Start: clock.FormatDate(p.Start), End: clock.FormatDate(p.End), LastDay: clock.FormatDate(p.LastDay),
			Days: int32(p.Days), DaysLeft: int32(p.DaysLeft), PrevDate: clock.FormatDate(p.PrevDate), NextDate: clock.FormatDate(p.NextDate)},
		Totals: &budgetv1.Totals{Budgeted: eur(o.Budgeted), Spent: eur(o.Spent), MonthlyNeed: eur(o.MonthlyNeed)}}
	for _, e := range o.Envelopes {
		out.Envelopes = append(out.Envelopes, envelopeToProto(sc, e))
	}
	for _, pt := range o.Pots {
		out.Pots = append(out.Pots, potToProto(sc, pt))
	}
	for _, a := range o.Accounts {
		out.Accounts = append(out.Accounts, &budgetv1.Account{Id: a.ID.String(), Name: a.Name, Kind: a.Kind, IsShared: a.Shared,
			IsMine: a.OwnerID == sc.UserID})
	}
	if o.Allowance != nil {
		out.Allowance = allowanceToProto(*o.Allowance)
	}
	if s := o.Partner; s != nil {
		pct, lvl := usage(s.Spent, s.Amount)
		out.PartnerAllowance = &budgetv1.PartnerAllowance{Amount: eur(s.Amount), Spent: eur(s.Spent), Percent: int32(pct),
			Level: protoconv.Of[budgetv1.Level](lvl), PeriodStart: clock.FormatDate(s.PeriodStart), PeriodEnd: clock.FormatDate(s.PeriodEnd),
			UpdatedAt: timestamppb.New(s.UpdatedAt)}
	}
	return out
}

// GetBudgetOverview implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) GetBudgetOverview(ctx context.Context, req *budgetv1.GetBudgetOverviewRequest) (*budgetv1.GetBudgetOverviewResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.GetBudgetOverviewResponse, error) {
		at, err := parseOptionalDay("date", req.Date)
		if err != nil {
			return nil, err
		}
		o, err := s.uc.Overview(ctx, sc, at)
		if err != nil {
			return nil, err
		}
		return overviewToProto(sc, o), nil
	})
}

// SaveBudgetSettings implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) SaveBudgetSettings(ctx context.Context, req *budgetv1.SaveBudgetSettingsRequest) (*budgetv1.SaveBudgetSettingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.SaveBudgetSettingsResponse, error) {
		in := SettingsInput{Mode: protoconv.Short(req.GetPeriodMode()), AnchorDay: int(req.GetAnchorDay())}
		if req.PaydayPerson != nil {
			in.PaydayPerson = protoconv.Short(req.GetPaydayPerson())
		}
		out, err := s.uc.SaveSettings(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &budgetv1.SaveBudgetSettingsResponse{Settings: settingsToProto(sc, out)}, nil
	})
}

// CreateBudgetEnvelope implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) CreateBudgetEnvelope(ctx context.Context, req *budgetv1.CreateBudgetEnvelopeRequest) (*budgetv1.CreateBudgetEnvelopeResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.CreateBudgetEnvelopeResponse, error) {
		amount, err := parseAmount(req.GetAmount())
		if err != nil {
			return nil, err
		}
		e, err := s.uc.CreateEnvelope(ctx, sc, EnvelopeInput{CategoryKey: req.GetCategoryKey(), Amount: amount, Rollover: req.GetRollover(),
			Source: protoconv.Short(req.GetSource()), Shared: req.GetIsShared()})
		if err != nil {
			return nil, err
		}
		return &budgetv1.CreateBudgetEnvelopeResponse{Envelope: envelopeToProto(sc, e)}, nil
	})
}

// UpdateBudgetEnvelope implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) UpdateBudgetEnvelope(ctx context.Context, req *budgetv1.UpdateBudgetEnvelopeRequest) (*budgetv1.UpdateBudgetEnvelopeResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.UpdateBudgetEnvelopeResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		amount, err := parseAmount(req.GetAmount())
		if err != nil {
			return nil, err
		}
		e, err := s.uc.UpdateEnvelope(ctx, sc, id, EnvelopeUpdate{Amount: amount, Rollover: req.GetRollover(), Source: protoconv.Short(req.GetSource())})
		if err != nil {
			return nil, err
		}
		return &budgetv1.UpdateBudgetEnvelopeResponse{Envelope: envelopeToProto(sc, e)}, nil
	})
}

// DeleteBudgetEnvelope implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) DeleteBudgetEnvelope(ctx context.Context, req *budgetv1.DeleteBudgetEnvelopeRequest) (*budgetv1.DeleteBudgetEnvelopeResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.DeleteBudgetEnvelopeResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &budgetv1.DeleteBudgetEnvelopeResponse{}, s.uc.DeleteEnvelope(ctx, sc, id)
	})
}

// potFields are what a pot request carries besides its own fields.
func potFields(dateRaw, accountRaw *string) (*time.Time, *uuid.UUID, error) {
	date, err := parseOptionalDay("target_date", dateRaw)
	if err != nil {
		return nil, nil, err
	}
	account, err := parseOptionalID("account_id", accountRaw)
	return date, account, err
}

// CreateBudgetPot implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) CreateBudgetPot(ctx context.Context, req *budgetv1.CreateBudgetPotRequest) (*budgetv1.CreateBudgetPotResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.CreateBudgetPotResponse, error) {
		date, account, err := potFields(req.TargetDate, req.AccountId)
		if err != nil {
			return nil, err
		}
		in, err := potInput(req.GetName(), req.GetTarget(), req.Monthly, date, account, req.GetIsShared())
		if err != nil {
			return nil, err
		}
		p, err := s.uc.CreatePot(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &budgetv1.CreateBudgetPotResponse{Pot: potToProto(sc, p)}, nil
	})
}

// UpdateBudgetPot implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) UpdateBudgetPot(ctx context.Context, req *budgetv1.UpdateBudgetPotRequest) (*budgetv1.UpdateBudgetPotResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.UpdateBudgetPotResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		date, account, err := potFields(req.TargetDate, req.AccountId)
		if err != nil {
			return nil, err
		}
		in, err := potUpdate(req.GetName(), req.GetTarget(), req.Monthly, date, account, req.GetArchived())
		if err != nil {
			return nil, err
		}
		p, err := s.uc.UpdatePot(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &budgetv1.UpdateBudgetPotResponse{Pot: potToProto(sc, p)}, nil
	})
}

// DeleteBudgetPot implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) DeleteBudgetPot(ctx context.Context, req *budgetv1.DeleteBudgetPotRequest) (*budgetv1.DeleteBudgetPotResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.DeleteBudgetPotResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &budgetv1.DeleteBudgetPotResponse{}, s.uc.DeletePot(ctx, sc, id)
	})
}

// AddBudgetPotMove implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) AddBudgetPotMove(ctx context.Context, req *budgetv1.AddBudgetPotMoveRequest) (*budgetv1.AddBudgetPotMoveResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.AddBudgetPotMoveResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		day, err := parseOptionalDay("day", req.Day)
		if err != nil {
			return nil, err
		}
		in, err := moveInput(req.GetAmount(), req.Note, day)
		if err != nil {
			return nil, err
		}
		m, err := s.uc.AddMove(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &budgetv1.AddBudgetPotMoveResponse{Move: moveToProto(sc, m)}, nil
	})
}

// DeleteBudgetPotMove implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) DeleteBudgetPotMove(ctx context.Context, req *budgetv1.DeleteBudgetPotMoveRequest) (*budgetv1.DeleteBudgetPotMoveResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.DeleteBudgetPotMoveResponse, error) {
		pot, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		move, err := parseID("move_id", req.GetMoveId())
		if err != nil {
			return nil, err
		}
		return &budgetv1.DeleteBudgetPotMoveResponse{}, s.uc.DeleteMove(ctx, sc, pot, move)
	})
}

// SaveBudgetAllowance implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) SaveBudgetAllowance(ctx context.Context, req *budgetv1.SaveBudgetAllowanceRequest) (*budgetv1.SaveBudgetAllowanceResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.SaveBudgetAllowanceResponse, error) {
		a := Allowance{ShareTotal: req.GetShareTotal(), AccountIDs: make([]uuid.UUID, len(req.GetAccountIds()))}
		for i, raw := range req.GetAccountIds() {
			id, err := parseID("account_ids", raw)
			if err != nil {
				return nil, err
			}
			a.AccountIDs[i] = id
		}
		var err error
		if a.Amount, err = parseAmount(req.GetAmount()); err != nil {
			return nil, err
		}
		st, err := s.uc.SaveAllowance(ctx, sc, a)
		if err != nil {
			return nil, err
		}
		return &budgetv1.SaveBudgetAllowanceResponse{Allowance: allowanceToProto(st)}, nil
	})
}

// DeleteBudgetAllowance implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) DeleteBudgetAllowance(ctx context.Context, _ *budgetv1.DeleteBudgetAllowanceRequest) (*budgetv1.DeleteBudgetAllowanceResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.DeleteBudgetAllowanceResponse, error) {
		return &budgetv1.DeleteBudgetAllowanceResponse{}, s.uc.DeleteAllowance(ctx, sc)
	})
}

// CheckBudget implements budgetv1connect.BudgetServiceHandler.
func (s *RPCServer) CheckBudget(ctx context.Context, _ *budgetv1.CheckBudgetRequest) (*budgetv1.CheckBudgetResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.CheckBudgetResponse, error) {
		return &budgetv1.CheckBudgetResponse{}, s.uc.RequestCheck(ctx, sc)
	})
}
