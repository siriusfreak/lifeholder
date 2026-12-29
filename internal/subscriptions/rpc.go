package subscriptions

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	subsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/subscriptions/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/subscriptions/v1/subscriptionsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.subscriptions.v1 for the web app (ARCH-V2 §7.3, Этап 4):
// SubscriptionService, ContractService and PoolService over the same use cases as the REST Server
// (the Service, the request helpers of views.go), which stays until the web app has moved over.
// Request shapes are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ svc *Service }

var (
	_ subscriptionsv1connect.SubscriptionServiceHandler = (*RPCServer)(nil)
	_ subscriptionsv1connect.ContractServiceHandler     = (*RPCServer)(nil)
	_ subscriptionsv1connect.PoolServiceHandler         = (*RPCServer)(nil)
)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(svc *Service) *RPCServer { return &RPCServer{svc: svc} }

// Register adds the services to server.
func (s *RPCServer) Register(server *connect.Server) {
	subscriptionsv1connect.RegisterSubscriptionServiceHandler(server, s)
	subscriptionsv1connect.RegisterContractServiceHandler(server, s)
	subscriptionsv1connect.RegisterPoolServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with, so both APIs
// fail alike. Unknown errors stay as they are (internal, logged).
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

// withLang is withReaderLocale for a request's optional lang.
func withLang(ctx context.Context, lang *string) context.Context {
	if lang == nil {
		return ctx
	}
	return withReaderLocale(ctx, *lang)
}

// parseID reads a request id; protovalidate checked its form, so this only fails on a message it
// has not seen.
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

func parseDay(field, s string) (time.Time, error) {
	d, err := clock.ParseDate(s)
	if err != nil {
		return d, apperr.Under(field, err)
	}
	return d, nil
}

func listScopeOf(v commonv1.ListScope) (ListScope, error) {
	ls, err := scope.ListScopeFromProto(v)
	if err != nil {
		return "", apperr.Under("scope", err)
	}
	return ListScope(ls), nil
}

// short is the REST string of an optional request enum ("" when unset).
func short[E protoreflect.Enum](e *E) string {
	if e == nil {
		return ""
	}
	return protoconv.Short(*e)
}

func moneyOf(d decimal.Decimal, currency string) *commonv1.Money {
	if currency == "" {
		currency = "EUR"
	}
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func optionalMoney(d *decimal.Decimal, currency string) *commonv1.Money {
	if d == nil {
		return nil
	}
	return moneyOf(*d, currency)
}

func optionalAmount(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func optionalUUID(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func optionalDay(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func optionalInt(n *int) *int32 {
	if n == nil {
		return nil
	}
	v := int32(*n)
	return &v
}

func visProto(v scope.Visibility) commonv1.Visibility { return scope.VisibilityToProto(v) }

func termsToProto(t Terms) *subsv1.Terms {
	out := &subsv1.Terms{ContractStart: optionalDay(t.Start), ContractEnd: optionalDay(t.End), MinTermMonths: int32(t.MinTermMonths),
		NoticeValue: int32(t.NoticeValue), NoticeMonthEnd: t.NoticeMonthEnd, RenewalMonths: int32(t.RenewalMonths),
		ConsumerRules: t.Consumer}
	if t.NoticeValue > 0 && t.NoticeUnit.Valid() {
		u := protoconv.Of[subsv1.NoticeUnit](string(t.NoticeUnit))
		out.NoticeUnit = &u
	}
	if t.Source != "" {
		src := protoconv.Of[subsv1.TermsSource](t.Source)
		out.Source = &src
	}
	return out
}

func deadlineToProto(dl Deadline) *subsv1.Deadline {
	return &subsv1.Deadline{CancelBy: clock.FormatDate(dl.CancelBy), TermEnd: clock.FormatDate(dl.TermEnd), AnyTime: dl.AnyTime}
}

func subToProto(x Subscription, viewer uuid.UUID) *subsv1.Subscription {
	out := &subsv1.Subscription{Id: x.ID.String(), OwnerId: x.OwnerID.String(), OwnerName: x.OwnerName, IsMine: x.OwnerID == viewer,
		Editable: x.editableBy(viewer), Visibility: visProto(x.Visibility), Status: protoconv.Of[subsv1.SubscriptionStatus](string(x.Status)),
		Origin: protoconv.Of[subsv1.SubscriptionOrigin](string(x.Origin)), Name: x.Name, DisplayName: x.shownName(),
		Merchant: x.Merchant, ViaMerchant: optStr(x.ViaMerchant), Product: optStr(x.Product),
		Category: protoconv.Of[subsv1.Category](string(x.Category)), AccountId: optionalUUID(x.AccountID),
		AccountName: optStr(x.AccountName), Amount: moneyOf(x.Amount, x.Currency), Currency: x.Currency,
		Monthly: moneyOf(x.Monthly(), x.Currency), Cadence: protoconv.Of[subsv1.Cadence](string(x.Cadence)), Variable: x.Variable,
		Confidence: x.Confidence, FirstCharge: optionalDay(x.FirstCharge), LastCharge: optionalDay(x.LastCharge),
		NextCharge: optionalDay(x.NextCharge), Terms: termsToProto(x.Terms), CancelBy: optionalDay(x.CancelBy),
		TermEnd: optionalDay(x.TermEnd), CancelAnytime: x.AnyTime, ReminderDays: int32(x.ReminderDays),
		CalendarReminder: x.CalendarReminder, Notes: x.Notes, OpenEvents: int32(x.OpenEvents), CancelledOn: optionalDay(x.CancelledOn),
		MergedInto: optionalUUID(x.MergedInto), MergedCount: optionalInt(x.mergedCount()), IsContract: x.IsContract(),
		Contract: x.Contract, ContractNumber: optStr(x.ContractNumber), CustomerNumber: optStr(x.CustomerNumber),
		ProviderAddress: optStr(x.ProviderAddress), ContractDocs: int32(x.ContractDocs), PendingTerms: int32(x.PendingTerms),
		PoolMembers: optionalInt(x.poolMembersCount()), CreatedAt: timestamppb.New(x.CreatedAt), UpdatedAt: timestamppb.New(x.UpdatedAt),
		CategoryKey: string(x.Category)}
	if x.TaxKind != "" {
		k := protoconv.Of[subsv1.TaxKind](string(x.TaxKind))
		out.TaxKind = &k
		out.TaxKindKey = optStr(string(x.TaxKind))
	}
	out.WorkShare = optionalAmount(x.WorkShare)
	if k, share := TaxHint(x.Category, x.Name); k != "" {
		out.TaxHint = &subsv1.TaxHint{Kind: protoconv.Of[subsv1.TaxKind](string(k)), Share: share.StringFixed(2), KindKey: string(k)}
	}
	if x.CancelSentOn != nil {
		out.Cancellation = &subsv1.Cancellation{SentOn: clock.FormatDate(*x.CancelSentOn),
			Via: protoconv.Of[subsv1.CancelVia](x.CancelSentVia), Effective: optionalDay(x.CancelEffective),
			ConfirmedOn: optionalDay(x.CancelConfirmedOn)}
	}
	return out
}

func subsToProto(xs []Subscription, viewer uuid.UUID) []*subsv1.Subscription {
	out := make([]*subsv1.Subscription, len(xs))
	for i, x := range xs {
		out[i] = subToProto(x, viewer)
	}
	return out
}

func signalToProto(g Signal, viewer uuid.UUID) *subsv1.Signal {
	return &subsv1.Signal{Id: g.ID.String(), Kind: protoconv.Of[subsv1.SignalKind](g.Kind), Source: protoconv.Of[subsv1.SignalSource](g.Source),
		EmailId: optionalUUID(g.emailFor(viewer)), SubscriptionId: optionalUUID(g.SubscriptionID), Sender: g.Sender, Subject: g.Subject,
		ReceivedOn: clock.FormatDate(g.ReceivedOn), Amount: optionalAmount(g.Amount), EffectiveOn: optionalDay(g.EffectiveOn),
		IsMine: g.OwnerID == viewer}
}

func upcomingToProto(in []Upcoming) []*subsv1.Upcoming {
	out := make([]*subsv1.Upcoming, len(in))
	for i, u := range in {
		out[i] = &subsv1.Upcoming{SubscriptionId: u.SubscriptionID.String(), Name: u.Name, Kind: protoconv.Of[subsv1.UpcomingKind](u.Kind),
			Date: clock.FormatDate(u.Date), Amount: moneyOf(u.Amount, u.Currency), Currency: u.Currency, IsMine: u.Mine}
	}
	return out
}

func promoToProto(v PromoView, viewer uuid.UUID) *subsv1.SubscriptionPromo {
	return &subsv1.SubscriptionPromo{Id: v.ID.String(), SubscriptionId: v.SubscriptionID.String(),
		Source: protoconv.Of[subsv1.PromoSource](v.Source), Status: protoconv.Of[subsv1.PromoStatus](v.Status),
		Visibility: visProto(v.Visibility), IsMine: v.OwnerID == viewer, PromoUntil: optionalDay(v.Until),
		PromoPrice: optionalAmount(v.PromoPrice), RegularPrice: optionalAmount(v.RegularPrice),
		YearlyIncrease: optionalAmount(v.YearlyIncrease), BonusAmount: optionalAmount(v.BonusAmount),
		BonusExpectedOn: optionalDay(v.BonusExpected), BonusPaidOn: optionalDay(v.BonusPaidOn), JumpOn: optionalDay(v.JumpOn),
		JumpAmount: optionalAmount(v.JumpAmount), CancelBy: optionalDay(v.CancelBy), TermEnd: optionalDay(v.TermEnd),
		CancelAnytime: v.AnyTime}
}

func poolToProto(v PoolView, viewer uuid.UUID) *subsv1.Pool {
	ps := poolSheet(v, viewer)
	cur := ps.Currency
	out := &subsv1.Pool{SubscriptionId: ps.SubscriptionID.String(), Editable: ps.Editable, IsMine: ps.IsMine, OwnerName: ps.OwnerName,
		Currency: cur, Cadence: protoconv.Of[subsv1.Cadence](string(ps.Cadence)), Amount: moneyOf(ps.Amount, cur),
		Monthly: moneyOf(ps.Monthly, cur), MyShare: moneyOf(ps.MyShare, cur), MyMonthly: moneyOf(ps.MyMonthly, cur),
		NextCharge: optionalDay(ps.NextCharge), Charged: moneyOf(ps.Charged, cur), Collected: moneyOf(ps.Collected, cur),
		OwedToMe: moneyOf(ps.OwedToMe, cur), Members: make([]*subsv1.PoolMember, len(ps.Members)),
		History: make([]*subsv1.PoolEntry, len(ps.History))}
	for i, m := range ps.Members {
		out.Members[i] = &subsv1.PoolMember{Id: optionalUUID(m.ID), IsOwner: m.IsOwner, Name: m.Name, Ibans: m.IBANs,
			MatchWords: m.MatchWords, ShareKind: protoconv.Of[subsv1.PoolShareKind](m.ShareKind), ShareValue: optionalAmount(m.ShareValue),
			JoinedOn: optionalDay(m.JoinedOn), LeftOn: optionalDay(m.LeftOn), Active: m.Active,
			SharePerPeriod: moneyOf(m.SharePerPeriod, cur), Due: moneyOf(m.Due, cur), Paid: moneyOf(m.Paid, cur),
			Owes: moneyOf(m.Owes, cur), LastPaidOn: optionalDay(m.LastPaidOn), PaidUntil: optionalDay(m.PaidUntil),
			PeriodsBehind: int32(m.PeriodsBehind), PeriodsAhead: int32(m.PeriodsAhead)}
	}
	for i, e := range ps.History {
		x := &subsv1.PoolEntry{Kind: protoconv.Of[subsv1.PoolEntryKind](e.Kind), Id: e.ID.String(), Date: clock.FormatDate(e.Date),
			Amount: moneyOf(e.Amount, cur), Source: protoconv.Of[subsv1.PoolEntrySource](e.Source), MemberId: optionalUUID(e.MemberID),
			TransactionId: optionalUUID(e.TransactionID), BookingName: optStr(e.BookingName), AccountName: optStr(e.AccountName),
			Note: optStr(e.Note), Manual: e.Manual, PaymentId: optionalUUID(e.PaymentID), Parts: make([]*subsv1.PoolPart, len(e.Parts))}
		if e.Direction != "" {
			d := protoconv.Of[subsv1.PoolDirection](e.Direction)
			x.Direction = &d
		}
		for j, p := range e.Parts {
			x.Parts[j] = &subsv1.PoolPart{MemberId: optionalUUID(p.MemberID), Amount: moneyOf(p.Amount, cur)}
		}
		out.History[i] = x
	}
	return out
}

// ---- SubscriptionService ----

// ListSubscriptions implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) ListSubscriptions(ctx context.Context, req *subsv1.ListSubscriptionsRequest) (*subsv1.ListSubscriptionsResponse, error) {
	ctx = withLang(ctx, req.Lang)
	return call(ctx, func(sc scope.Scope) (*subsv1.ListSubscriptionsResponse, error) {
		ls, err := listScopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		f := ListFilter{Scope: ls, Status: Status(short(req.Status)), Category: Category(short(req.Category))}
		if f.AccountID, err = parseOptionalID("account_id", req.AccountId); err != nil {
			return nil, err
		}
		subs, err := s.svc.List(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		return &subsv1.ListSubscriptionsResponse{Items: subsToProto(subs, sc.UserID)}, nil
	})
}

// CreateSubscription implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) CreateSubscription(ctx context.Context, req *subsv1.CreateSubscriptionRequest) (*subsv1.CreateSubscriptionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.CreateSubscriptionResponse, error) {
		amount, err := parseAmount(req.GetAmount())
		if err != nil {
			return nil, err
		}
		n := NewSubscription{Name: req.GetName(), Amount: amount, Cadence: Cadence(protoconv.Short(req.GetCadence())),
			Category: Category(short(req.Category)), Shared: req.GetShared(), Contract: req.GetContract(), Notes: req.GetNotes()}
		if n.NextOn, err = parseOptionalDay("next_charge", req.NextCharge); err != nil {
			return nil, err
		}
		if n.AccountID, err = parseOptionalID("account_id", req.AccountId); err != nil {
			return nil, err
		}
		if n.SignalID, err = parseOptionalID("signal_id", req.SignalId); err != nil {
			return nil, err
		}
		x, err := s.svc.Create(ctx, sc, n)
		if err != nil {
			return nil, err
		}
		return &subsv1.CreateSubscriptionResponse{Subscription: subToProto(x, sc.UserID)}, nil
	})
}

// GetSubscriptionSummary implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) GetSubscriptionSummary(ctx context.Context, req *subsv1.GetSubscriptionSummaryRequest) (*subsv1.GetSubscriptionSummaryResponse, error) {
	ctx = withLang(ctx, req.Lang)
	return call(ctx, func(sc scope.Scope) (*subsv1.GetSubscriptionSummaryResponse, error) {
		ls, err := listScopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		if ls == "" {
			ls = ListAll
		}
		sum, err := s.svc.Summary(ctx, sc, ls)
		if err != nil {
			return nil, err
		}
		out := &subsv1.GetSubscriptionSummaryResponse{Monthly: moneyOf(sum.Monthly, ""), Yearly: moneyOf(sum.Yearly, ""),
			SharedMonthly: moneyOf(sum.SharedMonthly, ""), Active: int32(sum.Active), Suggested: int32(sum.Suggested),
			OpenEvents: int32(sum.OpenEvents), ByPerson: make([]*subsv1.PersonTotal, len(sum.ByPerson)),
			Upcoming: upcomingToProto(sum.Upcoming), Deadlines: upcomingToProto(sum.Deadlines)}
		for i, p := range sum.ByPerson {
			out.ByPerson[i] = &subsv1.PersonTotal{OwnerId: p.OwnerID.String(), Name: p.Name, IsMine: p.Mine,
				Monthly: moneyOf(p.Monthly, ""), Count: int32(p.Count)}
		}
		return out, nil
	})
}

// DetectSubscriptions implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) DetectSubscriptions(ctx context.Context, _ *subsv1.DetectSubscriptionsRequest) (*subsv1.DetectSubscriptionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.DetectSubscriptionsResponse, error) {
		return &subsv1.DetectSubscriptionsResponse{}, s.svc.RequestRefresh(ctx, sc)
	})
}

