package utilities

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/utilities/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTTP of the supplier switch (§9.71): meters, price steps, switches and their steps, energy letters.

func readingInput(b *api.ReadingInput, v decimal.Decimal) ReadingInput {
	in := ReadingInput{ReadOn: b.ReadOn.Time, Value: v}
	if b.Source != nil {
		in.Source = string(*b.Source)
	}
	if b.Kind != nil {
		in.Kind = string(*b.Kind)
	}
	return in
}

func meterToAPI(m Meter, me uuid.UUID) api.Meter {
	out := api.Meter{Id: m.ID, Kind: api.Kind(m.Kind), MeterNumber: m.MeterNumber, MaloPresent: m.MaLo != "", Unit: api.Unit(m.Unit),
		Conversion: optAmount(m.Conversion), Label: m.Label, Mine: m.OwnerID == me, Shared: m.Visibility == scope.Household}
	if m.MaLo != "" {
		malo := m.MaLo
		out.MaloId = &malo
	}
	return out
}

func priceToAPI(p Price) api.Price {
	return api.Price{Id: p.ID, ValidFrom: date(p.ValidFrom), UnitPriceCt: optAmount(p.UnitPriceCt), BasePriceMonth: optAmount(p.BasePriceMonth),
		Gross: p.Gross, Cause: api.PriceCause(p.Cause), DocumentId: p.DocumentID, NotifiedOn: optDate(p.NotifiedOn),
		SpecialUntil: optDate(p.SpecialUntil)}
}

