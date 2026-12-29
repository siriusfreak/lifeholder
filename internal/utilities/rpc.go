package utilities

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	utilv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/utilities/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/utilities/v1/utilitiesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.utilities.v1.UtilityService for the web app (ARCH-V2 §7.3, Этап 4) over
// the same use cases as the REST Server, which stays until the web app has moved over; reading a
// meter photo stays the REST upload (POST /api/utilities/scan), which stores nothing. Request
// shapes are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ utilitiesv1connect.UtilityServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds UtilityService to server.
func (s *RPCServer) Register(server *connect.Server) {
	utilitiesv1connect.RegisterUtilityServiceHandler(server, s)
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
	return d, nil
}

func parseOptionalDay(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := parseDay(field, *s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// days reads the request's optional dates into their fields.
func days(fields ...dayField) error {
	for _, f := range fields {
		d, err := parseOptionalDay(f.field, f.src)
		if err != nil {
			return err
		}
		*f.dst = d
	}
	return nil
}

type dayField struct {
	field string
	src   *string
	dst   **time.Time
}

// decimals reads the request's decimal strings into their fields, as REST's parseAmount does.
func decimals(fields ...decField) error {
	for _, f := range fields {
		d, err := parseAmount(f.src)
		if err != nil {
			return err
		}
		*f.dst = d
	}
	return nil
}

type decField struct {
	src *string
	dst **decimal.Decimal
}

// eur is a euro amount; REST writes it with places decimals (the stored ones as stored).
func eur(d decimal.Decimal, places int32) *commonv1.Money {
	return pmoney.ToProto(pmoney.New(d.Round(places), "EUR"))
}

func eurOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return eur(*d, 2)
}

func dayStr(t time.Time) string { return clock.FormatDate(t) }

func dayOpt(t *time.Time) *string {
	if t == nil {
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

func tsOpt(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func intOpt(n *int) *int32 {
	if n == nil {
		return nil
	}
	v := int32(*n)
	return &v
}

func contractToProto(c Contract, me uuid.UUID, today time.Time) *utilv1.Contract {
	out := &utilv1.Contract{Id: c.ID.String(), Kind: protoconv.Of[utilv1.Kind](c.Kind), Provider: c.Provider, Payee: c.Payee,
		CustomerNumber: c.CustomerNumber, MeterNumber: c.MeterNumber, Unit: protoconv.Of[utilv1.Unit](c.Unit), Conversion: optAmount(c.Conversion),
		UnitPriceCt: optAmount(c.UnitPriceCt), BasePriceYear: eurOpt(c.BasePriceYear), Abschlag: eurOpt(c.Abschlag),
		PeriodStart: dayOpt(c.PeriodStart), PriceGuaranteeUntil: dayOpt(c.GuaranteeUntil), SubscriptionId: idOpt(c.SubscriptionID),
		Reminders: c.Reminders, Notes: c.Notes, Mine: c.OwnerID == me, Shared: c.Visibility == scope.Household, CheckedAt: tsOpt(c.CheckedAt),
		MeterId: c.MeterID.String(), SupplyType: protoconv.Of[utilv1.SupplyType](c.SupplyType),
		Status: protoconv.Of[utilv1.ContractStatus](c.Status(today)), SupplyFrom: dayOpt(c.SupplyFrom), SupplyTo: dayOpt(c.SupplyTo),
		ConfirmedOn: dayOpt(c.ConfirmedOn), WithdrawnOn: dayOpt(c.WithdrawnOn), ContractNumber: c.ContractNumber,
		MinTermUntil: dayOpt(c.MinTermUntil),
		Notice:       &utilv1.Notice{Value: intOpt(c.Notice.Value), MonthEnd: c.Notice.MonthEnd, Anytime: c.Notice.Anytime},
		Bonus: &utilv1.Bonus{Amount: eurOpt(c.Bonus.Amount), ConditionMonths: intOpt(c.Bonus.ConditionMonths), DueOn: dayOpt(c.Bonus.DueOn),
			PaidOn: dayOpt(c.Bonus.PaidOn)},
		FinalBill: &utilv1.FinalBill{DocumentId: idOpt(c.FinalBill.DocumentID), On: dayOpt(c.FinalBill.On), Balance: eurOpt(c.FinalBill.Balance)},
		Origin:    protoconv.Of[utilv1.ContractOrigin](c.Origin)}
	if c.Notice.Unit != "" {
		u := protoconv.Of[utilv1.NoticeUnit](c.Notice.Unit)
		out.Notice.Unit = &u
	}
	if c.GuaranteeScope != "" {
		g := protoconv.Of[utilv1.GuaranteeScope](c.GuaranteeScope)
		out.PriceGuaranteeScope = &g
	}
	if c.Bonus.Kind != "" {
		k := protoconv.Of[utilv1.BonusKind](c.Bonus.Kind)
		out.Bonus.Kind = &k
	}
	return out
}

func readingToProto(r Reading, me uuid.UUID) *utilv1.Reading {
	kind := r.Kind
	if kind == "" {
		kind = ReadingActual
	}
	return &utilv1.Reading{Id: r.ID.String(), ReadOn: dayStr(r.ReadOn), Value: r.Value.String(), Source: protoconv.Of[utilv1.Source](r.Source),
		ByMe: r.EnteredBy == me, Kind: protoconv.Of[utilv1.ReadingKind](kind), MeterId: r.MeterID.String(), ContractId: idOpt(r.ContractID),
		DocumentId: idOpt(r.DocumentID)}
}

func projectionToProto(p Projection) *utilv1.Projection {
	return &utilv1.Projection{PeriodFrom: dayStr(p.PeriodFrom), PeriodTo: dayStr(p.PeriodTo), From: dayStr(p.From), To: dayStr(p.To),
		Units: p.Units.String(), DailyUnits: p.DailyUnits.String(), AnnualUnits: p.AnnualUnits.String(), AnnualBilled: p.AnnualBilled.String(),
		ConversionEstimated: p.ConversionEstimated, Cost: eur(p.Cost, 2), PaidSoFar: eur(p.PaidSoFar, 2), PaidMonths: int32(p.PaidMonths),
		Planned: p.Planned, Abschlaege: eur(p.Abschlaege, 2), Balance: eur(p.Balance, 2), GapPct: p.GapPct.StringFixed(1),
		OverThreshold: p.OverThreshold(), SuggestedAbschlag: eur(p.SuggestedAbschlag, 0)}
}

func billToProto(b BillCheck) *utilv1.BillCheck {
	out := &utilv1.BillCheck{DocumentId: b.DocumentID.String(), Title: b.Title, Date: dayOpt(b.Date), PeriodFrom: dayOpt(b.PeriodFrom),
		PeriodTo: dayOpt(b.PeriodTo), Consumption: optAmount(b.Consumption), Abschlaege: eurOpt(b.Abschlaege), Balance: eurOpt(b.Balance),
		Paid: eurOpt(b.Paid), Measured: optAmount(b.Measured), Findings: make([]utilv1.BillFinding, len(b.Findings))}
	if b.ConsumptionUnit != "" {
		u := protoconv.Of[utilv1.Unit](b.ConsumptionUnit)
		out.ConsumptionUnit = &u
	}
	for i, f := range b.Findings {
		out.Findings[i] = protoconv.Of[utilv1.BillFinding](f)
	}
	return out
}

func meterToProto(m Meter, me uuid.UUID) *utilv1.Meter {
	out := &utilv1.Meter{Id: m.ID.String(), Kind: protoconv.Of[utilv1.Kind](m.Kind), MeterNumber: m.MeterNumber, MaloPresent: m.MaLo != "",
		Unit: protoconv.Of[utilv1.Unit](m.Unit), Conversion: optAmount(m.Conversion), Label: m.Label, Mine: m.OwnerID == me,
		Shared: m.Visibility == scope.Household}
	if m.MaLo != "" {
		malo := m.MaLo
		out.MaloId = &malo
	}
	return out
}

func priceToProto(p Price) *utilv1.Price {
	return &utilv1.Price{Id: p.ID.String(), ValidFrom: dayStr(p.ValidFrom), UnitPriceCt: optAmount(p.UnitPriceCt),
		BasePriceMonth: eurOpt(p.BasePriceMonth), Gross: p.Gross, Cause: protoconv.Of[utilv1.PriceCause](p.Cause),
		DocumentId: idOpt(p.DocumentID), NotifiedOn: dayOpt(p.NotifiedOn), SpecialUntil: dayOpt(p.SpecialUntil)}
}

func switchToProto(s Switch, me uuid.UUID) *utilv1.Switch {
	return &utilv1.Switch{Id: s.ID.String(), MeterId: s.MeterID.String(), FromContractId: idOpt(s.FromID), ViaContractId: idOpt(s.ViaID),
		ToContractId: idOpt(s.ToID), RequestedOn: dayOpt(s.RequestedOn), Channel: protoconv.Of[utilv1.SwitchChannel](s.Channel),
		ExpectedStart: dayOpt(s.ExpectedStart), Origin: protoconv.Of[utilv1.SwitchOrigin](s.Origin), Suggested: s.Suggested,
		ClosedAt: tsOpt(s.ClosedAt), Mine: s.OwnerID == me, Shared: s.Visibility == scope.Household}
}

func stepToProto(s Step) *utilv1.Step {
	out := &utilv1.Step{Name: s.Name, TaskKey: optStr(s.TaskKey), ReceivableKey: optStr(s.RecvKey), State: s.State, Due: dayOpt(s.Due),
		DoneOn: dayOpt(s.DoneOn), ContractId: idOpt(s.ContractID), Escalated: s.Escalated, Title: s.Title, Notes: s.Notes,
		Evidence: make([]*utilv1.Evidence, len(s.Evidence))}
	for i, e := range s.Evidence {
		out.Evidence[i] = &utilv1.Evidence{Kind: protoconv.Of[utilv1.EvidenceKind](e.Kind), Id: e.ID.String()}
	}
	return out
}

func stepsToProto(ss []Step) []*utilv1.Step {
	out := make([]*utilv1.Step, len(ss))
	for i, s := range ss {
		out[i] = stepToProto(s)
	}
	return out
}

func letterToProto(l Letter, me uuid.UUID) *utilv1.Letter {
	out := &utilv1.Letter{Id: l.ID.String(), Source: protoconv.Of[utilv1.LetterSource](l.Source), DocumentId: idOpt(l.DocumentID),
		Kind: l.Kind, Supplier: l.Facts.Supplier, Quote: l.Facts.Quote, Title: l.Title, LetterDate: dayOpt(l.LetterDate),
		MeterId: idOpt(l.MeterID), ContractId: idOpt(l.ContractID), Status: protoconv.Of[utilv1.LetterStatus](l.Status),
		AppliedFields: l.AppliedFields, Conflict: l.Conflict, Mine: l.OwnerID == me, Shared: l.Visibility == scope.Household}
	if l.Commodity != "" {
		k := protoconv.Of[utilv1.Kind](l.Commodity)
		out.Commodity = &k
	}
	return out
}

func overviewToProto(o Overview, me uuid.UUID) *utilv1.GetUtilitiesResponse {
	out := &utilv1.GetUtilitiesResponse{Today: dayStr(o.Today), ScanReady: o.ScanReady, LettersReady: o.LettersReady,
		Contracts: make([]*utilv1.ContractView, len(o.Contracts)), Meters: make([]*utilv1.MeterView, len(o.Meters)),
		Switches: make([]*utilv1.SwitchView, len(o.Switches)), Letters: make([]*utilv1.LetterView, len(o.Letters)),
		Alerts: stepsToProto(o.Alerts)}
	for i, m := range o.Meters {
		mv := &utilv1.MeterView{Meter: meterToProto(m.Meter, me), Readings: make([]*utilv1.Reading, len(m.Readings)),
			Years: make([]*utilv1.MeterYear, len(m.Years)), ContractIds: make([]string, len(m.Contracts))}
		for j, r := range m.Readings {
			mv.Readings[j] = readingToProto(r, me)
		}
		for j, y := range m.Years {
			mv.Years[j] = &utilv1.MeterYear{Year: int32(y.Year), Rolling: y.Rolling, From: dayStr(y.From), To: dayStr(y.To),
				Units: y.Units.StringFixed(0), Estimated: y.Estimated}
		}
		for j, id := range m.Contracts {
			mv.ContractIds[j] = id.String()
		}
		out.Meters[i] = mv
	}
	for i, sw := range o.Switches {
		sv := &utilv1.SwitchView{Switch: switchToProto(sw.Switch, me), State: protoconv.Of[utilv1.SwitchState](sw.State),
			Steps: stepsToProto(sw.Steps)}
		if sw.Next != nil {
			sv.NextStep = stepToProto(*sw.Next)
		}
		out.Switches[i] = sv
	}
	for i, l := range o.Letters {
		lv := &utilv1.LetterView{Letter: letterToProto(l.Letter, me), NewContract: l.NewContract, Diffs: make([]*utilv1.Diff, len(l.Diffs))}
		for j, d := range l.Diffs {
			lv.Diffs[j] = &utilv1.Diff{Field: d.Field, Current: d.Current, Proposed: d.Proposed}
		}
		out.Letters[i] = lv
	}
	for i, v := range o.Contracts {
		cv := &utilv1.ContractView{Contract: contractToProto(v.Contract, me, o.Today), Readings: make([]*utilv1.Reading, len(v.Readings)),
			Payments: make([]*utilv1.MonthPaid, len(v.Payments)), Bills: make([]*utilv1.BillCheck, len(v.Bills)),
			Prices: make([]*utilv1.Price, len(v.Prices)), Findings: make([]utilv1.ContractFinding, len(v.Findings))}
		for j, p := range v.Prices {
			cv.Prices[j] = priceToProto(p)
		}
		if v.Current != nil {
			cv.CurrentPrice = priceToProto(*v.Current)
		}
		if e := v.Estimate; e != nil {
			cv.Estimate = &utilv1.Estimate{From: dayStr(e.From), To: dayStr(e.To), Units: e.Units.StringFixed(1), Paid: eur(e.Paid, 2),
				Cost: eur(e.Cost, 2), Balance: eur(e.Balance, 2), Low: eur(e.Low, 2), High: eur(e.High, 2), Interpolated: e.Interpolated, Open: e.Open}
		} else if v.NoEstimate != "" {
			ne := protoconv.Of[utilv1.NoEstimate](v.NoEstimate)
			cv.NoEstimate = &ne
		}
		for j, f := range v.Findings {
			cv.Findings[j] = protoconv.Of[utilv1.ContractFinding](f)
		}
		for j, r := range v.Readings {
			cv.Readings[j] = readingToProto(r, me)
		}
		for j, m := range v.Payments {
			cv.Payments[j] = &utilv1.MonthPaid{Month: dayStr(m.Month), Amount: eur(m.Amount, 2), Count: int32(m.Count), Mine: m.Mine}
		}
		if v.Projection != nil {
			cv.Projection = projectionToProto(*v.Projection)
		} else if v.NoProj != "" {
			np := protoconv.Of[utilv1.NoProjection](v.NoProj)
			cv.NoProjection = &np
		}
		for j, b := range v.Bills {
			cv.Bills[j] = billToProto(b)
		}
		out.Contracts[i] = cv
	}
	return out
}

func contractInputOf(b *utilv1.ContractFields) (Input, error) {
	if b == nil {
		return Input{}, ErrInvalid
	}
	in := Input{Kind: protoconv.Short(b.GetKind()), Provider: b.GetProvider(), Payee: b.GetPayee(), CustomerNumber: b.GetCustomerNumber(),
		MeterNumber: b.GetMeterNumber(), Notes: b.GetNotes(), Shared: b.Shared, Reminders: b.Reminders == nil || b.GetReminders(),
		Unit: protoconv.Short(b.GetUnit()), SupplyType: protoconv.Short(b.GetSupplyType()), ContractNumber: b.GetContractNumber(),
		GuaranteeScope: protoconv.Short(b.GetPriceGuaranteeScope())}
	var err error
	if in.SubscriptionID, err = parseOptionalID("contract.subscription_id", b.SubscriptionId); err != nil {
		return in, err
	}
	if in.MeterID, err = parseOptionalID("contract.meter_id", b.MeterId); err != nil {
		return in, err
	}
	if err := days(dayField{"contract.period_start", b.PeriodStart, &in.PeriodStart},
		dayField{"contract.price_guarantee_until", b.PriceGuaranteeUntil, &in.GuaranteeUntil},
		dayField{"contract.supply_from", b.SupplyFrom, &in.SupplyFrom}, dayField{"contract.supply_to", b.SupplyTo, &in.SupplyTo},
		dayField{"contract.confirmed_on", b.ConfirmedOn, &in.ConfirmedOn}, dayField{"contract.withdrawn_on", b.WithdrawnOn, &in.WithdrawnOn},
		dayField{"contract.min_term_until", b.MinTermUntil, &in.MinTermUntil}); err != nil {
		return in, err
	}
	if n := b.GetNotice(); n != nil {
		in.Notice = Notice{MonthEnd: n.GetMonthEnd(), Anytime: n.GetAnytime(), Unit: protoconv.Short(n.GetUnit())}
		if n.Value != nil {
			v := int(n.GetValue())
			in.Notice.Value = &v
		}
	}
	if bo := b.GetBonus(); bo != nil {
		in.Bonus = Bonus{Kind: protoconv.Short(bo.GetKind())}
		if bo.ConditionMonths != nil {
			m := int(bo.GetConditionMonths())
			in.Bonus.ConditionMonths = &m
		}
		if err := days(dayField{"contract.bonus.due_on", bo.DueOn, &in.Bonus.DueOn},
			dayField{"contract.bonus.paid_on", bo.PaidOn, &in.Bonus.PaidOn}); err != nil {
			return in, err
		}
		if in.Bonus.Amount, err = parseAmount(bo.Amount); err != nil {
			return in, err
		}
	}
	if fb := b.GetFinalBill(); fb != nil {
		if in.FinalBill.DocumentID, err = parseOptionalID("contract.final_bill.document_id", fb.DocumentId); err != nil {
			return in, err
		}
		if err := days(dayField{"contract.final_bill.on", fb.On, &in.FinalBill.On}); err != nil {
			return in, err
		}
		if in.FinalBill.Balance, err = parseAmount(fb.Balance); err != nil {
			return in, err
		}
	}
	return in, decimals(decField{b.Conversion, &in.Conversion}, decField{b.UnitPriceCt, &in.UnitPriceCt},
		decField{b.BasePriceYear, &in.BasePriceYear}, decField{b.Abschlag, &in.Abschlag})
}

func readingInputOf(b *utilv1.ReadingFields) (ReadingInput, error) {
	if b == nil {
		return ReadingInput{}, ErrInvalid
	}
	on, err := parseDay("reading.read_on", b.GetReadOn())
	if err != nil {
		return ReadingInput{}, err
	}
	value := b.GetValue()
	v, err := parseAmount(&value)
	if err == nil && v == nil {
		err = fmt.Errorf("%w: value", ErrInvalid)
	}
	if err != nil {
		return ReadingInput{}, err
	}
	return ReadingInput{ReadOn: on, Value: *v, Source: protoconv.Short(b.GetSource()), Kind: protoconv.Short(b.GetKind())}, nil
}

func meterInputOf(b *utilv1.MeterFields) (MeterInput, error) {
	if b == nil {
		return MeterInput{}, ErrInvalid
	}
	in := MeterInput{Kind: protoconv.Short(b.GetKind()), MeterNumber: b.GetMeterNumber(), MaLo: b.GetMaloId(), Label: b.GetLabel(),
		Shared: b.Shared, Unit: protoconv.Short(b.GetUnit())}
	var err error
	in.Conversion, err = parseAmount(b.Conversion)
	return in, err
}

func switchInputOf(b *utilv1.SwitchFields) (SwitchInput, error) {
	if b == nil {
		return SwitchInput{}, ErrInvalid
	}
	in := SwitchInput{Channel: protoconv.Short(b.GetChannel())}
	var err error
	for _, x := range []struct {
		field string
		src   *string
		dst   **uuid.UUID
	}{{"switch.meter_id", b.MeterId, &in.MeterID}, {"switch.from_contract_id", b.FromContractId, &in.FromID},
		{"switch.via_contract_id", b.ViaContractId, &in.ViaID}, {"switch.to_contract_id", b.ToContractId, &in.ToID}} {
		if *x.dst, err = parseOptionalID(x.field, x.src); err != nil {
			return in, err
		}
	}
	return in, days(dayField{"switch.requested_on", b.RequestedOn, &in.RequestedOn},
		dayField{"switch.expected_start", b.ExpectedStart, &in.ExpectedStart})
}

// GetUtilities implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) GetUtilities(ctx context.Context, _ *utilv1.GetUtilitiesRequest) (*utilv1.GetUtilitiesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*utilv1.GetUtilitiesResponse, error) {
		o, err := s.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		return overviewToProto(o, sc.UserID), nil
	})
}

// CheckUtilities implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) CheckUtilities(ctx context.Context, _ *utilv1.CheckUtilitiesRequest) (*utilv1.CheckUtilitiesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*utilv1.CheckUtilitiesResponse, error) {
		return &utilv1.CheckUtilitiesResponse{}, s.uc.RequestRun(ctx, sc)
	})
}