// ListSubscriptionSignals implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) ListSubscriptionSignals(ctx context.Context, _ *subsv1.ListSubscriptionSignalsRequest) (*subsv1.ListSubscriptionSignalsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.ListSubscriptionSignalsResponse, error) {
		sigs, err := s.svc.Signals(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &subsv1.ListSubscriptionSignalsResponse{Items: make([]*subsv1.Signal, len(sigs))}
		for i, g := range sigs {
			out.Items[i] = signalToProto(g, sc.UserID)
		}
		return out, nil
	})
}

// UpdateSubscriptionSignal implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) UpdateSubscriptionSignal(ctx context.Context, req *subsv1.UpdateSubscriptionSignalRequest) (*subsv1.UpdateSubscriptionSignalResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.UpdateSubscriptionSignalResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		link, err := parseOptionalID("subscription_id", req.SubscriptionId)
		if err != nil {
			return nil, err
		}
		return &subsv1.UpdateSubscriptionSignalResponse{}, s.svc.UpdateSignal(ctx, sc, id, req.Dismissed, link, req.GetUnlink())
	})
}

// DismissSubscriptionEvent implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) DismissSubscriptionEvent(ctx context.Context, req *subsv1.DismissSubscriptionEventRequest) (*subsv1.DismissSubscriptionEventResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.DismissSubscriptionEventResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &subsv1.DismissSubscriptionEventResponse{}, s.svc.DismissEvent(ctx, sc, id)
	})
}

