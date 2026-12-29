package rent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	rentv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/rent/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/rent/v1/rentv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.rent.v1.RentService for the web app (ARCH-V2 §7.3, Этап 4) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ rentv1connect.RentServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds RentService to server.
func (s *RPCServer) Register(server *connect.Server) {
	rentv1connect.RegisterRentServiceHandler(server, s)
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

// withID is call for a request on one row: its id parsed first.
func withID[R any](ctx context.Context, rawID string, fn func(sc scope.Scope, id uuid.UUID) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(sc, id)
	})
}

// parseID reads a request id; protovalidate checked its form.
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

func parseDay(field, s string) (time.Time, error) {
	d, err := clock.ParseDate(s)
	if err != nil {
		return time.Time{}, apperr.Under(field, err)
	}
	return civil(d), nil
}

func parseOptionalDay(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := clock.ParseOptionalDate(*s)
	if err != nil {
		return nil, apperr.Under(field, err)
	}
	return civilPtr(d), nil
}

// eur is a rent or a cost: euros with two decimals, as REST writes it.
func eur(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func eurOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return eur(*d)
}

func dayOf(t time.Time) string { return clock.FormatDate(t) }

func dayOpt(t *time.Time) *string {
	if t == nil || t.IsZero() {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func idOpt(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func stepToProto(s Step, viewer uuid.UUID) *rentv1.Step {
	return &rentv1.Step{Id: s.ID.String(), LeaseId: s.LeaseID.String(), From: dayOf(s.From), Net: eurOpt(s.Net), Gross: eurOpt(s.Gross),
		Kind: s.Kind, Status: protoconv.Of[rentv1.StepStatus](s.Status), Source: protoconv.Of[rentv1.StepSource](s.Source), Note: s.Note,
		IsShared: s.Visibility == scope.Household, IsMine: s.OwnerID == viewer}
}

func checkToProto(c RequestCheck) *rentv1.RequestCheck {
	return &rentv1.RequestCheck{Kind: c.Kind, Current: eurOpt(c.Current), Requested: eur(c.Requested), Increase: eurOpt(c.Increase),
		IncreasePct: amtPtr(c.IncreasePct), ReplyBy: dayOpt(c.ReplyBy), SueBy: dayOpt(c.SueBy), OwedFrom: dayOf(c.OwedFrom),
		LastChange: dayOpt(c.LastChange), CapPct: c.CapPct.String(), CapReduced: c.CapReduced, CapBase: eurOpt(c.CapBase),
		CapBaseDate: dayOf(c.CapBaseDate), CapLimit: eurOpt(c.CapLimit), RequestedPerM2: amtPtr(c.RequestedPerM2),
		RefPerM2: amtPtr(c.RefPerM2), RefSource: c.RefSource, RefLimit: eurOpt(c.RefLimit), UpperLimit: eurOpt(c.UpperLimit),
		IndexLimit: eurOpt(c.IndexLimit), Allowed: eur(c.Allowed), Void: c.Void, Issues: issues(c.Issues)}
}

func requestToProto(r Request, c RequestCheck, viewer uuid.UUID) *rentv1.IncreaseRequest {
	return &rentv1.IncreaseRequest{Id: r.ID.String(), LeaseId: r.LeaseID.String(), Kind: r.Kind, ReceivedOn: dayOf(r.ReceivedOn),
		LetterDate: dayOpt(r.LetterDate), RequestedRent: eur(r.RequestedRent), RequestedFrom: dayOpt(r.RequestedFrom),
		Basis: protoconv.Of[rentv1.Basis](r.Basis), LandlordRef: amtPtr(r.LandlordRef), IndexOld: amtPtr(r.IndexOld),
		IndexNew: amtPtr(r.IndexNew), Decision: protoconv.Of[rentv1.Decision](r.Decision), DecidedOn: dayOpt(r.DecidedOn),
		AgreedRent: eurOpt(r.AgreedRent), Note: r.Note, IsMine: r.OwnerID == viewer, Check: checkToProto(c)}
}

func seriesToProto(s *Series) *rentv1.Series {
	out := &rentv1.Series{Iban: s.IBAN, Name: s.Name, Shared: s.Shared, First: dayOf(s.First), Last: dayOf(s.Last),
		Points: make([]*rentv1.SeriesPoint, len(s.Points)), Steps: make([]*rentv1.SeriesStep, len(s.Steps))}
	for i, p := range s.Points {
		out.Points[i] = &rentv1.SeriesPoint{Month: dayOf(p.Month), Amount: eur(p.Amount), Count: int32(p.Count)}
	}
	for i, x := range s.Steps {
		out.Steps[i] = &rentv1.SeriesStep{From: dayOf(x.From), Old: eur(x.Old), New: eur(x.New)}
	}
	return out
}

func leaseToProto(v LeaseView, viewer uuid.UUID) *rentv1.Lease {
	l := v.Lease
	out := &rentv1.Lease{Id: l.ID.String(), Status: protoconv.Of[rentv1.LeaseStatus](l.Status), Title: l.Title, Landlord: l.Landlord,
		LandlordAddress: l.LandlordAddress, LandlordIban: l.LandlordIBAN, TenantNames: l.TenantNames, PropertyAddress: l.PropertyAddress,
		ContractId: idOpt(l.ContractID), DocumentId: idOpt(l.DocumentID), City: protoconv.Of[rentv1.City](l.City),
		StartOn: dayOpt(l.StartOn), EndOn: dayOpt(l.EndOn), AreaM2: amtPtr(l.AreaM2), RentKind: protoconv.Of[rentv1.RentKind](l.RentKind),
		PrepayOperating: eurOpt(l.PrepayOperating), PrepayHeating: eurOpt(l.PrepayHeating),
		Mietspiegel: &rentv1.Mietspiegel{Edition: l.MS.Edition, Field: l.MS.Field, Lower: amtPtr(l.MS.Lower), Mid: amtPtr(l.MS.Mid),
			Upper: amtPtr(l.MS.Upper), Own: amtPtr(l.MS.Own)},
		StartRef: amtPtr(l.StartRef), PrevRent: eurOpt(l.PrevRent), NewBuild: l.NewBuild, Modernised: l.Modernised,
		IndexBaseMonth: dayOpt(l.IndexBaseMonth), IndexBaseValue: amtPtr(l.IndexBaseValue), Source: protoconv.Of[rentv1.LeaseSource](l.Source),
		Note: l.Note, IsShared: l.Visibility == scope.Household, IsMine: l.OwnerID == viewer}
	for _, s := range v.shownSteps() {
		out.Steps = append(out.Steps, stepToProto(s, viewer))
	}
	for _, r := range v.shownRequests() {
		out.Requests = append(out.Requests, requestToProto(r.Request, r.Check, viewer))
	}
	o := v.Outlook
	out.Outlook = &rentv1.Outlook{Current: eurOpt(o.Current), PerM2: amtPtr(o.PerM2), EarliestRequest: dayOpt(o.EarliestRequest),
		EarliestEffective: dayOpt(o.EarliestEffective), CapLimit: eurOpt(o.CapLimit), CapPct: o.CapPct.String(), RefLimit: eurOpt(o.RefLimit),
		Issues: issues(o.Issues)}
	if o.NextStaffel != nil {
		out.Outlook.NextStaffelFrom, out.Outlook.NextStaffelNet = dayOpt(&o.NextStaffel.From), eurOpt(o.NextStaffel.Net)
	}
	m := v.MPB
	out.Mpb = &rentv1.Mpb{Applies: m.Applies, Reason: m.Reason, StartRent: eurOpt(m.StartRent), Limit: eurOpt(m.Limit),
		RefLimit: eurOpt(m.RefLimit), Over: m.Over, Excess: eurOpt(m.Excess), RuegeBy: dayOpt(m.RuegeBy), Issues: issues(m.Issues)}
	if v.Series != nil {
		out.Series = seriesToProto(v.Series)
	}
	if v.Contract != nil {
		out.Contract = &rentv1.ContractRef{Id: v.Contract.ID.String(), Name: v.Contract.Name, Amount: eur(v.Contract.Amount)}
	}
	return out
}

func statementToProto(v StatementView) *rentv1.Statement {
	st, c := v.Statement, v.Check
	out := &rentv1.Statement{Id: st.ID.String(), LeaseId: idOpt(st.LeaseID), DocumentId: idOpt(st.DocumentID),
		Source: protoconv.Of[rentv1.StatementSource](st.Source), Title: st.Title, PeriodFrom: dayOpt(st.PeriodFrom),
		PeriodTo: dayOpt(st.PeriodTo), ReceivedOn: dayOpt(st.ReceivedOn), AreaM2: amtPtr(st.AreaM2),
		Lines: make([]*rentv1.CostLine, len(st.Lines)), LinesManual: st.LinesManual,
		HeatingMode: protoconv.Of[rentv1.HeatingMode](st.HeatingMode), HeatingManual: st.HeatingManual,
		RemoteReadable: protoconv.Of[rentv1.TriState](st.RemoteReadable), MonthlyInfo: protoconv.Of[rentv1.TriState](st.MonthlyInfo),
		Balance: eurOpt(st.Balance), Advances: eurOpt(st.Advances), IsShared: st.Visibility == scope.Household, IsMine: v.Mine}
	for i, l := range st.Lines {
		out.Lines[i] = &rentv1.CostLine{Cat: protoconv.Of[rentv1.Category](l.Cat), Label: l.Label, Amount: eur(l.Amount)}
	}
	out.Check = &rentv1.StatementCheck{Months: int32(c.Months), Area: amtPtr(c.Area), Benchmark: c.Benchmark,
		Cats: make([]*rentv1.CatCheck, len(c.Cats)), Total: eur(c.Total), ColdPerM2: amtPtr(c.ColdPerM2), WarmPerM2: amtPtr(c.WarmPerM2),
		HeatingTotal: eur(c.HeatingTotal), HeatCutPct: c.HeatCutPct.String(), HeatCut: eur(c.HeatCut), HeatCutMaybe: c.HeatCutMaybe,
		NotAllowed: eur(c.NotAllowed), ObjectionBy: dayOpt(c.ObjectionBy), Flags: issues(c.Flags)}
	for i, cc := range c.Cats {
		out.Check.Cats[i] = &rentv1.CatCheck{Cat: protoconv.Of[rentv1.Category](cc.Cat), Amount: eur(cc.Amount),
			PerM2Month: amtPtr(cc.PerM2Month), Mean: amtPtr(cc.Mean), Upper: amtPtr(cc.Upper), Flag: cc.Flag}
	}
	return out
}

func letterToProto(l Letter) *rentv1.Letter {
	return &rentv1.Letter{Kind: l.Kind, Subject: l.Subject, Body: l.Body, Explanation: l.Explanation}
}

// decField is one decimal string of a request and where it goes.
type decField struct {
	dst   **decimal.Decimal
	src   *string
	field string
}

// decimals reads the request's decimal strings into their fields, as REST's parseAmt does.
func decimals(fields ...decField) error {
	for _, f := range fields {
		v, err := parseAmt(f.src, f.field)
		if err != nil {
			return err
		}
		*f.dst = v
	}
	return nil
}

func leaseInputOf(b *rentv1.LeaseFields) (LeaseInput, error) {
	if b == nil {
		return LeaseInput{}, ErrInvalid
	}
	in := LeaseInput{Title: b.GetTitle(), Landlord: b.GetLandlord(), LandlordAddress: b.GetLandlordAddress(),
		LandlordIBAN: b.GetLandlordIban(), TenantNames: b.GetTenantNames(), PropertyAddress: b.GetPropertyAddress(),
		City: protoconv.Short(b.GetCity()), RentKind: protoconv.Short(b.GetRentKind()), NewBuild: b.GetNewBuild(),
		Modernised: b.GetModernised(), Note: b.GetNote(), Shared: b.IsShared}
	var err error
	if in.ContractID, err = parseOptionalID("lease.contract_id", b.ContractId); err != nil {
		return in, err
	}
	if in.DocumentID, err = parseOptionalID("lease.document_id", b.DocumentId); err != nil {
		return in, err
	}
	for _, d := range []struct {
		field string
		src   *string
		dst   **time.Time
	}{{"lease.start_on", b.StartOn, &in.StartOn}, {"lease.end_on", b.EndOn, &in.EndOn},
		{"lease.index_base_month", b.IndexBaseMonth, &in.IndexBaseMonth}} {
		if *d.dst, err = parseOptionalDay(d.field, d.src); err != nil {
			return in, err
		}
	}
	fields := []decField{{&in.AreaM2, b.AreaM2, "area_m2"}, {&in.PrepayOperating, b.PrepayOperating, "prepay_operating"},
		{&in.PrepayHeating, b.PrepayHeating, "prepay_heating"}, {&in.StartRef, b.StartRef, "start_ref"},
		{&in.PrevRent, b.PrevRent, "prev_rent"}, {&in.IndexBaseValue, b.IndexBaseValue, "index_base_value"},
		{&in.StartRent, b.StartRent, "start_rent"}}
	if ms := b.Mietspiegel; ms != nil {
		in.MS.Edition, in.MS.Field = ms.Edition, ms.Field
		fields = append(fields, decField{&in.MS.Lower, ms.Lower, "mietspiegel.lower"}, decField{&in.MS.Mid, ms.Mid, "mietspiegel.mid"},
			decField{&in.MS.Upper, ms.Upper, "mietspiegel.upper"}, decField{&in.MS.Own, ms.Own, "mietspiegel.own"})
	}
	return in, decimals(fields...)
}

func stepInputOf(b *rentv1.StepFields) (StepInput, error) {
	if b == nil {
		return StepInput{}, ErrInvalid
	}
	from, err := parseDay("step.from", b.GetFrom())
	if err != nil {
		return StepInput{}, err
	}
	in := StepInput{From: from, Kind: b.GetKind(), Note: b.GetNote()}
	return in, decimals(decField{&in.Net, b.Net, "net"}, decField{&in.Gross, b.Gross, "gross"})
}

func requestInputOf(b *rentv1.RequestFields) (RequestInput, error) {
	if b == nil {
		return RequestInput{}, ErrInvalid
	}
	in := RequestInput{Kind: b.GetKind(), Basis: protoconv.Short(b.GetBasis()), Decision: protoconv.Short(b.GetDecision()),
		Note: b.GetNote()}
	var err error
	if in.ReceivedOn, err = parseDay("request.received_on", b.GetReceivedOn()); err != nil {
		return in, err
	}
	for _, d := range []struct {
		field string
		src   *string
		dst   **time.Time
	}{{"request.letter_date", b.LetterDate, &in.LetterDate}, {"request.requested_from", b.RequestedFrom, &in.RequestedFrom},
		{"request.decided_on", b.DecidedOn, &in.DecidedOn}} {
		if *d.dst, err = parseOptionalDay(d.field, d.src); err != nil {
			return in, err
		}
	}
	rr := b.GetRequestedRent()
	req, err := parseAmt(&rr, "requested_rent")
	if err != nil || req == nil {
		return in, fmt.Errorf("%w: requested_rent", ErrInvalid)
	}
	in.RequestedRent = *req
	return in, decimals(decField{&in.LandlordRef, b.LandlordRef, "landlord_ref"}, decField{&in.IndexOld, b.IndexOld, "index_old"},
		decField{&in.IndexNew, b.IndexNew, "index_new"}, decField{&in.AgreedRent, b.AgreedRent, "agreed_rent"})
}

func statementInputOf(b *rentv1.StatementFields) (StatementInput, error) {
	if b == nil {
		return StatementInput{}, ErrInvalid
	}
	in := StatementInput{Title: b.GetTitle(), HeatingMode: protoconv.Short(b.GetHeatingMode()),
		RemoteReadable: protoconv.Short(b.GetRemoteReadable()), MonthlyInfo: protoconv.Short(b.GetMonthlyInfo()), Shared: b.IsShared}
	var err error
	if in.LeaseID, err = parseOptionalID("statement.lease_id", b.LeaseId); err != nil {
		return in, err
	}
	for _, d := range []struct {
		field string
		src   *string
		dst   **time.Time
	}{{"statement.period_from", b.PeriodFrom, &in.PeriodFrom}, {"statement.period_to", b.PeriodTo, &in.PeriodTo},
		{"statement.received_on", b.ReceivedOn, &in.ReceivedOn}} {
		if *d.dst, err = parseOptionalDay(d.field, d.src); err != nil {
			return in, err
		}
	}
	if err := decimals(decField{&in.AreaM2, b.AreaM2, "area_m2"}, decField{&in.Balance, b.Balance, "balance"},
		decField{&in.Advances, b.Advances, "advances"}); err != nil {
		return in, err
	}
	if b.GetLinesSet() || len(b.GetLines()) > 0 {
		in.Lines = make([]CostLine, 0, len(b.GetLines()))
		for _, l := range b.GetLines() {
			a, err := parseAmt(&l.Amount, "line amount")
			if err != nil || a == nil {
				return in, fmt.Errorf("%w: line amount", ErrInvalid)
			}
			in.Lines = append(in.Lines, CostLine{Cat: protoconv.Short(l.GetCat()), Label: l.GetLabel(), Amount: *a})
		}
	}
	return in, nil
}

// GetRent implements rentv1connect.RentServiceHandler.
func (s *RPCServer) GetRent(ctx context.Context, _ *rentv1.GetRentRequest) (*rentv1.GetRentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*rentv1.GetRentResponse, error) {
		o, err := s.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &rentv1.GetRentResponse{Leases: make([]*rentv1.Lease, len(o.Leases)), Statements: make([]*rentv1.Statement, len(o.Statements)),
			Unmatched: make([]*rentv1.Series, len(o.Unmatched))}
		for i, l := range o.Leases {
			out.Leases[i] = leaseToProto(l, sc.UserID)
		}
		for i, st := range o.Statements {
			out.Statements[i] = statementToProto(st)
		}
		for i, se := range o.Unmatched {
			out.Unmatched[i] = seriesToProto(se)
		}
		return out, nil
	})
}

// CheckRent implements rentv1connect.RentServiceHandler.
func (s *RPCServer) CheckRent(ctx context.Context, _ *rentv1.CheckRentRequest) (*rentv1.CheckRentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*rentv1.CheckRentResponse, error) {
		return &rentv1.CheckRentResponse{}, s.uc.RequestCheck(ctx, sc)
	})
}

