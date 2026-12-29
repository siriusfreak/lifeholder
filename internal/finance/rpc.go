package finance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.finance.v1 for the web app (ARCH-V2 §7.3, Этап 3): AccountService,
// TransactionService, CategoryService, SavedViewService, ReceiptService, LinkService,
// StoryService, ImportService and BankService over the same use cases as the REST
// Server, which it holds (one wiring for both APIs while /api/finance stays). Validation the REST
// adapter does by hand is protovalidate's here; everything else, the errors included, goes through
// the same code.
type RPCServer struct{ srv *Server }

var (
	_ financev1connect.AccountServiceHandler     = (*RPCServer)(nil)
	_ financev1connect.TransactionServiceHandler = (*RPCServer)(nil)
	_ financev1connect.CategoryServiceHandler    = (*RPCServer)(nil)
	_ financev1connect.SavedViewServiceHandler   = (*RPCServer)(nil)
)

// NewRPCServer builds the Connect adapter over the REST server's use cases.
func NewRPCServer(srv *Server) *RPCServer { return &RPCServer{srv: srv} }

// Register adds the services to s.
func (s *RPCServer) Register(server *connect.Server) {
	financev1connect.RegisterAccountServiceHandler(server, s)
	financev1connect.RegisterTransactionServiceHandler(server, s)
	financev1connect.RegisterCategoryServiceHandler(server, s)
	financev1connect.RegisterSavedViewServiceHandler(server, s)
	financev1connect.RegisterReceiptServiceHandler(server, s)
	financev1connect.RegisterLinkServiceHandler(server, s)
	financev1connect.RegisterStoryServiceHandler(server, s)
	financev1connect.RegisterImportServiceHandler(server, s)
	financev1connect.RegisterBankServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with (errProblem and
// the rule errors), so both APIs fail alike. Unknown errors stay as they are (internal, logged).
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := ruleProblem(err)
	if !ok {
		pr, ok = linkProblem(err)
	}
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
	if err != nil {
		var zero R
		return zero, rpcError(err)
	}
	r, err := fn(sc)
	if err != nil {
		var zero R
		return zero, rpcError(err)
	}
	return r, nil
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

func listScopeOf(v commonv1.ListScope) (ListScope, error) {
	ls, err := scope.ListScopeFromProto(v)
	if err != nil {
		return "", apperr.Under("scope", err)
	}
	if ls == "" {
		return ListAll, nil
	}
	return ListScope(ls), nil
}

func visibilityOf(field string, v *commonv1.Visibility) (*scope.Visibility, error) {
	if v == nil {
		return nil, nil
	}
	vis, err := scope.VisibilityFromProto(*v)
	if err != nil {
		return nil, apperr.Under(field, err)
	}
	return &vis, nil
}

func taxTagOf(t *financev1.TaxTag) *TaxTag {
	if t == nil {
		return nil
	}
	tag := TaxTag(protoconv.Short(*t))
	return &tag
}

// ---- AccountService ----

// ListAccounts implements financev1connect.AccountServiceHandler.
func (s *RPCServer) ListAccounts(ctx context.Context, req *financev1.ListAccountsRequest) (*financev1.ListAccountsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.ListAccountsResponse, error) {
		ls, err := listScopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		accts, err := s.srv.uc.ListAccounts(ctx, sc, ls)
		if err != nil {
			return nil, err
		}
		out := &financev1.ListAccountsResponse{Accounts: make([]*financev1.Account, len(accts))}
		for i, a := range accts {
			out.Accounts[i] = accountToProto(a, sc)
		}
		return out, nil
	})
}

// UpdateAccount implements financev1connect.AccountServiceHandler.
func (s *RPCServer) UpdateAccount(ctx context.Context, req *financev1.UpdateAccountRequest) (*financev1.UpdateAccountResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.UpdateAccountResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := AccountPatch{Name: req.Name}
		if p.Visibility, err = visibilityOf("visibility", req.Visibility); err != nil {
			return nil, err
		}
		if req.Kind != nil {
			k := AccountKind(protoconv.Short(req.GetKind()))
			p.Kind = &k
		}
		a, err := s.srv.uc.UpdateAccount(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &financev1.UpdateAccountResponse{Account: accountToProto(a, sc)}, nil
	})
}

// DeleteAccount implements financev1connect.AccountServiceHandler.
func (s *RPCServer) DeleteAccount(ctx context.Context, req *financev1.DeleteAccountRequest) (*financev1.DeleteAccountResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.DeleteAccountResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &financev1.DeleteAccountResponse{}, s.srv.uc.DeleteAccount(ctx, sc, id)
	})
}

// rpcPSU is the person behind an RPC, as psuMiddleware takes it from a REST request: their address
// (httpx.ClientIP: behind TRUSTED_PROXIES, from X-Forwarded-For) and the browser.
func rpcPSU(ctx context.Context) *PSU {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return nil
	}
	return &PSU{IP: httpx.ClientIPContext(ctx, info.PeerAddr), UserAgent: truncate(info.RequestHeader().Get("User-Agent"), 300)}
}