// CreateUtilityContract implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) CreateUtilityContract(ctx context.Context, req *utilv1.CreateUtilityContractRequest) (*utilv1.CreateUtilityContractResponse, error) {
	return call(ctx, func(sc scope.Scope) (*utilv1.CreateUtilityContractResponse, error) {
		in, err := contractInputOf(req.GetContract())
		if err != nil {
			return nil, err
		}
		c, err := s.uc.Create(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.CreateUtilityContractResponse{Contract: contractToProto(c, sc.UserID, time.Now())}, nil
	})
}

// UpdateUtilityContract implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) UpdateUtilityContract(ctx context.Context, req *utilv1.UpdateUtilityContractRequest) (*utilv1.UpdateUtilityContractResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.UpdateUtilityContractResponse, error) {
		in, err := contractInputOf(req.GetContract())
		if err != nil {
			return nil, err
		}
		c, err := s.uc.Update(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.UpdateUtilityContractResponse{Contract: contractToProto(c, sc.UserID, time.Now())}, nil
	})
}

// DeleteUtilityContract implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) DeleteUtilityContract(ctx context.Context, req *utilv1.DeleteUtilityContractRequest) (*utilv1.DeleteUtilityContractResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.DeleteUtilityContractResponse, error) {
		return &utilv1.DeleteUtilityContractResponse{}, s.uc.Delete(ctx, sc, id)
	})
}

