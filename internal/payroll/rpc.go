package payroll

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	payrollv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/payroll/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/payroll/v1/payrollv1connect"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.payroll.v1.PayrollService for the web app (ARCH-V2 §7.3, Этап 5) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ payrollv1connect.PayrollServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds PayrollService to server.
func (s *RPCServer) Register(server *connect.Server) {
	payrollv1connect.RegisterPayrollServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := problem(err)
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
	if err == nil {
		var r R
		if r, err = fn(sc); err == nil {
			return r, nil
		}
	}
	var zero R
	return zero, rpcError(err)
}

// parseID reads a request id; protovalidate checked its form.
func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func moneyOf(d decimal.Decimal, currency string) *commonv1.Money {
	if currency == "" {
		currency = "EUR"
	}
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func moneyOpt(d *decimal.Decimal, currency string) *commonv1.Money {
	if d == nil {
		return nil
	}
	return moneyOf(*d, currency)
}

func eurNonZero(d decimal.Decimal) *commonv1.Money { return moneyOpt(nonZeroDec(d), "") }

func idOpt(id uuid.UUID) *string {
	if id == uuid.Nil {
		return nil
	}
	s := id.String()
	return &s
}

func int32Opt(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}

func ints(v []int) []int32 {
	out := make([]int32, len(v))
	for i, x := range v {
		out[i] = int32(x)
	}
	return out
}

func payslipToProto(p Payslip, sc scope.Scope) *payrollv1.Payslip {
	p, review := shown(p)
	cur := p.Currency
	out := &payrollv1.Payslip{Id: p.ID.String(), OwnerId: p.OwnerID.String(), IsMine: p.OwnerID == sc.UserID,
		Visibility: scope.VisibilityToProto(p.Visibility), DocumentId: p.DocumentID.String(), Employer: p.Employer,
		Period: clock.FormatMonth(p.Period), Currency: p.Currency, Gross: moneyOf(p.Gross, cur), TaxGross: moneyOpt(p.TaxGross, cur),
		Lohnsteuer: moneyOpt(p.Lohnsteuer, cur), Soli: moneyOpt(p.Soli, cur), Kirchensteuer: moneyOpt(p.Kirchensteuer, cur),
		Kv: moneyOpt(p.KV, cur), Pv: moneyOpt(p.PV, cur), Rv: moneyOpt(p.RV, cur), Av: moneyOpt(p.AV, cur), Net: moneyOf(p.Net, cur),
		Payout: moneyOpt(p.Payout, cur), Bav: moneyOpt(p.BAV, cur), OneOff: moneyOpt(p.OneOff, cur),
		Parser: protoconv.Of[payrollv1.PayslipParser](string(p.Parser)), CreatedAt: timestamppb.New(p.CreatedAt),
		Kind: protoconv.Of[payrollv1.PayslipKind](string(p.Kind)), Equity: moneyOpt(p.Equity, cur), YtdTaxGross: moneyOpt(p.YTDTaxGross, cur),
		Review: review, Status: protoconv.Of[payrollv1.PayslipStatus](string(p.Status)), CanonicalId: p.CanonicalID.String(),
		Copies: int32(p.Copies), Covered: p.Covered}
	if p.IssuedOn != nil {
		d := clock.FormatDate(*p.IssuedOn)
		out.IssuedOn = &d
	}
	if p.TaxClass > 0 {
		tc := int32(p.TaxClass)
		out.TaxClass = &tc
	}
	if p.Faktor != nil {
		f := p.Faktor.StringFixed(3)
		out.Faktor = &f
	}
	for _, b := range p.Benefits {
		x := &payrollv1.Benefit{Label: b.Label, Amount: moneyOf(b.Amount, cur)}
		if b.Code != "" {
			code := b.Code
			x.Code = &code
		}
		out.Benefits = append(out.Benefits, x)
	}
	return out
}

func wageToProto(w port.WageSummary, sc scope.Scope) *payrollv1.WageSummary {
	x := extrasOf(w)
	out := &payrollv1.WageSummary{PersonId: w.PersonID.String(), IsMine: w.PersonID == sc.UserID, Employer: w.Employer,
		Certificate: w.Certificate, Months: int32(w.Months), Gross: moneyOf(w.Gross, ""), Lohnsteuer: moneyOf(w.Lohnsteuer, ""),
		Soli: moneyOf(w.Soli, ""), Kirchensteuer: moneyOf(w.Kirchensteuer, ""), RvEmployee: moneyOf(w.RVEmployee, ""),
		KvEmployee: moneyOf(w.KVEmployee, ""), PvEmployee: moneyOf(w.PVEmployee, ""), AvEmployee: moneyOf(w.AVEmployee, ""),
		Bav: moneyOf(w.BAV, ""), Visibility: scope.VisibilityToProto(w.Visibility), CommuteTaxFree: eurNonZero(w.TaxFreeCommute),
		CommuteFlatTaxed: eurNonZero(w.FlatTaxedCommute), RvEmployer: eurNonZero(w.RVEmployer), KvEmployerFree: eurNonZero(w.KVEmployerFree),
		PkvEmployerFree: eurNonZero(w.PKVEmployerFree), PvEmployerFree: eurNonZero(w.PVEmployerFree), PkvReported: eurNonZero(w.PKVReported),
		KirchensteuerOneoff: eurNonZero(w.KirchensteuerOneOff), PayslipMonths: int32(w.PayslipMonths), NeedsReview: int32(w.NeedsReview),
		Duplicates: int32(w.Duplicates), Mismatch: moneyOpt(x.Mismatch, ""), Restated: moneyOpt(x.Restated, ""),
		Uncovered: moneyOpt(x.Uncovered, ""), UncoveredBefore: int32Opt(x.UncoveredBefore), DerivedMonths: ints(w.DerivedMonths)}
	for _, id := range w.SourcePayslipIDs {
		out.PayslipIds = append(out.PayslipIds, id.String())
	}
	for _, b := range w.Basis {
		xb := &payrollv1.WageBasis{Kind: protoconv.Of[payrollv1.WageBasisKind](b.Kind), From: int32(b.From), To: int32(b.To),
			Months: ints(b.Months), Gross: moneyOf(b.Gross, "")}
		if b.Corrected {
			xb.Corrected = &b.Corrected
		}
		if b.Kind == port.BasisCertificate {
			from, to := clock.FormatDate(b.PeriodFrom), clock.FormatDate(b.PeriodTo)
			xb.PeriodFrom, xb.PeriodTo = &from, &to
		}
		out.Basis = append(out.Basis, xb)
	}
	if w.TaxClass > 0 {
		tc := int32(w.TaxClass)
		out.TaxClass = &tc
	}
	return out
}

func salaryToProto(m port.SalaryMatch, sc scope.Scope) *payrollv1.SalaryMatch {
	out := &payrollv1.SalaryMatch{PersonId: m.PersonID.String(), IsMine: m.PersonID == sc.UserID, Employer: m.Employer,
		Period: clock.FormatMonth(m.Period), Status: protoconv.Of[payrollv1.SalaryMatchStatus](m.Status), Expected: moneyOpt(m.Expected, ""),
		Received: moneyOpt(m.Received, ""), Difference: moneyOpt(difference(m), ""), Bonus: m.Bonus, Manual: m.Manual,
		Visibility: scope.VisibilityToProto(m.Visibility), TransactionId: idOpt(m.TransactionID)}
	if m.PayslipID != uuid.Nil {
		doc := m.DocumentID.String()
		out.PayslipId, out.DocumentId = idOpt(m.PayslipID), &doc
	}
	if m.BookingDate != nil {
		d := clock.FormatDate(*m.BookingDate)
		out.BookingDate = &d
	}
	return out
}

func salaryItems(ms []port.SalaryMatch, sc scope.Scope) []*payrollv1.SalaryMatch {
	out := make([]*payrollv1.SalaryMatch, len(ms))
	for i, m := range ms {
		out[i] = salaryToProto(m, sc)
	}
	return out
}

// ListPayslips implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) ListPayslips(ctx context.Context, req *payrollv1.ListPayslipsRequest) (*payrollv1.ListPayslipsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.ListPayslipsResponse, error) {
		ls, err := scope.ListScopeFromProto(req.GetScope())
		if err != nil {
			return nil, apperr.Under("scope", err)
		}
		slips, err := s.uc.Payslips(ctx, sc, int(req.GetYear()), listScopeOr(ls))
		if err != nil {
			return nil, err
		}
		out := &payrollv1.ListPayslipsResponse{Items: make([]*payrollv1.Payslip, len(slips))}
		for i, p := range slips {
			out.Items[i] = payslipToProto(p, sc)
		}
		return out, nil
	})
}

