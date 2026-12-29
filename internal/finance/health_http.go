package finance

import (
	"context"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTTP adapter of the bank feed guard (health.go, debitwatch.go).

// HealthUseCases is what the HTTP layer needs for the feed guard.
type HealthUseCases interface {
	FeedHealth(ctx context.Context, sc scope.Scope) ([]AccountHealth, error)
	DebitAlerts(ctx context.Context, sc scope.Scope, all bool) ([]DebitAlert, error)
	AcceptBalance(ctx context.Context, sc scope.Scope, accountID uuid.UUID) error
	DismissDebitAlert(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

var _ HealthUseCases = (*Service)(nil)

// healthCall resolves the scope and the use cases; problem maps an error to the response.
func healthCall[R any](ctx context.Context, s *Server, problem func(problemResponse) R,
	fn func(sc scope.Scope, hu HealthUseCases) (R, error)) (R, error) {
	fail := func(err error) (R, error) {
		if pr, ok := errProblem(err); ok {
			return problem(pr), nil
		}
		var zero R
		return zero, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	hu, ok := s.uc.(HealthUseCases)
	if !ok {
		return fail(ErrNotFound)
	}
	r, err := fn(sc, hu)
	if err != nil {
		return fail(err)
	}
	return r, nil
}

func moneyPtr(d *decimal.Decimal, currency string) *apicommon.Money {
	if d == nil {
		return nil
	}
	m := apicommon.NewMoney(*d, currency)
	return &m
}

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func healthToAPI(h AccountHealth, me uuid.UUID) api.AccountHealth {
	out := api.AccountHealth{AccountId: h.AccountID, IsMine: h.OwnerID == me, Shared: h.Shared,
		Status: api.HealthStatus(h.Status), CheckedAt: h.CheckedAt, Reported: moneyPtr(h.Reported, h.Currency),
		ReportedAt: datePtr(h.ReportedAt), Computed: moneyPtr(h.Computed, h.Currency), Drift: moneyPtr(h.Drift, h.Currency),
		DriftSince: h.DriftSince, LastSyncedAt: h.LastSyncedAt, StaleSince: h.StaleSince, GapSince: datePtr(h.GapSince),
		Duplicates: h.Duplicates, Monitored: h.Monitored}
	if h.GapSince != nil {
		d := h.GapDays
		out.GapDays = &d
	}
	return out
}

func debitToAPI(d DebitAlert, me uuid.UUID) api.DebitAlert {
	return api.DebitAlert{Id: d.ID, IsMine: d.OwnerID == me, Shared: d.Shared, AccountId: d.AccountID,
		AccountName: d.AccountName, TransactionId: d.TransactionID, BookingDate: openapi_types.Date{Time: d.BookingDate},
		Name: d.Name, Amount: apicommon.NewMoney(d.Amount, d.Currency), Median: moneyPtr(d.Median, d.Currency),
		Reason: api.DebitAlertReason(d.Reason), ReturnBy: openapi_types.Date{Time: d.ReturnBy}, WithMandate: d.WithMandate,
		Dismissed: d.Dismissed}
}

// GetFeedHealth implements api.StrictServerInterface.
func (s *Server) GetFeedHealth(ctx context.Context, req api.GetFeedHealthRequestObject) (api.GetFeedHealthResponseObject, error) {
	return healthCall(ctx, s, func(pr problemResponse) api.GetFeedHealthResponseObject {
		return api.GetFeedHealthdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, hu HealthUseCases) (api.GetFeedHealthResponseObject, error) {
		hs, err := hu.FeedHealth(ctx, sc)
		if err != nil {
			return nil, err
		}
		ds, err := hu.DebitAlerts(ctx, sc, req.Params.All != nil && *req.Params.All)
		if err != nil {
			return nil, err
		}
		out := api.GetFeedHealth200JSONResponse{Accounts: make([]api.AccountHealth, len(hs)),
			Debits: make([]api.DebitAlert, len(ds))}
		for i, h := range hs {
			out.Accounts[i] = healthToAPI(h, sc.UserID)
		}
		for i, d := range ds {
			out.Debits[i] = debitToAPI(d, sc.UserID)
		}
		return out, nil
	})
}

// AcceptAccountBalance implements api.StrictServerInterface.
func (s *Server) AcceptAccountBalance(ctx context.Context, req api.AcceptAccountBalanceRequestObject) (api.AcceptAccountBalanceResponseObject, error) {
	return healthCall(ctx, s, func(pr problemResponse) api.AcceptAccountBalanceResponseObject {
		return api.AcceptAccountBalancedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, hu HealthUseCases) (api.AcceptAccountBalanceResponseObject, error) {
		if err := hu.AcceptBalance(ctx, sc, req.Id); err != nil {
			return nil, err
		}
		return api.AcceptAccountBalance204Response{}, nil
	})
}

// DismissDebitAlert implements api.StrictServerInterface.
func (s *Server) DismissDebitAlert(ctx context.Context, req api.DismissDebitAlertRequestObject) (api.DismissDebitAlertResponseObject, error) {
	return healthCall(ctx, s, func(pr problemResponse) api.DismissDebitAlertResponseObject {
		return api.DismissDebitAlertdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, hu HealthUseCases) (api.DismissDebitAlertResponseObject, error) {
		if err := hu.DismissDebitAlert(ctx, sc, req.Id); err != nil {
			return nil, err
		}
		return api.DismissDebitAlert204Response{}, nil
	})
}