// AddUtilityReading implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) AddUtilityReading(ctx context.Context, req *utilv1.AddUtilityReadingRequest) (*utilv1.AddUtilityReadingResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.AddUtilityReadingResponse, error) {
		in, err := readingInputOf(req.GetReading())
		if err != nil {
			return nil, err
		}
		r, err := s.uc.AddReading(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.AddUtilityReadingResponse{Reading: readingToProto(r, sc.UserID)}, nil
	})
}

// DeleteUtilityReading implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) DeleteUtilityReading(ctx context.Context, req *utilv1.DeleteUtilityReadingRequest) (*utilv1.DeleteUtilityReadingResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.DeleteUtilityReadingResponse, error) {
		return &utilv1.DeleteUtilityReadingResponse{}, s.uc.DeleteReading(ctx, sc, id)
	})
}

// CreateUtilityMeter implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) CreateUtilityMeter(ctx context.Context, req *utilv1.CreateUtilityMeterRequest) (*utilv1.CreateUtilityMeterResponse, error) {
	return call(ctx, func(sc scope.Scope) (*utilv1.CreateUtilityMeterResponse, error) {
		in, err := meterInputOf(req.GetMeter())
		if err != nil {
			return nil, err
		}
		m, err := s.uc.CreateMeter(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.CreateUtilityMeterResponse{Meter: meterToProto(m, sc.UserID)}, nil
	})
}