// GetSubscription implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) GetSubscription(ctx context.Context, req *subsv1.GetSubscriptionRequest) (*subsv1.GetSubscriptionResponse, error) {
	ctx = withLang(ctx, req.Lang)
	return call(ctx, func(sc scope.Scope) (*subsv1.GetSubscriptionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		d, err := s.svc.Get(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		me, cur := sc.UserID, d.Currency
		out := &subsv1.GetSubscriptionResponse{Subscription: subToProto(d.Subscription, me), Charges: make([]*subsv1.Charge, len(d.Charges)),
			Events: make([]*subsv1.Event, len(d.Events)), Signals: make([]*subsv1.Signal, len(d.Signals)),
			Documents: make([]*subsv1.LinkedDocument, len(d.Documents)), TermsSuggestions: make([]*subsv1.StoredTermsSuggestion, len(d.Suggestions)),
			Merged: subsToProto(d.Merged, me)}
		for i, c := range d.Charges {
			ccur := c.Currency
			if ccur == "" {
				ccur = cur
			}
			out.Charges[i] = &subsv1.Charge{Id: c.ID.String(), Source: protoconv.Of[subsv1.ChargeSource](c.Source),
				TransactionId: optionalUUID(c.TransactionID), ChargedOn: clock.FormatDate(c.ChargedOn), Amount: moneyOf(c.Amount, ccur),
				Visibility: visProto(c.Visibility)}
		}
		for i, e := range d.Events {
			out.Events[i] = &subsv1.Event{Id: e.ID.String(), Kind: protoconv.Of[subsv1.EventKind](e.Kind), On: clock.FormatDate(e.On),
				OldAmount: optionalMoney(e.OldAmount, cur), NewAmount: optionalMoney(e.NewAmount, cur),
				Source: protoconv.Of[subsv1.EventSource](e.Source), Status: protoconv.Of[subsv1.EventStatus](e.Status), IsMine: e.OwnerID == me}
		}
		for i, g := range d.Signals {
			out.Signals[i] = signalToProto(g, me)
		}
		for i, l := range d.Documents {
			out.Documents[i] = &subsv1.LinkedDocument{DocumentId: l.DocumentID.String(), Title: l.Title, DocType: optStr(l.DocType),
				Manual: l.Manual, Role: protoconv.Of[subsv1.DocumentRole](l.Role), Visibility: visProto(l.Visibility), IsMine: l.Mine}
		}
		for i, g := range d.Suggestions {
			x := &subsv1.StoredTermsSuggestion{Id: g.ID.String(), DocumentId: g.DocumentID.String(), DocumentTitle: g.DocumentTitle,
				Status: protoconv.Of[subsv1.SuggestionStatus](g.Status), Terms: termsToProto(g.Terms), CancelAnytime: g.AnyTime,
				Quote: g.Quote, ContractNumber: g.ContractNumber, CustomerNumber: g.CustomerNumber, ProviderName: g.ProviderName,
				ProviderAddress: g.ProviderAddress, IsMine: g.OwnerID == me, Visibility: visProto(g.Visibility)}
			if dl, ok := suggestionDeadline(g.Terms, g.AnyTime, d.Category, s.svc.today(), s.svc.contractLaw(ctx, sc)); ok {
				x.Deadline = deadlineToProto(dl)
			}
			out.TermsSuggestions[i] = x
		}
		return out, nil
	})
}

