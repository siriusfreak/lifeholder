package cash

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/cash/api"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Server implements the generated strict server.
type Server struct{ svc *Service }

var _ api.StrictServerInterface = (*Server)(nil)

func problem(err error) (int, apicommon.Problem, bool) {
	switch {
	case errors.Is(err, scope.ErrMissing):
		return http.StatusUnauthorized, apicommon.NewProblem(http.StatusUnauthorized, "unauthenticated", ""), true
	case errors.Is(err, finport.ErrCashNotFound):
		return http.StatusNotFound, apicommon.NewProblem(http.StatusNotFound, "not_found", ""), true
	case errors.Is(err, finport.ErrCashForbidden):
		return http.StatusForbidden, apicommon.NewProblem(http.StatusForbidden, "forbidden", ""), true
	case errors.Is(err, finport.ErrCashSpouseEntries):
		return http.StatusConflict, apicommon.NewProblem(http.StatusConflict, "spouse_entries", err.Error()), true
	case errors.Is(err, finport.ErrCashInvalid):
		return http.StatusBadRequest, apicommon.NewProblem(http.StatusBadRequest, "bad_request", err.Error()), true
	}
	return 0, apicommon.Problem{}, false
}

func money(d decimal.Decimal, currency string) apicommon.Money {
	if currency == "" {
		currency = "EUR"
	}
	return apicommon.Money{Amount: d.StringFixed(2), Currency: currency}
}

func vis(shared bool) apicommon.Visibility {
	if shared {
		return apicommon.Visibility(scope.Household)
	}
	return apicommon.Visibility(scope.Private)
}

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func count(c finport.CashCount, cur string, me uuid.UUID) api.Count {
	return api.Count{Id: c.ID, CountedOn: date(c.CountedOn), Counted: money(c.Counted, cur), Expected: money(c.Expected, cur),
		Difference: money(c.Difference, cur), AdjustmentId: c.Adjustment, IsMine: c.OwnerID == me}
}

func wallet(w finport.CashWallet, me uuid.UUID) api.Wallet {
	out := api.Wallet{Id: w.ID, Name: w.Name, Balance: money(w.Balance, w.Currency), MonthIn: money(w.MonthIn, w.Currency),
		MonthOut: money(w.MonthOut, w.Currency), Entries: w.Entries, Visibility: vis(w.Shared), IsMine: w.OwnerID == me,
		Feeds: w.Feeds, OtherEntries: w.OtherEntries}
	if w.FeedSince != nil {
		d := date(*w.FeedSince)
		out.FeedSince = &d
	}
	if w.LastCount != nil {
		c := count(*w.LastCount, w.Currency, me)
		out.LastCount = &c
	}
	return out
}

func entry(e finport.CashEntry, me uuid.UUID) api.Entry {
	out := api.Entry{Id: e.ID, WalletId: e.WalletID, WalletName: e.WalletName, Kind: api.EntryKind(e.Kind), Date: date(e.Date),
		Amount: money(e.Amount, e.Currency), Category: e.CategoryKey, Note: e.Note, Visibility: vis(e.Shared),
		IsMine: e.OwnerID == me, CreatedAt: e.CreatedAt, BankTransactionId: e.BankTxID, ReceiptDocuments: e.ReceiptDocs,
		ReceiptPending: e.ReceiptPending, Cash35a: e.Cash35a}
	if e.TaxTag != "" {
		t := e.TaxTag
		out.TaxTag = &t
	}
	if e.BankAccount != "" {
		a := e.BankAccount
		out.BankAccount = &a
	}
	if out.ReceiptDocuments == nil {
		out.ReceiptDocuments = []uuid.UUID{}
	}
	return out
}

