package settle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	settlev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1/settlev1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.settle.v1.SettleService for the web app (ARCH-V2 §7.3, Этап 5) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ settlev1connect.SettleServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds SettleService to server.
func (s *RPCServer) Register(server *connect.Server) {
	settlev1connect.RegisterSettleServiceHandler(server, s)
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

func parseDay(field, s string) (time.Time, error) {
	d, err := clock.ParseDate(s)
	if err != nil {
		return time.Time{}, apperr.Under(field, err)
	}
	return d, nil
}

func eur(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func optionalID(id uuid.UUID) *string {
	if id == uuid.Nil {
		return nil
	}
	s := id.String()
	return &s
}

func settingsToProto(st Settings) *settlev1.Settings {
	out := &settlev1.Settings{Configured: st.Configured, Mode: protoconv.Of[settlev1.SplitMode](st.Mode),
		FixedUserId: optionalID(st.FixedUserID), FixedPct: amount(st.FixedPct), Categories: append([]string{}, st.Categories...),
		CountedCategories: append([]string{}, st.CountedCategories...), StartMonth: clock.FormatDate(st.StartMonth),
		EffectiveStartMonth: clock.FormatDate(st.EffectiveStart), Threshold: eur(st.Threshold)}
	ids := make([]uuid.UUID, 0, len(st.FixedShares))
	for id := range st.FixedShares {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	for _, id := range ids {
		out.FixedShares = append(out.FixedShares, &settlev1.MemberShare{MemberId: id.String(), Pct: amount(st.FixedShares[id])})
	}
	return out
}

// fixedSharesInput reads the request's shares; protovalidate checked their form. Nil: none sent.
func fixedSharesInput(shares []*settlev1.MemberShare) (map[uuid.UUID]decimal.Decimal, error) {
	if len(shares) == 0 {
		return nil, nil
	}
	out := make(map[uuid.UUID]decimal.Decimal, len(shares))
	for i, x := range shares {
		field := fmt.Sprintf("fixed_shares[%d]", i)
		id, err := parseID(field+".member_id", x.GetMemberId())
		if err != nil {
			return nil, err
		}
		pct, err := decimal.NewFromString(x.GetPct())
		if err != nil {
			return nil, apperr.Field(field+".pct", "string.pattern", "must be a percentage")
		}
		if _, dup := out[id]; dup {
			return nil, apperr.Field(field+".member_id", "repeated.unique", "a member's share is given twice")
		}
		out[id] = pct
	}
	return out, nil
}

func entryToProto(e Entry, me uuid.UUID) *settlev1.Entry {
	return &settlev1.Entry{Id: e.ID.String(), Kind: protoconv.Of[settlev1.EntryKind](e.Kind),
		Source: protoconv.Of[settlev1.EntrySource](e.Source), PayerId: e.PayerID.String(), PayeeId: e.PayeeID.String(),
		Amount: eur(e.Amount), Day: clock.FormatDate(e.Day), Note: e.Note, Mine: e.OwnerID == me, Counted: e.Counted, Voided: e.Voided}
}

func overviewToProto(o Overview, me uuid.UUID) *settlev1.GetSettleResponse {
	out := &settlev1.GetSettleResponse{Settings: settingsToProto(o.Settings),
		ShareReason: protoconv.Of[settlev1.ShareReason](o.ShareReason),
		Balance: &settlev1.Balance{Amount: eur(o.Balance.Amount), Settled: o.Settled,
			DebtorId: optionalID(o.Balance.DebtorID), CreditorId: optionalID(o.Balance.CreditorID)}}
	for _, m := range o.Members {
		x := &settlev1.Member{Id: m.ID.String(), Name: m.Name, Me: m.ID == me, SharePct: amount(m.SharePct), IncomeKnown: m.IncomeKnown,
			Net: eur(m.Net)}
		if m.CheckedAt != nil {
			x.CheckedAt = timestamppb.New(*m.CheckedAt)
		}
		out.Members = append(out.Members, x)
	}
	if p := o.Proposal; p != nil {
		x := &settlev1.Proposal{Amount: eur(p.Amount), DebtorId: p.DebtorID.String(), CreditorId: p.CreditorID.String()}
		if p.JointAccountID != uuid.Nil {
			name := p.JointAccountName
			x.JointAccountId, x.JointAccountName, x.JointAmount = optionalID(p.JointAccountID), &name, eur(p.JointAmount)
		}
		out.Proposal = x
	}
	for _, t := range o.Transfers {
		out.Transfers = append(out.Transfers, &settlev1.Transfer{PayerId: t.PayerID.String(), PayeeId: t.PayeeID.String(),
			Amount: eur(t.Amount), Due: t.Due})
	}
	for _, m := range o.Months {
		x := &settlev1.Month{Month: clock.FormatDate(m.Month), Total: eur(m.Total)}
		for _, mm := range m.Members {
			x.Members = append(x.Members, &settlev1.MemberMonth{MemberId: mm.MemberID.String(), Costs: eur(mm.Costs),
				Deposits: eur(mm.Deposits), Paid: eur(mm.Paid), Share: eur(mm.Share), Delta: eur(mm.Delta)})
		}
		for _, c := range m.Categories {
			x.Categories = append(x.Categories, &settlev1.CategoryRow{MemberId: c.OwnerID.String(), CategoryKey: c.Category,
				Amount: eur(c.Amount), Count: int32(c.Count)})
		}
		out.Months = append(out.Months, x)
	}
	for _, e := range o.Entries {
		out.Entries = append(out.Entries, entryToProto(e, me))
	}
	for _, a := range o.Accounts {
		out.Accounts = append(out.Accounts, &settlev1.SharedAccount{Id: a.ID.String(), Name: a.Name, OwnerId: a.OwnerID.String(),
			Mine: a.OwnerID == me, Mode: protoconv.Of[settlev1.AccountMode](a.Mode)})
	}
	return out
}

// GetSettle implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) GetSettle(ctx context.Context, _ *settlev1.GetSettleRequest) (*settlev1.GetSettleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.GetSettleResponse, error) {
		o, err := s.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		return overviewToProto(o, sc.UserID), nil
	})
}

