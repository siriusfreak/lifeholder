package invest

import (
	"context"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/api"
	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SuggestTransferLots implements api.StrictServerInterface.
func (s *Server) SuggestTransferLots(ctx context.Context, req api.SuggestTransferLotsRequestObject) (api.SuggestTransferLotsResponseObject, error) {
	fail := func(err error) (api.SuggestTransferLotsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SuggestTransferLotsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	sg, err := s.uc.SuggestTransferLots(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := api.SuggestTransferLots200JSONResponse{Available: sg.Available, Transferred: sg.Transferred.String(),
		Estimated: sg.Estimated.String(), Unestimated: sg.Unestimated, Lots: make([]api.LotSuggestion, len(sg.Lots))}
	for i, l := range sg.Lots {
		out.Lots[i] = api.LotSuggestion{PayslipId: l.PayslipID, DocumentId: l.DocumentID,
			Period: openapi_types.Date{Time: l.Period}, AcquiredOn: openapi_types.Date{Time: l.AcquiredOn}, Employer: l.Employer,
			Label: l.Label, CostEur: money(l.CostEUR), Quantity: decString(l.Quantity), PriceEur: decString(l.PriceEUR),
			Inferred: l.Inferred, Purchase: l.Purchase, EmployerMatch: l.EmployerMatch, Note: l.Note,
			SoldToCover: moneyPtr(l.SoldToCover), DeliveredEur: moneyPtr(l.DeliveredEUR),
			TakenElsewhere: decString(l.TakenElsewhere)}
	}
	return out, nil
}

func reclaimsAPI(in []port.WithholdingReclaim) *[]api.WithholdingReclaim {
	out := make([]api.WithholdingReclaim, len(in))
	for i, r := range in {
		out[i] = api.WithholdingReclaim{Isin: r.ISIN, Name: r.Name, Country: r.Country, Payments: r.Payments,
			Gross: money(r.Gross), Withheld: money(r.Withheld), Rate: r.Rate.String(), TreatyRate: r.TreatyRate.String(),
			Reclaimable: money(r.Reclaimable), Form: r.Form, Authority: r.Authority}
		if r.Deadline != nil {
			out[i].Deadline = &openapi_types.Date{Time: *r.Deadline}
		}
	}
	return &out
}

func vpChecksAPI(in []port.VorabpauschaleCheck) *[]api.VPCheck {
	out := make([]api.VPCheck, len(in))
	for i, c := range in {
		out[i] = api.VPCheck{Isin: c.ISIN, Name: c.Name, Category: api.FundCategory(c.Category), ForYear: c.ForYear,
			Status: api.VPCheckStatus(c.Status), Basiszins: c.Basiszins.String(), BasiszinsVerified: c.BasiszinsVerified,
			Computed: money(c.Computed), Teilfreistellung: c.Teilfreistellung.String(), Taxable: money(c.Taxable), Tax: money(c.Tax)}
		if c.Reported != nil {
			r := money(*c.Reported)
			out[i].Reported = &r
		}
	}
	return &out
}

func lossCertificatesAPI(in []port.LossCertificateHint, sc scope.Scope) *[]api.LossCertificateHint {
	out := make([]api.LossCertificateHint, len(in))
	for i, h := range in {
		out[i] = api.LossCertificateHint{AccountId: h.AccountID, Label: h.Label, Pot: api.LossCertificateHintPot(h.Pot),
			Loss: money(h.Loss), Offsettable: money(h.Offsettable), TaxEffect: money(h.TaxEffect),
			Deadline: openapi_types.Date{Time: h.Deadline}, DeadlinePassed: h.DeadlinePassed, IsMine: h.OwnerID == sc.UserID}
	}
	return &out
}

func exemptionPlanAPI(p *port.ExemptionPlan, sc scope.Scope) *api.ExemptionPlan {
	if p == nil {
		return nil
	}
	out := api.ExemptionPlan{Year: p.Year, Allowance: money(p.Allowance), Joint: p.Joint, Ordered: money(p.Ordered),
		Used: money(p.Used), TaxOnUnused: money(p.TaxOnUnused), NeedsChange: p.NeedsChange, OverAllowance: p.OverAllowance, Applicable: p.Applicable,
		Accounts: make([]api.ExemptionAllocation, len(p.Accounts))}
	for i, a := range p.Accounts {
		out.Accounts[i] = api.ExemptionAllocation{AccountId: a.AccountID, Label: a.Label, Current: money(a.Current), Joint: a.Joint,
			Used: money(a.Used), Withheld: money(a.Withheld), Expected: money(a.Expected), Suggested: money(a.Suggested),
			IsMine: a.OwnerID == sc.UserID}
	}
	return &out
}

func moneyPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := money(*d)
	return &s
}
