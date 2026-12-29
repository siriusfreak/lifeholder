package tax

import (
	"context"
	"fmt"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ListTaxInsurances serves the RPC InsuranceService.ListTaxInsurances (lifeholder.taxinsurance.v1).
func (o views) ListTaxInsurances(ctx context.Context, req api.ListTaxInsurancesRequestObject) (api.InsuranceOverview, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.InsuranceOverview{}, err
	}
	ov, err := o.uc.InsurancesOverview(ctx, sc, int(req.Year))
	if err != nil {
		return api.InsuranceOverview{}, err
	}
	return insuranceOverviewToAPI(ov, sc), nil
}

// CreateTaxInsurance serves the RPC InsuranceService.CreateTaxInsurance
// (lifeholder.taxinsurance.v1).
func (o views) CreateTaxInsurance(ctx context.Context, req api.CreateTaxInsuranceRequestObject) (api.Insurance, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.Insurance{}, err
	}
	b := req.Body
	if b == nil {
		return api.Insurance{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	n := NewInsurance{Name: b.Name, Insurer: b.Insurer, Type: string(b.InsType), Policyholder: b.PolicyholderUserId,
		ContractStart: dateOf(b.ContractStart)}
	if n.Splits, err = splitsFromAPI(b.Splits); err != nil {
		return api.Insurance{}, err
	}
	if b.Year != nil {
		n.Year = int(*b.Year)
	}
	if n.ManualEUR, err = parseDecimal(b.ManualEur, "manual_eur"); err != nil {
		return api.Insurance{}, err
	}
	if b.Visibility != nil {
		n.Visibility = scope.Visibility(*b.Visibility)
	}
	row, err := o.uc.CreateInsurance(ctx, sc, n)
	if err != nil {
		return api.Insurance{}, err
	}
	return insuranceToAPI(row, sc), nil
}

// UpdateTaxInsurance serves the RPC InsuranceService.UpdateTaxInsurance
// (lifeholder.taxinsurance.v1).
func (o views) UpdateTaxInsurance(ctx context.Context, req api.UpdateTaxInsuranceRequestObject) (api.Insurance, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.Insurance{}, err
	}
	b := req.Body
	if b == nil {
		return api.Insurance{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	p := InsurancePatch{Name: b.Name, Insurer: b.Insurer, Policyholder: b.PolicyholderUserId,
		ContractStart: dateOf(b.ContractStart)}
	if b.InsType != nil {
		p.Type = ptr(string(*b.InsType))
	}
	if b.Status != nil {
		p.Status = ptr(InsuranceStatus(*b.Status))
	}
	if b.Visibility != nil {
		p.Visibility = ptr(scope.Visibility(*b.Visibility))
	}
	if p.Splits, err = splitsFromAPI(b.Splits); err != nil {
		return api.Insurance{}, err
	}
	row, err := o.uc.UpdateInsurance(ctx, sc, req.Id, int(req.Params.Year), p)
	if err != nil {
		return api.Insurance{}, err
	}
	return insuranceToAPI(row, sc), nil
}

// SetTaxInsuranceYear serves the RPC InsuranceService.SetTaxInsuranceYear
// (lifeholder.taxinsurance.v1).
func (o views) SetTaxInsuranceYear(ctx context.Context, req api.SetTaxInsuranceYearRequestObject) (api.Insurance, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.Insurance{}, err
	}
	b := req.Body
	if b == nil {
		return api.Insurance{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	in := InsuranceYearInput{CertifiedDocumentID: b.CertifiedDocumentId}
	if in.ManualEUR, err = parseDecimal(b.ManualEur, "manual_eur"); err != nil {
		return api.Insurance{}, err
	}
	if in.CertifiedEUR, err = parseDecimal(b.CertifiedEur, "certified_eur"); err != nil {
		return api.Insurance{}, err
	}
	if in.CertifiedBasisEUR, err = parseDecimal(b.CertifiedBasisEur, "certified_basis_eur"); err != nil {
		return api.Insurance{}, err
	}
	row, err := o.uc.SetInsuranceYear(ctx, sc, req.Id, int(req.Year), in)
	if err != nil {
		return api.Insurance{}, err
	}
	return insuranceToAPI(row, sc), nil
}

// DeleteTaxInsurance serves the RPC InsuranceService.DeleteTaxInsurance
// (lifeholder.taxinsurance.v1).
func (o views) DeleteTaxInsurance(ctx context.Context, req api.DeleteTaxInsuranceRequestObject) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return err
	}
	if err := o.uc.DeleteInsurance(ctx, sc, req.Id); err != nil {
		return err
	}
	return nil
}

func dateOf(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := d.Time
	return &t
}

func splitsFromAPI(sp *api.InsuranceSplits) (InsuranceSplits, error) {
	var out InsuranceSplits
	if sp == nil {
		return out, nil
	}
	var err error
	if out.KfzHaftpflicht, err = parseDecimal(sp.KfzHaftpflichtShare, "kfz_haftpflicht_share"); err != nil {
		return out, err
	}
	if out.RechtsschutzWork, err = parseDecimal(sp.RechtsschutzWorkShare, "rechtsschutz_work_share"); err != nil {
		return out, err
	}
	if out.UnfallWork, err = parseDecimal(sp.UnfallWorkShare, "unfall_work_share"); err != nil {
		return out, err
	}
	out.PKVBasis, err = parseDecimal(sp.PkvBasisShare, "pkv_basis_share")
	return out, err
}

func moneyPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	return ptr(d.StringFixed(2))
}

