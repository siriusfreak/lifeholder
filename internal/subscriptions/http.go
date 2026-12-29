package subscriptions

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/internal/subscriptions/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Server implements the generated strict server.
type Server struct{ svc *Service }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(svc *Service) *Server { return &Server{svc: svc} }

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
	var verr *llm.ValidationError
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrDocumentNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrNotOwner):
		return p(http.StatusForbidden, "not_owner", "only the owner can do this")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrShareConfirm):
		return p(http.StatusConflict, "share_confirm", "accepting shows a private document's content to the household")
	case errors.Is(err, ErrConflict):
		return p(http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, ErrNoText):
		return p(http.StatusUnprocessableEntity, "no_text", "the document has no text yet")
	case errors.Is(err, ErrNoExtractor):
		return p(http.StatusServiceUnavailable, "no_llm", "no LLM is configured")
	case errors.Is(err, llm.ErrBudgetExceeded):
		return p(http.StatusTooManyRequests, "llm_budget", "the daily LLM budget is used up")
	case errors.Is(err, llm.ErrRefused), errors.As(err, &verr):
		return p(http.StatusUnprocessableEntity, "unreadable", "the terms could not be read")
	}
	return problemResponse{}, false
}

func date(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := day(d.Time)
	return &t
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func termsToAPI(t Terms) api.Terms {
	out := api.Terms{ContractStart: date(t.Start), ContractEnd: date(t.End), MinTermMonths: t.MinTermMonths,
		NoticeValue: t.NoticeValue, NoticeMonthEnd: t.NoticeMonthEnd, RenewalMonths: t.RenewalMonths, ConsumerRules: t.Consumer}
	if t.NoticeValue > 0 && t.NoticeUnit.Valid() {
		u := api.NoticeUnit(t.NoticeUnit)
		out.NoticeUnit = &u
	}
	if t.Source != "" {
		src := api.TermsSource(t.Source)
		out.Source = &src
	}
	return out
}

func subToAPI(x Subscription, sc scope.Scope) api.Subscription {
	out := api.Subscription{Id: x.ID, OwnerId: x.OwnerID, OwnerName: x.OwnerName, IsMine: x.OwnerID == sc.UserID,
		Editable: x.editableBy(sc.UserID), Visibility: apicommon.Visibility(x.Visibility),
		Status: api.Status(x.Status), Origin: api.SubscriptionOrigin(x.Origin), Name: x.Name, DisplayName: x.shownName(),
		Merchant: x.Merchant, ViaMerchant: optStr(x.ViaMerchant), Product: optStr(x.Product), Category: api.Category(x.Category), AccountId: x.AccountID,
		AccountName: optStr(x.AccountName), Amount: x.Amount.StringFixed(2), Currency: x.Currency,
		Monthly: x.Monthly().StringFixed(2), Cadence: api.Cadence(x.Cadence), Variable: x.Variable, Confidence: x.Confidence,
		FirstCharge: date(x.FirstCharge), LastCharge: date(x.LastCharge), NextCharge: date(x.NextCharge),
		Terms: termsToAPI(x.Terms), CancelBy: date(x.CancelBy), TermEnd: date(x.TermEnd), CancelAnytime: x.AnyTime,
		ReminderDays: x.ReminderDays, CalendarReminder: x.CalendarReminder, Notes: x.Notes, OpenEvents: x.OpenEvents,
		CancelledOn: date(x.CancelledOn), CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt}
	if x.TaxKind != "" {
		k := api.TaxKind(x.TaxKind)
		out.TaxKind = &k
	}
	if x.WorkShare != nil {
		w := x.WorkShare.StringFixed(2)
		out.WorkShare = &w
	}
	if k, share := TaxHint(x.Category, x.Name); k != "" {
		out.TaxHint = &api.TaxHint{Kind: api.TaxKind(k), Share: share.StringFixed(2)}
	}
	out.MergedInto, out.MergedCount = x.MergedInto, x.mergedCount()
	out.IsContract, out.Contract, out.ContractDocs, out.PendingTerms = x.IsContract(), x.Contract, x.ContractDocs, x.PendingTerms
	out.PoolMembers = x.poolMembersCount()
	out.ContractNumber, out.CustomerNumber, out.ProviderAddress = optStr(x.ContractNumber), optStr(x.CustomerNumber),
		optStr(x.ProviderAddress)
	if x.CancelSentOn != nil {
		out.Cancellation = &api.Cancellation{SentOn: openapi_types.Date{Time: *x.CancelSentOn}, Via: api.CancelVia(x.CancelSentVia),
			Effective: date(x.CancelEffective), ConfirmedOn: date(x.CancelConfirmedOn)}
	}
	return out
}

func deadlineToAPI(t Terms, anyTime bool, cat Category, today time.Time, law contractlaw.Law) *api.Deadline {
	dl, ok := suggestionDeadline(t, anyTime, cat, today, law)
	if !ok {
		return nil
	}
	return &api.Deadline{CancelBy: openapi_types.Date{Time: dl.CancelBy}, TermEnd: openapi_types.Date{Time: dl.TermEnd},
		AnyTime: dl.AnyTime}
}

func signalToAPI(g Signal, sc scope.Scope) api.Signal {
	out := api.Signal{Id: g.ID, Kind: api.SignalKind(g.Kind), Source: api.SignalSource(g.Source), SubscriptionId: g.SubscriptionID,
		Sender: g.Sender, Subject: g.Subject, ReceivedOn: openapi_types.Date{Time: g.ReceivedOn},
		EffectiveOn: date(g.EffectiveOn), IsMine: g.OwnerID == sc.UserID, EmailId: g.emailFor(sc.UserID)}
	if g.Amount != nil {
		a := g.Amount.StringFixed(2)
		out.Amount = &a
	}
	return out
}

// ListSubscriptions implements api.StrictServerInterface.
func (s *Server) ListSubscriptions(ctx context.Context, req api.ListSubscriptionsRequestObject) (api.ListSubscriptionsResponseObject, error) {
	if req.Params.Lang != nil {
		ctx = withReaderLocale(ctx, string(*req.Params.Lang))
	}
	sc, err := scope.Require(ctx)
	if err == nil {
		f := ListFilter{AccountID: req.Params.AccountId}
		if req.Params.Scope != nil {
			f.Scope = ListScope(*req.Params.Scope)
		}
		if req.Params.Status != nil {
			f.Status = Status(*req.Params.Status)
		}
		if req.Params.Category != nil {
			f.Category = Category(*req.Params.Category)
		}
		var subs []Subscription
		if subs, err = s.svc.List(ctx, sc, f); err == nil {
			out := api.ListSubscriptions200JSONResponse{Items: make([]api.Subscription, len(subs))}
			for i, x := range subs {
				out.Items[i] = subToAPI(x, sc)
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListSubscriptionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateSubscription implements api.StrictServerInterface.
func (s *Server) CreateSubscription(ctx context.Context, req api.CreateSubscriptionRequestObject) (api.CreateSubscriptionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		b := req.Body
		var amount decimal.Decimal
		if amount, err = parseAmount(b.Amount); err == nil {
			n := NewSubscription{Name: b.Name, Amount: amount, Cadence: Cadence(b.Cadence), NextOn: fromDate(b.NextCharge),
				AccountID: b.AccountId, Shared: b.Shared != nil && *b.Shared, SignalID: b.SignalId,
				Contract: b.Contract != nil && *b.Contract}
			if b.Category != nil {
				n.Category = Category(*b.Category)
			}
			if b.Notes != nil {
				n.Notes = *b.Notes
			}
			var x Subscription
			if x, err = s.svc.Create(ctx, sc, n); err == nil {
				return api.CreateSubscription201JSONResponse(subToAPI(x, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateSubscriptiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetSubscriptionSummary implements api.StrictServerInterface.
func (s *Server) GetSubscriptionSummary(ctx context.Context, req api.GetSubscriptionSummaryRequestObject) (api.GetSubscriptionSummaryResponseObject, error) {
	if req.Params.Lang != nil {
		ctx = withReaderLocale(ctx, string(*req.Params.Lang))
	}
	sc, err := scope.Require(ctx)
	if err == nil {
		ls := ListAll
		if req.Params.Scope != nil {
			ls = ListScope(*req.Params.Scope)
		}
		var sum Summary
		if sum, err = s.svc.Summary(ctx, sc, ls); err == nil {
			up := func(in []Upcoming) []api.Upcoming {
				out := make([]api.Upcoming, len(in))
				for i, u := range in {
					out[i] = api.Upcoming{SubscriptionId: u.SubscriptionID, Name: u.Name, Kind: api.UpcomingKind(u.Kind),
						Date: openapi_types.Date{Time: u.Date}, Amount: u.Amount.StringFixed(2), Currency: u.Currency, IsMine: u.Mine}
				}
				return out
			}
			out := api.GetSubscriptionSummary200JSONResponse{Monthly: sum.Monthly.StringFixed(2), Yearly: sum.Yearly.StringFixed(2),
				SharedMonthly: sum.SharedMonthly.StringFixed(2), Active: sum.Active, Suggested: sum.Suggested,
				OpenEvents: sum.OpenEvents, ByPerson: make([]api.PersonTotal, len(sum.ByPerson)), Upcoming: up(sum.Upcoming),
				Deadlines: up(sum.Deadlines)}
			for i, p := range sum.ByPerson {
				out.ByPerson[i] = api.PersonTotal{OwnerId: p.OwnerID, Name: p.Name, IsMine: p.Mine, Monthly: p.Monthly.StringFixed(2),
					Count: p.Count}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetSubscriptionSummarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DetectSubscriptions implements api.StrictServerInterface.
func (s *Server) DetectSubscriptions(ctx context.Context, _ api.DetectSubscriptionsRequestObject) (api.DetectSubscriptionsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.svc.RequestRefresh(ctx, sc); err == nil {
			return api.DetectSubscriptions202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DetectSubscriptionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListSubscriptionSignals implements api.StrictServerInterface.
func (s *Server) ListSubscriptionSignals(ctx context.Context, _ api.ListSubscriptionSignalsRequestObject) (api.ListSubscriptionSignalsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var sigs []Signal
		if sigs, err = s.svc.Signals(ctx, sc); err == nil {
			out := api.ListSubscriptionSignals200JSONResponse{Items: make([]api.Signal, len(sigs))}
			for i, g := range sigs {
				out.Items[i] = signalToAPI(g, sc)
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListSubscriptionSignalsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateSubscriptionSignal implements api.StrictServerInterface.
func (s *Server) UpdateSubscriptionSignal(ctx context.Context, req api.UpdateSubscriptionSignalRequestObject) (api.UpdateSubscriptionSignalResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		b := req.Body
		var link *uuid.UUID
		if b.SubscriptionId != nil {
			id := *b.SubscriptionId
			link = &id
		}
		if err = s.svc.UpdateSignal(ctx, sc, req.Id, b.Dismissed, link, b.Unlink != nil && *b.Unlink); err == nil {
			return api.UpdateSubscriptionSignal204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateSubscriptionSignaldefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DismissSubscriptionEvent implements api.StrictServerInterface.
func (s *Server) DismissSubscriptionEvent(ctx context.Context, req api.DismissSubscriptionEventRequestObject) (api.DismissSubscriptionEventResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.svc.DismissEvent(ctx, sc, req.Id); err == nil {
			return api.DismissSubscriptionEvent204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DismissSubscriptionEventdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetSubscription implements api.StrictServerInterface.
func (s *Server) GetSubscription(ctx context.Context, req api.GetSubscriptionRequestObject) (api.GetSubscriptionResponseObject, error) {
	if req.Params.Lang != nil {
		ctx = withReaderLocale(ctx, string(*req.Params.Lang))
	}
	sc, err := scope.Require(ctx)
	if err == nil {
		var d Detail
		if d, err = s.svc.Get(ctx, sc, req.Id); err == nil {
			out := api.GetSubscription200JSONResponse{Subscription: subToAPI(d.Subscription, sc),
				Charges: make([]api.Charge, len(d.Charges)), Events: make([]api.Event, len(d.Events)),
				Signals: make([]api.Signal, len(d.Signals)), Documents: make([]api.LinkedDocument, len(d.Documents))}
			for i, c := range d.Charges {
				out.Charges[i] = api.Charge{Id: c.ID, Source: api.ChargeSource(c.Source), TransactionId: c.TransactionID,
					ChargedOn: openapi_types.Date{Time: c.ChargedOn}, Amount: c.Amount.StringFixed(2),
					Visibility: apicommon.Visibility(c.Visibility)}
			}
			for i, e := range d.Events {
				out.Events[i] = api.Event{Id: e.ID, Kind: api.EventKind(e.Kind), On: openapi_types.Date{Time: e.On},
					Source: api.EventSource(e.Source), Status: api.EventStatus(e.Status), IsMine: e.OwnerID == sc.UserID}
				if e.OldAmount != nil {
					a := e.OldAmount.StringFixed(2)
					out.Events[i].OldAmount = &a
				}
				if e.NewAmount != nil {
					a := e.NewAmount.StringFixed(2)
					out.Events[i].NewAmount = &a
				}
			}
			for i, g := range d.Signals {
				out.Signals[i] = signalToAPI(g, sc)
			}
			merged := make([]api.Subscription, len(d.Merged))
			for i, m := range d.Merged {
				merged[i] = subToAPI(m, sc)
			}
			out.Merged = &merged
			for i, l := range d.Documents {
				out.Documents[i] = api.LinkedDocument{DocumentId: l.DocumentID, Title: l.Title, Role: api.LinkedDocumentRole(l.Role),
					Visibility: apicommon.Visibility(l.Visibility), IsMine: l.Mine, Manual: l.Manual, DocType: optStr(l.DocType)}
			}
			out.TermsSuggestions = make([]api.StoredTermsSuggestion, len(d.Suggestions))
			for i, g := range d.Suggestions {
				out.TermsSuggestions[i] = api.StoredTermsSuggestion{Id: g.ID, DocumentId: g.DocumentID, DocumentTitle: g.DocumentTitle,
					Status: api.StoredTermsSuggestionStatus(g.Status), Terms: termsToAPI(g.Terms), CancelAnytime: g.AnyTime,
					Deadline: deadlineToAPI(g.Terms, g.AnyTime, d.Category, s.svc.today(), s.svc.contractLaw(ctx, sc)), Quote: g.Quote,
					ContractNumber: g.ContractNumber, CustomerNumber: g.CustomerNumber, ProviderName: g.ProviderName,
					ProviderAddress: g.ProviderAddress, IsMine: g.OwnerID == sc.UserID, Visibility: apicommon.Visibility(g.Visibility)}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetSubscriptiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func patchFromAPI(b api.SubscriptionPatch) (Patch, error) {
	p := Patch{Name: b.Name, Notes: b.Notes, Shared: b.Shared, ReminderDays: b.ReminderDays, CalendarReminder: b.CalendarReminder,
		NextOn: fromDate(b.NextCharge), Contract: b.Contract, ContractNumber: b.ContractNumber, CustomerNumber: b.CustomerNumber,
		ProviderAddress: b.ProviderAddress}
	if b.Status != nil {
		v := Status(*b.Status)
		p.Status = &v
	}
	if b.Category != nil {
		v := Category(*b.Category)
		p.Category = &v
	}
	if b.Cadence != nil {
		v := Cadence(*b.Cadence)
		p.Cadence = &v
	}
	if b.TaxKind != nil {
		v := taxMark(string(*b.TaxKind))
		p.TaxKind = &v
	}
	var err error
	if p.Amount, err = parseOptionalAmount(b.Amount); err != nil {
		return Patch{}, err
	}
	if p.WorkShare, err = parseOptionalAmount(b.WorkShare); err != nil {
		return Patch{}, err
	}
	return p, nil
}

// UpdateSubscription implements api.StrictServerInterface.
func (s *Server) UpdateSubscription(ctx context.Context, req api.UpdateSubscriptionRequestObject) (api.UpdateSubscriptionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var p Patch
		if p, err = patchFromAPI(*req.Body); err == nil {
			var x Subscription
			if x, err = s.svc.UpdateShown(ctx, sc, req.Id, p); err == nil {
				return api.UpdateSubscription200JSONResponse(subToAPI(x, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateSubscriptiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteSubscription implements api.StrictServerInterface.
func (s *Server) DeleteSubscription(ctx context.Context, req api.DeleteSubscriptionRequestObject) (api.DeleteSubscriptionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.svc.Delete(ctx, sc, req.Id); err == nil {
			return api.DeleteSubscription204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteSubscriptiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetSubscriptionTerms implements api.StrictServerInterface.
func (s *Server) SetSubscriptionTerms(ctx context.Context, req api.SetSubscriptionTermsRequestObject) (api.SetSubscriptionTermsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		b := req.Body
		t := Terms{Start: fromDate(b.ContractStart), End: fromDate(b.ContractEnd), MinTermMonths: b.MinTermMonths,
			NoticeValue: b.NoticeValue, NoticeMonthEnd: b.NoticeMonthEnd, RenewalMonths: b.RenewalMonths, Consumer: b.ConsumerRules}
		if b.NoticeUnit != nil {
			t.NoticeUnit = NoticeUnit(*b.NoticeUnit)
		}
		if b.Source != nil {
			t.Source = string(*b.Source)
		}
		var x Subscription
		if x, err = s.svc.SetTerms(ctx, sc, req.Id, t, b.DocumentId); err == nil {
			return api.SetSubscriptionTerms200JSONResponse(subToAPI(x, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetSubscriptionTermsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ExtractSubscriptionTerms implements api.StrictServerInterface.
func (s *Server) ExtractSubscriptionTerms(ctx context.Context, req api.ExtractSubscriptionTermsRequestObject) (api.ExtractSubscriptionTermsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var sug TermsSuggestion
		if sug, err = s.svc.ExtractTerms(ctx, sc, req.Id, TermsSource{DocumentID: req.Body.DocumentId, EmailID: req.Body.EmailId}); err == nil {
			out := api.ExtractSubscriptionTerms200JSONResponse{Terms: termsToAPI(sug.Terms), CancelAnytime: sug.AnyTime, Quote: sug.Quote,
				Provider: sug.Provider, Model: sug.Model, ContractNumber: optStr(sug.ContractNumber),
				CustomerNumber: optStr(sug.CustomerNumber), ProviderName: optStr(sug.ProviderName),
				ProviderAddress: optStr(sug.ProviderAddress)}
			if sug.Deadline != nil {
				out.Deadline = &api.Deadline{CancelBy: openapi_types.Date{Time: sug.Deadline.CancelBy},
					TermEnd: openapi_types.Date{Time: sug.Deadline.TermEnd}, AnyTime: sug.Deadline.AnyTime}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ExtractSubscriptionTermsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// LinkSubscriptionDocument implements api.StrictServerInterface.
func (s *Server) LinkSubscriptionDocument(ctx context.Context, req api.LinkSubscriptionDocumentRequestObject) (api.LinkSubscriptionDocumentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		role := ""
		if req.Body.Role != nil {
			role = string(*req.Body.Role)
		}
		if err = s.svc.LinkDocument(ctx, sc, req.Id, req.Body.DocumentId, role); err == nil {
			return api.LinkSubscriptionDocument204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.LinkSubscriptionDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UnlinkSubscriptionDocument implements api.StrictServerInterface.
func (s *Server) UnlinkSubscriptionDocument(ctx context.Context, req api.UnlinkSubscriptionDocumentRequestObject) (api.UnlinkSubscriptionDocumentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.svc.UnlinkDocument(ctx, sc, req.Id, req.DocumentId); err == nil {
			return api.UnlinkSubscriptionDocument204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UnlinkSubscriptionDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// MergeSubscription implements api.StrictServerInterface.
func (s *Server) MergeSubscription(ctx context.Context, req api.MergeSubscriptionRequestObject) (api.MergeSubscriptionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var p MergePreview
		if p, err = s.svc.Merge(ctx, sc, req.Id, req.Body.OtherId, req.Body.DryRun != nil && *req.Body.DryRun); err == nil {
			out := api.MergeSubscription200JSONResponse{Survivor: subToAPI(p.Survivor, sc), Absorbed: subToAPI(p.Absorbed, sc),
				Status: api.Status(p.Status), Copies: make([]api.MergePreviewCopies, len(p.Copies)), Charges: p.Charges,
				Signals: p.Signals, Documents: p.Documents, Applied: p.Applied}
			for i, c := range p.Copies {
				out.Copies[i] = api.MergePreviewCopies(c)
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.MergeSubscriptiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SplitSubscription implements api.StrictServerInterface.
func (s *Server) SplitSubscription(ctx context.Context, req api.SplitSubscriptionRequestObject) (api.SplitSubscriptionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.svc.Split(ctx, sc, req.Id); err == nil {
			return api.SplitSubscription204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SplitSubscriptiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListContracts implements api.StrictServerInterface.
func (s *Server) ListContracts(ctx context.Context, req api.ListContractsRequestObject) (api.ListContractsResponseObject, error) {
	if req.Params.Lang != nil {
		ctx = withReaderLocale(ctx, string(*req.Params.Lang))
	}
	sc, err := scope.Require(ctx)
	if err == nil {
		f := ContractFilter{Scope: ListAll}
		if req.Params.Scope != nil {
			f.Scope = ListScope(*req.Params.Scope)
		}
		if req.Params.Category != nil {
			f.Category = Category(*req.Params.Category)
		}
		var cl ContractList
		if cl, err = s.svc.Contracts(ctx, sc, f); err == nil {
			out := api.ListContracts200JSONResponse{Items: make([]api.Subscription, len(cl.Items)), Monthly: cl.Monthly.StringFixed(2),
				Yearly: cl.Yearly.StringFixed(2), DueSoon: cl.DueSoon}
			for i, x := range cl.Items {
				out.Items[i] = subToAPI(x, sc)
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListContractsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AcceptTermsSuggestion implements api.StrictServerInterface.
func (s *Server) AcceptTermsSuggestion(ctx context.Context, req api.AcceptTermsSuggestionRequestObject) (api.AcceptTermsSuggestionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var x Subscription
		if x, err = s.svc.AcceptTermsSuggestion(ctx, sc, req.Id, req.Params.Share != nil && *req.Params.Share); err == nil {
			return api.AcceptTermsSuggestion200JSONResponse(subToAPI(x, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AcceptTermsSuggestiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DismissTermsSuggestion implements api.StrictServerInterface.
func (s *Server) DismissTermsSuggestion(ctx context.Context, req api.DismissTermsSuggestionRequestObject) (api.DismissTermsSuggestionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.svc.DismissTermsSuggestion(ctx, sc, req.Id); err == nil {
			return api.DismissTermsSuggestion204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DismissTermsSuggestiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// MarkCancellationSent implements api.StrictServerInterface.
func (s *Server) MarkCancellationSent(ctx context.Context, req api.MarkCancellationSentRequestObject) (api.MarkCancellationSentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		in := CancellationInput{SentOn: req.Body.SentOn.Time, Via: string(req.Body.Via), Effective: fromDate(req.Body.Effective)}
		var x Subscription
		if x, err = s.svc.MarkCancellationSent(ctx, sc, req.Id, in); err == nil {
			return api.MarkCancellationSent200JSONResponse(subToAPI(x, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.MarkCancellationSentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UndoCancellation implements api.StrictServerInterface.
func (s *Server) UndoCancellation(ctx context.Context, req api.UndoCancellationRequestObject) (api.UndoCancellationResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var x Subscription
		if x, err = s.svc.UndoCancellation(ctx, sc, req.Id); err == nil {
			return api.UndoCancellation200JSONResponse(subToAPI(x, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UndoCancellationdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ConfirmCancellation implements api.StrictServerInterface.
func (s *Server) ConfirmCancellation(ctx context.Context, req api.ConfirmCancellationRequestObject) (api.ConfirmCancellationResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		in := ConfirmationInput{ConfirmedOn: req.Body.ConfirmedOn.Time, Effective: fromDate(req.Body.Effective),
			DocumentID: req.Body.DocumentId}
		var x Subscription
		if x, err = s.svc.ConfirmCancellation(ctx, sc, req.Id, in); err == nil {
			return api.ConfirmCancellation200JSONResponse(subToAPI(x, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ConfirmCancellationdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CancellationLetter implements api.StrictServerInterface.
func (s *Server) CancellationLetter(ctx context.Context, req api.CancellationLetterRequestObject) (api.CancellationLetterResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		b := req.Body
		in := LetterInput{Effective: fromDate(b.Effective)}
		if b.SenderName != nil {
			in.SenderName = *b.SenderName
		}
		if b.SenderAddress != nil {
			in.SenderAddress = *b.SenderAddress
		}
		if b.Place != nil {
			in.Place = *b.Place
		}
		if b.Reason != nil {
			in.Reason = string(*b.Reason)
		}
		var l Letter
		if l, err = s.svc.CancellationLetter(ctx, sc, req.Id, in); err == nil {
			out := api.CancellationLetter200JSONResponse{Sender: l.Sender, Recipient: l.Recipient, PlaceDate: l.PlaceDate,
				Subject: l.Subject, Body: l.Body, End: date(l.End), Law: l.Law}
			if out.Law == nil {
				out.Law = []string{}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CancellationLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
