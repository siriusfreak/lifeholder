package fees

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	feesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/fees/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/fees/v1/feesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.fees.v1.FeeService for the web app (ARCH-V2 §7.3, Этап 3): the same use
// cases as the REST Server, which stays until the web app has moved over.
type RPCServer struct{ uc UseCases }

var _ feesv1connect.FeeServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds FeeService to s.
func (s *RPCServer) Register(server *connect.Server) {
	feesv1connect.RegisterFeeServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, ErrInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return err
}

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

func eur(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func categoryToProto(c CategoryTotal) *feesv1.CategoryTotal {
	return &feesv1.CategoryTotal{Kind: protoconv.Of[feesv1.FeeKind](c.Kind), Paid: eur(c.Paid), Estimated: eur(c.Estimated),
		Claimed: eur(c.Claimed), Count: int32(c.Count)}
}

func itemToProto(it Item, me uuid.UUID) *feesv1.Item {
	out := &feesv1.Item{Id: it.ID.String(), Kind: protoconv.Of[feesv1.FeeKind](it.Kind),
		SourceKind: protoconv.Of[feesv1.SourceKind](it.SourceKind), SourceId: it.SourceID.String(), AccountKey: it.AccountKey,
		AccountLabel: it.AccountLabel, Counterparty: it.Counterparty, BookedOn: clock.FormatDate(it.BookedOn), Amount: eur(it.Amount),
		Estimated: it.Estimated, Claimed: it.Claimed, Detail: it.Detail, Dismissed: it.Dismissed, Mine: it.OwnerID == me,
		Shared: it.Visibility == scope.Household}
	if c := it.FX; c != nil {
		out.Fx = &feesv1.FXCheck{Currency: c.Currency, Amount: pmoney.ToProto(pmoney.New(c.Amount.Round(2), c.Currency)),
			EcbRate: c.ECBRate.String(), EcbDay: clock.FormatDate(c.ECBDay)}
		if !c.BankRate.IsZero() {
			r := c.BankRate.String()
			out.Fx.BankRate = &r
		}
	}
	return out
}

func hintToProto(h Hint, me uuid.UUID) *feesv1.Hint {
	return &feesv1.Hint{Id: h.ID.String(), Code: protoconv.Of[feesv1.HintCode](h.Code), AccountKey: h.AccountKey,
		AccountLabel: h.AccountLabel, Paid: eur(h.Paid), Saving: eur(h.Saving), Count: int32(h.Count), AltKey: h.AltKey,
		AltLabel: h.AltLabel, Dismissed: h.Dismissed, Mine: h.OwnerID == me, Shared: h.Visibility == scope.Household,
		HasTask: h.TaskKey != ""}
}

// GetFees implements feesv1connect.FeeServiceHandler.
func (s *RPCServer) GetFees(ctx context.Context, _ *feesv1.GetFeesRequest) (*feesv1.GetFeesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*feesv1.GetFeesResponse, error) {
		o, err := s.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &feesv1.GetFeesResponse{From: clock.FormatDate(o.From), To: clock.FormatDate(o.To),
			Total:      &feesv1.Total{Paid: eur(o.Total.Paid), Estimated: eur(o.Total.Estimated), Claimed: eur(o.Total.Claimed), Count: int32(o.Total.Count)},
			Categories: make([]*feesv1.CategoryTotal, len(o.Categories)), Accounts: make([]*feesv1.AccountTotal, len(o.Accounts)),
			Items: make([]*feesv1.Item, len(o.Items)), Hints: make([]*feesv1.Hint, len(o.Hints)), AccountFees: o.AccountFees}
		if o.CheckedAt != nil {
			out.CheckedAt = timestamppb.New(*o.CheckedAt)
		}
		for i, c := range o.Categories {
			out.Categories[i] = categoryToProto(c)
		}
		for i, a := range o.Accounts {
			at := &feesv1.AccountTotal{Key: a.Key, Label: a.Label, Shared: a.Shared, Paid: eur(a.Paid), Estimated: eur(a.Estimated),
				Claimed: eur(a.Claimed), Count: int32(a.Count), Kinds: make([]*feesv1.CategoryTotal, len(a.Kinds))}
			for j, k := range a.Kinds {
				at.Kinds[j] = categoryToProto(k)
			}
			out.Accounts[i] = at
		}
		for i, it := range o.Items {
			out.Items[i] = itemToProto(it, sc.UserID)
		}
		for i, h := range o.Hints {
			out.Hints[i] = hintToProto(h, sc.UserID)
		}
		return out, nil
	})
}

// CheckFees implements feesv1connect.FeeServiceHandler.
func (s *RPCServer) CheckFees(ctx context.Context, _ *feesv1.CheckFeesRequest) (*feesv1.CheckFeesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*feesv1.CheckFeesResponse, error) {
		return &feesv1.CheckFeesResponse{}, s.uc.RequestRun(ctx, sc)
	})
}

func parseID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, apperr.Field("id", "string.uuid", "must be a UUID")
	}
	return id, nil
}

// SetFeeItemDismissed implements feesv1connect.FeeServiceHandler.
func (s *RPCServer) SetFeeItemDismissed(ctx context.Context, req *feesv1.SetFeeItemDismissedRequest) (*feesv1.SetFeeItemDismissedResponse, error) {
	return call(ctx, func(sc scope.Scope) (*feesv1.SetFeeItemDismissedResponse, error) {
		id, err := parseID(req.GetId())
		if err != nil {
			return nil, err
		}
		return &feesv1.SetFeeItemDismissedResponse{}, s.uc.SetItemDismissed(ctx, sc, id, req.GetDismissed())
	})
}

// SetFeeHintDismissed implements feesv1connect.FeeServiceHandler.
func (s *RPCServer) SetFeeHintDismissed(ctx context.Context, req *feesv1.SetFeeHintDismissedRequest) (*feesv1.SetFeeHintDismissedResponse, error) {
	return call(ctx, func(sc scope.Scope) (*feesv1.SetFeeHintDismissedResponse, error) {
		id, err := parseID(req.GetId())
		if err != nil {
			return nil, err
		}
		return &feesv1.SetFeeHintDismissedResponse{}, s.uc.SetHintDismissed(ctx, sc, id, req.GetDismissed())
	})
}