// FixPayslip implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) FixPayslip(ctx context.Context, req *payrollv1.FixPayslipRequest) (*payrollv1.FixPayslipResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.FixPayslipResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		f, err := FixInput{Employer: req.Employer, Period: req.Period, Gross: req.GetGross(), Net: req.GetNet(), TaxGross: req.TaxGross,
			Lohnsteuer: req.Lohnsteuer, Soli: req.Soli, Kirchensteuer: req.Kirchensteuer, Payout: req.Payout}.fix()
		if err != nil {
			return nil, err
		}
		return &payrollv1.FixPayslipResponse{}, s.uc.FixPayslip(ctx, sc, id, f)
	})
}

// GetWageSummary implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) GetWageSummary(ctx context.Context, req *payrollv1.GetWageSummaryRequest) (*payrollv1.GetWageSummaryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.GetWageSummaryResponse, error) {
		ls, err := scope.ListScopeFromProto(req.GetScope())
		if err != nil {
			return nil, apperr.Under("scope", err)
		}
		sums, err := s.uc.WageSummaryIn(ctx, sc, int(req.GetYear()), listScopeOr(ls))
		if err != nil {
			return nil, err
		}
		out := &payrollv1.GetWageSummaryResponse{Items: make([]*payrollv1.WageSummary, len(sums))}
		for i, w := range sums {
			out.Items[i] = wageToProto(w, sc)
		}
		return out, nil
	})
}

