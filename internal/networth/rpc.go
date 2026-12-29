package networth

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	networthv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1/networthv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.networth.v1.NetWorthService for the web app (ARCH-V2 §7.3, Этап 5) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ networthv1connect.NetWorthServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds NetWorthService to server.
func (s *RPCServer) Register(server *connect.Server) {
	networthv1connect.RegisterNetWorthServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	_, body, ok := problemFor(err)
	if !ok || body.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*body.Code)
	if !ok {
		return err
	}
	msg := ""
	if body.Detail != nil {
		msg = *body.Detail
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

func moneyOf(d decimal.Decimal, currency string) *commonv1.Money {
	if currency == "" {
		currency = "EUR"
	}
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func eur(d decimal.Decimal) *commonv1.Money { return moneyOf(d, "") }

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

func idOpt(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func totalsToProto(t Totals) *networthv1.Totals {
	return &networthv1.Totals{Cash: eur(t.Cash), Savings: eur(t.Savings), Broker: eur(t.Broker), Assets: eur(t.Assets),
		Receivables: eur(t.Receivables), Liabilities: eur(t.Liabilities), AssetsTotal: eur(t.AssetsTotal()), Net: eur(t.Net())}
}

func termToProto(t SavingsTerm) *networthv1.SavingsTerm {
	return &networthv1.SavingsTerm{AccountId: t.AccountID.String(), Rate: t.Rate.StringFixed(2), PromoUntil: dayOpt(t.PromoUntil),
		FollowRate: rate(t.FollowRate), MaturesOn: dayOpt(t.MaturesOn), Note: t.Note, Shared: t.Shared}
}

func itemToProto(iv ItemView) *networthv1.Item {
	out := &networthv1.Item{Kind: protoconv.Of[networthv1.ItemKind](string(iv.Key.Kind)), Id: iv.Key.ID.String(), Name: iv.Name,
		Detail: iv.Detail, SubKind: iv.SubKind, Mine: iv.Mine, Shared: iv.Shared, IncludeHousehold: iv.IncludeHousehold, Covered: iv.Covered,
		Estimated: iv.Estimated, Unreliable: iv.Unreliable, Held: iv.Held, Value: eur(iv.Value),
		Class: protoconv.Of[networthv1.Class](string(classOf(iv))), MyPct: amt(iv.MyPct), MyValue: eur(iv.MyValue)}
	for _, sh := range iv.Shares {
		out.Shares = append(out.Shares, &networthv1.Share{UserId: sh.UserID.String(), Pct: amt(sh.Pct)})
	}
	if iv.CashUnknown {
		out.CashUnknown = &iv.CashUnknown
	}
	if iv.Plan != nil {
		paid, behind, n := int32(iv.Paid), int32(iv.Behind), int32(len(iv.Plan.Rows))
		out.Paid, out.Behind, out.Installments = &paid, &behind, &n
		out.DebtFreeOn = dayOpt(&iv.Plan.DebtFreeOn)
		out.EffectiveRate = amtPtr(&iv.Plan.EffectiveRate)
		out.Installment = eur(iv.Plan.Installment)
	}
	if iv.Currency != "" {
		c := iv.Currency
		out.Currency = &c
		if iv.Native != nil {
			out.NativeValue = moneyOf(*iv.Native, c)
		}
		if iv.Rate != nil && !iv.Rate.Day.IsZero() {
			r := iv.Rate.PerEUR.String()
			out.FxRate, out.FxDay = &r, dayOpt(&iv.Rate.Day)
		}
	}
	return out
}

func assetToProto(a Asset, me uuid.UUID) *networthv1.Asset {
	out := &networthv1.Asset{Id: a.ID.String(), Mine: a.OwnerID == me, Kind: protoconv.Of[networthv1.AssetKind](string(a.Kind)),
		Name: a.Name, Value: eur(a.Value), Shared: a.Shared, AcquiredOn: dayOpt(a.AcquiredOn), DisposedOn: dayOpt(a.DisposedOn),
		Depreciation: networthv1.Depreciation_DEPRECIATION_NONE, PurchasePrice: eurOpt(a.PurchasePrice), ResidualValue: eur(a.ResidualValue),
		IncludeHousehold: a.IncludeHousehold, Note: a.Note}
	if a.Linear {
		y := int32(a.DepreciationYrs)
		out.Depreciation, out.DepreciationYears = networthv1.Depreciation_DEPRECIATION_LINEAR, &y
	}
	return out
}

func liabilityToProto(l Liability, me uuid.UUID) *networthv1.Liability {
	out := &networthv1.Liability{Id: l.ID.String(), Mine: l.OwnerID == me, Kind: protoconv.Of[networthv1.LiabilityKind](string(l.Kind)),
		Name: l.Name, Creditor: l.Creditor, MatchText: l.MatchText, Principal: eur(l.Principal), Installments: int32(l.Installments),
		InstallmentAmount: eurOpt(l.InstallmentAmount), FirstDue: clock.FormatDate(l.FirstDue), OpenedOn: dayOpt(l.OpenedOn),
		ClosedOn: dayOpt(l.ClosedOn), AccountId: idOpt(l.AccountID), Shared: l.Shared, IncludeHousehold: l.IncludeHousehold, Note: l.Note}
	if l.AnnualRate != nil {
		s := l.AnnualRate.StringFixed(3)
		out.AnnualRate = &s
	}
	return out
}

func overviewToProto(o Overview) *networthv1.GetNetWorthResponse {
	out := &networthv1.GetNetWorthResponse{View: protoconv.Of[networthv1.View](string(o.View)), AsOf: clock.FormatDate(o.AsOf),
		Totals: totalsToProto(o.Totals), OptIn: totalsToProto(o.OptIn), PartnerOptIn: eur(o.PartnerOptIn), Excluded: int32(o.Excluded), ExcludedNames: o.ExcludedNames,
		Estimated: o.Estimated, Pending: o.Pending}
	for _, m := range o.Household {
		out.Household = append(out.Household, &networthv1.Member{UserId: m.ID.String(), Name: m.Name, Me: m.Me})
	}
	for _, m := range o.Members {
		out.Members = append(out.Members, &networthv1.MemberNet{UserId: m.ID.String(), Name: m.Name, Me: m.Me, Shared: eur(m.Shared),
			OptIn: eur(m.OptIn), OptInKnown: m.OptInKnown, Net: eur(m.Net)})
	}
	for _, it := range o.Items {
		out.Items = append(out.Items, itemToProto(it))
	}
	for _, e := range o.Exposure {
		out.Exposure = append(out.Exposure, &networthv1.Exposure{Currency: e.Currency, Value: eur(e.Value), Pct: e.Pct.StringFixed(1)})
	}
	for _, h := range o.History {
		out.History = append(out.History, &networthv1.HistoryPoint{Month: clock.FormatDate(h.Month), AsOf: clock.FormatDate(h.AsOf),
			Assets: eur(h.Assets), Liabilities: eur(h.Liabilities), Net: eur(h.Net), Estimated: h.Estimated})
	}
	for _, t := range o.Terms {
		out.Terms = append(out.Terms, &networthv1.TermView{Term: termToProto(t.SavingsTerm), AccountName: t.AccountName,
			Balance: eur(t.Balance), YearlyInterest: eur(t.YearlyInterest), PromoDrop: eurOpt(t.PromoDrop),
			PromoTaskDue: dayOpt(t.PromoTaskDue), MatureTaskDue: dayOpt(t.MatureTaskDue), Mine: t.Mine})
	}
	for _, sg := range o.Suggestions {
		out.Suggestions = append(out.Suggestions, &networthv1.Suggestion{Creditor: sg.Creditor, MatchText: sg.MatchText,
			Installment: eur(sg.Installment), FirstPaid: clock.FormatDate(sg.FirstPaid), LastPaid: clock.FormatDate(sg.LastPaid),
			Paid: int32(sg.Paid), AccountId: sg.AccountID.String(), Shared: sg.Shared, CoveredBy: idOpt(sg.CoveredBy)})
	}
	return out
}

// itemKey reads an item a request names.
func itemKey(kind networthv1.ShareKind, raw string) (ItemKey, error) {
	id, err := parseID("id", raw)
	if err != nil {
		return ItemKey{}, err
	}
	return ItemKey{ItemKind(protoconv.Short(kind)), id}, nil
}

func assetFields(in *networthv1.AssetInput) (Asset, error) {
	acquired, err := parseOptionalDay("asset.acquired_on", in.AcquiredOn)
	if err != nil {
		return Asset{}, err
	}
	disposed, err := parseOptionalDay("asset.disposed_on", in.DisposedOn)
	if err != nil {
		return Asset{}, err
	}
	var years *int
	if in.DepreciationYears != nil {
		y := int(in.GetDepreciationYears())
		years = &y
	}
	return AssetFields{Kind: protoconv.Short(in.GetKind()), Name: in.GetName(), Value: in.GetValue(), Shared: in.GetShared(),
		AcquiredOn: acquired, DisposedOn: disposed, Linear: in.GetDepreciation() == networthv1.Depreciation_DEPRECIATION_LINEAR,
		PurchasePrice: in.PurchasePrice, ResidualValue: in.ResidualValue, Years: years, IncludeHousehold: in.GetIncludeHousehold(),
		Note: in.GetNote()}.asset()
}

func liabilityFields(in *networthv1.LiabilityInput) (Liability, error) {
	first, err := clock.ParseDate(in.GetFirstDue())
	if err != nil {
		return Liability{}, apperr.Under("liability.first_due", err)
	}
	opened, err := parseOptionalDay("liability.opened_on", in.OpenedOn)
	if err != nil {
		return Liability{}, err
	}
	closed, err := parseOptionalDay("liability.closed_on", in.ClosedOn)
	if err != nil {
		return Liability{}, err
	}
	account, err := parseOptionalID("liability.account_id", in.AccountId)
	if err != nil {
		return Liability{}, err
	}
	return LiabilityFields{Kind: protoconv.Short(in.GetKind()), Name: in.GetName(), Creditor: in.GetCreditor(), MatchText: in.GetMatchText(),
		Principal: in.GetPrincipal(), AnnualRate: in.AnnualRate, InstallmentAmount: in.InstallmentAmount, Installments: int(in.GetInstallments()),
		FirstDue: first, OpenedOn: opened, ClosedOn: closed, AccountID: account, Shared: in.GetShared(),
		IncludeHousehold: in.GetIncludeHousehold(), Note: in.GetNote()}.liability()
}

// GetNetWorth implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) GetNetWorth(ctx context.Context, req *networthv1.GetNetWorthRequest) (*networthv1.GetNetWorthResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.GetNetWorthResponse, error) {
		o, err := s.uc.Overview(ctx, sc, viewOr(protoconv.Short(req.GetView())))
		if err != nil {
			return nil, err
		}
		return overviewToProto(o), nil
	})
}