// UpdateSubscription implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) UpdateSubscription(ctx context.Context, req *subsv1.UpdateSubscriptionRequest) (*subsv1.UpdateSubscriptionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.UpdateSubscriptionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := Patch{Name: req.Name, Notes: req.Notes, Shared: req.Shared, CalendarReminder: req.CalendarReminder, Contract: req.Contract,
			ContractNumber: req.ContractNumber, CustomerNumber: req.CustomerNumber, ProviderAddress: req.ProviderAddress}
		if req.ReminderDays != nil {
			n := int(req.GetReminderDays())
			p.ReminderDays = &n
		}
		if req.Status != nil {
			v := Status(short(req.Status))
			p.Status = &v
		}
		if req.Category != nil {
			v := Category(short(req.Category))
			p.Category = &v
		}
		if req.Cadence != nil {
			v := Cadence(short(req.Cadence))
			p.Cadence = &v
		}
		if req.TaxKind != nil {
			v := taxMark(short(req.TaxKind))
			p.TaxKind = &v
		}
		if p.NextOn, err = parseOptionalDay("next_charge", req.NextCharge); err != nil {
			return nil, err
		}
		if p.Amount, err = parseOptionalAmount(req.Amount); err != nil {
			return nil, err
		}
		if p.WorkShare, err = parseOptionalAmount(req.WorkShare); err != nil {
			return nil, err
		}
		x, err := s.svc.UpdateShown(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &subsv1.UpdateSubscriptionResponse{Subscription: subToProto(x, sc.UserID)}, nil
	})
}