// GetCashOverview implements api.StrictServerInterface.
func (s *Server) GetCashOverview(ctx context.Context, _ api.GetCashOverviewRequestObject) (api.GetCashOverviewResponseObject, error) {
	fail := func(err error) (api.GetCashOverviewResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.GetCashOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	o, err := s.svc.Overview(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := api.GetCashOverview200JSONResponse{Wallets: make([]api.Wallet, len(o.Wallets)),
		RecentCategories: o.RecentCategories, UnrecordedReceipts: make([]api.CashReceipt, len(o.Unrecorded))}
	if out.RecentCategories == nil {
		out.RecentCategories = []string{}
	}
	for i, w := range o.Wallets {
		out.Wallets[i] = wallet(w, sc.UserID)
	}
	for i, r := range o.Unrecorded {
		out.UnrecordedReceipts[i] = api.CashReceipt{Id: r.ID, Source: api.CashReceiptSource(r.Source), Merchant: r.Merchant,
			Total: money(r.Total, r.Currency), Date: date(r.Date)}
	}
	return out, nil
}

// CreateCashWallet implements api.StrictServerInterface.
func (s *Server) CreateCashWallet(ctx context.Context, req api.CreateCashWalletRequestObject) (api.CreateCashWalletResponseObject, error) {
	fail := func(err error) (api.CreateCashWalletResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.CreateCashWalletdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	b := req.Body
	in := finport.CashWalletInput{Name: b.Name, Shared: b.Shared != nil && *b.Shared, Feed: b.Feed != nil && *b.Feed}
	if b.Opening != nil {
		if in.Opening, err = ParseAmount(*b.Opening); err != nil {
			return fail(err)
		}
	}
	if b.FeedSince != nil {
		t := b.FeedSince.Time
		in.FeedSince = &t
	}
	w, err := s.svc.Book().CreateCashWallet(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	return api.CreateCashWallet201JSONResponse(wallet(w, sc.UserID)), nil
}

// UpdateCashWallet implements api.StrictServerInterface.
func (s *Server) UpdateCashWallet(ctx context.Context, req api.UpdateCashWalletRequestObject) (api.UpdateCashWalletResponseObject, error) {
	fail := func(err error) (api.UpdateCashWalletResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.UpdateCashWalletdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	b := req.Body
	p := finport.CashWalletPatch{Name: b.Name, Shared: b.Shared, Feed: b.Feed}
	if b.FeedSince != nil {
		t := b.FeedSince.Time
		p.FeedSince = &t
	}
	w, err := s.svc.Book().UpdateCashWallet(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateCashWallet200JSONResponse(wallet(w, sc.UserID)), nil
}

// DeleteCashWallet implements api.StrictServerInterface.
func (s *Server) DeleteCashWallet(ctx context.Context, req api.DeleteCashWalletRequestObject) (api.DeleteCashWalletResponseObject, error) {
	fail := func(err error) (api.DeleteCashWalletResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.DeleteCashWalletdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.svc.Book().DeleteCashWallet(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteCashWallet204Response{}, nil
}

// ListCashCounts implements api.StrictServerInterface.
func (s *Server) ListCashCounts(ctx context.Context, req api.ListCashCountsRequestObject) (api.ListCashCountsResponseObject, error) {
	fail := func(err error) (api.ListCashCountsResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.ListCashCountsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	cs, err := s.svc.Book().CashCounts(ctx, sc, req.Id, 50)
	if err != nil {
		return fail(err)
	}
	out := api.ListCashCounts200JSONResponse{Items: make([]api.Count, len(cs))}
	for i, c := range cs {
		out.Items[i] = count(c, "EUR", sc.UserID)
	}
	return out, nil
}

// CountCash implements api.StrictServerInterface.
func (s *Server) CountCash(ctx context.Context, req api.CountCashRequestObject) (api.CountCashResponseObject, error) {
	fail := func(err error) (api.CountCashResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.CountCashdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	counted, err := ParseAmount(req.Body.Counted)
	if err != nil {
		return fail(err)
	}
	c, err := s.svc.Book().CountCash(ctx, sc, req.Id, counted)
	if err != nil {
		return fail(err)
	}
	return api.CountCash201JSONResponse(count(c, "EUR", sc.UserID)), nil
}

// ListCashEntries implements api.StrictServerInterface.
func (s *Server) ListCashEntries(ctx context.Context, req api.ListCashEntriesRequestObject) (api.ListCashEntriesResponseObject, error) {
	fail := func(err error) (api.ListCashEntriesResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.ListCashEntriesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	f := finport.CashEntryFilter{}
	q := req.Params
	if q.Wallet != nil {
		f.WalletID = *q.Wallet
	}
	if q.From != nil {
		f.From = q.From.Time
	}
	if q.To != nil {
		f.To = q.To.Time
	}
	if q.Limit != nil {
		f.Limit = *q.Limit
	}
	es, err := s.svc.Book().CashEntries(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListCashEntries200JSONResponse{Items: make([]api.Entry, len(es))}
	for i, e := range es {
		out.Items[i] = entry(e, sc.UserID)
	}
	return out, nil
}

// CreateCashEntry implements api.StrictServerInterface.
func (s *Server) CreateCashEntry(ctx context.Context, req api.CreateCashEntryRequestObject) (api.CreateCashEntryResponseObject, error) {
	fail := func(err error) (api.CreateCashEntryResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.CreateCashEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	b := req.Body
	amount, err := ParseAmount(b.Amount)
	if err != nil {
		return fail(err)
	}
	in := finport.CashEntryInput{WalletID: b.WalletId, Amount: amount, CategoryKey: b.Category,
		Inflow: b.Inflow != nil && *b.Inflow, ReceiptDocID: b.ReceiptDocumentId, ReceiptMailID: b.ReceiptMailId}
	if b.ClientId != nil {
		in.ClientID = *b.ClientId
	}
	if b.Date != nil {
		in.Date = b.Date.Time
	}
	if b.Note != nil {
		in.Note = *b.Note
	}
	e, created, err := s.svc.AddEntry(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	if created {
		return api.CreateCashEntry201JSONResponse(entry(e, sc.UserID)), nil
	}
	return api.CreateCashEntry200JSONResponse(entry(e, sc.UserID)), nil
}

// UpdateCashEntry implements api.StrictServerInterface.
func (s *Server) UpdateCashEntry(ctx context.Context, req api.UpdateCashEntryRequestObject) (api.UpdateCashEntryResponseObject, error) {
	fail := func(err error) (api.UpdateCashEntryResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.UpdateCashEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	b := req.Body
	p := finport.CashEntryPatch{Inflow: b.Inflow, CategoryKey: b.Category, Note: b.Note}
	if b.Amount != nil {
		a, err := ParseAmount(*b.Amount)
		if err != nil {
			return fail(err)
		}
		p.Amount = &a
	}
	if b.Date != nil {
		t := b.Date.Time
		p.Date = &t
	}
	e, err := s.svc.Book().UpdateCashEntry(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateCashEntry200JSONResponse(entry(e, sc.UserID)), nil
}

// DeleteCashEntry implements api.StrictServerInterface.
func (s *Server) DeleteCashEntry(ctx context.Context, req api.DeleteCashEntryRequestObject) (api.DeleteCashEntryResponseObject, error) {
	fail := func(err error) (api.DeleteCashEntryResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.DeleteCashEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.svc.Book().DeleteCashEntry(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteCashEntry204Response{}, nil
}

// ListCashWithdrawals implements api.StrictServerInterface.
func (s *Server) ListCashWithdrawals(ctx context.Context, req api.ListCashWithdrawalsRequestObject) (api.ListCashWithdrawalsResponseObject, error) {
	fail := func(err error) (api.ListCashWithdrawalsResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.ListCashWithdrawalsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var since *time.Time
	if req.Params.Since != nil {
		t := req.Params.Since.Time
		since = &t
	}
	ws, err := s.svc.Withdrawals(ctx, sc, since)
	if err != nil {
		return fail(err)
	}
	out := api.ListCashWithdrawals200JSONResponse{Items: make([]api.Withdrawal, len(ws))}
	for i, w := range ws {
		item := api.Withdrawal{TransactionId: w.TxID, AccountName: w.AccountName, Date: date(w.Date),
			Amount: money(w.Amount, w.Currency), Name: w.Name, Visibility: vis(w.Shared), IsMine: w.OwnerID == sc.UserID,
			WalletId: w.WalletID, Skipped: w.Skipped, Linkable: w.Linkable}
		if w.WalletName != "" {
			n := w.WalletName
			item.WalletName = &n
		}
		out.Items[i] = item
	}
	return out, nil
}

// LinkCashWithdrawal implements api.StrictServerInterface.
func (s *Server) LinkCashWithdrawal(ctx context.Context, req api.LinkCashWithdrawalRequestObject) (api.LinkCashWithdrawalResponseObject, error) {
	fail := func(err error) (api.LinkCashWithdrawalResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.LinkCashWithdrawaldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.svc.Book().LinkCashWithdrawal(ctx, sc, req.Id, req.Body.WalletId); err != nil {
		return fail(err)
	}
	return api.LinkCashWithdrawal204Response{}, nil
}

// UnlinkCashWithdrawal implements api.StrictServerInterface.
func (s *Server) UnlinkCashWithdrawal(ctx context.Context, req api.UnlinkCashWithdrawalRequestObject) (api.UnlinkCashWithdrawalResponseObject, error) {
	fail := func(err error) (api.UnlinkCashWithdrawalResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.UnlinkCashWithdrawaldefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.svc.Book().UnlinkCashWithdrawal(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.UnlinkCashWithdrawal204Response{}, nil
}
