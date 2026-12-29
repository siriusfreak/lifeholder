package finance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	ListAccounts(ctx context.Context, sc scope.Scope, ls ListScope) ([]Account, error)
	UpdateAccount(ctx context.Context, sc scope.Scope, id uuid.UUID, p AccountPatch) (Account, error)
	DeleteAccount(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	ListTransactions(ctx context.Context, sc scope.Scope, f TxFilter) (TxPage, error)
	GetTransaction(ctx context.Context, sc scope.Scope, id uuid.UUID) (Transaction, error)
	SetPairOverride(ctx context.Context, sc scope.Scope, id uuid.UUID, o PairOverride) (Transaction, error)
	Categorize(ctx context.Context, sc scope.Scope, id uuid.UUID, ch CategoryChange) (Transaction, *Rule, error)
	ListRules(ctx context.Context, sc scope.Scope) ([]Rule, error)
	CreateRule(ctx context.Context, sc scope.Scope, r Rule) (Rule, error)
	SetRuleStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, st RuleStatus) (Rule, error)
	DeleteRule(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Import(ctx context.Context, sc scope.Scope, in ImportInput) (Import, bool, error)
	ListImports(ctx context.Context, sc scope.Scope) ([]Import, error)
	Summary(ctx context.Context, sc scope.Scope, ls ListScope, from, to time.Time, f SummaryFilter) (Summary, error)
	MaxUploadBytes() int64
}