// DeleteSubscription implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) DeleteSubscription(ctx context.Context, req *subsv1.DeleteSubscriptionRequest) (*subsv1.DeleteSubscriptionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.DeleteSubscriptionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &subsv1.DeleteSubscriptionResponse{}, s.svc.Delete(ctx, sc, id)
	})
}

// MergeSubscription implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) MergeSubscription(ctx context.Context, req *subsv1.MergeSubscriptionRequest) (*subsv1.MergeSubscriptionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.MergeSubscriptionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		other, err := parseID("other_id", req.GetOtherId())
		if err != nil {
			return nil, err
		}
		p, err := s.svc.Merge(ctx, sc, id, other, req.GetDryRun())
		if err != nil {
			return nil, err
		}
		out := &subsv1.MergeSubscriptionResponse{Survivor: subToProto(p.Survivor, sc.UserID), Absorbed: subToProto(p.Absorbed, sc.UserID),
			Status: protoconv.Of[subsv1.SubscriptionStatus](string(p.Status)), Copies: make([]subsv1.MergeCopy, len(p.Copies)),
			Charges: int32(p.Charges), Signals: int32(p.Signals), Documents: int32(p.Documents), Applied: p.Applied}
		for i, c := range p.Copies {
			out.Copies[i] = protoconv.Of[subsv1.MergeCopy](c)
		}
		return out, nil
	})
}

// SplitSubscription implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) SplitSubscription(ctx context.Context, req *subsv1.SplitSubscriptionRequest) (*subsv1.SplitSubscriptionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.SplitSubscriptionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &subsv1.SplitSubscriptionResponse{}, s.svc.Split(ctx, sc, id)
	})
}

// ListSubscriptionPromos implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) ListSubscriptionPromos(ctx context.Context, req *subsv1.ListSubscriptionPromosRequest) (*subsv1.ListSubscriptionPromosResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.ListSubscriptionPromosResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		views, err := s.svc.Promos(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &subsv1.ListSubscriptionPromosResponse{Items: make([]*subsv1.SubscriptionPromo, len(views))}
		for i, v := range views {
			out.Items[i] = promoToProto(v, sc.UserID)
		}
		return out, nil
	})
}

// SetSubscriptionPromo implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) SetSubscriptionPromo(ctx context.Context, req *subsv1.SetSubscriptionPromoRequest) (*subsv1.SetSubscriptionPromoResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.SetSubscriptionPromoResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		in := PromoInput{Private: req.GetPrivate()}
		if in.Until, err = parseOptionalDay("promo_until", req.PromoUntil); err != nil {
			return nil, err
		}
		if in.BonusExpected, err = parseOptionalDay("bonus_expected_on", req.BonusExpectedOn); err != nil {
			return nil, err
		}
		if in.PromoPrice, err = parseOptionalAmount(req.PromoPrice); err != nil {
			return nil, err
		}
		if in.RegularPrice, err = parseOptionalAmount(req.RegularPrice); err != nil {
			return nil, err
		}
		if in.BonusAmount, err = parseOptionalAmount(req.BonusAmount); err != nil {
			return nil, err
		}
		v, err := s.svc.SetPromo(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &subsv1.SetSubscriptionPromoResponse{Promo: promoToProto(v, sc.UserID)}, nil
	})
}

// DismissSubscriptionPromo implements subscriptionsv1connect.SubscriptionServiceHandler.
func (s *RPCServer) DismissSubscriptionPromo(ctx context.Context, req *subsv1.DismissSubscriptionPromoRequest) (*subsv1.DismissSubscriptionPromoResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.DismissSubscriptionPromoResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		promo, err := parseID("promo_id", req.GetPromoId())
		if err != nil {
			return nil, err
		}
		return &subsv1.DismissSubscriptionPromoResponse{}, s.svc.DismissPromo(ctx, sc, id, promo)
	})
}

// ---- ContractService ----