// RebuildNetWorth implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) RebuildNetWorth(ctx context.Context, _ *networthv1.RebuildNetWorthRequest) (*networthv1.RebuildNetWorthResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.RebuildNetWorthResponse, error) {
		return &networthv1.RebuildNetWorthResponse{}, s.uc.RequestRebuild(ctx, sc, true)
	})
}

// SetNetWorthShares implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) SetNetWorthShares(ctx context.Context, req *networthv1.SetNetWorthSharesRequest) (*networthv1.SetNetWorthSharesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.SetNetWorthSharesResponse, error) {
		key, err := itemKey(req.GetKind(), req.GetId())
		if err != nil {
			return nil, err
		}
		in := make([]ShareInput, len(req.GetShares()))
		for i, sh := range req.GetShares() {
			user, err := parseID("shares.user_id", sh.GetUserId())
			if err != nil {
				return nil, err
			}
			in[i] = ShareInput{UserID: user, Pct: sh.GetPct()}
		}
		shares, err := sharesOf(in)
		if err != nil {
			return nil, err
		}
		return &networthv1.SetNetWorthSharesResponse{}, s.uc.SetShares(ctx, sc, key, shares)
	})
}

// ResetNetWorthShares implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) ResetNetWorthShares(ctx context.Context, req *networthv1.ResetNetWorthSharesRequest) (*networthv1.ResetNetWorthSharesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.ResetNetWorthSharesResponse, error) {
		key, err := itemKey(req.GetKind(), req.GetId())
		if err != nil {
			return nil, err
		}
		return &networthv1.ResetNetWorthSharesResponse{}, s.uc.SetShares(ctx, sc, key, nil)
	})
}

