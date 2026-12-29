package utilities

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/utilities/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	RequestRun(ctx context.Context, sc scope.Scope) error
	Create(ctx context.Context, sc scope.Scope, in Input) (Contract, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (Contract, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	AddReading(ctx context.Context, sc scope.Scope, contractID uuid.UUID, in ReadingInput) (Reading, error)
	DeleteReading(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Scan(ctx context.Context, sc scope.Scope, mime string, photo []byte) (ScanResult, error)
	AddMeterReading(ctx context.Context, sc scope.Scope, meterID uuid.UUID, in ReadingInput) (Reading, error)
	CreateMeter(ctx context.Context, sc scope.Scope, in MeterInput) (Meter, error)
	UpdateMeter(ctx context.Context, sc scope.Scope, id uuid.UUID, in MeterInput) (Meter, error)
	DeleteMeter(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	AddPrice(ctx context.Context, sc scope.Scope, contractID uuid.UUID, in PriceInput) (Price, error)
	DeletePrice(ctx context.Context, sc scope.Scope, contractID, priceID uuid.UUID) error
	CreateSwitch(ctx context.Context, sc scope.Scope, in SwitchInput) (Switch, error)
	UpdateSwitch(ctx context.Context, sc scope.Scope, id uuid.UUID, in SwitchInput) (Switch, error)
	ConfirmSwitch(ctx context.Context, sc scope.Scope, id uuid.UUID) (Switch, error)
	DeleteSwitch(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	MarkStep(ctx context.Context, sc scope.Scope, switchID uuid.UUID, step string, in MarkInput) error
	UnmarkStep(ctx context.Context, sc scope.Scope, switchID uuid.UUID, step string) error
	ApplyLetter(ctx context.Context, sc scope.Scope, id uuid.UUID, fields []string, target string) (Letter, error)
	IgnoreLetter(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	ScanLetter(ctx context.Context, sc scope.Scope, docID uuid.UUID) error
	RequestBackfill(ctx context.Context, sc scope.Scope) error
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api on mux behind mw plus a body limit (a meter photo).
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(MaxPhotoBytes + 1<<20)).Generated()},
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
	var tooLarge *http.MaxBytesError
	var invalid *llm.ValidationError
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "")
	case errors.Is(err, ErrOverlap):
		return p(http.StatusConflict, "overlapping_supply", "")
	case errors.Is(err, ErrMeterMismatch):
		return p(http.StatusConflict, "meter_mismatch", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	case errors.As(err, &tooLarge):
		return p(http.StatusRequestEntityTooLarge, "too_large", "")
	case errors.Is(err, ErrLimit):
		return p(http.StatusTooManyRequests, "scan_limit", "")
	case errors.Is(err, ErrUnavailable):
		return p(http.StatusServiceUnavailable, "scan_unavailable", "")
	case errors.Is(err, llm.ErrRefused), errors.As(err, &invalid):
		return p(http.StatusUnprocessableEntity, "unreadable", "")
	}
	return problemResponse{}, false
}

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func optDate(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	d := date(*t)
	return &d
}

func optAmount(d *decimal.Decimal) *api.Amount {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

func parseAmount(s *api.Amount) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, fmt.Errorf("%w: amount", ErrInvalid)
	}
	return &d, nil
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func inputFrom(b *api.ContractInput) (Input, error) {
	if b == nil {
		return Input{}, ErrInvalid
	}
	in := Input{Kind: string(b.Kind), Provider: b.Provider, Payee: str(b.Payee), CustomerNumber: str(b.CustomerNumber),
		MeterNumber: str(b.MeterNumber), Notes: str(b.Notes), SubscriptionID: b.SubscriptionId, Shared: b.Shared,
		Reminders: b.Reminders == nil || *b.Reminders}
	if b.Unit != nil {
		in.Unit = string(*b.Unit)
	}
	if b.PeriodStart != nil {
		t := b.PeriodStart.Time
		in.PeriodStart = &t
	}
	if b.PriceGuaranteeUntil != nil {
		t := b.PriceGuaranteeUntil.Time
		in.GuaranteeUntil = &t
	}
	in.MeterID = b.MeterId
	if b.SupplyType != nil {
		in.SupplyType = string(*b.SupplyType)
	}
	in.SupplyFrom, in.SupplyTo, in.ConfirmedOn = fromDate(b.SupplyFrom), fromDate(b.SupplyTo), fromDate(b.ConfirmedOn)
	in.WithdrawnOn, in.MinTermUntil = fromDate(b.WithdrawnOn), fromDate(b.MinTermUntil)
	in.ContractNumber = str(b.ContractNumber)
	if b.Notice != nil {
		in.Notice = Notice{Value: b.Notice.Value, MonthEnd: b.Notice.MonthEnd, Anytime: b.Notice.Anytime}
		if b.Notice.Unit != nil {
			in.Notice.Unit = string(*b.Notice.Unit)
		}
	}
	if b.PriceGuaranteeScope != nil {
		in.GuaranteeScope = string(*b.PriceGuaranteeScope)
	}
	var err error
	if b.Bonus != nil {
		in.Bonus = Bonus{ConditionMonths: b.Bonus.ConditionMonths, DueOn: fromDate(b.Bonus.DueOn), PaidOn: fromDate(b.Bonus.PaidOn)}
		if b.Bonus.Kind != nil {
			in.Bonus.Kind = string(*b.Bonus.Kind)
		}
		if in.Bonus.Amount, err = parseAmount(b.Bonus.Amount); err != nil {
			return in, err
		}
	}
	if b.FinalBill != nil {
		in.FinalBill = FinalBill{DocumentID: b.FinalBill.DocumentId, On: fromDate(b.FinalBill.On)}
		if in.FinalBill.Balance, err = parseAmount(b.FinalBill.Balance); err != nil {
			return in, err
		}
	}
	for _, x := range []struct {
		dst **decimal.Decimal
		src *api.Amount
	}{{&in.Conversion, b.Conversion}, {&in.UnitPriceCt, b.UnitPriceCt}, {&in.BasePriceYear, b.BasePriceYear},
		{&in.Abschlag, b.Abschlag}} {
		if *x.dst, err = parseAmount(x.src); err != nil {
			return in, err
		}
	}
	return in, nil
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := d.Time
	return &t
}

func contractToAPI(c Contract, me uuid.UUID, today time.Time) api.Contract {
	out := api.Contract{Id: c.ID, Kind: api.Kind(c.Kind), Provider: c.Provider, Payee: c.Payee, CustomerNumber: c.CustomerNumber,
		MeterNumber: c.MeterNumber, Unit: api.Unit(c.Unit), Conversion: optAmount(c.Conversion), UnitPriceCt: optAmount(c.UnitPriceCt),
		BasePriceYear: optAmount(c.BasePriceYear), Abschlag: optAmount(c.Abschlag), PeriodStart: optDate(c.PeriodStart),
		PriceGuaranteeUntil: optDate(c.GuaranteeUntil), SubscriptionId: c.SubscriptionID, Reminders: c.Reminders, Notes: c.Notes,
		Mine: c.OwnerID == me, Shared: c.Visibility == scope.Household, CheckedAt: c.CheckedAt,
		MeterId: c.MeterID, SupplyType: api.SupplyType(c.SupplyType), Status: api.ContractStatus(c.Status(today)),
		SupplyFrom: optDate(c.SupplyFrom), SupplyTo: optDate(c.SupplyTo), ConfirmedOn: optDate(c.ConfirmedOn),
		WithdrawnOn: optDate(c.WithdrawnOn), ContractNumber: c.ContractNumber, MinTermUntil: optDate(c.MinTermUntil),
		Notice: api.Notice{Value: c.Notice.Value, MonthEnd: c.Notice.MonthEnd, Anytime: c.Notice.Anytime},
		Bonus: api.Bonus{Amount: optAmount(c.Bonus.Amount), ConditionMonths: c.Bonus.ConditionMonths, DueOn: optDate(c.Bonus.DueOn),
			PaidOn: optDate(c.Bonus.PaidOn)},
		FinalBill: api.FinalBill{DocumentId: c.FinalBill.DocumentID, On: optDate(c.FinalBill.On), Balance: optAmount(c.FinalBill.Balance)},
		Origin:    api.ContractOrigin(c.Origin)}
	if c.Notice.Unit != "" {
		u := api.NoticeUnit(c.Notice.Unit)
		out.Notice.Unit = &u
	}
	if c.GuaranteeScope != "" {
		g := api.ContractPriceGuaranteeScope(c.GuaranteeScope)
		out.PriceGuaranteeScope = &g
	}
	if c.Bonus.Kind != "" {
		k := api.BonusKind(c.Bonus.Kind)
		out.Bonus.Kind = &k
	}
	return out
}

func readingToAPI(r Reading, me uuid.UUID) api.Reading {
	kind := r.Kind
	if kind == "" {
		kind = ReadingActual
	}
	return api.Reading{Id: r.ID, ReadOn: date(r.ReadOn), Value: r.Value.String(), Source: api.Source(r.Source), ByMe: r.EnteredBy == me,
		Kind: api.ReadingKind(kind), MeterId: r.MeterID, ContractId: r.ContractID, DocumentId: r.DocumentID}
}

func projectionToAPI(p Projection) api.Projection {
	return api.Projection{PeriodFrom: date(p.PeriodFrom), PeriodTo: date(p.PeriodTo), From: date(p.From), To: date(p.To),
		Units: p.Units.String(), DailyUnits: p.DailyUnits.String(), AnnualUnits: p.AnnualUnits.String(),
		AnnualBilled: p.AnnualBilled.String(), ConversionEstimated: p.ConversionEstimated, Cost: p.Cost.StringFixed(2),
		PaidSoFar: p.PaidSoFar.StringFixed(2), PaidMonths: p.PaidMonths, Planned: p.Planned, Abschlaege: p.Abschlaege.StringFixed(2),
		Balance: p.Balance.StringFixed(2), GapPct: p.GapPct.StringFixed(1), OverThreshold: p.OverThreshold(),
		SuggestedAbschlag: p.SuggestedAbschlag.StringFixed(0)}
}

func billToAPI(b BillCheck) api.BillCheck {
	out := api.BillCheck{DocumentId: b.DocumentID, Title: b.Title, Date: optDate(b.Date), PeriodFrom: optDate(b.PeriodFrom),
		PeriodTo: optDate(b.PeriodTo), Consumption: optAmount(b.Consumption), Abschlaege: optAmount(b.Abschlaege),
		Balance: optAmount(b.Balance), Paid: optAmount(b.Paid), Measured: optAmount(b.Measured),
		Findings: make([]api.BillCheckFindings, 0, len(b.Findings))}
	if b.ConsumptionUnit != "" {
		u := api.Unit(b.ConsumptionUnit)
		out.ConsumptionUnit = &u
	}
	for _, f := range b.Findings {
		out.Findings = append(out.Findings, api.BillCheckFindings(f))
	}
	return out
}

func overviewToAPI(o Overview, me uuid.UUID) api.Overview {
	out := api.Overview{Today: date(o.Today), ScanReady: o.ScanReady, LettersReady: o.LettersReady,
		Contracts: make([]api.ContractView, 0, len(o.Contracts)), Meters: make([]api.MeterView, 0, len(o.Meters)),
		Switches: make([]api.SwitchView, 0, len(o.Switches)), Letters: make([]api.LetterView, 0, len(o.Letters)),
		Alerts: stepsToAPI(o.Alerts)}
	for _, m := range o.Meters {
		mv := api.MeterView{Meter: meterToAPI(m.Meter, me), Readings: make([]api.Reading, 0, len(m.Readings)),
			Years: make([]api.MeterYear, 0, len(m.Years)), ContractIds: m.Contracts}
		for _, r := range m.Readings {
			mv.Readings = append(mv.Readings, readingToAPI(r, me))
		}
		for _, y := range m.Years {
			mv.Years = append(mv.Years, api.MeterYear{Year: y.Year, Rolling: y.Rolling, From: date(y.From), To: date(y.To),
				Units: y.Units.StringFixed(0), Estimated: y.Estimated})
		}
		out.Meters = append(out.Meters, mv)
	}
	for _, sw := range o.Switches {
		sv := api.SwitchView{Switch: switchToAPI(sw.Switch, me), State: api.SwitchViewState(sw.State), Steps: stepsToAPI(sw.Steps)}
		if sw.Next != nil {
			n := stepToAPI(*sw.Next)
			sv.NextStep = &n
		}
		out.Switches = append(out.Switches, sv)
	}
	for _, l := range o.Letters {
		lv := api.LetterView{Letter: letterToAPI(l.Letter, me), NewContract: l.NewContract, Diffs: make([]api.Diff, 0, len(l.Diffs))}
		for _, d := range l.Diffs {
			lv.Diffs = append(lv.Diffs, api.Diff{Field: d.Field, Current: d.Current, Proposed: d.Proposed})
		}
		out.Letters = append(out.Letters, lv)
	}
	for _, v := range o.Contracts {
		cv := api.ContractView{Contract: contractToAPI(v.Contract, me, o.Today), Readings: make([]api.Reading, 0, len(v.Readings)),
			Payments: make([]api.MonthPaid, 0, len(v.Payments)), Bills: make([]api.BillCheck, 0, len(v.Bills)),
			Prices: make([]api.Price, 0, len(v.Prices)), Findings: make([]api.ContractViewFindings, 0, len(v.Findings))}
		for _, p := range v.Prices {
			cv.Prices = append(cv.Prices, priceToAPI(p))
		}
		if v.Current != nil {
			p := priceToAPI(*v.Current)
			cv.CurrentPrice = &p
		}
		if e := v.Estimate; e != nil {
			cv.Estimate = &api.Estimate{From: date(e.From), To: date(e.To), Units: e.Units.StringFixed(1), Paid: e.Paid.StringFixed(2),
				Cost: e.Cost.StringFixed(2), Balance: e.Balance.StringFixed(2), Low: e.Low.StringFixed(2), High: e.High.StringFixed(2),
				Interpolated: e.Interpolated, Open: e.Open}
		} else if v.NoEstimate != "" {
			ne := api.ContractViewNoEstimate(v.NoEstimate)
			cv.NoEstimate = &ne
		}
		for _, f := range v.Findings {
			cv.Findings = append(cv.Findings, api.ContractViewFindings(f))
		}
		for _, r := range v.Readings {
			cv.Readings = append(cv.Readings, readingToAPI(r, me))
		}
		for _, m := range v.Payments {
			cv.Payments = append(cv.Payments, api.MonthPaid{Month: date(m.Month), Amount: m.Amount.StringFixed(2), Count: m.Count, Mine: m.Mine})
		}
		if v.Projection != nil {
			p := projectionToAPI(*v.Projection)
			cv.Projection = &p
		} else if v.NoProj != "" {
			np := api.ContractViewNoProjection(v.NoProj)
			cv.NoProjection = &np
		}
		for _, b := range v.Bills {
			cv.Bills = append(cv.Bills, billToAPI(b))
		}
		out.Contracts = append(out.Contracts, cv)
	}
	return out
}

// GetUtilities implements api.StrictServerInterface.
func (s *Server) GetUtilities(ctx context.Context, _ api.GetUtilitiesRequestObject) (api.GetUtilitiesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			return api.GetUtilities200JSONResponse(overviewToAPI(o, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetUtilitiesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckUtilities implements api.StrictServerInterface.
func (s *Server) CheckUtilities(ctx context.Context, _ api.CheckUtilitiesRequestObject) (api.CheckUtilitiesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestRun(ctx, sc); err == nil {
			return api.CheckUtilities202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckUtilitiesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateUtilityContract implements api.StrictServerInterface.
func (s *Server) CreateUtilityContract(ctx context.Context, req api.CreateUtilityContractRequestObject) (api.CreateUtilityContractResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in Input
		if in, err = inputFrom(req.Body); err == nil {
			var c Contract
			if c, err = s.uc.Create(ctx, sc, in); err == nil {
				return api.CreateUtilityContract201JSONResponse(contractToAPI(c, sc.UserID, time.Now())), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateUtilityContractdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateUtilityContract implements api.StrictServerInterface.
func (s *Server) UpdateUtilityContract(ctx context.Context, req api.UpdateUtilityContractRequestObject) (api.UpdateUtilityContractResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var in Input
		if in, err = inputFrom(req.Body); err == nil {
			var c Contract
			if c, err = s.uc.Update(ctx, sc, req.Id, in); err == nil {
				return api.UpdateUtilityContract200JSONResponse(contractToAPI(c, sc.UserID, time.Now())), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateUtilityContractdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteUtilityContract implements api.StrictServerInterface.
func (s *Server) DeleteUtilityContract(ctx context.Context, req api.DeleteUtilityContractRequestObject) (api.DeleteUtilityContractResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Delete(ctx, sc, req.Id); err == nil {
			return api.DeleteUtilityContract204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteUtilityContractdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddUtilityReading implements api.StrictServerInterface.
func (s *Server) AddUtilityReading(ctx context.Context, req api.AddUtilityReadingRequestObject) (api.AddUtilityReadingResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var v *decimal.Decimal
		if v, err = parseAmount(&req.Body.Value); err == nil && v == nil {
			err = fmt.Errorf("%w: value", ErrInvalid)
		}
		if err == nil {
			in := readingInput(req.Body, *v)
			var r Reading
			if r, err = s.uc.AddReading(ctx, sc, req.Id, in); err == nil {
				return api.AddUtilityReading201JSONResponse(readingToAPI(r, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddUtilityReadingdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteUtilityReading implements api.StrictServerInterface.
func (s *Server) DeleteUtilityReading(ctx context.Context, req api.DeleteUtilityReadingRequestObject) (api.DeleteUtilityReadingResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteReading(ctx, sc, req.Id); err == nil {
			return api.DeleteUtilityReading204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteUtilityReadingdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// readPhoto reads the multipart part "photo" (bounded) and its declared type.
func readPhoto(mr *multipart.Reader) (string, []byte, error) {
	if mr == nil {
		return "", nil, fmt.Errorf("%w: multipart body", ErrInvalid)
	}
	var mime string
	var data []byte
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, errors.Join(ErrInvalid, err)
		}
		if part.FormName() == "photo" {
			if data != nil {
				return "", nil, fmt.Errorf("%w: one photo", ErrInvalid)
			}
			mime = part.Header.Get("Content-Type")
			if data, err = io.ReadAll(io.LimitReader(part, MaxPhotoBytes+1)); err != nil {
				return "", nil, err
			}
			if len(data) > MaxPhotoBytes {
				return "", nil, fmt.Errorf("%w: photo too large", ErrInvalid)
			}
		}
		_ = part.Close()
	}
	if len(data) == 0 {
		return "", nil, fmt.Errorf("%w: photo missing", ErrInvalid)
	}
	if sniff := http.DetectContentType(data); sniff == "image/jpeg" || sniff == "image/png" || sniff == "image/webp" ||
		sniff == "image/gif" {
		mime = sniff
	}
	return mime, data, nil
}

// ScanUtilityMeter implements api.StrictServerInterface.
func (s *Server) ScanUtilityMeter(ctx context.Context, req api.ScanUtilityMeterRequestObject) (api.ScanUtilityMeterResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var mime string
		var data []byte
		if mime, data, err = readPhoto(req.Body); err == nil {
			var r ScanResult
			if r, err = s.uc.Scan(ctx, sc, mime, data); err == nil {
				out := api.ScanResult{Readable: r.Readable, MeterNumber: r.MeterNumber, Value: optAmount(r.Value),
					ContractId: r.ContractID, MeterId: r.MeterID}
				if r.Unit != "" {
					u := api.Unit(r.Unit)
					out.Unit = &u
				}
				return api.ScanUtilityMeter200JSONResponse(out), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.ScanUtilityMeterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
