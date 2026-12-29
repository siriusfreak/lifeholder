package finance

import (
	"context"
	"strconv"
	"strings"

	"github.com/google/uuid"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TransactionService of RPCServer (rpc.go).

// filterScope is a list's scope as the REST adapters pass it on: unset stays "" (the use case's
// default, all).
func filterScope(v commonv1.ListScope) (ListScope, error) {
	ls, err := scope.ListScopeFromProto(v)
	if err != nil {
		return "", apperr.Under("scope", err)
	}
	return ListScope(ls), nil
}

func pageOf(next string) *commonv1.PageInfo { return &commonv1.PageInfo{NextPageToken: next} }

// bookingFilterOf reads a BookingFilter the way viewFilterFromAPI reads the REST one.
func bookingFilterOf(b *financev1.BookingFilter) (ViewFilter, error) {
	if b == nil {
		return ViewFilter{}, errBody("filter")
	}
	in := bookingFilterInput{Category: b.Category, TaxTag: b.TaxTag, AmountMin: b.AmountMin, AmountMax: b.AmountMax,
		Counterparty: b.Counterparty, IBAN: b.Iban, Q: b.Q, HasReceipt: b.HasReceipt}
	var err error
	if b.Scope != nil {
		if in.Scope, err = filterScope(b.GetScope()); err != nil {
			return ViewFilter{}, apperr.Under("filter", err)
		}
	}
	if in.From, err = parseOptionalDay("from", b.From); err != nil {
		return ViewFilter{}, apperr.Under("filter", err)
	}
	if in.To, err = parseOptionalDay("to", b.To); err != nil {
		return ViewFilter{}, apperr.Under("filter", err)
	}
	if in.AccountID, err = parseOptionalID("account_id", b.AccountId); err != nil {
		return ViewFilter{}, apperr.Under("filter", err)
	}
	if b.Direction != nil {
		d := protoconv.Short(b.GetDirection())
		in.Direction = &d
	}
	return in.viewFilter()
}

// ListTransactions implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) ListTransactions(ctx context.Context, req *financev1.ListTransactionsRequest) (*financev1.ListTransactionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.ListTransactionsResponse, error) {
		f := TxFilter{Category: req.GetCategory(), Review: req.GetReview(), Query: req.GetQ(), Cursor: req.GetPageToken(),
			Limit: int(req.GetPageSize())}
		var err error
		if f.Scope, err = filterScope(req.GetScope()); err != nil {
			return nil, err
		}
		if f.From, err = parseOptionalDay("from", req.From); err != nil {
			return nil, err
		}
		if f.To, err = parseOptionalDay("to", req.To); err != nil {
			return nil, err
		}
		if f.AccountID, err = parseOptionalID("account_id", req.AccountId); err != nil {
			return nil, err
		}
		if req.TaxTag != nil {
			f.TaxTag = TaxTag(protoconv.Short(req.GetTaxTag()))
		}
		page, err := s.srv.uc.ListTransactions(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		return &financev1.ListTransactionsResponse{Transactions: txsToProto(page.Items, sc), Page: pageOf(page.NextCursor)}, nil
	})
}

// SearchTransactions implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) SearchTransactions(ctx context.Context, req *financev1.SearchTransactionsRequest) (*financev1.SearchTransactionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.SearchTransactionsResponse, error) {
		if s.srv.views == nil {
			return nil, errBody("body")
		}
		f, err := bookingFilterOf(req.GetFilter())
		if err != nil {
			return nil, err
		}
		page, totals, err := s.srv.views.SearchTransactions(ctx, sc, f, req.GetPageToken(), int(req.GetPageSize()))
		if err != nil {
			return nil, err
		}
		return &financev1.SearchTransactionsResponse{Transactions: txsToProto(page.Items, sc), Page: pageOf(page.NextCursor),
			Totals: &financev1.ViewTotals{Count: int32(totals.Count), Sum: eurOf(totals.Sum), Income: eurOf(totals.Income),
				Expenses: eurOf(totals.Expenses)}}, nil
	})
}

// GetTransaction implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) GetTransaction(ctx context.Context, req *financev1.GetTransactionRequest) (*financev1.GetTransactionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.GetTransactionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		t, err := s.srv.uc.GetTransaction(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.GetTransactionResponse{Transaction: txToProto(t, sc)}, nil
	})
}

func optionalTaxTagString(s *string) *TaxTag {
	if s == nil {
		return nil
	}
	tag := TaxTag(*s)
	return &tag
}