// UpdateUtilityMeter implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) UpdateUtilityMeter(ctx context.Context, req *utilv1.UpdateUtilityMeterRequest) (*utilv1.UpdateUtilityMeterResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.UpdateUtilityMeterResponse, error) {
		in, err := meterInputOf(req.GetMeter())
		if err != nil {
			return nil, err
		}
		m, err := s.uc.UpdateMeter(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.UpdateUtilityMeterResponse{Meter: meterToProto(m, sc.UserID)}, nil
	})
}

// DeleteUtilityMeter implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) DeleteUtilityMeter(ctx context.Context, req *utilv1.DeleteUtilityMeterRequest) (*utilv1.DeleteUtilityMeterResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.DeleteUtilityMeterResponse, error) {
		return &utilv1.DeleteUtilityMeterResponse{}, s.uc.DeleteMeter(ctx, sc, id)
	})
}

// AddUtilityMeterReading implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) AddUtilityMeterReading(ctx context.Context, req *utilv1.AddUtilityMeterReadingRequest) (*utilv1.AddUtilityMeterReadingResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.AddUtilityMeterReadingResponse, error) {
		in, err := readingInputOf(req.GetReading())
		if err != nil {
			return nil, err
		}
		r, err := s.uc.AddMeterReading(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.AddUtilityMeterReadingResponse{Reading: readingToProto(r, sc.UserID)}, nil
	})
}