// ListContracts implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) ListContracts(ctx context.Context, req *subsv1.ListContractsRequest) (*subsv1.ListContractsResponse, error) {
	ctx = withLang(ctx, req.Lang)
	return call(ctx, func(sc scope.Scope) (*subsv1.ListContractsResponse, error) {
		ls, err := listScopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		if ls == "" {
			ls = ListAll
		}
		cl, err := s.svc.Contracts(ctx, sc, ContractFilter{Scope: ls, Category: Category(short(req.Category))})
		if err != nil {
			return nil, err
		}
		return &subsv1.ListContractsResponse{Items: subsToProto(cl.Items, sc.UserID), Monthly: moneyOf(cl.Monthly, ""),
			Yearly: moneyOf(cl.Yearly, ""), DueSoon: int32(cl.DueSoon)}, nil
	})
}

// subscriptionAnswer runs a use case answering the subscription.
func (s *RPCServer) subscriptionAnswer(ctx context.Context, idField, rawID string,
	fn func(sc scope.Scope, id uuid.UUID) (Subscription, error)) (*subsv1.Subscription, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.Subscription, error) {
		id, err := parseID(idField, rawID)
		if err != nil {
			return nil, err
		}
		x, err := fn(sc, id)
		if err != nil {
			return nil, err
		}
		return subToProto(x, sc.UserID), nil
	})
}

// AcceptTermsSuggestion implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) AcceptTermsSuggestion(ctx context.Context, req *subsv1.AcceptTermsSuggestionRequest) (*subsv1.AcceptTermsSuggestionResponse, error) {
	x, err := s.subscriptionAnswer(ctx, "id", req.GetId(), func(sc scope.Scope, id uuid.UUID) (Subscription, error) {
		return s.svc.AcceptTermsSuggestion(ctx, sc, id, req.GetShare())
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.AcceptTermsSuggestionResponse{Subscription: x}, nil
}

// DismissTermsSuggestion implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) DismissTermsSuggestion(ctx context.Context, req *subsv1.DismissTermsSuggestionRequest) (*subsv1.DismissTermsSuggestionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.DismissTermsSuggestionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &subsv1.DismissTermsSuggestionResponse{}, s.svc.DismissTermsSuggestion(ctx, sc, id)
	})
}

// MarkCancellationSent implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) MarkCancellationSent(ctx context.Context, req *subsv1.MarkCancellationSentRequest) (*subsv1.MarkCancellationSentResponse, error) {
	x, err := s.subscriptionAnswer(ctx, "id", req.GetId(), func(sc scope.Scope, id uuid.UUID) (Subscription, error) {
		sent, err := parseDay("sent_on", req.GetSentOn())
		if err != nil {
			return Subscription{}, err
		}
		in := CancellationInput{SentOn: sent, Via: protoconv.Short(req.GetVia())}
		if in.Effective, err = parseOptionalDay("effective", req.Effective); err != nil {
			return Subscription{}, err
		}
		return s.svc.MarkCancellationSent(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.MarkCancellationSentResponse{Subscription: x}, nil
}

// UndoCancellation implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) UndoCancellation(ctx context.Context, req *subsv1.UndoCancellationRequest) (*subsv1.UndoCancellationResponse, error) {
	x, err := s.subscriptionAnswer(ctx, "id", req.GetId(), func(sc scope.Scope, id uuid.UUID) (Subscription, error) {
		return s.svc.UndoCancellation(ctx, sc, id)
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.UndoCancellationResponse{Subscription: x}, nil
}

// ConfirmCancellation implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) ConfirmCancellation(ctx context.Context, req *subsv1.ConfirmCancellationRequest) (*subsv1.ConfirmCancellationResponse, error) {
	x, err := s.subscriptionAnswer(ctx, "id", req.GetId(), func(sc scope.Scope, id uuid.UUID) (Subscription, error) {
		on, err := parseDay("confirmed_on", req.GetConfirmedOn())
		if err != nil {
			return Subscription{}, err
		}
		in := ConfirmationInput{ConfirmedOn: on}
		if in.Effective, err = parseOptionalDay("effective", req.Effective); err != nil {
			return Subscription{}, err
		}
		if in.DocumentID, err = parseOptionalID("document_id", req.DocumentId); err != nil {
			return Subscription{}, err
		}
		return s.svc.ConfirmCancellation(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.ConfirmCancellationResponse{Subscription: x}, nil
}

// CancellationLetter implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) CancellationLetter(ctx context.Context, req *subsv1.CancellationLetterRequest) (*subsv1.CancellationLetterResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.CancellationLetterResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		in := LetterInput{SenderName: req.GetSenderName(), SenderAddress: req.GetSenderAddress(), Place: req.GetPlace(),
			Reason: short(req.Reason)}
		if in.Effective, err = parseOptionalDay("effective", req.Effective); err != nil {
			return nil, err
		}
		l, err := s.svc.CancellationLetter(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &subsv1.CancellationLetterResponse{Sender: l.Sender, Recipient: l.Recipient, PlaceDate: l.PlaceDate, Subject: l.Subject,
			Body: l.Body, End: optionalDay(l.End), Law: l.Law}, nil
	})
}

// SetSubscriptionTerms implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) SetSubscriptionTerms(ctx context.Context, req *subsv1.SetSubscriptionTermsRequest) (*subsv1.SetSubscriptionTermsResponse, error) {
	x, err := s.subscriptionAnswer(ctx, "id", req.GetId(), func(sc scope.Scope, id uuid.UUID) (Subscription, error) {
		t := Terms{MinTermMonths: int(req.GetMinTermMonths()), NoticeValue: int(req.GetNoticeValue()), NoticeMonthEnd: req.GetNoticeMonthEnd(),
			RenewalMonths: int(req.GetRenewalMonths()), Consumer: req.GetConsumerRules(), NoticeUnit: NoticeUnit(short(req.NoticeUnit)),
			Source: short(req.Source)}
		var err error
		if t.Start, err = parseOptionalDay("contract_start", req.ContractStart); err != nil {
			return Subscription{}, err
		}
		if t.End, err = parseOptionalDay("contract_end", req.ContractEnd); err != nil {
			return Subscription{}, err
		}
		doc, err := parseOptionalID("document_id", req.DocumentId)
		if err != nil {
			return Subscription{}, err
		}
		return s.svc.SetTerms(ctx, sc, id, t, doc)
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.SetSubscriptionTermsResponse{Subscription: x}, nil
}

// ExtractSubscriptionTerms implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) ExtractSubscriptionTerms(ctx context.Context, req *subsv1.ExtractSubscriptionTermsRequest) (*subsv1.ExtractSubscriptionTermsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.ExtractSubscriptionTermsResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		var src TermsSource
		if src.DocumentID, err = parseOptionalID("document_id", req.DocumentId); err != nil {
			return nil, err
		}
		if src.EmailID, err = parseOptionalID("email_id", req.EmailId); err != nil {
			return nil, err
		}
		g, err := s.svc.ExtractTerms(ctx, sc, id, src)
		if err != nil {
			return nil, err
		}
		out := &subsv1.ExtractSubscriptionTermsResponse{Terms: termsToProto(g.Terms), CancelAnytime: g.AnyTime, Quote: g.Quote,
			Provider: g.Provider, Model: g.Model, ContractNumber: optStr(g.ContractNumber), CustomerNumber: optStr(g.CustomerNumber),
			ProviderName: optStr(g.ProviderName), ProviderAddress: optStr(g.ProviderAddress)}
		if g.Deadline != nil {
			out.Deadline = deadlineToProto(*g.Deadline)
		}
		return out, nil
	})
}