// CreateLease implements rentv1connect.RentServiceHandler.
func (s *RPCServer) CreateLease(ctx context.Context, req *rentv1.CreateLeaseRequest) (*rentv1.CreateLeaseResponse, error) {
	return call(ctx, func(sc scope.Scope) (*rentv1.CreateLeaseResponse, error) {
		in, err := leaseInputOf(req.GetLease())
		if err != nil {
			return nil, err
		}
		v, err := s.uc.CreateLease(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.CreateLeaseResponse{Lease: leaseToProto(v, sc.UserID)}, nil
	})
}

// UpdateLease implements rentv1connect.RentServiceHandler.
func (s *RPCServer) UpdateLease(ctx context.Context, req *rentv1.UpdateLeaseRequest) (*rentv1.UpdateLeaseResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.UpdateLeaseResponse, error) {
		in, err := leaseInputOf(req.GetLease())
		if err != nil {
			return nil, err
		}
		v, err := s.uc.UpdateLease(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.UpdateLeaseResponse{Lease: leaseToProto(v, sc.UserID)}, nil
	})
}

// DeleteLease implements rentv1connect.RentServiceHandler.
func (s *RPCServer) DeleteLease(ctx context.Context, req *rentv1.DeleteLeaseRequest) (*rentv1.DeleteLeaseResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.DeleteLeaseResponse, error) {
		return &rentv1.DeleteLeaseResponse{}, s.uc.DeleteLease(ctx, sc, id)
	})
}

