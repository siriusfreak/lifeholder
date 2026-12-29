package payroll

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/api"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Payslips(ctx context.Context, sc scope.Scope, year int, ls ListScope) ([]Payslip, error)
	AnnualWageSummary(ctx context.Context, sc scope.Scope, year int) ([]port.WageSummary, error)
	WageSummaryIn(ctx context.Context, sc scope.Scope, year int, ls ListScope) ([]port.WageSummary, error)
	Notices(ctx context.Context, sc scope.Scope) ([]Notice, error)
	DismissNotice(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	RequestParse(ctx context.Context, sc scope.Scope, documentID uuid.UUID) error
	FixPayslip(ctx context.Context, sc scope.Scope, id uuid.UUID, f PayslipFix) error
	SalaryMatches(ctx context.Context, sc scope.Scope, year int) ([]port.SalaryMatch, error)
	SalaryForTransactions(ctx context.Context, sc scope.Scope, ids []uuid.UUID) ([]port.SalaryMatch, error)
	RequestSalaryCheck(ctx context.Context, sc scope.Scope) error
	SetSalary(ctx context.Context, sc scope.Scope, payslipID uuid.UUID, action SalaryAction, transactionID uuid.UUID) error
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the payroll routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(1 << 10)).Generated()},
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
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrDocumentNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrNotOwner):
		return p(http.StatusForbidden, "not_owner", "only the document's owner can do this")
	case errors.Is(err, ErrNotPayroll):
		return p(http.StatusUnprocessableEntity, "not_payroll", "the document is not a payslip or Lohnsteuerbescheinigung")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