// LinkSubscriptionDocument implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) LinkSubscriptionDocument(ctx context.Context, req *subsv1.LinkSubscriptionDocumentRequest) (*subsv1.LinkSubscriptionDocumentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.LinkSubscriptionDocumentResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		doc, err := parseID("document_id", req.GetDocumentId())
		if err != nil {
			return nil, err
		}
		return &subsv1.LinkSubscriptionDocumentResponse{}, s.svc.LinkDocument(ctx, sc, id, doc, short(req.Role))
	})
}

// UnlinkSubscriptionDocument implements subscriptionsv1connect.ContractServiceHandler.
func (s *RPCServer) UnlinkSubscriptionDocument(ctx context.Context, req *subsv1.UnlinkSubscriptionDocumentRequest) (*subsv1.UnlinkSubscriptionDocumentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.UnlinkSubscriptionDocumentResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		doc, err := parseID("document_id", req.GetDocumentId())
		if err != nil {
			return nil, err
		}
		return &subsv1.UnlinkSubscriptionDocumentResponse{}, s.svc.UnlinkDocument(ctx, sc, id, doc)
	})
}

// ---- PoolService ----

// ListPoolDebts implements subscriptionsv1connect.PoolServiceHandler.
func (s *RPCServer) ListPoolDebts(ctx context.Context, req *subsv1.ListPoolDebtsRequest) (*subsv1.ListPoolDebtsResponse, error) {
	ctx = withLang(ctx, req.Lang)
	return call(ctx, func(sc scope.Scope) (*subsv1.ListPoolDebtsResponse, error) {
		ds, err := s.svc.PoolDebts(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &subsv1.ListPoolDebtsResponse{Items: make([]*subsv1.PoolDebt, len(ds))}
		for i, d := range ds {
			out.Items[i] = &subsv1.PoolDebt{SubscriptionId: d.SubscriptionID.String(), SubscriptionName: d.Subscription,
				MemberId: d.MemberID.String(), Name: d.Name, Owes: moneyOf(d.Owes, d.Currency), Currency: d.Currency,
				PeriodsBehind: int32(d.PeriodsBehind)}
		}
		for _, t := range poolDebtTotals(ds) {
			out.Totals = append(out.Totals, &subsv1.PoolTotal{Currency: t.Currency, Amount: moneyOf(t.Amount, t.Currency)})
		}
		return out, nil
	})
}

// poolAnswer runs a use case answering the pool of the request's subscription.
func (s *RPCServer) poolAnswer(ctx context.Context, rawID string, fn func(sc scope.Scope, id uuid.UUID) (PoolView, error)) (*subsv1.Pool, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.Pool, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			return nil, err
		}
		v, err := fn(sc, id)
		if err != nil {
			return nil, err
		}
		return poolToProto(v, sc.UserID), nil
	})
}

