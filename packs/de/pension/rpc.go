package pension

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/reflect/protoreflect"

	pensionv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/pension/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/pension/v1/pensionv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.pension.v1.PensionService for the web app (ARCH-V2 §7.3, Этап 5) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ pensionv1connect.PensionServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds PensionService to server.
func (s *RPCServer) Register(server *connect.Server) {
	pensionv1connect.RegisterPensionServiceHandler(server, s)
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

// days reads optional days in order, each under its field.
func days(fields []string, values ...*string) ([]*time.Time, error) {
	out := make([]*time.Time, len(values))
	for i, v := range values {
		d, err := parseOptionalDay(fields[i], v)
		if err != nil {
			return nil, err
		}
		out[i] = d
	}
	return out, nil
}

func eur(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func eurOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return eur(*d)
}

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func enumOpt[E interface {
	~int32
	Descriptor() protoreflect.EnumDescriptor
}](s string) *E {
	if s == "" {
		return nil
	}
	e := protoconv.Of[E](s)
	return &e
}

func profileToProto(p Profile) *pensionv1.Profile {
	return &pensionv1.Profile{BirthDate: dayOpt(p.BirthDate), RetirementOn: dayOpt(p.RetirementOn),
		TargetMode: protoconv.Of[pensionv1.TargetMode](p.TargetMode), TargetShare: amt(p.TargetShare, 3), TargetAmount: eurOpt(p.TargetAmount),
		FutureMode: protoconv.Of[pensionv1.FutureMode](p.FutureMode), FutureEp: amtPtr(p.FutureEP, 4),
		ForeignCountries: append([]string{}, p.ForeignCountries...), ForeignReported: p.ForeignReported, InfoReminder: p.InfoReminder,
		Saved: p.Saved}
}

func statementToProto(s Statement, delta *decimal.Decimal) *pensionv1.Statement {
	out := &pensionv1.Statement{Id: s.ID.String(), Kind: protoconv.Of[pensionv1.StatementKind](s.Kind), IssuedOn: clock.FormatDate(s.IssuedOn),
		Entitlement: eurOpt(s.Entitlement), Projected: eurOpt(s.Projected), Disability: eurOpt(s.Disability),
		Entgeltpunkte: amtPtr(s.Entgeltpunkte, 4), EpDelta: amtPtr(delta, 4), RetirementOn: dayOpt(s.RetirementOn),
		Status: protoconv.Of[pensionv1.StatementStatus](s.Status), Edited: s.Edited, FromDocument: s.DocumentID != nil,
		PeriodsCount: int32(len(s.Periods))}
	if s.otherPerson {
		out.OtherPerson = &s.otherPerson
	}
	if s.DocumentID != nil {
		id := s.DocumentID.String()
		out.DocumentId = &id
	}
	for _, c := range s.Contributions {
		out.Contributions = append(out.Contributions, &pensionv1.Contribution{Year: int32(c.Year), Employee: eur(c.Employee),
			Employer: eur(c.Employer)})
	}
	return out
}

func productToProto(p Product) *pensionv1.Product {
	return &pensionv1.Product{Id: p.ID.String(), Kind: protoconv.Of[pensionv1.ProductKind](p.Kind), Name: p.Name, Provider: p.Provider,
		Source: protoconv.Of[pensionv1.ProductSource](p.Source), MonthlyContribution: eurOpt(p.MonthlyContribution),
		ExpectedMonthly: eurOpt(p.ExpectedMonthly), Capital: eurOpt(p.Capital), AsOf: dayOpt(p.AsOf),
		Status: protoconv.Of[pensionv1.ProductStatus](p.Status)}
}

func findingToProto(f Finding) *pensionv1.Finding {
	out := &pensionv1.Finding{Kind: protoconv.Of[pensionv1.FindingKind](f.Kind), Months: int32(f.Months), From: dayOpt(f.From),
		To: dayOpt(f.To), Drv: eurOpt(f.DRV), Payroll: eurOpt(f.Payroll), Regime: enumOpt[pensionv1.Regime](string(f.Regime))}
	if f.Year > 0 {
		y := int32(f.Year)
		out.Year = &y
	}
	if f.Country != "" {
		c := f.Country
		out.Country = &c
	}
	return out
}

func projectionToProto(p Projection) *pensionv1.Projection {
	out := &pensionv1.Projection{RetirementOn: dayOpt(p.RetirementOn), RetirementFrom: enumOpt[pensionv1.RetirementFrom](p.RetirementFrom),
		YearsLeft: amt(p.YearsLeft, 2), EpNow: amtPtr(p.EPNow, 4), EpNowFrom: enumOpt[pensionv1.EpNowFrom](p.EPNowFrom),
		EpNowUnknown: p.EPNowUnknown, EpPerYear: amt(p.EPPerYear, 4), EpPerYearFrom: protoconv.Of[pensionv1.EpPerYearFrom](p.EPPerYearFrom),
		EpAtRetirement: amtPtr(p.EPAtRetirement, 4), Rentenwert: eur(p.Rentenwert), Gross: eurOpt(p.Gross), Net: eurOpt(p.Net),
		ProductsTotal: eur(p.ProductsTotal), Target: eurOpt(p.Target), TargetFrom: enumOpt[pensionv1.TargetMode](p.TargetFrom),
		NetPayMedian: eurOpt(p.NetPayMedian), Total: eurOpt(p.Total), Gap: eurOpt(p.Gap), StatementProjected: eurOpt(p.StatementProjected)}
	for _, pp := range p.Products {
		out.Products = append(out.Products, &pensionv1.ProductProjection{ProductId: pp.Product.ID.String(), Monthly: eurOpt(pp.Monthly),
			Estimated: pp.Estimated})
	}
	return out
}

func overviewToProto(o Overview) *pensionv1.GetPensionOverviewResponse {
	out := &pensionv1.GetPensionOverviewResponse{Profile: profileToProto(o.Profile), Projection: projectionToProto(o.Projection)}
	for _, s := range statementsNewestFirst(o) {
		out.Statements = append(out.Statements, statementToProto(s.Statement, s.Delta))
	}
	for _, p := range o.Periods {
		out.Periods = append(out.Periods, &pensionv1.Period{From: clock.FormatDate(p.From), To: clock.FormatDate(p.To),
			Kind: protoconv.Of[pensionv1.PeriodKind](p.Kind), Label: p.Label, Earnings: eurOpt(p.Earnings), Country: p.Country})
	}
	for _, p := range o.Products {
		out.Products = append(out.Products, productToProto(p))
	}
	for _, c := range o.Profile.ForeignCountries {
		out.Countries = append(out.Countries, &pensionv1.Country{Code: c, Regime: protoconv.Of[pensionv1.Regime](string(RegimeOf(c)))})
	}
	out.Gaps = &pensionv1.Gaps{HasVerlauf: o.Gaps.HasVerlauf, Cutoff: dayOpt(o.Cutoff), WaitingMonths: int32(o.Gaps.WaitingMonths),
		WaitingNeeded: waitingMonths, ContributionMonths: int32(o.Gaps.ContributionMonths)}
	for _, f := range o.Gaps.Findings {
		out.Gaps.Findings = append(out.Gaps.Findings, findingToProto(f))
	}
	out.Info = &pensionv1.Info{Status: protoconv.Of[pensionv1.InfoStatus](o.Info.Status), Kind: enumOpt[pensionv1.StatementKind](o.Info.Kind),
		LatestOn: dayOpt(o.Info.LatestOn), NextDue: dayOpt(o.Info.NextDue), EligibleOn: dayOpt(o.Info.EligibleOn),
		IntervalMonths: int32(o.Info.IntervalMonths)}
	if o.Info.Age != nil {
		a := int32(*o.Info.Age)
		out.Info.Age = &a
	}
	pp := paramsOn(o.Today)
	src := pp.Year.Source
	out.Params = &pensionv1.Params{Rentenwert: eur(pp.Rentenwert.Value), RentenwertFrom: clock.FormatDate(pp.Rentenwert.From),
		RentenwertSource: pp.Rentenwert.Source, AverageWage: amt(pp.Year.AverageWage, 0), AverageWageYear: int32(pp.Year.Year),
		AverageWageProvisional: pp.Year.Provisional, AverageWageSource: &src, BbgYear: amt(pp.Year.RVBBGYear, 0),
		EmployeeRate: amt(pp.EmployeeRate, 3), Deductions: amt(pp.Deductions, 4), RealReturn: amt(pp.RealReturn, 3),
		PayoutRate: amt(pp.PayoutRate, 3)}
	return out
}

// GetPensionOverview implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) GetPensionOverview(ctx context.Context, _ *pensionv1.GetPensionOverviewRequest) (*pensionv1.GetPensionOverviewResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.GetPensionOverviewResponse, error) {
		o, err := s.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		return overviewToProto(o), nil
	})
}

