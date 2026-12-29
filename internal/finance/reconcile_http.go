package finance

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTTP adapter of the reconciliation use cases (reconcile.go, §9.56).

// ReconcileUseCases are what the HTTP adapter needs (ReconcileService implements them).
type ReconcileUseCases interface {
	Suggest(ctx context.Context, sc scope.Scope, accountID uuid.UUID) (ReconcileSuggestion, error)
	Reconcile(ctx context.Context, sc scope.Scope, in ReconcileInput) (Reconciliation, error)
	List(ctx context.Context, sc scope.Scope, accountID *uuid.UUID, limit int) ([]Reconciliation, error)
	Unlock(ctx context.Context, sc scope.Scope, id uuid.UUID, reason string) (Reconciliation, error)
	TransactionLock(ctx context.Context, sc scope.Scope, id uuid.UUID) (TxLock, error)
	UnlockTransaction(ctx context.Context, sc scope.Scope, id uuid.UUID, reason string) (TxLock, error)
	RelockTransaction(ctx context.Context, sc scope.Scope, id uuid.UUID) (TxLock, error)
}

var _ ReconcileUseCases = (*ReconcileService)(nil)

func reconciliationToAPI(r Reconciliation) api.Reconciliation {
	out := api.Reconciliation{Id: r.ID, AccountId: r.AccountID, AccountName: r.AccountName, ByMe: r.ByMe, Shared: r.Shared,
		ImportId: r.ImportID, AsOf: dateToAPI(r.AsOf), Statement: apicommon.NewMoney(r.Statement, r.Currency),
		Computed: apicommon.NewMoney(r.Computed, r.Currency), Difference: apicommon.NewMoney(r.Difference(), r.Currency),
		Basis: api.ReconciliationBasis(r.Basis), Bookings: r.Bookings, Status: api.ReconcileStatus(r.Status),
		Source: api.ReconciliationSource(r.Source), Drift: apicommon.NewMoney(r.Drift, r.Currency), DriftCount: r.DriftCount,
		Note: optional(r.Note), UnlockReason: optional(r.UnlockReason), UnlockedAt: r.UnlockedAt, CreatedAt: r.CreatedAt}
	return out
}

func txLockToAPI(l TxLock) api.TxLock {
	out := api.TxLock{Locked: l.Locked, CanEdit: l.CanEdit, ReconciliationId: l.ReconciliationID}
	if l.AsOf != nil {
		d := dateToAPI(*l.AsOf)
		out.AsOf = &d
	}
	if l.Unlocked != nil {
		out.Unlocked = &api.TxUnlock{Reason: l.Unlocked.Reason, At: l.Unlocked.At, ByMe: l.Unlocked.ByMe}
	}
	return out
}

// reconcileCall is viewCall plus the not-wired check.
func reconcileCall[R any](ctx context.Context, s *Server, problem func(problemResponse) R,
	fn func(sc scope.Scope, rc ReconcileUseCases) (R, error)) (R, error) {
	return viewCall(ctx, problem, func(sc scope.Scope) (R, error) {
		if s.recon == nil {
			var zero R
			return zero, ErrNotFound
		}
		return fn(sc, s.recon)
	})
}

// ListReconciliations implements api.StrictServerInterface.
func (s *Server) ListReconciliations(ctx context.Context, req api.ListReconciliationsRequestObject) (api.ListReconciliationsResponseObject, error) {
	return reconcileCall(ctx, s, func(pr problemResponse) api.ListReconciliationsResponseObject {
		return api.ListReconciliationsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, rc ReconcileUseCases) (api.ListReconciliationsResponseObject, error) {
		limit := 0
		if req.Params.Limit != nil {
			limit = int(*req.Params.Limit)
		}
		rs, err := rc.List(ctx, sc, req.Params.AccountId, limit)
		if err != nil {
			return nil, err
		}
		out := make(api.ListReconciliations200JSONResponse, 0, len(rs))
		for _, r := range rs {
			out = append(out, reconciliationToAPI(r))
		}
		return out, nil
	})
}