// GetSubscriptionPool implements subscriptionsv1connect.PoolServiceHandler.
func (s *RPCServer) GetSubscriptionPool(ctx context.Context, req *subsv1.GetSubscriptionPoolRequest) (*subsv1.GetSubscriptionPoolResponse, error) {
	ctx = withLang(ctx, req.Lang)
	p, err := s.poolAnswer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (PoolView, error) { return s.svc.Pool(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &subsv1.GetSubscriptionPoolResponse{Pool: p}, nil
}

// SetSubscriptionPoolMembers implements subscriptionsv1connect.PoolServiceHandler.
func (s *RPCServer) SetSubscriptionPoolMembers(ctx context.Context, req *subsv1.SetSubscriptionPoolMembersRequest) (*subsv1.SetSubscriptionPoolMembersResponse, error) {
	p, err := s.poolAnswer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (PoolView, error) {
		in := make([]PoolMemberInput, len(req.GetMembers()))
		for i, m := range req.GetMembers() {
			x := PoolMemberInput{Name: m.GetName(), IBANs: m.GetIbans(), MatchWords: m.GetMatchWords(), ShareKind: short(m.ShareKind)}
			var err error
			if x.ID, err = parseOptionalID("id", m.Id); err == nil {
				if x.ShareValue, err = parseOptionalAmount(m.ShareValue); err == nil {
					if x.JoinedOn, err = parseOptionalDay("joined_on", m.JoinedOn); err == nil {
						if x.LeftOn, err = parseOptionalDay("left_on", m.LeftOn); err == nil {
							x.ShareSince, err = parseOptionalDay("share_since", m.ShareSince)
						}
					}
				}
			}
			if err != nil {
				return PoolView{}, err
			}
			in[i] = x
		}
		return s.svc.SetPoolMembers(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.SetSubscriptionPoolMembersResponse{Pool: p}, nil
}

// AddSubscriptionPoolPayment implements subscriptionsv1connect.PoolServiceHandler.
func (s *RPCServer) AddSubscriptionPoolPayment(ctx context.Context, req *subsv1.AddSubscriptionPoolPaymentRequest) (*subsv1.AddSubscriptionPoolPaymentResponse, error) {
	p, err := s.poolAnswer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (PoolView, error) {
		member, err := parseID("member_id", req.GetMemberId())
		if err != nil {
			return PoolView{}, err
		}
		amount, err := parseAmount(req.GetAmount())
		if err != nil {
			return PoolView{}, err
		}
		paid, err := parseDay("paid_on", req.GetPaidOn())
		if err != nil {
			return PoolView{}, err
		}
		return s.svc.AddPoolPayment(ctx, sc, id, NewPoolPayment{MemberID: member, Kind: protoconv.Short(req.GetKind()),
			Direction: short(req.Direction), Amount: amount, PaidOn: day(paid), Note: req.GetNote()})
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.AddSubscriptionPoolPaymentResponse{Pool: p}, nil
}

// DeleteSubscriptionPoolPayment implements subscriptionsv1connect.PoolServiceHandler.
func (s *RPCServer) DeleteSubscriptionPoolPayment(ctx context.Context, req *subsv1.DeleteSubscriptionPoolPaymentRequest) (*subsv1.DeleteSubscriptionPoolPaymentResponse, error) {
	p, err := s.poolAnswer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (PoolView, error) {
		payment, err := parseID("payment_id", req.GetPaymentId())
		if err != nil {
			return PoolView{}, err
		}
		return s.svc.DeletePoolPayment(ctx, sc, id, payment)
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.DeleteSubscriptionPoolPaymentResponse{Pool: p}, nil
}

// ListSubscriptionPoolCandidates implements subscriptionsv1connect.PoolServiceHandler.
func (s *RPCServer) ListSubscriptionPoolCandidates(ctx context.Context, req *subsv1.ListSubscriptionPoolCandidatesRequest) (*subsv1.ListSubscriptionPoolCandidatesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*subsv1.ListSubscriptionPoolCandidatesResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		cs, err := s.svc.PoolCandidates(ctx, sc, id, req.GetAll())
		if err != nil {
			return nil, err
		}
		out := &subsv1.ListSubscriptionPoolCandidatesResponse{Items: make([]*subsv1.PoolCandidate, len(cs))}
		for i, c := range cs {
			b := c.Booking
			out.Items[i] = &subsv1.PoolCandidate{TransactionId: b.ID.String(), Date: clock.FormatDate(day(b.BookingDate)),
				Amount: moneyOf(b.Amount, b.Currency), Currency: b.Currency, Name: b.Name, Purpose: b.Purpose,
				AccountName: optStr(b.AccountName), MemberId: optionalUUID(c.MemberID), Evidence: int32(c.Evidence),
				Ambiguous: c.Ambiguous, Rejected: c.Rejected}
		}
		return out, nil
	})
}

// AssignSubscriptionPoolCredit implements subscriptionsv1connect.PoolServiceHandler.
func (s *RPCServer) AssignSubscriptionPoolCredit(ctx context.Context, req *subsv1.AssignSubscriptionPoolCreditRequest) (*subsv1.AssignSubscriptionPoolCreditResponse, error) {
	p, err := s.poolAnswer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (PoolView, error) {
		tx, err := parseID("transaction_id", req.GetTransactionId())
		if err != nil {
			return PoolView{}, err
		}
		member, err := parseOptionalID("member_id", req.MemberId)
		if err != nil {
			return PoolView{}, err
		}
		return s.svc.AssignPoolCredit(ctx, sc, id, tx, member)
	})
	if err != nil {
		return nil, err
	}
	return &subsv1.AssignSubscriptionPoolCreditResponse{Pool: p}, nil
}
