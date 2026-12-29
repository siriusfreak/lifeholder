package receivables

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	recv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/receivables/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/receivables/v1/receivablesv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.receivables.v1.ReceivableService for the web app (ARCH-V2 §7.3, Этап 4)
// over the same use cases as the REST Server, which stays until the web app has moved over.
// Request shapes are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct {
	uc    UseCases
	today func() time.Time
}

var _ receivablesv1connect.ReceivableServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(svc *Service) *RPCServer { return &RPCServer{uc: svc, today: svc.today} }

// Register adds ReceivableService to server.
func (s *RPCServer) Register(server *connect.Server) {
	receivablesv1connect.RegisterReceivableServiceHandler(server, s)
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
	if d != nil {
		c := civil(*d)
		d = &c
	}
	return d, nil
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

func optionalDay(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func optionalUUID(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func (s *RPCServer) toProto(r Receivable, viewer uuid.UUID) *recv1.Receivable {
	out := &recv1.Receivable{Id: r.ID.String(), Kind: protoconv.Of[recv1.ReceivableKind](r.Kind),
		Status: protoconv.Of[recv1.ReceivableStatus](r.Status), Title: r.Title, Counterparty: r.Counterparty,
		CounterpartyIban: r.CounterpartyIBAN, Reference: r.Reference, Amount: optionalMoney(r.Amount, r.Currency), Currency: r.Currency,
		Received: moneyOf(r.Received, r.Currency), Outstanding: optionalMoney(r.Outstanding(), r.Currency),
		OriginOn: optionalDay(r.OriginOn), EventOn: optionalDay(r.EventOn), EventEstimated: r.EventEstimated,
		ExpectedBy: optionalDay(r.ExpectedBy), ClaimDeadline: optionalDay(r.ClaimDeadline), DatesManual: r.DatesManual,
		ClaimedOn: optionalDay(r.ClaimedOn), PaidOn: optionalDay(r.PaidOn), SettleManual: r.SettleManual,
		ContractId: optionalUUID(r.ContractID), Source: protoconv.Of[recv1.ReceivableSource](r.Source), Note: r.Note,
		IsShared: r.Visibility == scope.Household, IsMine: r.OwnerID == viewer, Overdue: r.Overdue(s.today()),
		Links: make([]*recv1.Link, len(r.Links))}
	for i, l := range r.Links {
		x := &recv1.Link{TransactionId: l.TransactionID.String(), Role: protoconv.Of[recv1.LinkRole](l.Role), Manual: l.Manual, Seen: l.Seen}
		if l.Seen {
			cur, name, acc := l.Currency, l.Name, l.AccountName
			x.Date, x.Amount, x.Currency, x.Name, x.AccountName = optionalDay(&l.Date), moneyOf(l.Amount, l.Currency), &cur, &name, &acc
		}
		out.Links[i] = x
	}
	return out
}

func bookingToProto(b finport.Booking) *recv1.Booking {
	return &recv1.Booking{Id: b.ID.String(), Date: clock.FormatDate(civil(b.BookingDate)), Amount: moneyOf(b.Amount, b.Currency),
		Currency: b.Currency, Name: b.Name, Purpose: b.Purpose, Iban: b.CounterpartyIBAN, AccountName: b.AccountName, IsShared: b.Shared}
}

// inputFields is what Create and Update share.
type inputFields interface {
	GetKind() recv1.ReceivableKind
	GetTitle() string
	GetCounterparty() string
	GetCounterpartyIban() string
	GetReference() string
	GetNote() string
	GetIsShared() bool
}

func inputOf(b inputFields, amount, originOn, eventOn, expectedBy, claimDeadline, originTx *string) (Input, error) {
	in := Input{Kind: protoconv.Short(b.GetKind()), Title: b.GetTitle(), Counterparty: b.GetCounterparty(),
		CounterpartyIBAN: b.GetCounterpartyIban(), Reference: b.GetReference(), Note: b.GetNote(), Shared: b.GetIsShared()}
	var err error
	if in.Amount, err = parseOptionalAmount(amount); err != nil {
		return in, err
	}
	for _, d := range []struct {
		field string
		src   *string
		dst   **time.Time
	}{{"origin_on", originOn, &in.OriginOn}, {"event_on", eventOn, &in.EventOn}, {"expected_by", expectedBy, &in.ExpectedBy},
		{"claim_deadline", claimDeadline, &in.ClaimDeadline}} {
		if *d.dst, err = parseOptionalDay(d.field, d.src); err != nil {
			return in, err
		}
	}
	in.OriginTx, err = parseOptionalID("origin_tx_id", originTx)
	return in, err
}

// answer runs a use case on the request's receivable and answers it.
func (s *RPCServer) answer(ctx context.Context, rawID string, fn func(sc scope.Scope, id uuid.UUID) (Receivable, error)) (*recv1.Receivable, error) {
	return call(ctx, func(sc scope.Scope) (*recv1.Receivable, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			return nil, err
		}
		r, err := fn(sc, id)
		if err != nil {
			return nil, err
		}
		return s.toProto(r, sc.UserID), nil
	})
}

// ListReceivables implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) ListReceivables(ctx context.Context, req *recv1.ListReceivablesRequest) (*recv1.ListReceivablesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*recv1.ListReceivablesResponse, error) {
		ls, err := scope.ListScopeFromProto(req.GetScope())
		if err != nil {
			return nil, apperr.Under("scope", err)
		}
		f := ListFilter{Scope: ListScope(ls)}
		if req.Status != nil {
			f.Status = StatusGroup(protoconv.Short(req.GetStatus()))
		}
		l, err := s.uc.List(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		out := &recv1.ListReceivablesResponse{Items: make([]*recv1.Receivable, len(l.Items)), Summary: &recv1.Summary{
			Outstanding: moneyOf(l.Summary.Outstanding, ""), Expected: int32(l.Summary.Expected), UnknownAmount: int32(l.Summary.UnknownCount),
			Overdue: int32(l.Summary.Overdue), Proposed: int32(l.Summary.Proposed), ClaimSoon: int32(l.Summary.ClaimSoon)}}
		for i, r := range l.Items {
			out.Items[i] = s.toProto(r, sc.UserID)
		}
		return out, nil
	})
}