// ReconcileAccount implements api.StrictServerInterface.
func (s *Server) ReconcileAccount(ctx context.Context, req api.ReconcileAccountRequestObject) (api.ReconcileAccountResponseObject, error) {
	return reconcileCall(ctx, s, func(pr problemResponse) api.ReconcileAccountResponseObject {
		return api.ReconcileAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, rc ReconcileUseCases) (api.ReconcileAccountResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		bal, err := parseStatementBalance(req.Body.StatementBalance)
		if err != nil {
			return nil, fmt.Errorf("%w: statement balance", ErrInvalid)
		}
		in := ReconcileInput{AccountID: req.Body.AccountId, AsOf: req.Body.AsOf.Time, Statement: bal, ImportID: req.Body.ImportId}
		if req.Body.Note != nil {
			in.Note = *req.Body.Note
		}
		r, err := rc.Reconcile(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return api.ReconcileAccount201JSONResponse(reconciliationToAPI(r)), nil
	})
}

// ReconcileSuggestion implements api.StrictServerInterface.
func (s *Server) ReconcileSuggestion(ctx context.Context, req api.ReconcileSuggestionRequestObject) (api.ReconcileSuggestionResponseObject, error) {
	return reconcileCall(ctx, s, func(pr problemResponse) api.ReconcileSuggestionResponseObject {
		return api.ReconcileSuggestiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, rc ReconcileUseCases) (api.ReconcileSuggestionResponseObject, error) {
		sg, err := rc.Suggest(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		out := api.ReconcileSuggestion{AccountId: sg.AccountID, AsOf: dateToAPI(sg.AsOf),
			Computed: apicommon.NewMoney(sg.Computed, sg.Currency), Basis: api.ReconcileSuggestionBasis(sg.Basis),
			Bookings: sg.Bookings, ImportId: sg.ImportID}
		if sg.Statement != nil {
			m := apicommon.NewMoney(*sg.Statement, sg.Currency)
			out.Statement = &m
		}
		if sg.Source != "" {
			src := api.ReconcileSuggestionSource(sg.Source)
			out.Source = &src
		}
		if sg.LockedThrough != nil {
			d := dateToAPI(*sg.LockedThrough)
			out.LockedThrough = &d
		}
		if sg.Last != nil {
			l := reconciliationToAPI(*sg.Last)
			out.Last = &l
		}
		return api.ReconcileSuggestion200JSONResponse(out), nil
	})
}

// UnlockReconciliation implements api.StrictServerInterface.
func (s *Server) UnlockReconciliation(ctx context.Context, req api.UnlockReconciliationRequestObject) (api.UnlockReconciliationResponseObject, error) {
	return reconcileCall(ctx, s, func(pr problemResponse) api.UnlockReconciliationResponseObject {
		return api.UnlockReconciliationdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, rc ReconcileUseCases) (api.UnlockReconciliationResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		r, err := rc.Unlock(ctx, sc, req.Id, req.Body.Reason)
		if err != nil {
			return nil, err
		}
		return api.UnlockReconciliation200JSONResponse(reconciliationToAPI(r)), nil
	})
}

// GetTransactionLock implements api.StrictServerInterface.
func (s *Server) GetTransactionLock(ctx context.Context, req api.GetTransactionLockRequestObject) (api.GetTransactionLockResponseObject, error) {
	return reconcileCall(ctx, s, func(pr problemResponse) api.GetTransactionLockResponseObject {
		return api.GetTransactionLockdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, rc ReconcileUseCases) (api.GetTransactionLockResponseObject, error) {
		l, err := rc.TransactionLock(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.GetTransactionLock200JSONResponse(txLockToAPI(l)), nil
	})
}

// UnlockTransaction implements api.StrictServerInterface.
func (s *Server) UnlockTransaction(ctx context.Context, req api.UnlockTransactionRequestObject) (api.UnlockTransactionResponseObject, error) {
	return reconcileCall(ctx, s, func(pr problemResponse) api.UnlockTransactionResponseObject {
		return api.UnlockTransactiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, rc ReconcileUseCases) (api.UnlockTransactionResponseObject, error) {
		if req.Body == nil {
			return nil, fmt.Errorf("%w: body", ErrInvalid)
		}
		l, err := rc.UnlockTransaction(ctx, sc, req.Id, req.Body.Reason)
		if err != nil {
			return nil, err
		}
		return api.UnlockTransaction200JSONResponse(txLockToAPI(l)), nil
	})
}

// RelockTransaction implements api.StrictServerInterface.
func (s *Server) RelockTransaction(ctx context.Context, req api.RelockTransactionRequestObject) (api.RelockTransactionResponseObject, error) {
	return reconcileCall(ctx, s, func(pr problemResponse) api.RelockTransactionResponseObject {
		return api.RelockTransactiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, rc ReconcileUseCases) (api.RelockTransactionResponseObject, error) {
		l, err := rc.RelockTransaction(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.RelockTransaction200JSONResponse(txLockToAPI(l)), nil
	})
}

// parseStatementBalance reads «1.234,56», «1,234.56», «1234,56» or «-12.5»: the last of «,» and «.»
// is the decimal separator, the other one groups thousands.
func parseStatementBalance(s string) (decimal.Decimal, error) {
	raw := strings.NewReplacer(" ", "", "\u00a0", "", "'", "").Replace(strings.TrimSpace(s))
	dec := strings.LastIndexAny(raw, ",.")
	if dec >= 0 {
		group := "."
		if raw[dec] == '.' {
			group = ","
		}
		raw = strings.ReplaceAll(raw[:dec], group, "") + "." + raw[dec+1:]
	}
	return decimal.NewFromString(raw)
}