// SetLeaseStatus implements rentv1connect.RentServiceHandler.
func (s *RPCServer) SetLeaseStatus(ctx context.Context, req *rentv1.SetLeaseStatusRequest) (*rentv1.SetLeaseStatusResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.SetLeaseStatusResponse, error) {
		v, err := s.uc.SetLeaseStatus(ctx, sc, id, protoconv.Short(req.GetAction()))
		if err != nil {
			return nil, err
		}
		return &rentv1.SetLeaseStatusResponse{Lease: leaseToProto(v, sc.UserID)}, nil
	})
}

// AddStep implements rentv1connect.RentServiceHandler.
func (s *RPCServer) AddStep(ctx context.Context, req *rentv1.AddStepRequest) (*rentv1.AddStepResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.AddStepResponse, error) {
		in, err := stepInputOf(req.GetStep())
		if err != nil {
			return nil, err
		}
		st, err := s.uc.AddStep(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.AddStepResponse{Step: stepToProto(st, sc.UserID)}, nil
	})
}

// UpdateStep implements rentv1connect.RentServiceHandler.
func (s *RPCServer) UpdateStep(ctx context.Context, req *rentv1.UpdateStepRequest) (*rentv1.UpdateStepResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.UpdateStepResponse, error) {
		in, err := stepInputOf(req.GetStep())
		if err != nil {
			return nil, err
		}
		st, err := s.uc.UpdateStep(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.UpdateStepResponse{Step: stepToProto(st, sc.UserID)}, nil
	})
}