// SyncAccount implements financev1connect.AccountServiceHandler: the person is present, so the call
// carries their address and browser to the bank.
func (s *RPCServer) SyncAccount(ctx context.Context, req *financev1.SyncAccountRequest) (*financev1.SyncAccountResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.SyncAccountResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		res, err := s.srv.bank.Sync(ctx, sc, id, rpcPSU(ctx), false)
		if err != nil {
			return nil, err
		}
		return &financev1.SyncAccountResponse{Imported: int32(res.Imported), Duplicates: int32(res.Duplicates),
			SkippedOld: int32(res.SkippedOld)}, nil
	})
}

func (s *RPCServer) health() (HealthUseCases, error) {
	hu, ok := s.srv.uc.(HealthUseCases)
	if !ok {
		return nil, ErrNotFound
	}
	return hu, nil
}

// AcceptAccountBalance implements financev1connect.AccountServiceHandler.
func (s *RPCServer) AcceptAccountBalance(ctx context.Context, req *financev1.AcceptAccountBalanceRequest) (*financev1.AcceptAccountBalanceResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.AcceptAccountBalanceResponse, error) {
		hu, err := s.health()
		if err != nil {
			return nil, err
		}
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &financev1.AcceptAccountBalanceResponse{}, hu.AcceptBalance(ctx, sc, id)
	})
}

// DismissDebitAlert implements financev1connect.AccountServiceHandler.
func (s *RPCServer) DismissDebitAlert(ctx context.Context, req *financev1.DismissDebitAlertRequest) (*financev1.DismissDebitAlertResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.DismissDebitAlertResponse, error) {
		hu, err := s.health()
		if err != nil {
			return nil, err
		}
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &financev1.DismissDebitAlertResponse{}, hu.DismissDebitAlert(ctx, sc, id)
	})
}

// GetFeedHealth implements financev1connect.AccountServiceHandler.
func (s *RPCServer) GetFeedHealth(ctx context.Context, req *financev1.GetFeedHealthRequest) (*financev1.GetFeedHealthResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.GetFeedHealthResponse, error) {
		hu, err := s.health()
		if err != nil {
			return nil, err
		}
		hs, err := hu.FeedHealth(ctx, sc)
		if err != nil {
			return nil, err
		}
		ds, err := hu.DebitAlerts(ctx, sc, req.GetAll())
		if err != nil {
			return nil, err
		}
		out := &financev1.GetFeedHealthResponse{Accounts: make([]*financev1.AccountHealth, len(hs)),
			Debits: make([]*financev1.DebitAlert, len(ds))}
		for i, h := range hs {
			out.Accounts[i] = healthToProto(h, sc.UserID)
		}
		for i, d := range ds {
			out.Debits[i] = debitToProto(d, sc.UserID)
		}
		return out, nil
	})
}

// GetSummary implements financev1connect.AccountServiceHandler.
func (s *RPCServer) GetSummary(ctx context.Context, req *financev1.GetSummaryRequest) (*financev1.GetSummaryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.GetSummaryResponse, error) {
		ls, err := listScopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		f, err := parseOptionalDay("from", req.From)
		if err != nil {
			return nil, err
		}
		t, err := parseOptionalDay("to", req.To)
		if err != nil {
			return nil, err
		}
		sf := SummaryFilter{Category: req.GetCategory(), Query: req.GetQ()}
		if sf.AccountID, err = parseOptionalID("account_id", req.AccountId); err != nil {
			return nil, err
		}
		if req.TaxTag != nil {
			sf.TaxTag = TaxTag(protoconv.Short(req.GetTaxTag()))
		}
		from, to := s.srv.summaryPeriod(f, t)
		sum, err := s.srv.uc.Summary(ctx, sc, ls, from, to, sf)
		if err != nil {
			return nil, err
		}
		out := &financev1.GetSummaryResponse{From: clock.FormatDate(sum.From), To: clock.FormatDate(sum.To), Income: eurOf(sum.Income),
			Expenses: eurOf(sum.Expenses), Net: eurOf(sum.Income.Add(sum.Expenses)), Internal: eurOf(sum.Internal),
			Transactions: int32(sum.Transactions), Review: int32(sum.Review), TaxRelevant: int32(sum.TaxRelevant),
			ByCategory: make([]*financev1.CategoryTotal, len(sum.ByCategory))}
		for i, c := range sum.ByCategory {
			out.ByCategory[i] = &financev1.CategoryTotal{Category: c.Category, Amount: eurOf(c.Amount), Count: int32(c.Count)}
		}
		return out, nil
	})
}

// errBody is the REST adapters' «no body» answer for a request whose message is missing a part
// protovalidate requires (only reachable without the validate interceptor).
func errBody(what string) error { return fmt.Errorf("%w: %s", ErrInvalid, what) }
