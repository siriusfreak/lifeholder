package subscriptions

import (
	"context"
	"fmt"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/subscriptions/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTTP of the shared subscriptions («в складчину», pool_service.go).

func poolToAPI(v PoolView, sc scope.Scope) api.Pool {
	ps := poolSheet(v, sc.UserID)
	out := api.Pool{SubscriptionId: ps.SubscriptionID, Editable: ps.Editable, IsMine: ps.IsMine, OwnerName: ps.OwnerName,
		Currency: ps.Currency, Cadence: api.Cadence(ps.Cadence), Amount: ps.Amount.StringFixed(2),
		Monthly: ps.Monthly.StringFixed(2), MyShare: ps.MyShare.StringFixed(2), MyMonthly: ps.MyMonthly.StringFixed(2),
		Charged: ps.Charged.StringFixed(2), Collected: ps.Collected.StringFixed(2), OwedToMe: ps.OwedToMe.StringFixed(2),
		NextCharge: date(ps.NextCharge), Members: make([]api.PoolMember, len(ps.Members)), History: make([]api.PoolEntry, len(ps.History))}
	for i, m := range ps.Members {
		x := api.PoolMember{Id: m.ID, IsOwner: m.IsOwner, Name: m.Name, Ibans: m.IBANs, MatchWords: m.MatchWords, ShareKind: api.PoolShareKind(m.ShareKind),
			JoinedOn: date(m.JoinedOn), LeftOn: date(m.LeftOn), Active: m.Active, SharePerPeriod: m.SharePerPeriod.StringFixed(2),
			Due: m.Due.StringFixed(2), Paid: m.Paid.StringFixed(2), Owes: m.Owes.StringFixed(2), LastPaidOn: date(m.LastPaidOn),
			PaidUntil: date(m.PaidUntil), PeriodsBehind: m.PeriodsBehind, PeriodsAhead: m.PeriodsAhead}
		if x.Ibans == nil {
			x.Ibans = []string{}
		}
		if m.ShareValue != nil {
			sv := m.ShareValue.StringFixed(2)
			x.ShareValue = &sv
		}
		out.Members[i] = x
	}
	for i, e := range ps.History {
		x := api.PoolEntry{Kind: api.PoolEntryKind(e.Kind), Id: e.ID, Date: openapi_types.Date{Time: e.Date},
			Amount: e.Amount.StringFixed(2), Source: api.PoolEntrySource(e.Source), MemberId: e.MemberID,
			TransactionId: e.TransactionID, BookingName: optStr(e.BookingName), AccountName: optStr(e.AccountName),
			Note: optStr(e.Note), Manual: e.Manual, PaymentId: e.PaymentID, Parts: make([]api.PoolPart, len(e.Parts))}
		if e.Direction != "" {
			dir := api.PoolEntryDirection(e.Direction)
			x.Direction = &dir
		}
		for j, p := range e.Parts {
			x.Parts[j] = api.PoolPart{MemberId: p.MemberID, Amount: p.Amount.StringFixed(2)}
		}
		out.History[i] = x
	}
	return out
}

// ListPoolDebts implements api.StrictServerInterface.
func (s *Server) ListPoolDebts(ctx context.Context, req api.ListPoolDebtsRequestObject) (api.ListPoolDebtsResponseObject, error) {
	if req.Params.Lang != nil {
		ctx = withReaderLocale(ctx, string(*req.Params.Lang))
	}
	sc, err := scope.Require(ctx)
	if err == nil {
		var ds []PoolDebt
		if ds, err = s.svc.PoolDebts(ctx, sc); err == nil {
			out := api.ListPoolDebts200JSONResponse{Items: make([]api.PoolDebt, len(ds)), Totals: []api.PoolTotal{}}
			for i, d := range ds {
				out.Items[i] = api.PoolDebt{SubscriptionId: d.SubscriptionID, SubscriptionName: d.Subscription, MemberId: d.MemberID,
					Name: d.Name, Owes: d.Owes.StringFixed(2), Currency: d.Currency, PeriodsBehind: d.PeriodsBehind}
			}
			for _, t := range poolDebtTotals(ds) {
				out.Totals = append(out.Totals, api.PoolTotal{Currency: t.Currency, Amount: t.Amount.StringFixed(2)})
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListPoolDebtsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetSubscriptionPool implements api.StrictServerInterface.
func (s *Server) GetSubscriptionPool(ctx context.Context, req api.GetSubscriptionPoolRequestObject) (api.GetSubscriptionPoolResponseObject, error) {
	if req.Params.Lang != nil {
		ctx = withReaderLocale(ctx, string(*req.Params.Lang))
	}
	sc, err := scope.Require(ctx)
	if err == nil {
		var v PoolView
		if v, err = s.svc.Pool(ctx, sc, req.Id); err == nil {
			return api.GetSubscriptionPool200JSONResponse(poolToAPI(v, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetSubscriptionPooldefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetSubscriptionPoolMembers implements api.StrictServerInterface.
func (s *Server) SetSubscriptionPoolMembers(ctx context.Context, req api.SetSubscriptionPoolMembersRequestObject) (api.SetSubscriptionPoolMembersResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = fmt.Errorf("%w: body", ErrInvalid)
	}
	if err == nil {
		in := make([]PoolMemberInput, len(req.Body.Members))
		for i, m := range req.Body.Members {
			x := PoolMemberInput{ID: m.Id, Name: m.Name, JoinedOn: fromDate(m.JoinedOn), LeftOn: fromDate(m.LeftOn),
				ShareSince: fromDate(m.ShareSince)}
			if m.Ibans != nil {
				x.IBANs = *m.Ibans
			}
			if m.MatchWords != nil {
				x.MatchWords = *m.MatchWords
			}
			if m.ShareKind != nil {
				x.ShareKind = string(*m.ShareKind)
			}
			if x.ShareValue, err = parseOptionalAmount(m.ShareValue); err != nil {
				break
			}
			in[i] = x
		}
		if err == nil {
			var v PoolView
			if v, err = s.svc.SetPoolMembers(ctx, sc, req.Id, in); err == nil {
				return api.SetSubscriptionPoolMembers200JSONResponse(poolToAPI(v, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetSubscriptionPoolMembersdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddSubscriptionPoolPayment implements api.StrictServerInterface.
func (s *Server) AddSubscriptionPoolPayment(ctx context.Context, req api.AddSubscriptionPoolPaymentRequestObject) (api.AddSubscriptionPoolPaymentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = fmt.Errorf("%w: body", ErrInvalid)
	}
	if err == nil {
		b := req.Body
		var amount decimal.Decimal
		if amount, err = parseAmount(b.Amount); err == nil {
			n := NewPoolPayment{MemberID: b.MemberId, Kind: string(b.Kind), Amount: amount, PaidOn: day(b.PaidOn.Time)}
			if b.Direction != nil {
				n.Direction = string(*b.Direction)
			}
			if b.Note != nil {
				n.Note = *b.Note
			}
			var v PoolView
			if v, err = s.svc.AddPoolPayment(ctx, sc, req.Id, n); err == nil {
				return api.AddSubscriptionPoolPayment200JSONResponse(poolToAPI(v, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddSubscriptionPoolPaymentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteSubscriptionPoolPayment implements api.StrictServerInterface.
func (s *Server) DeleteSubscriptionPoolPayment(ctx context.Context, req api.DeleteSubscriptionPoolPaymentRequestObject) (api.DeleteSubscriptionPoolPaymentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var v PoolView
		if v, err = s.svc.DeletePoolPayment(ctx, sc, req.Id, req.PaymentId); err == nil {
			return api.DeleteSubscriptionPoolPayment200JSONResponse(poolToAPI(v, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteSubscriptionPoolPaymentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListSubscriptionPoolCandidates implements api.StrictServerInterface.
func (s *Server) ListSubscriptionPoolCandidates(ctx context.Context, req api.ListSubscriptionPoolCandidatesRequestObject) (api.ListSubscriptionPoolCandidatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var cs []PoolCandidate
		if cs, err = s.svc.PoolCandidates(ctx, sc, req.Id, req.Params.All != nil && *req.Params.All); err == nil {
			out := api.ListSubscriptionPoolCandidates200JSONResponse{Items: make([]api.PoolCandidate, len(cs))}
			for i, c := range cs {
				out.Items[i] = api.PoolCandidate{TransactionId: c.Booking.ID, Date: openapi_types.Date{Time: day(c.Booking.BookingDate)},
					Amount: c.Booking.Amount.StringFixed(2), Currency: c.Booking.Currency, Name: c.Booking.Name,
					Purpose: c.Booking.Purpose, AccountName: optStr(c.Booking.AccountName), MemberId: c.MemberID,
					Evidence: c.Evidence, Ambiguous: c.Ambiguous, Rejected: c.Rejected}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListSubscriptionPoolCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AssignSubscriptionPoolCredit implements api.StrictServerInterface.
func (s *Server) AssignSubscriptionPoolCredit(ctx context.Context, req api.AssignSubscriptionPoolCreditRequestObject) (api.AssignSubscriptionPoolCreditResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = fmt.Errorf("%w: body", ErrInvalid)
	}
	if err == nil {
		var v PoolView
		if v, err = s.svc.AssignPoolCredit(ctx, sc, req.Id, req.Body.TransactionId, req.Body.MemberId); err == nil {
			return api.AssignSubscriptionPoolCredit200JSONResponse(poolToAPI(v, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AssignSubscriptionPoolCreditdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