// DeleteStep implements rentv1connect.RentServiceHandler.
func (s *RPCServer) DeleteStep(ctx context.Context, req *rentv1.DeleteStepRequest) (*rentv1.DeleteStepResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.DeleteStepResponse, error) {
		return &rentv1.DeleteStepResponse{}, s.uc.DeleteStep(ctx, sc, id)
	})
}

// AddIncreaseRequest implements rentv1connect.RentServiceHandler.
func (s *RPCServer) AddIncreaseRequest(ctx context.Context, req *rentv1.AddIncreaseRequestRequest) (*rentv1.AddIncreaseRequestResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.AddIncreaseRequestResponse, error) {
		in, err := requestInputOf(req.GetRequest())
		if err != nil {
			return nil, err
		}
		v, err := s.uc.AddRequest(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.AddIncreaseRequestResponse{Request: requestToProto(v.Request, v.Check, sc.UserID)}, nil
	})
}

// UpdateIncreaseRequest implements rentv1connect.RentServiceHandler.
func (s *RPCServer) UpdateIncreaseRequest(ctx context.Context, req *rentv1.UpdateIncreaseRequestRequest) (*rentv1.UpdateIncreaseRequestResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.UpdateIncreaseRequestResponse, error) {
		in, err := requestInputOf(req.GetRequest())
		if err != nil {
			return nil, err
		}
		v, err := s.uc.UpdateRequest(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.UpdateIncreaseRequestResponse{Request: requestToProto(v.Request, v.Check, sc.UserID)}, nil
	})
}

