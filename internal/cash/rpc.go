package cash

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	cashv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/cash/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/cash/v1/cashv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.cash.v1.CashService for the web app (ARCH-V2 §7.3, Этап 3): the same
// use cases as the REST Server (the cash book of finance, the module's input checks), which stays
// until the web app has moved over. Request shapes are protovalidate's; amounts a person types are
// read by ParseAmount as REST reads them.
type RPCServer struct{ svc *Service }

var _ cashv1connect.CashServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(svc *Service) *RPCServer { return &RPCServer{svc: svc} }

// Register adds CashService to s.
func (s *RPCServer) Register(server *connect.Server) {
	cashv1connect.RegisterCashServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, finport.ErrCashNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, finport.ErrCashForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_FORBIDDEN, "").WithCause(err)
	case errors.Is(err, finport.ErrCashSpouseEntries):
		return apperr.New(commonv1.AppError_APP_ERROR_SPOUSE_ENTRIES, err.Error()).WithCause(err)
	case errors.Is(err, finport.ErrCashInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return err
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

func moneyOf(d decimal.Decimal, currency string) *commonv1.Money {
	if currency == "" {
		currency = "EUR"
	}
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func visOf(shared bool) commonv1.Visibility {
	if shared {
		return scope.VisibilityToProto(scope.Household)
	}
	return scope.VisibilityToProto(scope.Private)
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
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

func countToProto(c finport.CashCount, cur string, me uuid.UUID) *cashv1.Count {
	return &cashv1.Count{Id: c.ID.String(), CountedOn: clock.FormatDate(c.CountedOn), Counted: moneyOf(c.Counted, cur),
		Expected: moneyOf(c.Expected, cur), Difference: moneyOf(c.Difference, cur), AdjustmentId: optionalUUID(c.Adjustment),
		IsMine: c.OwnerID == me}
}

func walletToProto(w finport.CashWallet, me uuid.UUID) *cashv1.Wallet {
	out := &cashv1.Wallet{Id: w.ID.String(), Name: w.Name, Balance: moneyOf(w.Balance, w.Currency), MonthIn: moneyOf(w.MonthIn, w.Currency),
		MonthOut: moneyOf(w.MonthOut, w.Currency), Entries: int32(w.Entries), Visibility: visOf(w.Shared), IsMine: w.OwnerID == me,
		Feeds: w.Feeds, FeedSince: optionalDay(w.FeedSince), OtherEntries: w.OtherEntries}
	if w.LastCount != nil {
		out.LastCount = countToProto(*w.LastCount, w.Currency, me)
	}
	return out
}

func entryToProto(e finport.CashEntry, me uuid.UUID) *cashv1.Entry {
	out := &cashv1.Entry{Id: e.ID.String(), WalletId: e.WalletID.String(), WalletName: e.WalletName,
		Kind: protoconv.Of[cashv1.EntryKind](string(e.Kind)), Date: clock.FormatDate(e.Date), Amount: moneyOf(e.Amount, e.Currency),
		Category: e.CategoryKey, TaxTag: optional(e.TaxTag), Note: e.Note, Visibility: visOf(e.Shared), IsMine: e.OwnerID == me,
		CreatedAt: timestamppb.New(e.CreatedAt), BankTransactionId: optionalUUID(e.BankTxID), BankAccount: optional(e.BankAccount),
		ReceiptDocuments: make([]string, len(e.ReceiptDocs)), ReceiptPending: e.ReceiptPending, Cash_35A: e.Cash35a}
	for i, d := range e.ReceiptDocs {
		out.ReceiptDocuments[i] = d.String()
	}
	return out
}

// GetCashOverview implements cashv1connect.CashServiceHandler.
func (s *RPCServer) GetCashOverview(ctx context.Context, _ *cashv1.GetCashOverviewRequest) (*cashv1.GetCashOverviewResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.GetCashOverviewResponse, error) {
		o, err := s.svc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &cashv1.GetCashOverviewResponse{Wallets: make([]*cashv1.Wallet, len(o.Wallets)), RecentCategories: o.RecentCategories,
			UnrecordedReceipts: make([]*cashv1.CashReceipt, len(o.Unrecorded))}
		for i, w := range o.Wallets {
			out.Wallets[i] = walletToProto(w, sc.UserID)
		}
		for i, r := range o.Unrecorded {
			out.UnrecordedReceipts[i] = &cashv1.CashReceipt{Id: r.ID.String(), Source: protoconv.Of[cashv1.CashReceiptSource](r.Source),
				Merchant: r.Merchant, Total: moneyOf(r.Total, r.Currency), Date: clock.FormatDate(r.Date)}
		}
		return out, nil
	})
}

// CreateCashWallet implements cashv1connect.CashServiceHandler.
func (s *RPCServer) CreateCashWallet(ctx context.Context, req *cashv1.CreateCashWalletRequest) (*cashv1.CreateCashWalletResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.CreateCashWalletResponse, error) {
		in := finport.CashWalletInput{Name: req.GetName(), Shared: req.GetShared(), Feed: req.GetFeed()}
		var err error
		if req.Opening != nil {
			if in.Opening, err = ParseAmount(req.GetOpening()); err != nil {
				return nil, err
			}
		}
		if in.FeedSince, err = parseOptionalDay("feed_since", req.FeedSince); err != nil {
			return nil, err
		}
		w, err := s.svc.Book().CreateCashWallet(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &cashv1.CreateCashWalletResponse{Wallet: walletToProto(w, sc.UserID)}, nil
	})
}

