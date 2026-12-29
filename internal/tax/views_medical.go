package tax

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The views of the medical track (§9.36). The use cases are reached through
// MedicalUseCases so the UseCases interface (and its test fakes) stays as it is; a use-case set
// without them answers 404 not_found.

// MedicalUseCases is what the medical endpoints need from Service.
type MedicalUseCases interface {
	MedicalOverview(ctx context.Context, sc scope.Scope, year int) (MedicalOverview, error)
	ShareMedical(ctx context.Context, sc scope.Scope, year int, person uuid.UUID, share bool) (MedicalOverview, error)
	CreateCare(ctx context.Context, sc scope.Scope, year int, in CareInput) (CareEntry, error)
	UpdateCare(ctx context.Context, sc scope.Scope, id uuid.UUID, in CareInput) (CareEntry, error)
	DeleteCare(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

var _ MedicalUseCases = (*Service)(nil)

func (o views) medical(ctx context.Context) (MedicalUseCases, scope.Scope, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sc, err
	}
	m, ok := o.uc.(MedicalUseCases)
	if !ok {
		return nil, sc, ErrNotFound
	}
	return m, sc, nil
}

// GetTaxMedical serves the RPC MedicalService.GetTaxMedical (lifeholder.taxextras.v1).
func (o views) GetTaxMedical(ctx context.Context, req api.GetTaxMedicalRequestObject) (api.MedicalOverview, error) {
	m, sc, err := o.medical(ctx)
	if err != nil {
		return api.MedicalOverview{}, err
	}
	ov, err := m.MedicalOverview(ctx, sc, int(req.Year))
	if err != nil {
		return api.MedicalOverview{}, err
	}
	return medicalToAPI(ov, sc), nil
}

// ShareTaxMedical serves the RPC MedicalService.ShareTaxMedical (lifeholder.taxextras.v1).
func (o views) ShareTaxMedical(ctx context.Context, req api.ShareTaxMedicalRequestObject) (api.MedicalOverview, error) {
	m, sc, err := o.medical(ctx)
	if err != nil {
		return api.MedicalOverview{}, err
	}
	if req.Body == nil {
		return api.MedicalOverview{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	ov, err := m.ShareMedical(ctx, sc, int(req.Year), req.Body.PersonUserId, req.Body.Share)
	if err != nil {
		return api.MedicalOverview{}, err
	}
	return medicalToAPI(ov, sc), nil
}

func careFromAPI(b *api.CareInput) (CareInput, error) {
	if b == nil {
		return CareInput{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	return CareInput{CaredName: b.CaredName, Pflegegrad: int(b.Pflegegrad), Helpless: b.Helpless, Carers: int(b.Carers),
		AtHome: b.AtHome, Unpaid: b.Unpaid, DocumentID: b.DocumentId, Shared: b.Shared}, nil
}

// CreateTaxCare serves the RPC MedicalService.CreateTaxCare (lifeholder.taxextras.v1).
func (o views) CreateTaxCare(ctx context.Context, req api.CreateTaxCareRequestObject) (api.CareEntry, error) {
	m, sc, err := o.medical(ctx)
	if err != nil {
		return api.CareEntry{}, err
	}
	in, err := careFromAPI(req.Body)
	if err != nil {
		return api.CareEntry{}, err
	}
	e, err := m.CreateCare(ctx, sc, int(req.Year), in)
	if err != nil {
		return api.CareEntry{}, err
	}
	return careToAPI(e), nil
}

// UpdateTaxCare serves the RPC MedicalService.UpdateTaxCare (lifeholder.taxextras.v1).
func (o views) UpdateTaxCare(ctx context.Context, req api.UpdateTaxCareRequestObject) (api.CareEntry, error) {
	m, sc, err := o.medical(ctx)
	if err != nil {
		return api.CareEntry{}, err
	}
	in, err := careFromAPI(req.Body)
	if err != nil {
		return api.CareEntry{}, err
	}
	e, err := m.UpdateCare(ctx, sc, req.Id, in)
	if err != nil {
		return api.CareEntry{}, err
	}
	return careToAPI(e), nil
}

// DeleteTaxCare serves the RPC MedicalService.DeleteTaxCare (lifeholder.taxextras.v1).
func (o views) DeleteTaxCare(ctx context.Context, req api.DeleteTaxCareRequestObject) error {
	m, sc, err := o.medical(ctx)
	if err != nil {
		return err
	}
	if err := m.DeleteCare(ctx, sc, req.Id); err != nil {
		return err
	}
	return nil
}

func careToAPI(e CareEntry) api.CareEntry {
	return api.CareEntry{Id: e.ID, Year: int32(e.Year), CaredName: e.CaredName, Pflegegrad: int32(e.Pflegegrad),
		Helpless: e.Helpless, Carers: int32(e.Carers), DocumentId: e.DocumentID, Shared: e.Shared,
		Amount: money(e.PflegePauschbetrag(e.Year))}
}

func medicalToAPI(ov MedicalOverview, sc scope.Scope) api.MedicalOverview {
	a := ov.AGB
	rates := ov.Params.RatesGrund
	if ov.Joint {
		rates = ov.Params.RatesSplit
	}
	out := api.MedicalOverview{Year: int32(ov.Year), Joint: ov.Joint, Gde: money(a.GdE), Costs: money(a.Costs),
		Zumutbar: money(a.Zumutbar), Deductible: money(a.Krankheit), Pflege: money(a.Pflege), Gap: money(a.Gap),
		Pending: money(ov.Pending), Saving: money(ov.Saving), Band1End: money(ov.Params.Band1End.Value),
		Band2End: money(ov.Params.Band2End.Value), Persons: []api.MedicalPerson{}, Lines: []api.PurchaseLine{},
		Refunds: []api.MedicalRefund{}, Care: []api.CareEntry{}, CareDocuments: []api.Evidence{}, Bonus: []api.BonusPayout{}}
	for _, r := range rates {
		out.Rates = append(out.Rates, r.Value.String())
	}
	for _, p := range ov.Persons {
		mp := api.MedicalPerson{UserId: p.UserID, Name: p.Name, Private: money(p.Private), Stale: p.Stale,
			Household: money(p.Household), SharedItemId: p.SharedID}
		if p.Shared != nil {
			mp.Shared = ptr(money(*p.Shared))
		}
		out.Persons = append(out.Persons, mp)
	}
	for _, l := range ov.Lines {
		out.Lines = append(out.Lines, purchaseLineToAPI(l, sc, ov.Year))
	}
	for _, r := range ov.Refunds {
		mr := api.MedicalRefund{TransactionId: r.TxID, Date: openapi_types.Date{Time: dayOf(r.On)}, Amount: money(r.Amount),
			Payer: r.Payer, ItemId: r.ItemID, Evidence: []api.Evidence{}}
		if r.Status != "" {
			mr.ItemStatus = ptr(api.ItemStatus(r.Status))
		}
		for _, e := range r.Evidence {
			mr.Evidence = append(mr.Evidence, evidenceToAPI(e))
		}
		out.Refunds = append(out.Refunds, mr)
	}
	for _, e := range ov.Care {
		out.Care = append(out.Care, careToAPI(e))
	}
	for _, e := range ov.CareEvidence {
		out.CareDocuments = append(out.CareDocuments, evidenceToAPI(e))
	}
	for _, b := range ov.Bonus {
		out.Bonus = append(out.Bonus, api.BonusPayout{ProgrammeYear: int32(b.ProgrammeYear), Amount: money(b.Amount),
			PaidOn: openapi_types.Date{Time: dayOf(b.PaidOn)}, Manual: b.Manual})
	}
	return out
}