// CategorizeTransaction implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) CategorizeTransaction(ctx context.Context, req *financev1.CategorizeTransactionRequest) (*financev1.CategorizeTransactionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.CategorizeTransactionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		t, rule, err := s.srv.uc.Categorize(ctx, sc, id, CategoryChange{Category: req.GetCategory(), TaxTag: optionalTaxTagString(req.TaxTag)})
		if err != nil {
			return nil, err
		}
		return &financev1.CategorizeTransactionResponse{Transaction: txToProto(t, sc), SuggestedRule: optionalRuleToProto(rule, sc)}, nil
	})
}

// SetTransactionTransfer implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) SetTransactionTransfer(ctx context.Context, req *financev1.SetTransactionTransferRequest) (*financev1.SetTransactionTransferResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.SetTransactionTransferResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		var o PairOverride
		switch req.GetMode() {
		case financev1.TransferMode_TRANSFER_MODE_INTERNAL, financev1.TransferMode_TRANSFER_MODE_SPENDING:
			o = PairOverride(protoconv.Short(req.GetMode()))
		case financev1.TransferMode_TRANSFER_MODE_AUTO:
		default:
			return nil, apperr.Field("mode", "enum.defined_only", "must be internal, spending or auto")
		}
		t, err := s.srv.uc.SetPairOverride(ctx, sc, id, o)
		if err != nil {
			return nil, err
		}
		return &financev1.SetTransactionTransferResponse{Transaction: txToProto(t, sc)}, nil
	})
}

// BulkEditTransactions implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) BulkEditTransactions(ctx context.Context, req *financev1.BulkEditTransactionsRequest) (*financev1.BulkEditTransactionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.BulkEditTransactionsResponse, error) {
		if req.GetOp() == nil || s.srv.bulk == nil {
			return nil, errBody("body")
		}
		op := req.GetOp()
		in := BulkInput{Op: BulkOp{Kind: BulkOpKind(protoconv.Short(op.GetKind())), Category: op.GetCategory()}}
		if op.TaxTag != nil {
			in.Op.TaxTag = TaxTag(protoconv.Short(op.GetTaxTag()))
		}
		for i, raw := range req.GetIds() {
			id, err := uuid.Parse(raw)
			if err != nil {
				return nil, apperr.Field("ids["+strconv.Itoa(i)+"]", "string.uuid", "must be a UUID")
			}
			in.IDs = append(in.IDs, id)
		}
		if req.GetFilter() != nil && len(in.IDs) == 0 {
			f, err := bookingFilterOf(req.GetFilter())
			if err != nil {
				return nil, err
			}
			in.Filter = &f
		}
		r, err := s.srv.bulk.BulkEdit(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &financev1.BulkEditTransactionsResponse{Result: bulkResultToProto(r)}, nil
	})
}

// ListBulkRuns implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) ListBulkRuns(ctx context.Context, _ *financev1.ListBulkRunsRequest) (*financev1.ListBulkRunsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.ListBulkRunsResponse, error) {
		if s.srv.bulk == nil {
			return nil, ErrNotFound
		}
		runs, err := s.srv.bulk.BulkRuns(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &financev1.ListBulkRunsResponse{Runs: make([]*financev1.BulkRun, len(runs))}
		for i, r := range runs {
			out.Runs[i] = &financev1.BulkRun{Id: r.ID.String(), Op: bulkOpToProto(r.Op), Matched: int32(r.Matched),
				Changed: int32(r.Changed), UndoneAt: optionalTimestamp(r.UndoneAt), CreatedAt: timestamp(r.CreatedAt)}
		}
		return out, nil
	})
}

// UndoBulkRun implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) UndoBulkRun(ctx context.Context, req *financev1.UndoBulkRunRequest) (*financev1.UndoBulkRunResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.UndoBulkRunResponse, error) {
		if s.srv.bulk == nil {
			return nil, ErrNotFound
		}
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		r, err := s.srv.bulk.UndoBulk(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.UndoBulkRunResponse{Result: bulkResultToProto(r)}, nil
	})
}

// splitCall is call with the split use cases and the booking's id.
func (s *RPCServer) splitCall(ctx context.Context, rawID string, fn func(sc scope.Scope, su SplitUseCases, id uuid.UUID) (TxSplit, error)) (*financev1.TxSplit, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.TxSplit, error) {
		if s.srv.splits == nil {
			return nil, ErrNotFound
		}
		id, err := parseID("id", rawID)
		if err != nil {
			return nil, err
		}
		ts, err := fn(sc, s.srv.splits, id)
		if err != nil {
			return nil, err
		}
		return txSplitToProto(ts), nil
	})
}