// SetNetWorthOptIn implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) SetNetWorthOptIn(ctx context.Context, req *networthv1.SetNetWorthOptInRequest) (*networthv1.SetNetWorthOptInResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.SetNetWorthOptInResponse, error) {
		key, err := itemKey(req.GetKind(), req.GetId())
		if err != nil {
			return nil, err
		}
		return &networthv1.SetNetWorthOptInResponse{}, s.uc.SetOptIn(ctx, sc, key, req.GetIncludeHousehold())
	})
}

// CreateNetWorthAsset implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) CreateNetWorthAsset(ctx context.Context, req *networthv1.CreateNetWorthAssetRequest) (*networthv1.CreateNetWorthAssetResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.CreateNetWorthAssetResponse, error) {
		a, err := assetFields(req.GetAsset())
		if err != nil {
			return nil, err
		}
		if a, err = s.uc.CreateAsset(ctx, sc, a); err != nil {
			return nil, err
		}
		return &networthv1.CreateNetWorthAssetResponse{Asset: assetToProto(a, sc.UserID)}, nil
	})
}

// UpdateNetWorthAsset implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) UpdateNetWorthAsset(ctx context.Context, req *networthv1.UpdateNetWorthAssetRequest) (*networthv1.UpdateNetWorthAssetResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.UpdateNetWorthAssetResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		a, err := assetFields(req.GetAsset())
		if err != nil {
			return nil, err
		}
		if a, err = s.uc.UpdateAsset(ctx, sc, id, a); err != nil {
			return nil, err
		}
		return &networthv1.UpdateNetWorthAssetResponse{Asset: assetToProto(a, sc.UserID)}, nil
	})
}