// UpdateCashWallet implements cashv1connect.CashServiceHandler.
func (s *RPCServer) UpdateCashWallet(ctx context.Context, req *cashv1.UpdateCashWalletRequest) (*cashv1.UpdateCashWalletResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.UpdateCashWalletResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := finport.CashWalletPatch{Name: req.Name, Shared: req.Shared, Feed: req.Feed}
		if p.FeedSince, err = parseOptionalDay("feed_since", req.FeedSince); err != nil {
			return nil, err
		}
		w, err := s.svc.Book().UpdateCashWallet(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &cashv1.UpdateCashWalletResponse{Wallet: walletToProto(w, sc.UserID)}, nil
	})
}

// DeleteCashWallet implements cashv1connect.CashServiceHandler.
func (s *RPCServer) DeleteCashWallet(ctx context.Context, req *cashv1.DeleteCashWalletRequest) (*cashv1.DeleteCashWalletResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.DeleteCashWalletResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &cashv1.DeleteCashWalletResponse{}, s.svc.Book().DeleteCashWallet(ctx, sc, id)
	})
}

// ListCashCounts implements cashv1connect.CashServiceHandler.
func (s *RPCServer) ListCashCounts(ctx context.Context, req *cashv1.ListCashCountsRequest) (*cashv1.ListCashCountsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.ListCashCountsResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		cs, err := s.svc.Book().CashCounts(ctx, sc, id, 50)
		if err != nil {
			return nil, err
		}
		out := &cashv1.ListCashCountsResponse{Items: make([]*cashv1.Count, len(cs))}
		for i, c := range cs {
			out.Items[i] = countToProto(c, "EUR", sc.UserID)
		}
		return out, nil
	})
}

// CountCash implements cashv1connect.CashServiceHandler.
func (s *RPCServer) CountCash(ctx context.Context, req *cashv1.CountCashRequest) (*cashv1.CountCashResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.CountCashResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		counted, err := ParseAmount(req.GetCounted())
		if err != nil {
			return nil, err
		}
		c, err := s.svc.Book().CountCash(ctx, sc, id, counted)
		if err != nil {
			return nil, err
		}
		return &cashv1.CountCashResponse{Count: countToProto(c, "EUR", sc.UserID)}, nil
	})
}

// ListCashEntries implements cashv1connect.CashServiceHandler.
func (s *RPCServer) ListCashEntries(ctx context.Context, req *cashv1.ListCashEntriesRequest) (*cashv1.ListCashEntriesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.ListCashEntriesResponse, error) {
		var f finport.CashEntryFilter
		wallet, err := parseOptionalID("wallet", req.Wallet)
		if err != nil {
			return nil, err
		}
		if wallet != nil {
			f.WalletID = *wallet
		}
		from, err := parseOptionalDay("from", req.From)
		if err != nil {
			return nil, err
		}
		to, err := parseOptionalDay("to", req.To)
		if err != nil {
			return nil, err
		}
		if from != nil {
			f.From = *from
		}
		if to != nil {
			f.To = *to
		}
		f.Limit = int(req.GetLimit())
		es, err := s.svc.Book().CashEntries(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		out := &cashv1.ListCashEntriesResponse{Items: make([]*cashv1.Entry, len(es))}
		for i, e := range es {
			out.Items[i] = entryToProto(e, sc.UserID)
		}
		return out, nil
	})
}

