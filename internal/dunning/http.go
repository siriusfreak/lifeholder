package dunning

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/dunning/api"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	List(ctx context.Context, sc scope.Scope, group string) (List, error)
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (View, error)
	Create(ctx context.Context, sc scope.Scope, in Input) (View, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (View, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SetStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, action string, on *time.Time) (View, error)
	PaymentCandidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]finport.Booking, error)
	SetPayment(ctx context.Context, sc scope.Scope, id uuid.UUID, txID *uuid.UUID) (View, error)
	Reply(ctx context.Context, sc scope.Scope, id uuid.UUID, in ReplyInput) (Reply, error)
	RequestCheck(ctx context.Context, sc scope.Scope) error
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(16 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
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
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := civil(d.Time)
	return &t
}

func amountPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sourcesToAPI(ss []Source) []api.Source {
	out := make([]api.Source, 0, len(ss))
	for _, s := range ss {
		out = append(out, api.Source{Label: s.Label, Url: s.URL})
	}
	return out
}

func toAPI(v View) api.Letter {
	l := v.Letter
	out := api.Letter{Id: l.ID, Source: api.LetterSource(l.Source), SourceId: l.SourceID, Stage: api.Stage(l.Stage),
		Level: l.Level, Title: l.Title, Creditor: l.Creditor, Collector: l.Collector, Reference: l.Reference,
		InvoiceRefs: nonNil(l.InvoiceRefs), CustomerRefs: nonNil(l.CustomerRefs), Iban: l.IBAN,
		LetterDate: datePtr(l.LetterDate), ReceivedOn: datePtr(l.ReceivedOn), ClaimDate: datePtr(l.ClaimDate),
		DueDate: datePtr(l.DueDate), PayBy: datePtr(l.PayBy), Principal: amountPtr(l.Principal), Interest: amountPtr(l.Interest),
		DunningFees: amountPtr(l.DunningFees), CollectionFees: amountPtr(l.CollectionFees), OtherFees: amountPtr(l.OtherFees),
		Total: amountPtr(l.Total), FlatFee40: l.FlatFee40, PublicLaw: l.PublicLaw, Currency: l.Currency,
		FactsManual: l.FactsManual, Status: api.Status(l.Status), StatusOn: datePtr(l.StatusOn), StatusAuto: l.StatusAuto,
		Note: l.Note, CaseId: v.CaseID, CaseSize: v.CaseSize, Latest: v.Latest, Deadline: datePtr(v.Eval.Deadline),
		LimitationEnd: datePtr(v.Eval.LimitationEnd), Findings: make([]api.Finding, 0, len(v.Eval.Findings)),
		Replies: make([]api.ReplyKind, 0, len(v.Eval.Replies))}
	keep := l.KeepOpen
	out.KeepOpen = &keep
	if l.StaleReason != "" {
		r := api.LetterStaleReason(l.StaleReason)
		out.StaleReason = &r
	}
	steps := make([]api.CaseStep, 0, len(v.Steps))
	for _, st := range v.Steps {
		steps = append(steps, api.CaseStep{Id: st.ID, Stage: api.Stage(st.Stage), Level: st.Level,
			Date: openapi_types.Date{Time: st.Day}, Status: api.Status(st.Status), Total: amountPtr(st.Total), Sender: st.Sender})
	}
	out.CaseSteps = &steps
	if l.InterestRate != nil {
		r := l.InterestRate.StringFixed(3)
		out.InterestRate = &r
	}
	if v.Eval.DeadlineKind != "" {
		k := api.LetterDeadlineKind(v.Eval.DeadlineKind)
		out.DeadlineKind = &k
	}
	if f := v.Eval.Fees; f != nil {
		out.Fees = &api.FeeCheck{Value: f.Value.StringFixed(2), BaseFee: f.BaseFee.StringFixed(2), Simple: f.Simple.StringFixed(2),
			Usual: f.Usual.StringFixed(2), Max: f.Max.StringFixed(2), SimpleGross: f.SimpleGross.StringFixed(2),
			UsualGross: f.UsualGross.StringFixed(2), MaxGross: f.MaxGross.StringFixed(2), Table: f.Table}
	}
	for _, f := range v.Eval.Findings {
		params := f.Params
		if params == nil {
			params = map[string]string{}
		}
		out.Findings = append(out.Findings, api.Finding{Code: api.FindingCode(f.Code), Severity: api.Severity(f.Severity),
			Params: params, Sources: sourcesToAPI(f.Sources)})
	}
	for _, r := range v.Eval.Replies {
		out.Replies = append(out.Replies, api.ReplyKind(r))
	}
	if p := v.Payment; p != nil {
		lk, _ := l.link(RolePayment)
		out.Payment = &api.PaymentRef{TransactionId: p.TxID, Date: openapi_types.Date{Time: p.Date},
			Amount: p.Amount.StringFixed(2), Name: p.Name, AccountName: p.Account, Manual: lk.Manual,
			BeforeLetter: paidBefore(l, *p)}
		if p.Basis != "" {
			b := api.PaymentRefBasis(p.Basis)
			out.Payment.Basis = &b
		}
		if p.Count > 1 {
			c := p.Count
			out.Payment.Count = &c
		}
	}
	if lk, ok := l.link(RoleInvoice); ok {
		out.Invoice = &api.InvoiceRef{Kind: api.InvoiceRefKind(lk.ToKind), Id: lk.ToID, Title: l.Snap.InvoiceTitle,
			Date: datePtr(l.Snap.InvoiceDate), Total: amountPtr(l.Snap.InvoiceTotal)}
	}
	if lk, ok := l.link(RoleContract); ok {
		out.Contract = &api.ContractRef{Id: lk.ToID, Name: l.Snap.ContractName}
	}
	return out
}