// GetTransactionSplit implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) GetTransactionSplit(ctx context.Context, req *financev1.GetTransactionSplitRequest) (*financev1.GetTransactionSplitResponse, error) {
	ts, err := s.splitCall(ctx, req.GetId(), func(sc scope.Scope, su SplitUseCases, id uuid.UUID) (TxSplit, error) {
		return su.TransactionSplit(ctx, sc, id)
	})
	if err != nil {
		return nil, err
	}
	return &financev1.GetTransactionSplitResponse{Split: ts}, nil
}

// splitInputOf reads the parts the way splitInputFromAPI reads the REST ones; the amount is the
// Money's (the booking's currency counts).
func splitInputOf(req *financev1.SetTransactionSplitRequest) (SplitInput, error) {
	in := SplitInput{Parts: make([]SplitPart, 0, len(req.GetParts())), ShareLabels: req.GetShareLabels()}
	if req.Source != nil {
		in.Source = protoconv.Short(req.GetSource())
	}
	if req.SourceId != nil {
		id, err := parseID("source_id", req.GetSourceId())
		if err != nil {
			return SplitInput{}, err
		}
		in.SourceID = id
	}
	for i, p := range req.GetParts() {
		field := "parts[" + strconv.Itoa(i) + "]"
		amt, err := pmoney.FromProto(p.GetAmount())
		if err != nil {
			return SplitInput{}, apperr.Under(field+".amount", err)
		}
		sp := SplitPart{Category: strings.TrimSpace(p.GetCategory()), Amount: amt.Amount, TaxTag: TaxTag(p.GetTaxTag()),
			Remainder: p.GetRemainder(), Label: p.GetLabel(), ItemIndex: -1}
		if p.PersonId != nil {
			if sp.PersonID, err = parseID(field+".person_id", p.GetPersonId()); err != nil {
				return SplitInput{}, err
			}
		}
		if p.ItemIndex != nil {
			sp.ItemIndex = int(p.GetItemIndex())
		}
		in.Parts = append(in.Parts, sp)
	}
	return in, nil
}

// SetTransactionSplit implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) SetTransactionSplit(ctx context.Context, req *financev1.SetTransactionSplitRequest) (*financev1.SetTransactionSplitResponse, error) {
	ts, err := s.splitCall(ctx, req.GetId(), func(sc scope.Scope, su SplitUseCases, id uuid.UUID) (TxSplit, error) {
		in, err := splitInputOf(req)
		if err != nil {
			return TxSplit{}, err
		}
		return su.SetTransactionSplit(ctx, sc, id, in)
	})
	if err != nil {
		return nil, err
	}
	return &financev1.SetTransactionSplitResponse{Split: ts}, nil
}

// DeleteTransactionSplit implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) DeleteTransactionSplit(ctx context.Context, req *financev1.DeleteTransactionSplitRequest) (*financev1.DeleteTransactionSplitResponse, error) {
	ts, err := s.splitCall(ctx, req.GetId(), func(sc scope.Scope, su SplitUseCases, id uuid.UUID) (TxSplit, error) {
		return su.DeleteTransactionSplit(ctx, sc, id)
	})
	if err != nil {
		return nil, err
	}
	return &financev1.DeleteTransactionSplitResponse{Split: ts}, nil
}

// ShareTransactionSplitLabels implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) ShareTransactionSplitLabels(ctx context.Context, req *financev1.ShareTransactionSplitLabelsRequest) (*financev1.ShareTransactionSplitLabelsResponse, error) {
	ts, err := s.splitCall(ctx, req.GetId(), func(sc scope.Scope, su SplitUseCases, id uuid.UUID) (TxSplit, error) {
		return su.ShareSplitLabels(ctx, sc, id, req.GetShared())
	})
	if err != nil {
		return nil, err
	}
	return &financev1.ShareTransactionSplitLabelsResponse{Split: ts}, nil
}

// reconRPC is call with the reconciliation use cases.
func reconRPC[R any](ctx context.Context, s *RPCServer, fn func(sc scope.Scope, rc ReconcileUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		if s.srv.recon == nil {
			var zero R
			return zero, ErrNotFound
		}
		return fn(sc, s.srv.recon)
	})
}