// DeleteIncreaseRequest implements rentv1connect.RentServiceHandler.
func (s *RPCServer) DeleteIncreaseRequest(ctx context.Context, req *rentv1.DeleteIncreaseRequestRequest) (*rentv1.DeleteIncreaseRequestResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.DeleteIncreaseRequestResponse, error) {
		return &rentv1.DeleteIncreaseRequestResponse{}, s.uc.DeleteRequest(ctx, sc, id)
	})
}

// BuildIncreaseRequestLetter implements rentv1connect.RentServiceHandler.
func (s *RPCServer) BuildIncreaseRequestLetter(ctx context.Context, req *rentv1.BuildIncreaseRequestLetterRequest) (*rentv1.BuildIncreaseRequestLetterResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.BuildIncreaseRequestLetterResponse, error) {
		l, err := s.uc.RequestLetter(ctx, sc, id, protoconv.Short(req.GetKind()))
		if err != nil {
			return nil, err
		}
		return &rentv1.BuildIncreaseRequestLetterResponse{Letter: letterToProto(l)}, nil
	})
}

// BuildRuegeLetter implements rentv1connect.RentServiceHandler.
func (s *RPCServer) BuildRuegeLetter(ctx context.Context, req *rentv1.BuildRuegeLetterRequest) (*rentv1.BuildRuegeLetterResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.BuildRuegeLetterResponse, error) {
		l, err := s.uc.RuegeLetter(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &rentv1.BuildRuegeLetterResponse{Letter: letterToProto(l)}, nil
	})
}