func bookingToAPI(b finport.Booking) api.Booking {
	purpose := b.Purpose
	return api.Booking{Id: b.ID, Date: openapi_types.Date{Time: civil(b.BookingDate)}, Amount: b.Amount.StringFixed(2),
		Currency: b.Currency, Name: b.Name, Purpose: &purpose, AccountName: b.AccountName, IsShared: b.Shared}
}

func decOpt(s *string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, ErrInvalid
	}
	return &d, nil
}

func toInput(b *api.LetterInput) (Input, error) {
	in := Input{Stage: string(b.Stage), Title: deref(b.Title), Creditor: deref(b.Creditor), Collector: deref(b.Collector),
		Reference: deref(b.Reference), IBAN: deref(b.Iban), Note: deref(b.Note), LetterDate: fromDate(b.LetterDate),
		ReceivedOn: fromDate(b.ReceivedOn), ClaimDate: fromDate(b.ClaimDate), DueDate: fromDate(b.DueDate),
		PayBy: fromDate(b.PayBy)}
	if b.Level != nil {
		in.Level = *b.Level
	}
	if b.InvoiceRefs != nil {
		in.InvoiceRefs = *b.InvoiceRefs
	}
	if b.CustomerRefs != nil {
		in.CustomerRefs = *b.CustomerRefs
	}
	if b.FlatFee40 != nil {
		in.FlatFee40 = *b.FlatFee40
	}
	if b.PublicLaw != nil {
		in.PublicLaw = *b.PublicLaw
	}
	var err error
	for _, x := range []struct {
		dst **decimal.Decimal
		src *string
	}{{&in.Principal, b.Principal}, {&in.Interest, b.Interest}, {&in.InterestRate, b.InterestRate},
		{&in.DunningFees, b.DunningFees}, {&in.CollectionFees, b.CollectionFees}, {&in.OtherFees, b.OtherFees},
		{&in.Total, b.Total}} {
		if *x.dst, err = decOpt(x.src); err != nil {
			return in, err
		}
	}
	return in, nil
}