// AddUtilityPrice implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) AddUtilityPrice(ctx context.Context, req *utilv1.AddUtilityPriceRequest) (*utilv1.AddUtilityPriceResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.AddUtilityPriceResponse, error) {
		from, err := parseDay("valid_from", req.GetValidFrom())
		if err != nil {
			return nil, err
		}
		in := PriceInput{ValidFrom: from, Gross: req.Gross == nil || req.GetGross(), Cause: protoconv.Short(req.GetCause())}
		if err := days(dayField{"notified_on", req.NotifiedOn, &in.NotifiedOn}, dayField{"special_until", req.SpecialUntil, &in.SpecialUntil}); err != nil {
			return nil, err
		}
		if err := decimals(decField{req.UnitPriceCt, &in.UnitPriceCt}, decField{req.BasePriceMonth, &in.BasePriceMonth}); err != nil {
			return nil, err
		}
		p, err := s.uc.AddPrice(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.AddUtilityPriceResponse{Price: priceToProto(p)}, nil
	})
}

// DeleteUtilityPrice implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) DeleteUtilityPrice(ctx context.Context, req *utilv1.DeleteUtilityPriceRequest) (*utilv1.DeleteUtilityPriceResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.DeleteUtilityPriceResponse, error) {
		price, err := parseID("price_id", req.GetPriceId())
		if err != nil {
			return nil, err
		}
		return &utilv1.DeleteUtilityPriceResponse{}, s.uc.DeletePrice(ctx, sc, id, price)
	})
}