func shareStr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	return ptr(d.String())
}

func insuranceOverviewToAPI(ov InsuranceOverview, sc scope.Scope) api.InsuranceOverview {
	v := ov.Vorsorge
	out := api.InsuranceOverview{Year: int32(ov.Year), Insurances: []api.Insurance{},
		Vorsorge: api.VorsorgeSummary{Assessment: api.Assessment(ov.Assessment), BasisEur: money(v.Basis),
			OtherEur: money(v.Other), CapEur: money(v.Cap), DeductibleEur: money(v.Deductible), Absorbed: v.Absorbed,
			HeadroomEur: money(v.Headroom), PerPerson: []api.VorsorgePerson{}}}
	if out.Vorsorge.Assessment == "" {
		out.Vorsorge.Assessment = api.Assessment(AssessSeparate)
	}
	for _, p := range ov.PerPerson {
		out.Vorsorge.PerPerson = append(out.Vorsorge.PerPerson, api.VorsorgePerson{UserId: p.UserID,
			BasisEur: money(p.Basis), OtherEur: money(p.Other), CapEur: money(p.Cap), DeductibleEur: money(p.Deductible)})
	}
	for _, r := range ov.Rows {
		out.Insurances = append(out.Insurances, insuranceToAPI(r, sc))
	}
	return out
}

func insuranceToAPI(r InsuranceRow, sc scope.Scope) api.Insurance {
	out := api.Insurance{Id: r.ID, Name: r.Name, Insurer: r.Insurer, InsType: api.InsuranceType(r.Type),
		TypeSource: api.InsuranceTypeSource(r.TypeSource), Candidates: []api.InsuranceType{},
		Status: api.InsuranceStatus(r.Status), Origin: api.InsuranceOrigin(r.Origin),
		PolicyholderUserId: r.PolicyholderUserID, Visibility: api.InsuranceVisibility(r.Visibility),
		IsMine: r.OwnerID == sc.UserID, Pool: api.InsurancePool(r.Pool), DeductibleEur: money(r.Deductible),
		ExplainCode: r.Explain, Missing: []string{}, Evidence: []api.Evidence{}, ItemId: r.ItemID,
		EstimateEur: moneyPtr(r.Estimate),
		Splits: api.InsuranceSplits{KfzHaftpflichtShare: shareStr(r.KfzHaftpflichtShare),
			RechtsschutzWorkShare: shareStr(r.RechtsschutzWorkShare), UnfallWorkShare: shareStr(r.UnfallWorkShare),
			PkvBasisShare: shareStr(r.PKVBasisShare)}}
	out.Year = api.InsuranceYearAmounts{AmountSource: api.InsuranceYearAmountsAmountSource("none"), AmountEur: "0.00",
		RefundEur: "0.00"}
	if y := r.Year; y != nil {
		out.Year = api.InsuranceYearAmounts{PaidBookingsEur: moneyPtr(y.PaidBookingsEUR), BookingsCount: int32(y.BookingsCount),
			RefundEur: money(y.RefundEUR), EstimatedEur: moneyPtr(y.EstimatedEUR), CertifiedEur: moneyPtr(y.CertifiedEUR),
			CertifiedBasisEur: moneyPtr(y.CertifiedBasisEUR), CertifiedDocumentId: y.CertifiedDocumentID,
			ManualEur: moneyPtr(y.ManualEUR), AmountSource: api.InsuranceYearAmountsAmountSource(y.AmountSource),
			AmountEur: money(y.AmountEUR)}
	}
	for _, c := range r.Candidates {
		out.Candidates = append(out.Candidates, api.InsuranceType(c))
	}
	out.Missing = append(out.Missing, r.Missing...)
	if r.ContractStart != nil {
		out.ContractStart = &openapi_types.Date{Time: *r.ContractStart}
	}
	if r.Kz != "" {
		out.Kz = ptr(r.Kz)
	}
	if r.FormLine != "" {
		out.FormLine = ptr(r.FormLine)
	}
	if r.Effect != nil {
		out.EffectEur = ptr(r.Effect.StringFixed(2))
	}
	if r.ItemID != nil {
		out.ItemStatus = ptr(api.ItemStatus(r.ItemStatus))
	}
	for _, e := range r.Evidence {
		out.Evidence = append(out.Evidence, evidenceToAPI(e))
	}
	// The certificate's document id only when the caller may see the document (hidden evidence
	// never carries an id).
	if id := out.Year.CertifiedDocumentId; id != nil && r.OwnerID != sc.UserID {
		visible := false
		for _, e := range r.Evidence {
			if e.Kind == memberDocument && e.ToID == *id && !e.Hidden {
				visible = true
			}
		}
		if !visible {
			out.Year.CertifiedDocumentId = nil
		}
	}
	return out
}