// SavePensionProfile implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) SavePensionProfile(ctx context.Context, req *pensionv1.SavePensionProfileRequest) (*pensionv1.SavePensionProfileResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.SavePensionProfileResponse, error) {
		ds, err := days([]string{"birth_date", "retirement_on"}, req.BirthDate, req.RetirementOn)
		if err != nil {
			return nil, err
		}
		p, err := (ProfileInput{BirthDate: ds[0], RetirementOn: ds[1], TargetMode: protoconv.Short(req.GetTargetMode()),
			TargetShare: req.GetTargetShare(), TargetAmount: req.TargetAmount, FutureMode: protoconv.Short(req.GetFutureMode()),
			FutureEP: req.FutureEp, ForeignCountries: append([]string{}, req.GetForeignCountries()...), ForeignReported: req.GetForeignReported(),
			Reminds: req.GetInfoReminder()}).profile()
		if err != nil {
			return nil, err
		}
		if p, err = s.uc.SaveProfile(ctx, sc, p); err != nil {
			return nil, err
		}
		return &pensionv1.SavePensionProfileResponse{Profile: profileToProto(p)}, nil
	})
}

// AddPensionStatement implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) AddPensionStatement(ctx context.Context, req *pensionv1.AddPensionStatementRequest) (*pensionv1.AddPensionStatementResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.AddPensionStatementResponse, error) {
		issued := req.GetIssuedOn()
		ds, err := days([]string{"issued_on", "retirement_on"}, &issued, req.RetirementOn)
		if err != nil {
			return nil, err
		}
		if ds[0] == nil {
			return nil, apperr.Field("issued_on", clock.RuleRequired, "a date is required")
		}
		v, err := statementValues(protoconv.Short(req.GetKind()), *ds[0], ds[1], req.Entitlement, req.Projected, req.Disability,
			req.Entgeltpunkte)
		if err != nil {
			return nil, err
		}
		st, err := s.uc.AddStatement(ctx, sc, v)
		if err != nil {
			return nil, err
		}
		return &pensionv1.AddPensionStatementResponse{Statement: statementToProto(st, nil)}, nil
	})
}