// CreateCashEntry implements cashv1connect.CashServiceHandler.
func (s *RPCServer) CreateCashEntry(ctx context.Context, req *cashv1.CreateCashEntryRequest) (*cashv1.CreateCashEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.CreateCashEntryResponse, error) {
		wallet, err := parseID("wallet_id", req.GetWalletId())
		if err != nil {
			return nil, err
		}
		amount, err := ParseAmount(req.GetAmount())
		if err != nil {
			return nil, err
		}
		in := finport.CashEntryInput{ClientID: req.GetClientId(), WalletID: wallet, Amount: amount, CategoryKey: req.GetCategory(),
			Inflow: req.GetInflow(), Note: req.GetNote()}
		if in.ReceiptDocID, err = parseOptionalID("receipt_document_id", req.ReceiptDocumentId); err != nil {
			return nil, err
		}
		if in.ReceiptMailID, err = parseOptionalID("receipt_mail_id", req.ReceiptMailId); err != nil {
			return nil, err
		}
		day, err := parseOptionalDay("date", req.Date)
		if err != nil {
			return nil, err
		}
		if day != nil {
			in.Date = *day
		}
		e, created, err := s.svc.AddEntry(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &cashv1.CreateCashEntryResponse{Entry: entryToProto(e, sc.UserID), Created: created}, nil
	})
}

// UpdateCashEntry implements cashv1connect.CashServiceHandler.
func (s *RPCServer) UpdateCashEntry(ctx context.Context, req *cashv1.UpdateCashEntryRequest) (*cashv1.UpdateCashEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.UpdateCashEntryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := finport.CashEntryPatch{Inflow: req.Inflow, CategoryKey: req.Category, Note: req.Note}
		if req.Amount != nil {
			a, err := ParseAmount(req.GetAmount())
			if err != nil {
				return nil, err
			}
			p.Amount = &a
		}
		if p.Date, err = parseOptionalDay("date", req.Date); err != nil {
			return nil, err
		}
		e, err := s.svc.Book().UpdateCashEntry(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &cashv1.UpdateCashEntryResponse{Entry: entryToProto(e, sc.UserID)}, nil
	})
}

// DeleteCashEntry implements cashv1connect.CashServiceHandler.
func (s *RPCServer) DeleteCashEntry(ctx context.Context, req *cashv1.DeleteCashEntryRequest) (*cashv1.DeleteCashEntryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.DeleteCashEntryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &cashv1.DeleteCashEntryResponse{}, s.svc.Book().DeleteCashEntry(ctx, sc, id)
	})
}

// ListCashWithdrawals implements cashv1connect.CashServiceHandler.
func (s *RPCServer) ListCashWithdrawals(ctx context.Context, req *cashv1.ListCashWithdrawalsRequest) (*cashv1.ListCashWithdrawalsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.ListCashWithdrawalsResponse, error) {
		since, err := parseOptionalDay("since", req.Since)
		if err != nil {
			return nil, err
		}
		ws, err := s.svc.Withdrawals(ctx, sc, since)
		if err != nil {
			return nil, err
		}
		out := &cashv1.ListCashWithdrawalsResponse{Items: make([]*cashv1.Withdrawal, len(ws))}
		for i, w := range ws {
			out.Items[i] = &cashv1.Withdrawal{TransactionId: w.TxID.String(), AccountName: w.AccountName, Date: clock.FormatDate(w.Date),
				Amount: moneyOf(w.Amount, w.Currency), Name: w.Name, Visibility: visOf(w.Shared), IsMine: w.OwnerID == sc.UserID,
				WalletId: optionalUUID(w.WalletID), WalletName: optional(w.WalletName), Skipped: w.Skipped, Linkable: w.Linkable}
		}
		return out, nil
	})
}

// LinkCashWithdrawal implements cashv1connect.CashServiceHandler.
func (s *RPCServer) LinkCashWithdrawal(ctx context.Context, req *cashv1.LinkCashWithdrawalRequest) (*cashv1.LinkCashWithdrawalResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.LinkCashWithdrawalResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		wallet, err := parseID("wallet_id", req.GetWalletId())
		if err != nil {
			return nil, err
		}
		return &cashv1.LinkCashWithdrawalResponse{}, s.svc.Book().LinkCashWithdrawal(ctx, sc, id, wallet)
	})
}

// UnlinkCashWithdrawal implements cashv1connect.CashServiceHandler.
func (s *RPCServer) UnlinkCashWithdrawal(ctx context.Context, req *cashv1.UnlinkCashWithdrawalRequest) (*cashv1.UnlinkCashWithdrawalResponse, error) {
	return call(ctx, func(sc scope.Scope) (*cashv1.UnlinkCashWithdrawalResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &cashv1.UnlinkCashWithdrawalResponse{}, s.svc.Book().UnlinkCashWithdrawal(ctx, sc, id)
	})
}