// BankUseCases is what the HTTP layer needs from Bank.
type BankUseCases interface {
	// Banks and StartLink read the household's country when country is "".
	Banks(ctx context.Context, sc scope.Scope, country string) ([]ASPSP, error)
	StartLink(ctx context.Context, sc scope.Scope, bankName, country string, retryOf *uuid.UUID,
		credentials map[string]string) (LinkStart, error)
	Callback(ctx context.Context, sc scope.Scope, state, code, bankErr string) (string, error)
	Sync(ctx context.Context, sc scope.Scope, accountID uuid.UUID, psu *PSU, scheduled bool) (ingestResult, error)
	Status(ctx context.Context, sc scope.Scope) (Status, error)
	Revoke(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

// Server implements the generated strict server.
type Server struct {
	uc       UseCases
	bank     BankUseCases
	receipts ReceiptUseCases   // nil: receipt matching is not wired (404)
	cats     CategoryUseCases  // nil: the category queue and rule editing are not wired (404)
	splits   SplitUseCases     // nil: splitting bookings is not wired (404)
	recon    ReconcileUseCases // nil: reconciliation is not wired (404, §9.56)
	views    ViewUseCases      // nil: saved views and exports are not wired (§9.57)
	bulk     BulkUseCases      // nil: bulk edit is not wired (§9.57)
	scopes   CatScopeUseCases  // nil: scoped corrections and «never guess» are not wired (§9.66)
	previews PreviewUseCases   // nil: the import preview is not wired (§9.66)
	uploads  *UploadStore      // nil: statement uploads for PreviewImport/CommitImport are not wired (404)
	hides    HideUseCases      // nil: hiding bookings from the other member is not wired (404, §9.99)
	now      func() time.Time
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases, bank BankUseCases, now func() time.Time) *Server {
	return &Server{uc: uc, bank: bank, now: now}
}

// multipartSlack is room for the form fields and part headers around the file.
const multipartSlack = 1 << 20

// Mount registers the finance routes under /api (including /api/bank/callback) behind mw plus a
// body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, []api.StrictMiddlewareFunc{psuMiddleware}, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(srv.uc.MaxUploadBytes() + multipartSlack)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
	mux.Handle("POST "+UploadPath, mw.Append(httpx.MaxBody(srv.uc.MaxUploadBytes()+multipartSlack)).Then(srv.uploadHandler(logger)))
}

type psuKey struct{}

// psuMiddleware hands the person's IP and user agent to a manual sync (§9.6: forwarded as
// Psu-Ip-Address / Psu-User-Agent, so the bank treats the call as attended).
func psuMiddleware(f api.StrictHandlerFunc, operationID string) api.StrictHandlerFunc {
	if operationID != "SyncAccount" {
		return f
	}
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
		return f(context.WithValue(ctx, psuKey{}, PSU{IP: httpx.ClientIP(r), UserAgent: truncate(r.UserAgent(), 300)}), w, r, request)
	}
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

// errProblem maps domain errors to problems with stable codes the UI translates (error.<code>);
// ok is false for unexpected errors (500, logged).
func errProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	var tooLarge *http.MaxBytesError
	var rl *jobs.RateLimitError
	var pe *ProviderError
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrLocked), isLockViolation(err):
		return p(http.StatusConflict, "locked", "a reconciliation locks this booking: unlock it with a reason first")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may do this")
	case errors.Is(err, ErrTooLarge), errors.As(err, &tooLarge):
		return p(http.StatusRequestEntityTooLarge, "too_large", "file too large")
	case errors.Is(err, ErrUnknownFormat):
		return p(http.StatusUnsupportedMediaType, "unknown_format",
			"CAMT.053, MT940, a DKB, ING, N26, Sparkasse or Commerzbank CSV, an American Express CSV/XLSX or a PayPal CSV")
	case errors.Is(err, ErrNeedAccount):
		return p(http.StatusUnprocessableEntity, "need_account", "choose the account this file belongs to")
	case errors.Is(err, ErrSharedBySpouse):
		return p(http.StatusConflict, "shared_by_spouse", "the other household member already shares this account")
	case errors.Is(err, ErrNotConfigured):
		return p(http.StatusServiceUnavailable, "bank_not_configured", "Enable Banking is not configured")
	case errors.Is(err, ErrNotLinked):
		return p(http.StatusConflict, "not_linked", "the account is not linked to a bank")
	case errors.Is(err, ErrNotWhitelisted):
		return p(http.StatusConflict, "bank_not_whitelisted",
			"the Enable Banking application is in restricted mode: link this bank's accounts in the Enable Banking Control Panel first")
	case errors.Is(err, ErrWrongCredentials):
		return p(http.StatusBadRequest, "wrong_credentials", "the bank rejected the login data")
	case errors.Is(err, ErrUnknownBank):
		return p(http.StatusBadRequest, "bank_unknown", "the bank is not offered in this country")
	case errors.Is(err, ErrConsentExpired):
		return p(http.StatusConflict, "consent_expired", "link the bank again")
	case errors.As(err, &rl):
		return p(http.StatusTooManyRequests, "rate_limited", "the bank allows no more requests right now")
	case errors.As(err, &pe):
		return p(http.StatusBadGateway, "bank_error", pe.Error())
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrBadCursor):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