// UpdatePensionStatement implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) UpdatePensionStatement(ctx context.Context, req *pensionv1.UpdatePensionStatementRequest) (*pensionv1.UpdatePensionStatementResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.UpdatePensionStatementResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		ds, err := days([]string{"issued_on", "retirement_on"}, req.IssuedOn, req.RetirementOn)
		if err != nil {
			return nil, err
		}
		p, err := statementPatch(ds[0], ds[1], req.Dismissed, req.Entitlement, req.Projected, req.Disability, req.Entgeltpunkte)
		if err != nil {
			return nil, err
		}
		st, err := s.uc.UpdateStatement(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &pensionv1.UpdatePensionStatementResponse{Statement: statementToProto(st, nil)}, nil
	})
}

// DeletePensionStatement implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) DeletePensionStatement(ctx context.Context, req *pensionv1.DeletePensionStatementRequest) (*pensionv1.DeletePensionStatementResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.DeletePensionStatementResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &pensionv1.DeletePensionStatementResponse{}, s.uc.DeleteStatement(ctx, sc, id)
	})
}

// AddPensionProduct implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) AddPensionProduct(ctx context.Context, req *pensionv1.AddPensionProductRequest) (*pensionv1.AddPensionProductResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.AddPensionProductResponse, error) {
		asOf, err := parseOptionalDay("as_of", req.AsOf)
		if err != nil {
			return nil, err
		}
		v, err := productValues(protoconv.Short(req.GetKind()), req.GetName(), req.Provider, asOf, req.MonthlyContribution,
			req.ExpectedMonthly, req.Capital)
		if err != nil {
			return nil, err
		}
		p, err := s.uc.AddProduct(ctx, sc, v)
		if err != nil {
			return nil, err
		}
		return &pensionv1.AddPensionProductResponse{Product: productToProto(p)}, nil
	})
}

// UpdatePensionProduct implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) UpdatePensionProduct(ctx context.Context, req *pensionv1.UpdatePensionProductRequest) (*pensionv1.UpdatePensionProductResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.UpdatePensionProductResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		asOf, err := parseOptionalDay("as_of", req.AsOf)
		if err != nil {
			return nil, err
		}
		var kind *string
		if req.Kind != nil {
			k := protoconv.Short(req.GetKind())
			kind = &k
		}
		pt, err := productPatch(kind, req.Name, req.Provider, asOf, req.Dismissed, req.MonthlyContribution, req.ExpectedMonthly,
			req.Capital)
		if err != nil {
			return nil, err
		}
		p, err := s.uc.UpdateProduct(ctx, sc, id, pt)
		if err != nil {
			return nil, err
		}
		return &pensionv1.UpdatePensionProductResponse{Product: productToProto(p)}, nil
	})
}

// DeletePensionProduct implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) DeletePensionProduct(ctx context.Context, req *pensionv1.DeletePensionProductRequest) (*pensionv1.DeletePensionProductResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.DeletePensionProductResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &pensionv1.DeletePensionProductResponse{}, s.uc.DeleteProduct(ctx, sc, id)
	})
}

// CheckPension implements pensionv1connect.PensionServiceHandler.
func (s *RPCServer) CheckPension(ctx context.Context, _ *pensionv1.CheckPensionRequest) (*pensionv1.CheckPensionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*pensionv1.CheckPensionResponse, error) {
		return &pensionv1.CheckPensionResponse{}, s.uc.RequestCheck(ctx, sc)
	})
}