// CreateUtilitySwitch implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) CreateUtilitySwitch(ctx context.Context, req *utilv1.CreateUtilitySwitchRequest) (*utilv1.CreateUtilitySwitchResponse, error) {
	return call(ctx, func(sc scope.Scope) (*utilv1.CreateUtilitySwitchResponse, error) {
		in, err := switchInputOf(req.GetSwitch())
		if err != nil {
			return nil, err
		}
		sw, err := s.uc.CreateSwitch(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.CreateUtilitySwitchResponse{Switch: switchToProto(sw, sc.UserID)}, nil
	})
}

// UpdateUtilitySwitch implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) UpdateUtilitySwitch(ctx context.Context, req *utilv1.UpdateUtilitySwitchRequest) (*utilv1.UpdateUtilitySwitchResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.UpdateUtilitySwitchResponse, error) {
		in, err := switchInputOf(req.GetSwitch())
		if err != nil {
			return nil, err
		}
		sw, err := s.uc.UpdateSwitch(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &utilv1.UpdateUtilitySwitchResponse{Switch: switchToProto(sw, sc.UserID)}, nil
	})
}

// DeleteUtilitySwitch implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) DeleteUtilitySwitch(ctx context.Context, req *utilv1.DeleteUtilitySwitchRequest) (*utilv1.DeleteUtilitySwitchResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.DeleteUtilitySwitchResponse, error) {
		return &utilv1.DeleteUtilitySwitchResponse{}, s.uc.DeleteSwitch(ctx, sc, id)
	})
}