// UpdateSettleSettings implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) UpdateSettleSettings(ctx context.Context, req *settlev1.UpdateSettleSettingsRequest) (*settlev1.UpdateSettleSettingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.UpdateSettleSettingsResponse, error) {
		var fixed *uuid.UUID
		if req.FixedUserId != nil {
			id, err := parseID("fixed_user_id", req.GetFixedUserId())
			if err != nil {
				return nil, err
			}
			fixed = &id
		}
		var start *time.Time
		if req.StartMonth != nil {
			d, err := parseDay("start_month", req.GetStartMonth())
			if err != nil {
				return nil, err
			}
			start = &d
		}
		var cats []string
		if req.GetCategoriesSet() || len(req.GetCategories()) > 0 {
			cats = append([]string{}, req.GetCategories()...)
		}
		in, err := settingsInput(protoconv.Short(req.GetMode()), fixed, req.FixedPct, req.Threshold, cats, start)
		if err != nil {
			return nil, err
		}
		if in.FixedShares, err = fixedSharesInput(req.GetFixedShares()); err != nil {
			return nil, err
		}
		st, err := s.uc.UpdateSettings(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &settlev1.UpdateSettleSettingsResponse{Settings: settingsToProto(st)}, nil
	})
}

// CheckSettle implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) CheckSettle(ctx context.Context, _ *settlev1.CheckSettleRequest) (*settlev1.CheckSettleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.CheckSettleResponse, error) {
		return &settlev1.CheckSettleResponse{}, s.uc.RequestRun(ctx, sc)
	})
}

// SetSettleAccountMode implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) SetSettleAccountMode(ctx context.Context, req *settlev1.SetSettleAccountModeRequest) (*settlev1.SetSettleAccountModeResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.SetSettleAccountModeResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &settlev1.SetSettleAccountModeResponse{}, s.uc.SetAccountMode(ctx, sc, id, protoconv.Short(req.GetMode()))
	})
}

// CreateSettleEntry implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) CreateSettleEntry(ctx context.Context, req *settlev1.CreateSettleEntryRequest) (*settlev1.CreateSettleEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.CreateSettleEntryResponse, error) {
		payer, err := parseID("payer_id", req.GetPayerId())
		if err != nil {
			return nil, err
		}
		payee, err := parseID("payee_id", req.GetPayeeId())
		if err != nil {
			return nil, err
		}
		day, err := parseDay("day", req.GetDay())
		if err != nil {
			return nil, err
		}
		in, err := entryInput(protoconv.Short(req.GetKind()), payer, payee, req.GetAmount(), day, req.Note)
		if err != nil {
			return nil, err
		}
		e, err := s.uc.AddEntry(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &settlev1.CreateSettleEntryResponse{Entry: entryToProto(e, sc.UserID)}, nil
	})
}

// DeleteSettleEntry implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) DeleteSettleEntry(ctx context.Context, req *settlev1.DeleteSettleEntryRequest) (*settlev1.DeleteSettleEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.DeleteSettleEntryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &settlev1.DeleteSettleEntryResponse{}, s.uc.DeleteEntry(ctx, sc, id)
	})
}

// ListSettleBookings implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) ListSettleBookings(ctx context.Context, req *settlev1.ListSettleBookingsRequest) (*settlev1.ListSettleBookingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.ListSettleBookingsResponse, error) {
		month, err := parseDay("month", req.GetMonth())
		if err != nil {
			return nil, err
		}
		bs, err := s.uc.Bookings(ctx, sc, month)
		if err != nil {
			return nil, err
		}
		out := &settlev1.ListSettleBookingsResponse{Items: make([]*settlev1.Booking, len(bs))}
		for i, b := range bs {
			x := &settlev1.Booking{Id: b.ID.String(), Day: clock.FormatDate(b.Day), Name: b.Name, AccountName: b.AccountName,
				Amount: eur(b.Amount), CategoryKey: b.Category, Role: protoconv.Of[settlev1.BookingRole](b.Role),
				Override: protoconv.Of[settlev1.OverrideMode](b.Override)}
			if !b.Counted.IsZero() {
				x.Counted = eur(b.Counted)
			}
			out.Items[i] = x
		}
		return out, nil
	})
}

// SetSettleOverride implements settlev1connect.SettleServiceHandler.
func (s *RPCServer) SetSettleOverride(ctx context.Context, req *settlev1.SetSettleOverrideRequest) (*settlev1.SetSettleOverrideResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.SetSettleOverrideResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &settlev1.SetSettleOverrideResponse{}, s.uc.SetOverride(ctx, sc, id, protoconv.Short(req.GetMode()))
	})
}