// DeleteNetWorthAsset implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) DeleteNetWorthAsset(ctx context.Context, req *networthv1.DeleteNetWorthAssetRequest) (*networthv1.DeleteNetWorthAssetResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.DeleteNetWorthAssetResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &networthv1.DeleteNetWorthAssetResponse{}, s.uc.DeleteAsset(ctx, sc, id)
	})
}

// CreateNetWorthLiability implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) CreateNetWorthLiability(ctx context.Context, req *networthv1.CreateNetWorthLiabilityRequest) (*networthv1.CreateNetWorthLiabilityResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.CreateNetWorthLiabilityResponse, error) {
		l, err := liabilityFields(req.GetLiability())
		if err != nil {
			return nil, err
		}
		if l, err = s.uc.CreateLiability(ctx, sc, l); err != nil {
			return nil, err
		}
		return &networthv1.CreateNetWorthLiabilityResponse{Liability: liabilityToProto(l, sc.UserID)}, nil
	})
}

// GetNetWorthLiability implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) GetNetWorthLiability(ctx context.Context, req *networthv1.GetNetWorthLiabilityRequest) (*networthv1.GetNetWorthLiabilityResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.GetNetWorthLiabilityResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		d, err := s.uc.Schedule(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &networthv1.GetNetWorthLiabilityResponse{Liability: liabilityToProto(d.Liability, sc.UserID), Installment: eur(d.Plan.Installment),
			EffectiveRate: amt(d.Plan.EffectiveRate), TotalInterest: eur(d.Plan.TotalInterest), DebtFreeOn: clock.FormatDate(d.Plan.DebtFreeOn),
			Matched: d.Liability.MatchText != ""}
		for _, r := range d.Plan.Rows {
			out.Rows = append(out.Rows, &networthv1.ScheduleRow{N: int32(r.N), Due: clock.FormatDate(r.Due), Payment: eur(r.Payment),
				Interest: eur(r.Interest), Principal: eur(r.Principal), Balance: eur(r.Balance), PaidOn: dayOpt(r.PaidOn)})
		}
		return out, nil
	})
}

// UpdateNetWorthLiability implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) UpdateNetWorthLiability(ctx context.Context, req *networthv1.UpdateNetWorthLiabilityRequest) (*networthv1.UpdateNetWorthLiabilityResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.UpdateNetWorthLiabilityResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		l, err := liabilityFields(req.GetLiability())
		if err != nil {
			return nil, err
		}
		if l, err = s.uc.UpdateLiability(ctx, sc, id, l); err != nil {
			return nil, err
		}
		return &networthv1.UpdateNetWorthLiabilityResponse{Liability: liabilityToProto(l, sc.UserID)}, nil
	})
}

// DeleteNetWorthLiability implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) DeleteNetWorthLiability(ctx context.Context, req *networthv1.DeleteNetWorthLiabilityRequest) (*networthv1.DeleteNetWorthLiabilityResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.DeleteNetWorthLiabilityResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &networthv1.DeleteNetWorthLiabilityResponse{}, s.uc.DeleteLiability(ctx, sc, id)
	})
}

// SaveNetWorthSavingsTerm implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) SaveNetWorthSavingsTerm(ctx context.Context, req *networthv1.SaveNetWorthSavingsTermRequest) (*networthv1.SaveNetWorthSavingsTermResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.SaveNetWorthSavingsTermResponse, error) {
		account, err := parseID("account_id", req.GetAccountId())
		if err != nil {
			return nil, err
		}
		promo, err := parseOptionalDay("promo_until", req.PromoUntil)
		if err != nil {
			return nil, err
		}
		matures, err := parseOptionalDay("matures_on", req.MaturesOn)
		if err != nil {
			return nil, err
		}
		t, err := termOf(account, req.GetRate(), req.FollowRate, promo, matures, req.GetNote())
		if err != nil {
			return nil, err
		}
		if t, err = s.uc.SaveTerm(ctx, sc, t); err != nil {
			return nil, err
		}
		return &networthv1.SaveNetWorthSavingsTermResponse{Term: termToProto(t)}, nil
	})
}

// DeleteNetWorthSavingsTerm implements networthv1connect.NetWorthServiceHandler.
func (s *RPCServer) DeleteNetWorthSavingsTerm(ctx context.Context, req *networthv1.DeleteNetWorthSavingsTermRequest) (*networthv1.DeleteNetWorthSavingsTermResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.DeleteNetWorthSavingsTermResponse, error) {
		account, err := parseID("account_id", req.GetAccountId())
		if err != nil {
			return nil, err
		}
		return &networthv1.DeleteNetWorthSavingsTermResponse{}, s.uc.DeleteTerm(ctx, sc, account)
	})
}