// lockCall is reconRPC for the booking lock operations.
func (s *RPCServer) lockCall(ctx context.Context, rawID string, fn func(sc scope.Scope, rc ReconcileUseCases, id uuid.UUID) (TxLock, error)) (*financev1.TxLock, error) {
	return reconRPC(ctx, s, func(sc scope.Scope, rc ReconcileUseCases) (*financev1.TxLock, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			return nil, err
		}
		l, err := fn(sc, rc, id)
		if err != nil {
			return nil, err
		}
		return txLockToProto(l), nil
	})
}

// GetTransactionLock implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) GetTransactionLock(ctx context.Context, req *financev1.GetTransactionLockRequest) (*financev1.GetTransactionLockResponse, error) {
	l, err := s.lockCall(ctx, req.GetId(), func(sc scope.Scope, rc ReconcileUseCases, id uuid.UUID) (TxLock, error) {
		return rc.TransactionLock(ctx, sc, id)
	})
	if err != nil {
		return nil, err
	}
	return &financev1.GetTransactionLockResponse{Lock: l}, nil
}

// UnlockTransaction implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) UnlockTransaction(ctx context.Context, req *financev1.UnlockTransactionRequest) (*financev1.UnlockTransactionResponse, error) {
	l, err := s.lockCall(ctx, req.GetId(), func(sc scope.Scope, rc ReconcileUseCases, id uuid.UUID) (TxLock, error) {
		return rc.UnlockTransaction(ctx, sc, id, req.GetReason())
	})
	if err != nil {
		return nil, err
	}
	return &financev1.UnlockTransactionResponse{Lock: l}, nil
}

// RelockTransaction implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) RelockTransaction(ctx context.Context, req *financev1.RelockTransactionRequest) (*financev1.RelockTransactionResponse, error) {
	l, err := s.lockCall(ctx, req.GetId(), func(sc scope.Scope, rc ReconcileUseCases, id uuid.UUID) (TxLock, error) {
		return rc.RelockTransaction(ctx, sc, id)
	})
	if err != nil {
		return nil, err
	}
	return &financev1.RelockTransactionResponse{Lock: l}, nil
}

// ListReconciliations implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) ListReconciliations(ctx context.Context, req *financev1.ListReconciliationsRequest) (*financev1.ListReconciliationsResponse, error) {
	return reconRPC(ctx, s, func(sc scope.Scope, rc ReconcileUseCases) (*financev1.ListReconciliationsResponse, error) {
		acct, err := parseOptionalID("account_id", req.AccountId)
		if err != nil {
			return nil, err
		}
		rs, err := rc.List(ctx, sc, acct, int(req.GetLimit()))
		if err != nil {
			return nil, err
		}
		out := &financev1.ListReconciliationsResponse{Reconciliations: make([]*financev1.Reconciliation, len(rs))}
		for i, r := range rs {
			out.Reconciliations[i] = reconciliationToProto(r)
		}
		return out, nil
	})
}

// ReconcileAccount implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) ReconcileAccount(ctx context.Context, req *financev1.ReconcileAccountRequest) (*financev1.ReconcileAccountResponse, error) {
	return reconRPC(ctx, s, func(sc scope.Scope, rc ReconcileUseCases) (*financev1.ReconcileAccountResponse, error) {
		acct, err := parseID("account_id", req.GetAccountId())
		if err != nil {
			return nil, err
		}
		asOf, err := clock.ParseDate(req.GetAsOf())
		if err != nil {
			return nil, apperr.Under("as_of", err)
		}
		bal, err := pmoney.FromProto(req.GetStatementBalance())
		if err != nil {
			return nil, apperr.Under("statement_balance", err)
		}
		in := ReconcileInput{AccountID: acct, AsOf: asOf, Statement: bal.Amount, Note: req.GetNote()}
		if in.ImportID, err = parseOptionalID("import_id", req.ImportId); err != nil {
			return nil, err
		}
		r, err := rc.Reconcile(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &financev1.ReconcileAccountResponse{Reconciliation: reconciliationToProto(r)}, nil
	})
}