// CreateReceivable implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) CreateReceivable(ctx context.Context, req *recv1.CreateReceivableRequest) (*recv1.CreateReceivableResponse, error) {
	return call(ctx, func(sc scope.Scope) (*recv1.CreateReceivableResponse, error) {
		in, err := inputOf(req, req.Amount, req.OriginOn, req.EventOn, req.ExpectedBy, req.ClaimDeadline, req.OriginTxId)
		if err != nil {
			return nil, err
		}
		r, err := s.uc.Create(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &recv1.CreateReceivableResponse{Receivable: s.toProto(r, sc.UserID)}, nil
	})
}

// ListReceivableOrigins implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) ListReceivableOrigins(ctx context.Context, _ *recv1.ListReceivableOriginsRequest) (*recv1.ListReceivableOriginsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*recv1.ListReceivableOriginsResponse, error) {
		bs, err := s.uc.OriginCandidates(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &recv1.ListReceivableOriginsResponse{Items: make([]*recv1.Booking, len(bs))}
		for i, b := range bs {
			out.Items[i] = bookingToProto(b)
		}
		return out, nil
	})
}

// CheckReceivables implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) CheckReceivables(ctx context.Context, _ *recv1.CheckReceivablesRequest) (*recv1.CheckReceivablesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*recv1.CheckReceivablesResponse, error) {
		return &recv1.CheckReceivablesResponse{}, s.uc.RequestCheck(ctx, sc)
	})
}

// UpdateReceivable implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) UpdateReceivable(ctx context.Context, req *recv1.UpdateReceivableRequest) (*recv1.UpdateReceivableResponse, error) {
	r, err := s.answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Receivable, error) {
		in, err := inputOf(req, req.Amount, req.OriginOn, req.EventOn, req.ExpectedBy, req.ClaimDeadline, req.OriginTxId)
		if err != nil {
			return Receivable{}, err
		}
		return s.uc.Update(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &recv1.UpdateReceivableResponse{Receivable: r}, nil
}

// DeleteReceivable implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) DeleteReceivable(ctx context.Context, req *recv1.DeleteReceivableRequest) (*recv1.DeleteReceivableResponse, error) {
	return call(ctx, func(sc scope.Scope) (*recv1.DeleteReceivableResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &recv1.DeleteReceivableResponse{}, s.uc.Delete(ctx, sc, id)
	})
}

// SetReceivableStatus implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) SetReceivableStatus(ctx context.Context, req *recv1.SetReceivableStatusRequest) (*recv1.SetReceivableStatusResponse, error) {
	r, err := s.answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Receivable, error) {
		on, err := parseOptionalDay("on", req.On)
		if err != nil {
			return Receivable{}, err
		}
		return s.uc.SetStatus(ctx, sc, id, protoconv.Short(req.GetAction()), on)
	})
	if err != nil {
		return nil, err
	}
	return &recv1.SetReceivableStatusResponse{Receivable: r}, nil
}

// ListReceivableCandidates implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) ListReceivableCandidates(ctx context.Context, req *recv1.ListReceivableCandidatesRequest) (*recv1.ListReceivableCandidatesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*recv1.ListReceivableCandidatesResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		cs, err := s.uc.Candidates(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &recv1.ListReceivableCandidatesResponse{Items: make([]*recv1.Candidate, len(cs))}
		for i, c := range cs {
			out.Items[i] = &recv1.Candidate{Booking: bookingToProto(c.Booking), Evidence: int32(c.Evidence), Fits: c.Fits}
		}
		return out, nil
	})
}

// SettleReceivable implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) SettleReceivable(ctx context.Context, req *recv1.SettleReceivableRequest) (*recv1.SettleReceivableResponse, error) {
	r, err := s.answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Receivable, error) {
		txs := make([]uuid.UUID, len(req.GetTransactionIds()))
		for i, raw := range req.GetTransactionIds() {
			tx, err := parseID("transaction_ids", raw)
			if err != nil {
				return Receivable{}, err
			}
			txs[i] = tx
		}
		return s.uc.Settle(ctx, sc, id, txs)
	})
	if err != nil {
		return nil, err
	}
	return &recv1.SettleReceivableResponse{Receivable: r}, nil
}

// UnsettleReceivable implements receivablesv1connect.ReceivableServiceHandler.
func (s *RPCServer) UnsettleReceivable(ctx context.Context, req *recv1.UnsettleReceivableRequest) (*recv1.UnsettleReceivableResponse, error) {
	r, err := s.answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Receivable, error) { return s.uc.Unsettle(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &recv1.UnsettleReceivableResponse{Receivable: r}, nil
}