// ListCategories implements api.StrictServerInterface.
func (s *Server) ListCategories(ctx context.Context, _ api.ListCategoriesRequestObject) (api.ListCategoriesResponseObject, error) {
	if _, err := scope.Require(ctx); err != nil {
		pr, _ := errProblem(err)
		return api.ListCategoriesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	out := make(api.ListCategories200JSONResponse, len(Categories))
	for i, c := range Categories {
		out[i] = api.Category{Key: c.Key, Kind: api.CategoryKind(c.Kind), NameDe: c.DE, NameRu: c.RU, NameEn: c.EN}
		if c.Parent != "" {
			out[i].Parent = &c.Parent
		}
		if c.TaxTag != "" {
			t := api.TaxTag(c.TaxTag)
			out[i].TaxTag = &t
		}
	}
	return out, nil
}

func dateOf(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := d.Time
	return &t
}

// GetSummary implements api.StrictServerInterface. The default period is the current month.
func (s *Server) GetSummary(ctx context.Context, req api.GetSummaryRequestObject) (api.GetSummaryResponseObject, error) {
	fail := func(err error) (api.GetSummaryResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetSummarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	q := req.Params
	if (q.Scope != nil && !q.Scope.Valid()) || (q.TaxTag != nil && !q.TaxTag.Valid()) {
		return fail(fmt.Errorf("%w: query parameter out of range", ErrInvalid))
	}
	sf := SummaryFilter{AccountID: q.AccountId}
	if q.Category != nil {
		sf.Category = *q.Category
	}
	if q.TaxTag != nil {
		sf.TaxTag = TaxTag(*q.TaxTag)
	}
	if q.Q != nil {
		sf.Query = *q.Q
	}
	from, to := s.summaryPeriod(dateOf(q.From), dateOf(q.To))
	ls := ListAll
	if q.Scope != nil {
		ls = ListScope(*q.Scope)
	}
	sum, err := s.uc.Summary(ctx, sc, ls, from, to, sf)
	if err != nil {
		return fail(err)
	}
	out := api.GetSummary200JSONResponse{From: openapi_types.Date{Time: sum.From}, To: openapi_types.Date{Time: sum.To},
		Income: eur(sum.Income), Expenses: eur(sum.Expenses), Net: eur(sum.Income.Add(sum.Expenses)),
		Internal:     ptrMoney(eur(sum.Internal)),
		Transactions: sum.Transactions, Review: sum.Review, TaxRelevant: &sum.TaxRelevant,
		ByCategory: make([]api.CategoryTotal, len(sum.ByCategory))}
	for i, c := range sum.ByCategory {
		out.ByCategory[i] = api.CategoryTotal{Category: c.Category, Amount: eur(c.Amount), Count: c.Count}
	}
	return out, nil
}

// summaryPeriod is GetSummary's period: the given days, else the current month's first and last.
func (s *Server) summaryPeriod(f, t *time.Time) (time.Time, time.Time) {
	now := s.now()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 1, -1)
	if f != nil {
		from = *f
	}
	if t != nil {
		to = *t
	}
	return from, to
}

func eur(d decimal.Decimal) apicommon.Money { return apicommon.NewMoney(d, "EUR") }

// ListAccounts implements api.StrictServerInterface.
func (s *Server) ListAccounts(ctx context.Context, req api.ListAccountsRequestObject) (api.ListAccountsResponseObject, error) {
	fail := func(err error) (api.ListAccountsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListAccountsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ls := ListAll
	if req.Params.Scope != nil {
		if !req.Params.Scope.Valid() {
			return fail(fmt.Errorf("%w: scope", ErrInvalid))
		}
		ls = ListScope(*req.Params.Scope)
	}
	accts, err := s.uc.ListAccounts(ctx, sc, ls)
	if err != nil {
		return fail(err)
	}
	out := make(api.ListAccounts200JSONResponse, len(accts))
	for i, a := range accts {
		out[i] = accountToAPI(a, sc)
	}
	return out, nil
}

// UpdateAccount implements api.StrictServerInterface.
func (s *Server) UpdateAccount(ctx context.Context, req api.UpdateAccountRequestObject) (api.UpdateAccountResponseObject, error) {
	fail := func(err error) (api.UpdateAccountResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.UpdateAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var p AccountPatch
	if req.Body != nil {
		p.Name = req.Body.Name
		if req.Body.Visibility != nil {
			v := scope.Visibility(*req.Body.Visibility)
			p.Visibility = &v
		}
		if req.Body.Kind != nil {
			k := AccountKind(*req.Body.Kind)
			p.Kind = &k
		}
	}
	a, err := s.uc.UpdateAccount(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateAccount200JSONResponse(accountToAPI(a, sc)), nil
}

// DeleteAccount implements api.StrictServerInterface.
func (s *Server) DeleteAccount(ctx context.Context, req api.DeleteAccountRequestObject) (api.DeleteAccountResponseObject, error) {
	fail := func(err error) (api.DeleteAccountResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DeleteAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.DeleteAccount(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteAccount204Response{}, nil
}

// SyncAccount implements api.StrictServerInterface: the person is present, so the call carries
// their IP and user agent to the bank.
func (s *Server) SyncAccount(ctx context.Context, req api.SyncAccountRequestObject) (api.SyncAccountResponseObject, error) {
	fail := func(err error) (api.SyncAccountResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SyncAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var psu *PSU
	if p, ok := ctx.Value(psuKey{}).(PSU); ok {
		psu = &p
	}
	res, err := s.bank.Sync(ctx, sc, req.Id, psu, false)
	if err != nil {
		return fail(err)
	}
	return api.SyncAccount200JSONResponse{Imported: res.Imported, Duplicates: res.Duplicates, SkippedOld: res.SkippedOld}, nil
}

// ListTransactions implements api.StrictServerInterface.
func (s *Server) ListTransactions(ctx context.Context, req api.ListTransactionsRequestObject) (api.ListTransactionsResponseObject, error) {
	fail := func(err error) (api.ListTransactionsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListTransactionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	q := req.Params
	if (q.Scope != nil && !q.Scope.Valid()) || (q.TaxTag != nil && !q.TaxTag.Valid()) ||
		(q.Limit != nil && (*q.Limit < 1 || *q.Limit > 500)) {
		return fail(fmt.Errorf("%w: query parameter out of range", ErrInvalid))
	}
	f := TxFilter{From: dateOf(q.From), To: dateOf(q.To), AccountID: q.AccountId}
	if q.Scope != nil {
		f.Scope = ListScope(*q.Scope)
	}
	if q.Category != nil {
		f.Category = *q.Category
	}
	if q.TaxTag != nil {
		f.TaxTag = TaxTag(*q.TaxTag)
	}
	if q.Review != nil {
		f.Review = *q.Review
	}
	if q.Q != nil {
		f.Query = *q.Q
	}
	if q.Cursor != nil {
		f.Cursor = *q.Cursor
	}
	if q.Limit != nil {
		f.Limit = int(*q.Limit)
	}
	page, err := s.uc.ListTransactions(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListTransactions200JSONResponse{Items: make([]api.Transaction, len(page.Items))}
	for i, t := range page.Items {
		out.Items[i] = txToAPI(t, sc)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return out, nil
}

// GetTransaction implements api.StrictServerInterface.
func (s *Server) GetTransaction(ctx context.Context, req api.GetTransactionRequestObject) (api.GetTransactionResponseObject, error) {
	fail := func(err error) (api.GetTransactionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetTransactiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	t, err := s.uc.GetTransaction(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.GetTransaction200JSONResponse(txToAPI(t, sc)), nil
}

// SetTransactionTransfer implements api.StrictServerInterface.
func (s *Server) SetTransactionTransfer(ctx context.Context, req api.SetTransactionTransferRequestObject) (api.SetTransactionTransferResponseObject, error) {
	fail := func(err error) (api.SetTransactionTransferResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SetTransactionTransferdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil || !req.Body.Mode.Valid() {
		return fail(fmt.Errorf("%w: mode", ErrInvalid))
	}
	o := PairOverride(req.Body.Mode)
	if req.Body.Mode == api.TransferDecisionModeAuto {
		o = ""
	}
	t, err := s.uc.SetPairOverride(ctx, sc, req.Id, o)
	if err != nil {
		return fail(err)
	}
	return api.SetTransactionTransfer200JSONResponse(txToAPI(t, sc)), nil
}

// CategorizeTransaction implements api.StrictServerInterface.
func (s *Server) CategorizeTransaction(ctx context.Context, req api.CategorizeTransactionRequestObject) (api.CategorizeTransactionResponseObject, error) {
	fail := func(err error) (api.CategorizeTransactionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.CategorizeTransactiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	ch := CategoryChange{Category: req.Body.Category}
	if req.Body.TaxTag != nil {
		tag := TaxTag(*req.Body.TaxTag)
		ch.TaxTag = &tag
	}
	t, rule, err := s.uc.Categorize(ctx, sc, req.Id, ch)
	if err != nil {
		return fail(err)
	}
	out := api.CategorizeTransaction200JSONResponse{Transaction: txToAPI(t, sc)}
	if rule != nil {
		r := ruleToAPI(*rule, sc)
		out.SuggestedRule = &r
	}
	return out, nil
}

// ListImports implements api.StrictServerInterface.
func (s *Server) ListImports(ctx context.Context, _ api.ListImportsRequestObject) (api.ListImportsResponseObject, error) {
	fail := func(err error) (api.ListImportsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListImportsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ims, err := s.uc.ListImports(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := make(api.ListImports200JSONResponse, len(ims))
	for i, im := range ims {
		out[i] = importToAPI(im)
	}
	return out, nil
}

// ImportStatement implements api.StrictServerInterface.
func (s *Server) ImportStatement(ctx context.Context, req api.ImportStatementRequestObject) (api.ImportStatementResponseObject, error) {
	fail := func(err error) (api.ImportStatementResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ImportStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	in, err := s.readForm(req.Body)
	if err != nil {
		return fail(err)
	}
	im, created, err := s.uc.Import(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	if created {
		return api.ImportStatement201JSONResponse(importToAPI(im)), nil
	}
	return api.ImportStatement200JSONResponse(importToAPI(im)), nil
}

func (s *Server) readForm(mr *multipart.Reader) (ImportInput, error) {
	var in ImportInput
	if mr == nil {
		return in, fmt.Errorf("%w: multipart body", ErrInvalid)
	}
	max := s.uc.MaxUploadBytes()
	gotFile := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return in, errors.Join(ErrInvalid, err)
		}
		switch part.FormName() {
		case "file":
			if gotFile {
				return in, fmt.Errorf("%w: one file per import", ErrInvalid)
			}
			gotFile = true
			in.Filename = truncate(part.FileName(), 255)
			if in.Data, err = io.ReadAll(io.LimitReader(part, max+1)); err != nil {
				return in, err
			}
			if int64(len(in.Data)) > max {
				return in, ErrTooLarge
			}
		case "account_id":
			v, err := readField(part)
			if err != nil {
				return in, err
			}
			if v != "" {
				id, err := uuid.Parse(v)
				if err != nil {
					return in, fmt.Errorf("%w: account_id", ErrInvalid)
				}
				in.AccountID = &id
			}
		case "visibility":
			v, err := readField(part)
			if err != nil {
				return in, err
			}
			in.Visibility = scope.Visibility(v)
		case "skip_rows":
			if in.SkipRows, err = readSkipRows(part); err != nil {
				return in, err
			}
			in.SkipRowsSet = true
		}
		_ = part.Close()
	}
	if !gotFile {
		return in, fmt.Errorf("%w: file part missing", ErrInvalid)
	}
	return in, nil
}

func readField(p *multipart.Part) (string, error) {
	b, err := io.ReadAll(io.LimitReader(p, 1<<10+1))
	if err != nil {
		return "", err
	}
	if len(b) > 1<<10 {
		return "", fmt.Errorf("%w: form field too long", ErrInvalid)
	}
	return strings.TrimSpace(string(b)), nil
}

// GetBankStatus implements api.StrictServerInterface.
func (s *Server) GetBankStatus(ctx context.Context, _ api.GetBankStatusRequestObject) (api.GetBankStatusResponseObject, error) {
	fail := func(err error) (api.GetBankStatusResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetBankStatusdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	st, err := s.bank.Status(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := api.GetBankStatus200JSONResponse{Configured: st.Configured, Connections: []api.BankConnection{},
		Links: []api.LinkAttempt{}}
	for _, c := range st.Connections {
		accounts := c.Accounts
		if accounts == nil {
			accounts = []string{}
		}
		out.Connections = append(out.Connections, api.BankConnection{Id: c.ID, BankName: c.BankName, Country: c.Country,
			Status: api.ConnectionStatus(c.Status), ValidUntil: c.ValidUntil, Accounts: accounts, LastSyncedAt: c.LastSyncedAt,
			CreatedAt: c.CreatedAt})
	}
	for _, a := range st.Attempts {
		tries := a.Tries
		l := api.LinkAttempt{Id: a.ID, BankName: a.BankName, Country: a.Country, Status: api.LinkAttemptStatus(a.Status),
			Tries: &tries, CreatedAt: a.CreatedAt}
		if a.Error != "" {
			e := a.Error
			l.Error = &e
		}
		out.Links = append(out.Links, l)
	}
	return out, nil
}

// ListBanks implements api.StrictServerInterface.
func (s *Server) ListBanks(ctx context.Context, req api.ListBanksRequestObject) (api.ListBanksResponseObject, error) {
	fail := func(err error) (api.ListBanksResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListBanksdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	country := "" // the household's
	if req.Params.Country != nil {
		country = *req.Params.Country
	}
	banks, err := s.bank.Banks(ctx, sc, country)
	if err != nil {
		return fail(err)
	}
	out := make(api.ListBanks200JSONResponse, len(banks))
	for i, b := range banks {
		beta := b.Beta
		out[i] = api.Bank{Name: b.Name, Country: b.Country, Beta: &beta}
		if len(b.Credentials) > 0 {
			creds := make([]api.BankCredential, len(b.Credentials))
			for j, c := range b.Credentials {
				creds[j] = api.BankCredential{Name: c.Name, Title: c.Title, Required: c.Required,
					Description: optional(c.Description), Template: optional(c.Template)}
			}
			out[i].Credentials = &creds
		}
		if b.Logo != "" {
			logo := b.Logo
			out[i].Logo = &logo
		}
		if b.MaxConsent > 0 {
			days := int(b.MaxConsent.Hours() / 24)
			out[i].MaxConsentDays = &days
		}
	}
	return out, nil
}

// StartBankLink implements api.StrictServerInterface.
func (s *Server) StartBankLink(ctx context.Context, req api.StartBankLinkRequestObject) (api.StartBankLinkResponseObject, error) {
	fail := func(err error) (api.StartBankLinkResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.StartBankLinkdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	country := ""
	if req.Body.Country != nil {
		country = *req.Body.Country
	}
	var creds map[string]string
	if req.Body.Credentials != nil {
		creds = *req.Body.Credentials
	}
	start, err := s.bank.StartLink(ctx, sc, req.Body.BankName, country, req.Body.RetryOf, creds)
	if err != nil {
		return fail(err)
	}
	return api.StartBankLink201JSONResponse{AttemptId: start.AttemptID, Url: start.URL}, nil
}

// DeleteBankConnection implements api.StrictServerInterface.
func (s *Server) DeleteBankConnection(ctx context.Context, req api.DeleteBankConnectionRequestObject) (api.DeleteBankConnectionResponseObject, error) {
	fail := func(err error) (api.DeleteBankConnectionResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DeleteBankConnectiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.bank.Revoke(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteBankConnection204Response{}, nil
}

// BankCallback implements api.StrictServerInterface: the browser comes back from the bank and
// is sent on to the accounts page whatever happened (the page shows the attempt's state).
func (s *Server) BankCallback(ctx context.Context, req api.BankCallbackRequestObject) (api.BankCallbackResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		pr, _ := errProblem(err)
		return api.BankCallbackdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	p := req.Params
	str := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}
	to, err := s.bank.Callback(ctx, sc, str(p.State), str(p.Code), str(p.Error))
	if err != nil {
		return nil, err
	}
	return api.BankCallback303Response{Headers: api.BankCallback303ResponseHeaders{Location: to}}, nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func accountToAPI(a Account, sc scope.Scope) api.Account {
	out := api.Account{Id: a.ID, OwnerId: a.OwnerID, IsMine: a.OwnerID == sc.UserID, Visibility: apicommon.Visibility(a.Visibility),
		Name: a.Name, BankName: optional(a.BankName), Iban: optional(a.IBAN), Currency: a.Currency,
		Source: api.AccountSource(a.Source), ConnectionId: a.ConnectionID, ConsentValidUntil: a.ConsentUntil,
		LastSyncedAt: a.LastSyncedAt, LastSyncError: optional(a.LastSyncError), CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt}
	count, linked, kind, manual := a.TxCount, a.LinkedCount, api.AccountKind(a.Kind), a.KindManual
	out.TransactionCount, out.LinkedCount, out.Kind, out.KindManual = &count, &linked, &kind, &manual
	if a.Balance != nil {
		m := apicommon.NewMoney(*a.Balance, a.Currency)
		out.Balance = &m
	}
	if a.BalanceAt != nil {
		out.BalanceAt = &openapi_types.Date{Time: *a.BalanceAt}
	}
	if a.ConnectionStatus != "" {
		st := api.ConnectionStatus(a.ConnectionStatus)
		out.ConnectionStatus = &st
	}
	return out
}

func txToAPI(t Transaction, sc scope.Scope) api.Transaction {
	out := api.Transaction{Id: t.ID, OwnerId: t.OwnerID, IsMine: t.OwnerID == sc.UserID,
		Visibility: apicommon.Visibility(t.Visibility), AccountId: t.AccountID, AccountName: t.AccountName,
		BookingDate: openapi_types.Date{Time: t.BookingDate}, Amount: apicommon.NewMoney(t.Amount, t.Currency),
		Counterparty: t.Counterparty, CounterpartyIban: optional(t.CounterpartyIBAN), Purpose: t.Purpose,
		Merchant: t.MerchantName, DisplayName: t.DisplayName, Category: optional(t.CategoryKey), CategoryConfidence: t.CategoryConfidence,
		SuggestedCategory: optional(t.SuggestedCategory), NeedsReview: t.NeedsReview, IsTransfer: t.IsTransfer,
		Source: api.TransactionSource(t.Source), CreatedAt: t.CreatedAt}
	if t.ValueDate != nil {
		out.ValueDate = &openapi_types.Date{Time: *t.ValueDate}
	}
	if t.NameSource != "" {
		ns := api.TransactionNameSource(t.NameSource)
		out.NameSource = &ns
	}
	count := t.ReceiptCount
	out.ReceiptCount = &count
	if t.CategorySource != "" {
		cs := api.CategorySource(t.CategorySource)
		out.CategorySource = &cs
	}
	if t.TaxTag != "" {
		tag := api.TaxTag(t.TaxTag)
		out.TaxTag = &tag
	}
	if t.PairOverride != "" {
		o := api.TransactionPairOverride(t.PairOverride)
		out.PairOverride = &o
	}
	if t.HiddenBy != "" {
		h := api.TransactionHiddenBy(t.HiddenBy)
		out.HiddenBy = &h
	}
	if t.PairHint != "" {
		h := api.TransactionPairHint(t.PairHint)
		out.PairHint = &h
	}
	if p := t.Pair; p != nil {
		out.Pair = &api.TxPair{Id: p.ID, Kind: api.PairKind(p.Kind), Role: api.TxPairRole(p.Role), TransactionId: p.OtherID,
			AccountId: p.OtherAccountID, AccountName: p.OtherAccountName, AccountKind: api.AccountKind(p.OtherAccountKind),
			BankName: optional(p.OtherBankName), BookingDate: openapi_types.Date{Time: p.OtherDate},
			Amount: apicommon.NewMoney(p.OtherAmount, p.OtherCurrency), Name: p.OtherName}
		if p.Manual {
			out.Pair.Manual = &p.Manual
		}
	}
	out.BrokerLink = brokerLinkToAPI(t.BrokerLink)
	return out
}

func importToAPI(im Import) api.Import {
	id := im.AccountID
	return api.Import{Id: im.ID, AccountId: &id, AccountName: optional(im.AccountName), Format: im.Format, Filename: im.Filename,
		Imported: im.Imported, Duplicates: im.Duplicates, SkippedOld: im.SkippedOld, CreatedAt: im.CreatedAt}
}

func ptrMoney(m apicommon.Money) *apicommon.Money { return &m }
