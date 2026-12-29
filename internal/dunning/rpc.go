package dunning

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	dunv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/dunning/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/dunning/v1/dunningv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.dunning.v1.DunningService for the web app (ARCH-V2 §7.3, Этап 4) over
// the same use cases as the REST Server, which stays until the web app has moved over. Request
// shapes are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ dunningv1connect.DunningServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds DunningService to server.
func (s *RPCServer) Register(server *connect.Server) {
	dunningv1connect.RegisterDunningServiceHandler(server, s)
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

func parseOptionalDay(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := clock.ParseOptionalDate(*s)
	if err != nil {
		return nil, apperr.Under(field, err)
	}
	return civilPtr(d), nil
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

func sourcesToProto(ss []Source) []*dunv1.Source {
	out := make([]*dunv1.Source, len(ss))
	for i, s := range ss {
		out[i] = &dunv1.Source{Label: s.Label, Url: s.URL}
	}
	return out
}

func letterToProto(v View) *dunv1.Letter {
	l := v.Letter
	cur := l.Currency
	out := &dunv1.Letter{Id: l.ID.String(), Source: protoconv.Of[dunv1.LetterSource](l.Source), Stage: protoconv.Of[dunv1.Stage](l.Stage),
		Level: int32(l.Level), Title: l.Title, Creditor: l.Creditor, Collector: l.Collector, Reference: l.Reference,
		InvoiceRefs: nonNil(l.InvoiceRefs), CustomerRefs: nonNil(l.CustomerRefs), Iban: l.IBAN, LetterDate: optionalDay(l.LetterDate),
		ReceivedOn: optionalDay(l.ReceivedOn), ClaimDate: optionalDay(l.ClaimDate), DueDate: optionalDay(l.DueDate),
		PayBy: optionalDay(l.PayBy), Principal: optionalMoney(l.Principal, cur), Interest: optionalMoney(l.Interest, cur),
		DunningFees: optionalMoney(l.DunningFees, cur), CollectionFees: optionalMoney(l.CollectionFees, cur),
		OtherFees: optionalMoney(l.OtherFees, cur), Total: optionalMoney(l.Total, cur), FlatFee_40: l.FlatFee40, PublicLaw: l.PublicLaw,
		Currency: cur, FactsManual: l.FactsManual, Status: protoconv.Of[dunv1.LetterStatus](l.Status), StatusOn: optionalDay(l.StatusOn),
		StatusAuto: l.StatusAuto, Note: l.Note, CaseId: v.CaseID.String(), CaseSize: int32(v.CaseSize), Latest: v.Latest,
		KeepOpen: l.KeepOpen, Deadline: optionalDay(v.Eval.Deadline), LimitationEnd: optionalDay(v.Eval.LimitationEnd),
		CaseSteps: make([]*dunv1.CaseStep, len(v.Steps)), Findings: make([]*dunv1.Finding, len(v.Eval.Findings)),
		Replies: make([]dunv1.ReplyKind, len(v.Eval.Replies))}
	if l.SourceID != nil {
		id := l.SourceID.String()
		out.SourceId = &id
	}
	if l.StaleReason != "" {
		r := protoconv.Of[dunv1.StaleReason](l.StaleReason)
		out.StaleReason = &r
	}
	if l.InterestRate != nil {
		r := l.InterestRate.StringFixed(3)
		out.InterestRate = &r
	}
	if v.Eval.DeadlineKind != "" {
		k := protoconv.Of[dunv1.DeadlineKind](v.Eval.DeadlineKind)
		out.DeadlineKind = &k
	}
	for i, st := range v.Steps {
		out.CaseSteps[i] = &dunv1.CaseStep{Id: st.ID.String(), Stage: protoconv.Of[dunv1.Stage](st.Stage), Level: int32(st.Level),
			Date: clock.FormatDate(st.Day), Status: protoconv.Of[dunv1.LetterStatus](st.Status), Total: optionalMoney(st.Total, cur),
			Sender: st.Sender}
	}
	if f := v.Eval.Fees; f != nil {
		eur := func(d decimal.Decimal) *commonv1.Money { return moneyOf(d, "EUR") }
		out.Fees = &dunv1.FeeCheck{Value: eur(f.Value), BaseFee: eur(f.BaseFee), Simple: eur(f.Simple), Usual: eur(f.Usual), Max: eur(f.Max),
			SimpleGross: eur(f.SimpleGross), UsualGross: eur(f.UsualGross), MaxGross: eur(f.MaxGross), Table: f.Table}
	}
	for i, f := range v.Eval.Findings {
		out.Findings[i] = &dunv1.Finding{Code: protoconv.Of[dunv1.FindingCode](f.Code), Severity: protoconv.Of[dunv1.Severity](f.Severity),
			Params: f.Params, Sources: sourcesToProto(f.Sources)}
	}
	for i, r := range v.Eval.Replies {
		out.Replies[i] = protoconv.Of[dunv1.ReplyKind](r)
	}
	if p := v.Payment; p != nil {
		lk, _ := l.link(RolePayment)
		out.Payment = &dunv1.PaymentRef{TransactionId: p.TxID.String(), Date: clock.FormatDate(p.Date), Amount: moneyOf(p.Amount, cur),
			Name: p.Name, AccountName: p.Account, Manual: lk.Manual, BeforeLetter: paidBefore(l, *p)}
		if p.Basis != "" {
			b := protoconv.Of[dunv1.PaymentBasis](p.Basis)
			out.Payment.Basis = &b
		}
		if p.Count > 1 {
			c := int32(p.Count)
			out.Payment.Count = &c
		}
	}
	if lk, ok := l.link(RoleInvoice); ok {
		out.Invoice = &dunv1.InvoiceRef{Kind: protoconv.Of[dunv1.InvoiceKind](lk.ToKind), Id: lk.ToID.String(), Title: l.Snap.InvoiceTitle,
			Date: optionalDay(l.Snap.InvoiceDate), Total: optionalMoney(l.Snap.InvoiceTotal, cur)}
	}
	if lk, ok := l.link(RoleContract); ok {
		out.Contract = &dunv1.ContractRef{Id: lk.ToID.String(), Name: l.Snap.ContractName}
	}
	return out
}

func bookingToProto(b finport.Booking) *dunv1.Booking {
	return &dunv1.Booking{Id: b.ID.String(), Date: clock.FormatDate(civil(b.BookingDate)), Amount: moneyOf(b.Amount, b.Currency),
		Currency: b.Currency, Name: b.Name, Purpose: b.Purpose, AccountName: b.AccountName, IsShared: b.Shared}
}

// letterFields is what CreateDunningRequest and UpdateDunningRequest share.
type letterFields interface {
	GetStage() dunv1.Stage
	GetLevel() int32
	GetTitle() string
	GetCreditor() string
	GetCollector() string
	GetReference() string
	GetInvoiceRefs() []string
	GetCustomerRefs() []string
	GetIban() string
	GetFlatFee_40() bool
	GetPublicLaw() bool
	GetNote() string
}

// letterInputOf reads a letter a person entered; dates and amounts are the request's optional fields in
// the order of Input.
func letterInputOf(b letterFields, letterDate, receivedOn, claimDate, dueDate, payBy *string,
	principal, interest, interestRate, dunningFees, collectionFees, otherFees, total *string) (Input, error) {
	in := Input{Stage: protoconv.Short(b.GetStage()), Level: int(b.GetLevel()), Title: b.GetTitle(), Creditor: b.GetCreditor(),
		Collector: b.GetCollector(), Reference: b.GetReference(), InvoiceRefs: b.GetInvoiceRefs(), CustomerRefs: b.GetCustomerRefs(),
		IBAN: b.GetIban(), FlatFee40: b.GetFlatFee_40(), PublicLaw: b.GetPublicLaw(), Note: b.GetNote()}
	var err error
	for _, d := range []struct {
		field string
		src   *string
		dst   **time.Time
	}{{"letter_date", letterDate, &in.LetterDate}, {"received_on", receivedOn, &in.ReceivedOn}, {"claim_date", claimDate, &in.ClaimDate},
		{"due_date", dueDate, &in.DueDate}, {"pay_by", payBy, &in.PayBy}} {
		if *d.dst, err = parseOptionalDay(d.field, d.src); err != nil {
			return in, err
		}
	}
	for _, x := range []struct {
		dst **decimal.Decimal
		src *string
	}{{&in.Principal, principal}, {&in.Interest, interest}, {&in.InterestRate, interestRate}, {&in.DunningFees, dunningFees},
		{&in.CollectionFees, collectionFees}, {&in.OtherFees, otherFees}, {&in.Total, total}} {
		if *x.dst, err = decOpt(x.src); err != nil {
			return in, err
		}
	}
	return in, nil
}

// answer runs a use case on the request's letter and answers it.
func answer(ctx context.Context, rawID string, fn func(sc scope.Scope, id uuid.UUID) (View, error)) (*dunv1.Letter, error) {
	return call(ctx, func(sc scope.Scope) (*dunv1.Letter, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			return nil, err
		}
		v, err := fn(sc, id)
		if err != nil {
			return nil, err
		}
		return letterToProto(v), nil
	})
}

// ListDunning implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) ListDunning(ctx context.Context, req *dunv1.ListDunningRequest) (*dunv1.ListDunningResponse, error) {
	return call(ctx, func(sc scope.Scope) (*dunv1.ListDunningResponse, error) {
		group := ""
		if req.Status != nil {
			group = protoconv.Short(req.GetStatus())
		}
		l, err := s.uc.List(ctx, sc, group)
		if err != nil {
			return nil, err
		}
		out := &dunv1.ListDunningResponse{Items: make([]*dunv1.Letter, len(l.Items)), Summary: &dunv1.Summary{Open: int32(l.Summary.Open),
			Court: int32(l.Summary.Court), PaidBefore: int32(l.Summary.PaidBefore), TimeBarred: int32(l.Summary.TimeBarred),
			Stale: int32(l.Summary.Stale), OpenTotal: moneyOf(l.Summary.OpenTotal, ""), NextDeadline: optionalDay(l.Summary.NextDeadline)}}
		for i, v := range l.Items {
			out.Items[i] = letterToProto(v)
		}
		return out, nil
	})
}