// CreateStatement implements rentv1connect.RentServiceHandler.
func (s *RPCServer) CreateStatement(ctx context.Context, req *rentv1.CreateStatementRequest) (*rentv1.CreateStatementResponse, error) {
	return call(ctx, func(sc scope.Scope) (*rentv1.CreateStatementResponse, error) {
		in, err := statementInputOf(req.GetStatement())
		if err != nil {
			return nil, err
		}
		v, err := s.uc.CreateStatement(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.CreateStatementResponse{Statement: statementToProto(v)}, nil
	})
}

// UpdateStatement implements rentv1connect.RentServiceHandler.
func (s *RPCServer) UpdateStatement(ctx context.Context, req *rentv1.UpdateStatementRequest) (*rentv1.UpdateStatementResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.UpdateStatementResponse, error) {
		in, err := statementInputOf(req.GetStatement())
		if err != nil {
			return nil, err
		}
		v, err := s.uc.UpdateStatement(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &rentv1.UpdateStatementResponse{Statement: statementToProto(v)}, nil
	})
}

// DeleteStatement implements rentv1connect.RentServiceHandler.
func (s *RPCServer) DeleteStatement(ctx context.Context, req *rentv1.DeleteStatementRequest) (*rentv1.DeleteStatementResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.DeleteStatementResponse, error) {
		return &rentv1.DeleteStatementResponse{}, s.uc.DeleteStatement(ctx, sc, id)
	})
}

// BuildStatementLetter implements rentv1connect.RentServiceHandler.
func (s *RPCServer) BuildStatementLetter(ctx context.Context, req *rentv1.BuildStatementLetterRequest) (*rentv1.BuildStatementLetterResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*rentv1.BuildStatementLetterResponse, error) {
		l, err := s.uc.StatementLetter(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &rentv1.BuildStatementLetterResponse{Letter: letterToProto(l)}, nil
	})
}