// ListDunning implements api.StrictServerInterface.
func (s *Server) ListDunning(ctx context.Context, req api.ListDunningRequestObject) (api.ListDunningResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		group := ""
		if req.Params.Status != nil {
			group = string(*req.Params.Status)
		}
		var l List
		if l, err = s.uc.List(ctx, sc, group); err == nil {
			out := api.LetterList{Items: make([]api.Letter, 0, len(l.Items)), Summary: api.Summary{Open: l.Summary.Open,
				Court: l.Summary.Court, PaidBefore: l.Summary.PaidBefore, TimeBarred: l.Summary.TimeBarred,
				Stale: l.Summary.Stale, OpenTotal: l.Summary.OpenTotal.StringFixed(2), NextDeadline: datePtr(l.Summary.NextDeadline)}}
			for _, v := range l.Items {
				out.Items = append(out.Items, toAPI(v))
			}
			return api.ListDunning200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListDunningdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateDunning implements api.StrictServerInterface.
func (s *Server) CreateDunning(ctx context.Context, req api.CreateDunningRequestObject) (api.CreateDunningResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var in Input
		if in, err = toInput(req.Body); err == nil {
			var v View
			if v, err = s.uc.Create(ctx, sc, in); err == nil {
				return api.CreateDunning201JSONResponse(toAPI(v)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateDunningdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckDunning implements api.StrictServerInterface.
func (s *Server) CheckDunning(ctx context.Context, _ api.CheckDunningRequestObject) (api.CheckDunningResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestCheck(ctx, sc); err == nil {
			return api.CheckDunning202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckDunningdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetDunning implements api.StrictServerInterface.
func (s *Server) GetDunning(ctx context.Context, req api.GetDunningRequestObject) (api.GetDunningResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var v View
		if v, err = s.uc.Get(ctx, sc, req.Id); err == nil {
			return api.GetDunning200JSONResponse(toAPI(v)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetDunningdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateDunning implements api.StrictServerInterface.
func (s *Server) UpdateDunning(ctx context.Context, req api.UpdateDunningRequestObject) (api.UpdateDunningResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var in Input
		if in, err = toInput(req.Body); err == nil {
			var v View
			if v, err = s.uc.Update(ctx, sc, req.Id, in); err == nil {
				return api.UpdateDunning200JSONResponse(toAPI(v)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateDunningdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteDunning implements api.StrictServerInterface.
func (s *Server) DeleteDunning(ctx context.Context, req api.DeleteDunningRequestObject) (api.DeleteDunningResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Delete(ctx, sc, req.Id); err == nil {
			return api.DeleteDunning204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteDunningdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetDunningStatus implements api.StrictServerInterface.
func (s *Server) SetDunningStatus(ctx context.Context, req api.SetDunningStatusRequestObject) (api.SetDunningStatusResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var v View
		if v, err = s.uc.SetStatus(ctx, sc, req.Id, string(req.Body.Action), fromDate(req.Body.On)); err == nil {
			return api.SetDunningStatus200JSONResponse(toAPI(v)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetDunningStatusdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListDunningPaymentCandidates implements api.StrictServerInterface.
func (s *Server) ListDunningPaymentCandidates(ctx context.Context, req api.ListDunningPaymentCandidatesRequestObject) (api.ListDunningPaymentCandidatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var bs []finport.Booking
		if bs, err = s.uc.PaymentCandidates(ctx, sc, req.Id); err == nil {
			out := make(api.ListDunningPaymentCandidates200JSONResponse, 0, len(bs))
			for _, b := range bs {
				out = append(out, bookingToAPI(b))
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListDunningPaymentCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetDunningPayment implements api.StrictServerInterface.
func (s *Server) SetDunningPayment(ctx context.Context, req api.SetDunningPaymentRequestObject) (api.SetDunningPaymentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		tx := req.Body.TransactionId
		var v View
		if v, err = s.uc.SetPayment(ctx, sc, req.Id, &tx); err == nil {
			return api.SetDunningPayment200JSONResponse(toAPI(v)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetDunningPaymentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ClearDunningPayment implements api.StrictServerInterface.
func (s *Server) ClearDunningPayment(ctx context.Context, req api.ClearDunningPaymentRequestObject) (api.ClearDunningPaymentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var v View
		if v, err = s.uc.SetPayment(ctx, sc, req.Id, nil); err == nil {
			return api.ClearDunningPayment200JSONResponse(toAPI(v)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ClearDunningPaymentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// BuildDunningReply implements api.StrictServerInterface.
func (s *Server) BuildDunningReply(ctx context.Context, req api.BuildDunningReplyRequestObject) (api.BuildDunningReplyResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var r Reply
		in := ReplyInput{Kind: string(req.Body.Kind), SenderName: deref(req.Body.SenderName),
			SenderAddress: deref(req.Body.SenderAddress), Place: deref(req.Body.Place)}
		if r, err = s.uc.Reply(ctx, sc, req.Id, in); err == nil {
			law := r.Law
			if law == nil {
				law = []string{}
			}
			return api.BuildDunningReply200JSONResponse(api.Reply{Kind: api.ReplyKind(r.Kind), Sender: r.Sender,
				Recipient: r.Recipient, PlaceDate: r.PlaceDate, Subject: r.Subject, Body: r.Body, Law: law,
				Sources: sourcesToAPI(r.Sources)}), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.BuildDunningReplydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