// CreateDunning implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) CreateDunning(ctx context.Context, req *dunv1.CreateDunningRequest) (*dunv1.CreateDunningResponse, error) {
	return call(ctx, func(sc scope.Scope) (*dunv1.CreateDunningResponse, error) {
		in, err := letterInputOf(req, req.LetterDate, req.ReceivedOn, req.ClaimDate, req.DueDate, req.PayBy, req.Principal, req.Interest,
			req.InterestRate, req.DunningFees, req.CollectionFees, req.OtherFees, req.Total)
		if err != nil {
			return nil, err
		}
		v, err := s.uc.Create(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &dunv1.CreateDunningResponse{Letter: letterToProto(v)}, nil
	})
}

// CheckDunning implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) CheckDunning(ctx context.Context, _ *dunv1.CheckDunningRequest) (*dunv1.CheckDunningResponse, error) {
	return call(ctx, func(sc scope.Scope) (*dunv1.CheckDunningResponse, error) {
		return &dunv1.CheckDunningResponse{}, s.uc.RequestCheck(ctx, sc)
	})
}

// GetDunning implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) GetDunning(ctx context.Context, req *dunv1.GetDunningRequest) (*dunv1.GetDunningResponse, error) {
	l, err := answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (View, error) { return s.uc.Get(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &dunv1.GetDunningResponse{Letter: l}, nil
}

// UpdateDunning implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) UpdateDunning(ctx context.Context, req *dunv1.UpdateDunningRequest) (*dunv1.UpdateDunningResponse, error) {
	l, err := answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (View, error) {
		in, err := letterInputOf(req, req.LetterDate, req.ReceivedOn, req.ClaimDate, req.DueDate, req.PayBy, req.Principal, req.Interest,
			req.InterestRate, req.DunningFees, req.CollectionFees, req.OtherFees, req.Total)
		if err != nil {
			return View{}, err
		}
		return s.uc.Update(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &dunv1.UpdateDunningResponse{Letter: l}, nil
}

// DeleteDunning implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) DeleteDunning(ctx context.Context, req *dunv1.DeleteDunningRequest) (*dunv1.DeleteDunningResponse, error) {
	return call(ctx, func(sc scope.Scope) (*dunv1.DeleteDunningResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &dunv1.DeleteDunningResponse{}, s.uc.Delete(ctx, sc, id)
	})
}

// SetDunningStatus implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) SetDunningStatus(ctx context.Context, req *dunv1.SetDunningStatusRequest) (*dunv1.SetDunningStatusResponse, error) {
	l, err := answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (View, error) {
		on, err := parseOptionalDay("on", req.On)
		if err != nil {
			return View{}, err
		}
		return s.uc.SetStatus(ctx, sc, id, protoconv.Short(req.GetAction()), on)
	})
	if err != nil {
		return nil, err
	}
	return &dunv1.SetDunningStatusResponse{Letter: l}, nil
}