// ListPayslips implements api.StrictServerInterface.
func (s *Server) ListPayslips(ctx context.Context, req api.ListPayslipsRequestObject) (api.ListPayslipsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		ls := ListAll
		if req.Params.Scope != nil {
			ls = listScopeOr(string(*req.Params.Scope))
		}
		var slips []Payslip
		if slips, err = s.uc.Payslips(ctx, sc, req.Params.Year, ls); err == nil {
			out := make(api.ListPayslips200JSONResponse, len(slips))
			for i, p := range slips {
				out[i] = payslipToAPI(p, sc)
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListPayslipsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func amount(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func payslipToAPI(p Payslip, sc scope.Scope) api.Payslip {
	p, review := shown(p)
	out := api.Payslip{Id: p.ID, OwnerId: p.OwnerID, IsMine: p.OwnerID == sc.UserID, Visibility: apicommon.Visibility(p.Visibility),
		DocumentId: p.DocumentID, Employer: p.Employer, Period: p.Period.Format("2006-01"), Currency: p.Currency,
		Gross: p.Gross.StringFixed(2), TaxGross: amount(p.TaxGross), Lohnsteuer: amount(p.Lohnsteuer), Soli: amount(p.Soli),
		Kirchensteuer: amount(p.Kirchensteuer), Kv: amount(p.KV), Pv: amount(p.PV), Rv: amount(p.RV), Av: amount(p.AV),
		Net: p.Net.StringFixed(2), Payout: amount(p.Payout), Bav: amount(p.BAV), OneOff: amount(p.OneOff), Parser: api.PayslipParser(p.Parser),
		CreatedAt: p.CreatedAt, Benefits: make([]api.Benefit, len(p.Benefits)), Kind: api.PayslipKind(p.Kind),
		Equity: amount(p.Equity), YtdTaxGross: amount(p.YTDTaxGross), Review: review, Status: api.PayslipStatus(p.Status),
		CanonicalId: p.CanonicalID, Copies: p.Copies, Covered: p.Covered}
	if p.IssuedOn != nil {
		out.IssuedOn = &openapi_types.Date{Time: *p.IssuedOn}
	}
	if p.TaxClass > 0 {
		out.TaxClass = &p.TaxClass
	}
	if p.Faktor != nil {
		f := p.Faktor.StringFixed(3)
		out.Faktor = &f
	}
	for i, b := range p.Benefits {
		out.Benefits[i] = api.Benefit{Label: b.Label, Amount: b.Amount.StringFixed(2)}
		if b.Code != "" {
			out.Benefits[i].Code = &b.Code
		}
	}
	return out
}

// GetWageSummary implements api.StrictServerInterface.
func (s *Server) GetWageSummary(ctx context.Context, req api.GetWageSummaryRequestObject) (api.GetWageSummaryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var sums []port.WageSummary
		if sums, err = s.uc.AnnualWageSummary(ctx, sc, req.Params.Year); err == nil {
			out := make(api.GetWageSummary200JSONResponse, len(sums))
			for i, w := range sums {
				out[i] = api.WageSummary{PersonId: w.PersonID, IsMine: w.PersonID == sc.UserID, Employer: w.Employer,
					Certificate: w.Certificate, Months: w.Months, Gross: w.Gross.StringFixed(2), Lohnsteuer: w.Lohnsteuer.StringFixed(2),
					Soli: w.Soli.StringFixed(2), Kirchensteuer: w.Kirchensteuer.StringFixed(2), RvEmployee: w.RVEmployee.StringFixed(2),
					KvEmployee: w.KVEmployee.StringFixed(2), PvEmployee: w.PVEmployee.StringFixed(2), AvEmployee: w.AVEmployee.StringFixed(2),
					Bav: w.BAV.StringFixed(2), Visibility: apicommon.Visibility(w.Visibility),
					CommuteTaxFree: nonZero(w.TaxFreeCommute), CommuteFlatTaxed: nonZero(w.FlatTaxedCommute),
					RvEmployer: nonZero(w.RVEmployer), KvEmployerFree: nonZero(w.KVEmployerFree),
					PkvEmployerFree: nonZero(w.PKVEmployerFree), PvEmployerFree: nonZero(w.PVEmployerFree),
					PkvReported: nonZero(w.PKVReported), KirchensteuerOneoff: nonZero(w.KirchensteuerOneOff),
					PayslipMonths: w.PayslipMonths, NeedsReview: w.NeedsReview, Duplicates: w.Duplicates,
					Basis: make([]api.WageBasis, len(w.Basis)), PayslipIds: append([]uuid.UUID{}, w.SourcePayslipIDs...)}
				x := extrasOf(w)
				out[i].Mismatch, out[i].Restated = amount(x.Mismatch), amount(x.Restated)
				out[i].Uncovered, out[i].UncoveredBefore = amount(x.Uncovered), x.UncoveredBefore
				if len(w.DerivedMonths) > 0 {
					out[i].DerivedMonths = &w.DerivedMonths
				}
				for j, b := range w.Basis {
					out[i].Basis[j] = api.WageBasis{Kind: api.WageBasisKind(b.Kind), From: b.From, To: b.To,
						Months: append([]int{}, b.Months...), Gross: b.Gross.StringFixed(2)}
					if b.Corrected {
						out[i].Basis[j].Corrected = &b.Corrected
					}
					if b.Kind == port.BasisCertificate {
						from, to := openapi_types.Date{Time: b.PeriodFrom}, openapi_types.Date{Time: b.PeriodTo}
						out[i].Basis[j].PeriodFrom, out[i].Basis[j].PeriodTo = &from, &to
					}
				}
				if w.TaxClass > 0 {
					out[i].TaxClass = &w.TaxClass
				}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetWageSummarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListPayslipNotices implements api.StrictServerInterface.
func (s *Server) ListPayslipNotices(ctx context.Context, _ api.ListPayslipNoticesRequestObject) (api.ListPayslipNoticesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var ns []Notice
		if ns, err = s.uc.Notices(ctx, sc); err == nil {
			out := make(api.ListPayslipNotices200JSONResponse, len(ns))
			for i, n := range ns {
				out[i] = api.Notice{Id: n.ID, ReceivedAt: n.ReceivedAt.In(time.UTC)}
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListPayslipNoticesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DismissPayslipNotice implements api.StrictServerInterface.
func (s *Server) DismissPayslipNotice(ctx context.Context, req api.DismissPayslipNoticeRequestObject) (api.DismissPayslipNoticeResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DismissNotice(ctx, sc, req.Id); err == nil {
			return api.DismissPayslipNotice204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DismissPayslipNoticedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ParsePayrollDocument implements api.StrictServerInterface.
func (s *Server) ParsePayrollDocument(ctx context.Context, req api.ParsePayrollDocumentRequestObject) (api.ParsePayrollDocumentResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestParse(ctx, sc, req.Id); err == nil {
			return api.ParsePayrollDocument202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ParsePayrollDocumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// FixPayslip implements api.StrictServerInterface.
func (s *Server) FixPayslip(ctx context.Context, req api.FixPayslipRequestObject) (api.FixPayslipResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var f PayslipFix
		if f, err = payslipFix(req.Body); err == nil {
			if err = s.uc.FixPayslip(ctx, sc, req.Id, f); err == nil {
				return api.FixPayslip204Response{}, nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.FixPayslipdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func payslipFix(b *api.PayslipFix) (PayslipFix, error) {
	if b == nil {
		return PayslipFix{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	return FixInput{Employer: b.Employer, Period: b.Period, Gross: b.Gross, Net: b.Net, TaxGross: b.TaxGross,
		Lohnsteuer: b.Lohnsteuer, Soli: b.Soli, Kirchensteuer: b.Kirchensteuer, Payout: b.Payout}.fix()
}

// nonZero is an amount, or nil when it is zero (a line not printed).
func nonZero(d decimal.Decimal) *string { return amount(nonZeroDec(d)) }

func salaryToAPI(m port.SalaryMatch, sc scope.Scope) api.SalaryMatch {
	out := api.SalaryMatch{PersonId: m.PersonID, IsMine: m.PersonID == sc.UserID, Employer: m.Employer,
		Period: m.Period.Format("2006-01"), Status: api.SalaryMatchStatus(m.Status), Expected: amount(m.Expected),
		Received: amount(m.Received), Bonus: m.Bonus, Manual: m.Manual, Visibility: apicommon.Visibility(m.Visibility)}
	if m.PayslipID != uuid.Nil {
		out.PayslipId, out.DocumentId = &m.PayslipID, &m.DocumentID
	}
	if m.TransactionID != uuid.Nil {
		out.TransactionId = &m.TransactionID
	}
	if m.BookingDate != nil {
		out.BookingDate = &openapi_types.Date{Time: *m.BookingDate}
	}
	out.Difference = amount(difference(m))
	return out
}

func salaryList(ms []port.SalaryMatch, sc scope.Scope) []api.SalaryMatch {
	out := make([]api.SalaryMatch, len(ms))
	for i, m := range ms {
		out[i] = salaryToAPI(m, sc)
	}
	return out
}

// ListSalaryMatches implements api.StrictServerInterface.
func (s *Server) ListSalaryMatches(ctx context.Context, req api.ListSalaryMatchesRequestObject) (api.ListSalaryMatchesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var ms []port.SalaryMatch
		if ms, err = s.uc.SalaryMatches(ctx, sc, req.Params.Year); err == nil {
			return api.ListSalaryMatches200JSONResponse(salaryList(ms, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListSalaryMatchesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetTransactionSalary implements api.StrictServerInterface.
func (s *Server) GetTransactionSalary(ctx context.Context, req api.GetTransactionSalaryRequestObject) (api.GetTransactionSalaryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var ms []port.SalaryMatch
		if ms, err = s.uc.SalaryForTransactions(ctx, sc, []uuid.UUID{req.Id}); err == nil {
			return api.GetTransactionSalary200JSONResponse(salaryList(ms, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetTransactionSalarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckSalary implements api.StrictServerInterface.
func (s *Server) CheckSalary(ctx context.Context, _ api.CheckSalaryRequestObject) (api.CheckSalaryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestSalaryCheck(ctx, sc); err == nil {
			return api.CheckSalary202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckSalarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetPayslipSalary implements api.StrictServerInterface.
func (s *Server) SetPayslipSalary(ctx context.Context, req api.SetPayslipSalaryRequestObject) (api.SetPayslipSalaryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if req.Body == nil {
			err = fmt.Errorf("%w: body", ErrInvalid)
		} else {
			tx := uuid.Nil
			if req.Body.TransactionId != nil {
				tx = *req.Body.TransactionId
			}
			if err = s.uc.SetSalary(ctx, sc, req.Id, SalaryAction(req.Body.Action), tx); err == nil {
				return api.SetPayslipSalary204Response{}, nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetPayslipSalarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