func switchToAPI(s Switch, me uuid.UUID) api.Switch {
	return api.Switch{Id: s.ID, MeterId: s.MeterID, FromContractId: s.FromID, ViaContractId: s.ViaID, ToContractId: s.ToID,
		RequestedOn: optDate(s.RequestedOn), Channel: api.SwitchChannel(s.Channel), ExpectedStart: optDate(s.ExpectedStart),
		Origin: api.SwitchOrigin(s.Origin), Suggested: s.Suggested, ClosedAt: s.ClosedAt, Mine: s.OwnerID == me,
		Shared: s.Visibility == scope.Household}
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func stepToAPI(s Step) api.Step {
	out := api.Step{Name: s.Name, TaskKey: optStr(s.TaskKey), ReceivableKey: optStr(s.RecvKey), State: api.StepState(s.State),
		Due: optDate(s.Due), DoneOn: optDate(s.DoneOn), ContractId: s.ContractID, Escalated: s.Escalated, Title: s.Title, Notes: s.Notes,
		Evidence: make([]api.Evidence, 0, len(s.Evidence))}
	for _, e := range s.Evidence {
		out.Evidence = append(out.Evidence, api.Evidence{Kind: api.EvidenceKind(e.Kind), Id: e.ID})
	}
	return out
}

func stepsToAPI(ss []Step) []api.Step {
	out := make([]api.Step, 0, len(ss))
	for _, s := range ss {
		out = append(out, stepToAPI(s))
	}
	return out
}

func letterToAPI(l Letter, me uuid.UUID) api.Letter {
	out := api.Letter{Id: l.ID, Source: api.LetterSource(l.Source), DocumentId: l.DocumentID, Kind: l.Kind, Supplier: l.Facts.Supplier,
		Quote: l.Facts.Quote, Title: l.Title, LetterDate: optDate(l.LetterDate), MeterId: l.MeterID, ContractId: l.ContractID,
		Status: api.LetterStatus(l.Status), AppliedFields: l.AppliedFields, Conflict: l.Conflict, Mine: l.OwnerID == me,
		Shared: l.Visibility == scope.Household}
	if out.AppliedFields == nil {
		out.AppliedFields = []string{}
	}
	if l.Commodity != "" {
		k := api.Kind(l.Commodity)
		out.Commodity = &k
	}
	return out
}

func meterInputFrom(b *api.MeterInput) (MeterInput, error) {
	if b == nil {
		return MeterInput{}, ErrInvalid
	}
	in := MeterInput{Kind: string(b.Kind), MeterNumber: str(b.MeterNumber), MaLo: str(b.MaloId), Label: str(b.Label), Shared: b.Shared}
	if b.Unit != nil {
		in.Unit = string(*b.Unit)
	}
	var err error
	in.Conversion, err = parseAmount(b.Conversion)
	return in, err
}

func switchInputFrom(b *api.SwitchInput) (SwitchInput, error) {
	if b == nil {
		return SwitchInput{}, ErrInvalid
	}
	in := SwitchInput{MeterID: b.MeterId, FromID: b.FromContractId, ViaID: b.ViaContractId, ToID: b.ToContractId,
		RequestedOn: fromDate(b.RequestedOn), ExpectedStart: fromDate(b.ExpectedStart)}
	if b.Channel != nil {
		in.Channel = string(*b.Channel)
	}
	return in, nil
}

// respond runs fn in the caller's scope and maps a known error to its problem.
func respond[T any](ctx context.Context, fn func(sc scope.Scope) (T, error), problemOf func(problemResponse) T) (T, error) {
	sc, err := scope.Require(ctx)
	var out T
	if err == nil {
		if out, err = fn(sc); err == nil {
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return problemOf(pr), nil
	}
	return out, err
}

// CreateUtilityMeter implements api.StrictServerInterface.
func (s *Server) CreateUtilityMeter(ctx context.Context, req api.CreateUtilityMeterRequestObject) (api.CreateUtilityMeterResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.CreateUtilityMeterResponseObject, error) {
		in, err := meterInputFrom(req.Body)
		if err != nil {
			return nil, err
		}
		m, err := s.uc.CreateMeter(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return api.CreateUtilityMeter201JSONResponse(meterToAPI(m, sc.UserID)), nil
	}, func(pr problemResponse) api.CreateUtilityMeterResponseObject {
		return api.CreateUtilityMeterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// UpdateUtilityMeter implements api.StrictServerInterface.
func (s *Server) UpdateUtilityMeter(ctx context.Context, req api.UpdateUtilityMeterRequestObject) (api.UpdateUtilityMeterResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.UpdateUtilityMeterResponseObject, error) {
		in, err := meterInputFrom(req.Body)
		if err != nil {
			return nil, err
		}
		m, err := s.uc.UpdateMeter(ctx, sc, req.Id, in)
		if err != nil {
			return nil, err
		}
		return api.UpdateUtilityMeter200JSONResponse(meterToAPI(m, sc.UserID)), nil
	}, func(pr problemResponse) api.UpdateUtilityMeterResponseObject {
		return api.UpdateUtilityMeterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// DeleteUtilityMeter implements api.StrictServerInterface.
func (s *Server) DeleteUtilityMeter(ctx context.Context, req api.DeleteUtilityMeterRequestObject) (api.DeleteUtilityMeterResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.DeleteUtilityMeterResponseObject, error) {
		if err := s.uc.DeleteMeter(ctx, sc, req.Id); err != nil {
			return nil, err
		}
		return api.DeleteUtilityMeter204Response{}, nil
	}, func(pr problemResponse) api.DeleteUtilityMeterResponseObject {
		return api.DeleteUtilityMeterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// AddUtilityMeterReading implements api.StrictServerInterface.
func (s *Server) AddUtilityMeterReading(ctx context.Context, req api.AddUtilityMeterReadingRequestObject) (api.AddUtilityMeterReadingResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.AddUtilityMeterReadingResponseObject, error) {
		if req.Body == nil {
			return nil, ErrInvalid
		}
		v, err := parseAmount(&req.Body.Value)
		if err == nil && v == nil {
			err = fmt.Errorf("%w: value", ErrInvalid)
		}
		if err != nil {
			return nil, err
		}
		r, err := s.uc.AddMeterReading(ctx, sc, req.Id, readingInput(req.Body, *v))
		if err != nil {
			return nil, err
		}
		return api.AddUtilityMeterReading201JSONResponse(readingToAPI(r, sc.UserID)), nil
	}, func(pr problemResponse) api.AddUtilityMeterReadingResponseObject {
		return api.AddUtilityMeterReadingdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// AddUtilityPrice implements api.StrictServerInterface.
func (s *Server) AddUtilityPrice(ctx context.Context, req api.AddUtilityPriceRequestObject) (api.AddUtilityPriceResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.AddUtilityPriceResponseObject, error) {
		b := req.Body
		if b == nil {
			return nil, ErrInvalid
		}
		in := PriceInput{ValidFrom: b.ValidFrom.Time, Gross: b.Gross == nil || *b.Gross, NotifiedOn: fromDate(b.NotifiedOn),
			SpecialUntil: fromDate(b.SpecialUntil)}
		if b.Cause != nil {
			in.Cause = string(*b.Cause)
		}
		var err error
		if in.UnitPriceCt, err = parseAmount(b.UnitPriceCt); err != nil {
			return nil, err
		}
		if in.BasePriceMonth, err = parseAmount(b.BasePriceMonth); err != nil {
			return nil, err
		}
		p, err := s.uc.AddPrice(ctx, sc, req.Id, in)
		if err != nil {
			return nil, err
		}
		return api.AddUtilityPrice201JSONResponse(priceToAPI(p)), nil
	}, func(pr problemResponse) api.AddUtilityPriceResponseObject {
		return api.AddUtilityPricedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// DeleteUtilityPrice implements api.StrictServerInterface.
func (s *Server) DeleteUtilityPrice(ctx context.Context, req api.DeleteUtilityPriceRequestObject) (api.DeleteUtilityPriceResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.DeleteUtilityPriceResponseObject, error) {
		if err := s.uc.DeletePrice(ctx, sc, req.Id, req.PriceId); err != nil {
			return nil, err
		}
		return api.DeleteUtilityPrice204Response{}, nil
	}, func(pr problemResponse) api.DeleteUtilityPriceResponseObject {
		return api.DeleteUtilityPricedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// CreateUtilitySwitch implements api.StrictServerInterface.
func (s *Server) CreateUtilitySwitch(ctx context.Context, req api.CreateUtilitySwitchRequestObject) (api.CreateUtilitySwitchResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.CreateUtilitySwitchResponseObject, error) {
		in, err := switchInputFrom(req.Body)
		if err != nil {
			return nil, err
		}
		sw, err := s.uc.CreateSwitch(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return api.CreateUtilitySwitch201JSONResponse(switchToAPI(sw, sc.UserID)), nil
	}, func(pr problemResponse) api.CreateUtilitySwitchResponseObject {
		return api.CreateUtilitySwitchdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// UpdateUtilitySwitch implements api.StrictServerInterface.
func (s *Server) UpdateUtilitySwitch(ctx context.Context, req api.UpdateUtilitySwitchRequestObject) (api.UpdateUtilitySwitchResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.UpdateUtilitySwitchResponseObject, error) {
		in, err := switchInputFrom(req.Body)
		if err != nil {
			return nil, err
		}
		sw, err := s.uc.UpdateSwitch(ctx, sc, req.Id, in)
		if err != nil {
			return nil, err
		}
		return api.UpdateUtilitySwitch200JSONResponse(switchToAPI(sw, sc.UserID)), nil
	}, func(pr problemResponse) api.UpdateUtilitySwitchResponseObject {
		return api.UpdateUtilitySwitchdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// ConfirmUtilitySwitch implements api.StrictServerInterface.
func (s *Server) ConfirmUtilitySwitch(ctx context.Context, req api.ConfirmUtilitySwitchRequestObject) (api.ConfirmUtilitySwitchResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.ConfirmUtilitySwitchResponseObject, error) {
		sw, err := s.uc.ConfirmSwitch(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.ConfirmUtilitySwitch200JSONResponse(switchToAPI(sw, sc.UserID)), nil
	}, func(pr problemResponse) api.ConfirmUtilitySwitchResponseObject {
		return api.ConfirmUtilitySwitchdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// DeleteUtilitySwitch implements api.StrictServerInterface.
func (s *Server) DeleteUtilitySwitch(ctx context.Context, req api.DeleteUtilitySwitchRequestObject) (api.DeleteUtilitySwitchResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.DeleteUtilitySwitchResponseObject, error) {
		if err := s.uc.DeleteSwitch(ctx, sc, req.Id); err != nil {
			return nil, err
		}
		return api.DeleteUtilitySwitch204Response{}, nil
	}, func(pr problemResponse) api.DeleteUtilitySwitchResponseObject {
		return api.DeleteUtilitySwitchdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// MarkUtilitySwitchStep implements api.StrictServerInterface.
func (s *Server) MarkUtilitySwitchStep(ctx context.Context, req api.MarkUtilitySwitchStepRequestObject) (api.MarkUtilitySwitchStepResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.MarkUtilitySwitchStepResponseObject, error) {
		b := req.Body
		if b == nil {
			return nil, ErrInvalid
		}
		in := MarkInput{DoneOn: fromDate(b.DoneOn), Dismissed: b.Dismissed != nil && *b.Dismissed, Note: str(b.Note), DocumentID: b.DocumentId}
		if err := s.uc.MarkStep(ctx, sc, req.Id, req.Step, in); err != nil {
			return nil, err
		}
		return api.MarkUtilitySwitchStep204Response{}, nil
	}, func(pr problemResponse) api.MarkUtilitySwitchStepResponseObject {
		return api.MarkUtilitySwitchStepdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// UnmarkUtilitySwitchStep implements api.StrictServerInterface.
func (s *Server) UnmarkUtilitySwitchStep(ctx context.Context, req api.UnmarkUtilitySwitchStepRequestObject) (api.UnmarkUtilitySwitchStepResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.UnmarkUtilitySwitchStepResponseObject, error) {
		if err := s.uc.UnmarkStep(ctx, sc, req.Id, req.Step); err != nil {
			return nil, err
		}
		return api.UnmarkUtilitySwitchStep204Response{}, nil
	}, func(pr problemResponse) api.UnmarkUtilitySwitchStepResponseObject {
		return api.UnmarkUtilitySwitchStepdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// ApplyUtilityLetter implements api.StrictServerInterface.
func (s *Server) ApplyUtilityLetter(ctx context.Context, req api.ApplyUtilityLetterRequestObject) (api.ApplyUtilityLetterResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.ApplyUtilityLetterResponseObject, error) {
		if req.Body == nil {
			return nil, ErrInvalid
		}
		fields := make([]string, len(req.Body.Fields))
		for i, f := range req.Body.Fields {
			fields[i] = string(f)
		}
		l, err := s.uc.ApplyLetter(ctx, sc, req.Id, fields, str(req.Body.Target))
		if err != nil {
			return nil, err
		}
		return api.ApplyUtilityLetter200JSONResponse(letterToAPI(l, sc.UserID)), nil
	}, func(pr problemResponse) api.ApplyUtilityLetterResponseObject {
		return api.ApplyUtilityLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// IgnoreUtilityLetter implements api.StrictServerInterface.
func (s *Server) IgnoreUtilityLetter(ctx context.Context, req api.IgnoreUtilityLetterRequestObject) (api.IgnoreUtilityLetterResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.IgnoreUtilityLetterResponseObject, error) {
		if err := s.uc.IgnoreLetter(ctx, sc, req.Id); err != nil {
			return nil, err
		}
		return api.IgnoreUtilityLetter204Response{}, nil
	}, func(pr problemResponse) api.IgnoreUtilityLetterResponseObject {
		return api.IgnoreUtilityLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// ScanUtilityLetter implements api.StrictServerInterface.
func (s *Server) ScanUtilityLetter(ctx context.Context, req api.ScanUtilityLetterRequestObject) (api.ScanUtilityLetterResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.ScanUtilityLetterResponseObject, error) {
		if req.Body == nil {
			return nil, ErrInvalid
		}
		if err := s.uc.ScanLetter(ctx, sc, req.Body.DocumentId); err != nil {
			return nil, err
		}
		return api.ScanUtilityLetter202Response{}, nil
	}, func(pr problemResponse) api.ScanUtilityLetterResponseObject {
		return api.ScanUtilityLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}

// BackfillUtilityLetters implements api.StrictServerInterface.
func (s *Server) BackfillUtilityLetters(ctx context.Context, _ api.BackfillUtilityLettersRequestObject) (api.BackfillUtilityLettersResponseObject, error) {
	return respond(ctx, func(sc scope.Scope) (api.BackfillUtilityLettersResponseObject, error) {
		if err := s.uc.RequestBackfill(ctx, sc); err != nil {
			return nil, err
		}
		return api.BackfillUtilityLetters202Response{}, nil
	}, func(pr problemResponse) api.BackfillUtilityLettersResponseObject {
		return api.BackfillUtilityLettersdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	})
}