// ListDunningPaymentCandidates implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) ListDunningPaymentCandidates(ctx context.Context, req *dunv1.ListDunningPaymentCandidatesRequest) (*dunv1.ListDunningPaymentCandidatesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*dunv1.ListDunningPaymentCandidatesResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		bs, err := s.uc.PaymentCandidates(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &dunv1.ListDunningPaymentCandidatesResponse{Items: make([]*dunv1.Booking, len(bs))}
		for i, b := range bs {
			out.Items[i] = bookingToProto(b)
		}
		return out, nil
	})
}

// SetDunningPayment implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) SetDunningPayment(ctx context.Context, req *dunv1.SetDunningPaymentRequest) (*dunv1.SetDunningPaymentResponse, error) {
	l, err := answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (View, error) {
		tx, err := parseID("transaction_id", req.GetTransactionId())
		if err != nil {
			return View{}, err
		}
		return s.uc.SetPayment(ctx, sc, id, &tx)
	})
	if err != nil {
		return nil, err
	}
	return &dunv1.SetDunningPaymentResponse{Letter: l}, nil
}

// ClearDunningPayment implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) ClearDunningPayment(ctx context.Context, req *dunv1.ClearDunningPaymentRequest) (*dunv1.ClearDunningPaymentResponse, error) {
	l, err := answer(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (View, error) { return s.uc.SetPayment(ctx, sc, id, nil) })
	if err != nil {
		return nil, err
	}
	return &dunv1.ClearDunningPaymentResponse{Letter: l}, nil
}

// BuildDunningReply implements dunningv1connect.DunningServiceHandler.
func (s *RPCServer) BuildDunningReply(ctx context.Context, req *dunv1.BuildDunningReplyRequest) (*dunv1.BuildDunningReplyResponse, error) {
	return call(ctx, func(sc scope.Scope) (*dunv1.BuildDunningReplyResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		r, err := s.uc.Reply(ctx, sc, id, ReplyInput{Kind: protoconv.Short(req.GetKind()), SenderName: req.GetSenderName(),
			SenderAddress: req.GetSenderAddress(), Place: req.GetPlace()})
		if err != nil {
			return nil, err
		}
		return &dunv1.BuildDunningReplyResponse{Kind: protoconv.Of[dunv1.ReplyKind](r.Kind), Sender: r.Sender, Recipient: r.Recipient,
			PlaceDate: r.PlaceDate, Subject: r.Subject, Body: r.Body, Law: r.Law, Sources: sourcesToProto(r.Sources)}, nil
	})
}