// ListPayslipNotices implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) ListPayslipNotices(ctx context.Context, _ *payrollv1.ListPayslipNoticesRequest) (*payrollv1.ListPayslipNoticesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.ListPayslipNoticesResponse, error) {
		ns, err := s.uc.Notices(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &payrollv1.ListPayslipNoticesResponse{Items: make([]*payrollv1.Notice, len(ns))}
		for i, n := range ns {
			out.Items[i] = &payrollv1.Notice{Id: n.ID.String(), ReceivedAt: timestamppb.New(n.ReceivedAt)}
		}
		return out, nil
	})
}

// DismissPayslipNotice implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) DismissPayslipNotice(ctx context.Context, req *payrollv1.DismissPayslipNoticeRequest) (*payrollv1.DismissPayslipNoticeResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.DismissPayslipNoticeResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &payrollv1.DismissPayslipNoticeResponse{}, s.uc.DismissNotice(ctx, sc, id)
	})
}

// ParsePayrollDocument implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) ParsePayrollDocument(ctx context.Context, req *payrollv1.ParsePayrollDocumentRequest) (*payrollv1.ParsePayrollDocumentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.ParsePayrollDocumentResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &payrollv1.ParsePayrollDocumentResponse{}, s.uc.RequestParse(ctx, sc, id)
	})
}

// ListSalaryMatches implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) ListSalaryMatches(ctx context.Context, req *payrollv1.ListSalaryMatchesRequest) (*payrollv1.ListSalaryMatchesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.ListSalaryMatchesResponse, error) {
		ms, err := s.uc.SalaryMatches(ctx, sc, int(req.GetYear()))
		if err != nil {
			return nil, err
		}
		return &payrollv1.ListSalaryMatchesResponse{Items: salaryItems(ms, sc)}, nil
	})
}

// CheckSalary implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) CheckSalary(ctx context.Context, _ *payrollv1.CheckSalaryRequest) (*payrollv1.CheckSalaryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.CheckSalaryResponse, error) {
		return &payrollv1.CheckSalaryResponse{}, s.uc.RequestSalaryCheck(ctx, sc)
	})
}

// GetTransactionSalary implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) GetTransactionSalary(ctx context.Context, req *payrollv1.GetTransactionSalaryRequest) (*payrollv1.GetTransactionSalaryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.GetTransactionSalaryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		ms, err := s.uc.SalaryForTransactions(ctx, sc, []uuid.UUID{id})
		if err != nil {
			return nil, err
		}
		return &payrollv1.GetTransactionSalaryResponse{Items: salaryItems(ms, sc)}, nil
	})
}

// SetPayslipSalary implements payrollv1connect.PayrollServiceHandler.
func (s *RPCServer) SetPayslipSalary(ctx context.Context, req *payrollv1.SetPayslipSalaryRequest) (*payrollv1.SetPayslipSalaryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*payrollv1.SetPayslipSalaryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		tx := uuid.Nil
		if req.TransactionId != nil {
			if tx, err = parseID("transaction_id", req.GetTransactionId()); err != nil {
				return nil, err
			}
		}
		return &payrollv1.SetPayslipSalaryResponse{}, s.uc.SetSalary(ctx, sc, id, SalaryAction(protoconv.Short(req.GetAction())), tx)
	})
}