// ConfirmUtilitySwitch implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) ConfirmUtilitySwitch(ctx context.Context, req *utilv1.ConfirmUtilitySwitchRequest) (*utilv1.ConfirmUtilitySwitchResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.ConfirmUtilitySwitchResponse, error) {
		sw, err := s.uc.ConfirmSwitch(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &utilv1.ConfirmUtilitySwitchResponse{Switch: switchToProto(sw, sc.UserID)}, nil
	})
}

// MarkUtilitySwitchStep implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) MarkUtilitySwitchStep(ctx context.Context, req *utilv1.MarkUtilitySwitchStepRequest) (*utilv1.MarkUtilitySwitchStepResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.MarkUtilitySwitchStepResponse, error) {
		in := MarkInput{Dismissed: req.GetDismissed(), Note: req.GetNote()}
		if err := days(dayField{"done_on", req.DoneOn, &in.DoneOn}); err != nil {
			return nil, err
		}
		var err error
		if in.DocumentID, err = parseOptionalID("document_id", req.DocumentId); err != nil {
			return nil, err
		}
		return &utilv1.MarkUtilitySwitchStepResponse{}, s.uc.MarkStep(ctx, sc, id, req.GetStep(), in)
	})
}

// UnmarkUtilitySwitchStep implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) UnmarkUtilitySwitchStep(ctx context.Context, req *utilv1.UnmarkUtilitySwitchStepRequest) (*utilv1.UnmarkUtilitySwitchStepResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.UnmarkUtilitySwitchStepResponse, error) {
		return &utilv1.UnmarkUtilitySwitchStepResponse{}, s.uc.UnmarkStep(ctx, sc, id, req.GetStep())
	})
}