// ReconcileSuggestion implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) ReconcileSuggestion(ctx context.Context, req *financev1.ReconcileSuggestionRequest) (*financev1.ReconcileSuggestionResponse, error) {
	return reconRPC(ctx, s, func(sc scope.Scope, rc ReconcileUseCases) (*financev1.ReconcileSuggestionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		sg, err := rc.Suggest(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &financev1.ReconcileSuggestionResponse{AccountId: sg.AccountID.String(), AsOf: clock.FormatDate(sg.AsOf),
			Statement: optionalMoney(sg.Statement, sg.Currency), Source: optionalEnum[financev1.BalanceSource](sg.Source),
			ImportId: optionalUUID(sg.ImportID), Computed: moneyOf(sg.Computed, sg.Currency),
			Basis: enumOf[financev1.ReconciliationBasis](sg.Basis), Bookings: int32(sg.Bookings), LockedThrough: optionalDay(sg.LockedThrough)}
		if sg.Last != nil {
			out.Last = reconciliationToProto(*sg.Last)
		}
		return out, nil
	})
}

// UnlockReconciliation implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) UnlockReconciliation(ctx context.Context, req *financev1.UnlockReconciliationRequest) (*financev1.UnlockReconciliationResponse, error) {
	return reconRPC(ctx, s, func(sc scope.Scope, rc ReconcileUseCases) (*financev1.UnlockReconciliationResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		r, err := rc.Unlock(ctx, sc, id, req.GetReason())
		if err != nil {
			return nil, err
		}
		return &financev1.UnlockReconciliationResponse{Reconciliation: reconciliationToProto(r)}, nil
	})
}

// SetTransactionHidden implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) SetTransactionHidden(ctx context.Context, req *financev1.SetTransactionHiddenRequest) (*financev1.SetTransactionHiddenResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.SetTransactionHiddenResponse, error) {
		if s.srv.hides == nil {
			return nil, ErrNotFound
		}
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		members, err := parseIDs("hidden_from", req.GetHiddenFrom())
		if err != nil {
			return nil, err
		}
		var t Transaction
		if req.GetHidden() && len(members) > 0 {
			t, err = s.srv.hides.SetTransactionHiddenFrom(ctx, sc, id, members)
		} else {
			t, err = s.srv.hides.SetTransactionHidden(ctx, sc, id, req.GetHidden())
		}
		if err != nil {
			return nil, err
		}
		return &financev1.SetTransactionHiddenResponse{Transaction: txToProto(t, sc)}, nil
	})
}

// ListHideRules implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) ListHideRules(ctx context.Context, _ *financev1.ListHideRulesRequest) (*financev1.ListHideRulesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.ListHideRulesResponse, error) {
		if s.srv.hides == nil {
			return nil, ErrNotFound
		}
		rules, err := s.srv.hides.ListHideRules(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &financev1.ListHideRulesResponse{Rules: make([]*financev1.HideRule, 0, len(rules))}
		for _, r := range rules {
			out.Rules = append(out.Rules, hideRuleToProto(r))
		}
		return out, nil
	})
}

// CreateHideRule implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) CreateHideRule(ctx context.Context, req *financev1.CreateHideRuleRequest) (*financev1.CreateHideRuleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.CreateHideRuleResponse, error) {
		if s.srv.hides == nil {
			return nil, ErrNotFound
		}
		from, err := parseOptionalID("transaction_id", req.TransactionId)
		if err != nil {
			return nil, err
		}
		members, err := parseIDs("hidden_from", req.GetHiddenFrom())
		if err != nil {
			return nil, err
		}
		in := HideRuleInput{FromTransaction: from, Value: req.GetValue(), Label: req.GetLabel(), HiddenFrom: members}
		if from == nil {
			if req.GetField() == financev1.HideRuleField_HIDE_RULE_FIELD_UNSPECIFIED {
				return nil, apperr.Field("field", "enum.not_in", "a field or a transaction is required")
			}
			if req.GetValue() == "" {
				return nil, apperr.Field("value", "required", "a value or a transaction is required")
			}
			in.Field = HideRuleField(protoconv.Short(req.GetField()))
			if req.GetOp() != financev1.HideRuleOp_HIDE_RULE_OP_UNSPECIFIED {
				in.Op = HideRuleOp(protoconv.Short(req.GetOp()))
			}
		}
		r, n, err := s.srv.hides.CreateHideRule(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &financev1.CreateHideRuleResponse{Rule: hideRuleToProto(r), Hidden: int32(n)}, nil
	})
}

// DeleteHideRule implements financev1connect.TransactionServiceHandler.
func (s *RPCServer) DeleteHideRule(ctx context.Context, req *financev1.DeleteHideRuleRequest) (*financev1.DeleteHideRuleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.DeleteHideRuleResponse, error) {
		if s.srv.hides == nil {
			return nil, ErrNotFound
		}
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		n, err := s.srv.hides.DeleteHideRule(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.DeleteHideRuleResponse{Shown: int32(n)}, nil
	})
}