// ApplyUtilityLetter implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) ApplyUtilityLetter(ctx context.Context, req *utilv1.ApplyUtilityLetterRequest) (*utilv1.ApplyUtilityLetterResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.ApplyUtilityLetterResponse, error) {
		fields := make([]string, len(req.GetFields()))
		for i, f := range req.GetFields() {
			fields[i] = protoconv.Short(f)
		}
		l, err := s.uc.ApplyLetter(ctx, sc, id, fields, req.GetTarget())
		if err != nil {
			return nil, err
		}
		return &utilv1.ApplyUtilityLetterResponse{Letter: letterToProto(l, sc.UserID)}, nil
	})
}

// IgnoreUtilityLetter implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) IgnoreUtilityLetter(ctx context.Context, req *utilv1.IgnoreUtilityLetterRequest) (*utilv1.IgnoreUtilityLetterResponse, error) {
	return withID(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (*utilv1.IgnoreUtilityLetterResponse, error) {
		return &utilv1.IgnoreUtilityLetterResponse{}, s.uc.IgnoreLetter(ctx, sc, id)
	})
}

// ScanUtilityLetter implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) ScanUtilityLetter(ctx context.Context, req *utilv1.ScanUtilityLetterRequest) (*utilv1.ScanUtilityLetterResponse, error) {
	return call(ctx, func(sc scope.Scope) (*utilv1.ScanUtilityLetterResponse, error) {
		doc, err := parseID("document_id", req.GetDocumentId())
		if err != nil {
			return nil, err
		}
		return &utilv1.ScanUtilityLetterResponse{}, s.uc.ScanLetter(ctx, sc, doc)
	})
}

// BackfillUtilityLetters implements utilitiesv1connect.UtilityServiceHandler.
func (s *RPCServer) BackfillUtilityLetters(ctx context.Context, _ *utilv1.BackfillUtilityLettersRequest) (*utilv1.BackfillUtilityLettersResponse, error) {
	return call(ctx, func(sc scope.Scope) (*utilv1.BackfillUtilityLettersResponse, error) {
		return &utilv1.BackfillUtilityLettersResponse{}, s.uc.RequestBackfill(ctx, sc)
	})
}
