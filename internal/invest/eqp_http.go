package invest

import (
	"context"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/invest/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// equatePlusPreviewer is the allocations preview (§9.75).
type equatePlusPreviewer interface {
	PreviewEquatePlusCSV(ctx context.Context, sc scope.Scope, f ImportFile) (EquatePlusPreview, error)
}

var _ equatePlusPreviewer = (*Service)(nil)

// PreviewEquatePlusCSV implements api.StrictServerInterface.
func (s *Server) PreviewEquatePlusCSV(ctx context.Context, req api.PreviewEquatePlusCSVRequestObject) (api.PreviewEquatePlusCSVResponseObject, error) {
	fail := func(err error) (api.PreviewEquatePlusCSVResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.PreviewEquatePlusCSVdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	p, ok := s.uc.(equatePlusPreviewer)
	if !ok {
		return fail(ErrNotFound)
	}
	f, err := s.readUpload(req.Body)
	if err != nil {
		return fail(err)
	}
	res, err := p.PreviewEquatePlusCSV(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.PreviewEquatePlusCSV200JSONResponse{Layout: api.EquatePlusPreviewLayout(res.Layout),
		Events: make([]api.BrokerPreviewEvent, len(res.Events))}
	for i, e := range res.Events {
		out.Events[i] = api.BrokerPreviewEvent{Index: e.Index, Kind: api.EventKind(e.Kind), TradeDate: openapi_types.Date{Time: e.TradeDate},
			Isin: e.ISIN, Name: e.Name, Quantity: e.Quantity.String(), AmountEur: money(e.AmountEUR),
			Status: api.BrokerPreviewEventStatus(e.Status), MatchId: e.MatchID}
	}
	if v := res.Vest; v != nil {
		pv := api.VestAllocationPreview{Shares: v.Alloc.Shares.String(), Price: v.Alloc.Price.String(), Currency: v.Alloc.Currency,
			TaxWithheld: money(v.Alloc.Tax), Grants: v.Alloc.Grants, Isin: v.ISIN, Name: v.Name, Ambiguous: v.Ambiguous,
			DateSource: dateSourceAPI(v.DateSource), SoldShares: v.SoldShares.String(), Notes: nonNil(v.Notes),
			Candidates: make([]api.VestMatch, len(v.Candidates)), Date: dayAPI(v.Date), ValueEur: moneyPtr(v.ValueEUR),
			TaxEur: moneyPtr(v.TaxEUR)}
		if v.Match != nil {
			m := vestMatchAPI(*v.Match)
			pv.Match = &m
		}
		for i, c := range v.Candidates {
			pv.Candidates[i] = vestMatchAPI(c)
		}
		if v.TaxPaid != "" {
			t := api.VestAllocationPreviewTaxPaid(v.TaxPaid)
			pv.TaxPaid = &t
		}
		pv.BasisEur, pv.SaleEur = moneyPtr(v.BasisEUR), moneyPtr(v.SaleEUR)
		if v.BasisSource != "" {
			b := api.VestAllocationPreviewBasisSource(v.BasisSource)
			pv.BasisSource = &b
		}
		if c := v.Conflict; c != nil {
			pv.BookedFrom = &api.VestBookedFrom{Filename: c.Filename, Date: openapi_types.Date{Time: c.Date}, Shares: c.Shares.String()}
		}
		out.Vest = &pv
	}
	if t := res.Transfer; t != nil {
		dup := t.Duplicate != nil
		pt := api.TransferAllocationPreview{Shares: t.Shares.String(), Isin: t.ISIN, Name: t.Name, Date: dayAPI(t.Date),
			DateSource: dateSourceAPI(t.DateSource), ReceivingDate: dayAPI(t.ReceivingDate), Duplicate: &dup}
		if t.Receiving != nil {
			l := t.ReceivingLabel
			pt.ReceivingLabel = &l
		}
		out.Transfer = &pt
	}
	out.Bookable = equatePlusBookable(res)
	return out, nil
}

func dayAPI(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func dateSourceAPI(s string) api.PlanDateSource {
	return api.PlanDateSource(planDateSource(s))
}

func vestMatchAPI(m VestMatch) api.VestMatch {
	out := api.VestMatch{PayslipId: m.Tranche.PayslipID, Month: m.Tranche.Period.Format("2006-01"), ValueEur: money(m.Tranche.Value),
		SoldToCoverEur: moneyPtr(m.Tranche.SoldToCover), ValueOff: m.ValueOff.Round(4).String(), Score: m.Score.Round(4).String()}
	if m.TaxOff != nil {
		v := m.TaxOff.Round(4).String()
		out.TaxOff = &v
	}
	return out
}

// planDetailsAPI is what an EquatePlus allocations or confirmation import booked (nil: none).
func planDetailsAPI(d ImportDetails) *api.PlanImportDetails {
	if d.Vest == nil && d.Transfer == nil {
		return nil
	}
	day := func(s string) openapi_types.Date {
		t, _ := time.Parse(time.DateOnly, s)
		return openapi_types.Date{Time: t}
	}
	str := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	vest := func(v VestDetails) api.PlanVestDetails {
		out := api.PlanVestDetails{Month: str(v.Month), Date: day(v.Date), DateSource: dateSourceAPI(v.DateSource),
			Shares: v.Shares, SoldShares: v.SoldShares, TaxPaid: api.PlanVestDetailsTaxPaid(v.TaxPaid), BasisEur: str(v.BasisEUR),
			SaleEur: str(v.SaleEUR), Reference: str(v.Reference)}
		if v.Basis != "" {
			b := api.PlanVestDetailsBasis(v.Basis)
			out.Basis = &b
		}
		if v.MovedFrom != "" {
			m := day(v.MovedFrom)
			out.MovedFrom = &m
		}
		if len(v.Notes) > 0 {
			n := v.Notes
			out.Notes = &n
		}
		return out
	}
	transfer := func(t TransferDetails) api.PlanTransferDetails {
		dup := t.Duplicate
		return api.PlanTransferDetails{Date: day(t.Date), DateSource: dateSourceAPI(t.DateSource), Shares: t.Shares,
			Destination: str(t.Destination), DestinationBroker: str(t.DestinationBroker), Receiving: str(t.Receiving),
			Reference: str(t.Reference), Duplicate: &dup}
	}
	out := &api.PlanImportDetails{Linked: d.Linked, Notes: nonNil(d.Notes)}
	if v := d.Vest; v != nil {
		pv := vest(*v)
		out.Vest = &pv
	}
	if t := d.Transfer; t != nil {
		pt := transfer(*t)
		out.Transfer = &pt
	}
	if len(d.Vests) > 0 {
		vs := make([]api.PlanVestDetails, len(d.Vests))
		for i, v := range d.Vests {
			vs[i] = vest(v)
		}
		out.Vests = &vs
	}
	if len(d.Transfers) > 0 {
		ts := make([]api.PlanTransferDetails, len(d.Transfers))
		for i, t := range d.Transfers {
			ts[i] = transfer(t)
		}
		out.Transfers = &ts
	}
	return out
}

// upcomingVester is the unvested schedule (§9.75).
type upcomingVester interface {
	UpcomingVests(ctx context.Context, sc scope.Scope) (UpcomingVests, error)
	ImportUpcomingVests(ctx context.Context, sc scope.Scope, f ImportFile) (UpcomingVests, error)
}

var _ upcomingVester = (*Service)(nil)

func upcomingAPI(u UpcomingVests) api.UpcomingVests {
	str := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	out := api.UpcomingVests{Items: make([]api.UpcomingVest, len(u.Items)), Shares: u.Shares.String(), ValueEur: money(u.ValueEUR),
		Unvalued: u.Unvalued, Past: u.Past, Isin: str(u.ISIN), Name: str(u.Name), PriceEur: moneyPtr(u.PriceEUR),
		PriceDate: dayAPI(u.PriceDate), Filename: str(u.Filename), ImportedAt: u.ImportedAt}
	for i, v := range u.Items {
		it := api.UpcomingVest{Date: openapi_types.Date{Time: v.Date}, Shares: v.Shares.String(), Plan: v.Plan,
			InstrumentType: v.InstrumentType, ValueEur: moneyPtr(v.ValueEUR), FileValue: moneyPtr(v.FileValue),
			FileCurrency: str(v.FileCurrency)}
		if v.ValueSource != "" {
			vs := api.UpcomingVestValueSource(v.ValueSource)
			it.ValueSource = &vs
		}
		out.Items[i] = it
	}
	return out
}

// GetUpcomingVests implements api.StrictServerInterface.
func (s *Server) GetUpcomingVests(ctx context.Context, _ api.GetUpcomingVestsRequestObject) (api.GetUpcomingVestsResponseObject, error) {
	fail := func(err error) (api.GetUpcomingVestsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetUpcomingVestsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	u, ok := s.uc.(upcomingVester)
	if !ok {
		return api.GetUpcomingVests200JSONResponse(upcomingAPI(UpcomingVests{})), nil
	}
	res, err := u.UpcomingVests(ctx, sc)
	if err != nil {
		return fail(err)
	}
	return api.GetUpcomingVests200JSONResponse(upcomingAPI(res)), nil
}

// ImportUpcomingVests implements api.StrictServerInterface.
func (s *Server) ImportUpcomingVests(ctx context.Context, req api.ImportUpcomingVestsRequestObject) (api.ImportUpcomingVestsResponseObject, error) {
	fail := func(err error) (api.ImportUpcomingVestsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ImportUpcomingVestsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	u, ok := s.uc.(upcomingVester)
	if !ok {
		return fail(ErrNotFound)
	}
	f, err := s.readUpload(req.Body)
	if err != nil {
		return fail(err)
	}
	res, err := u.ImportUpcomingVests(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	return api.ImportUpcomingVests200JSONResponse(upcomingAPI(res)), nil
}

func lotNoticesAPI(ns []LotNotice) []api.LotNotice {
	out := make([]api.LotNotice, len(ns))
	for i, n := range ns {
		out[i] = api.LotNotice{EventId: n.EventID, Quantity: n.Quantity.String(), OwnCostEur: money(n.OwnCost),
			VestCostEur: money(n.VestCost), OwnFrom: openapi_types.Date{Time: n.OwnFrom}, OwnTo: openapi_types.Date{Time: n.OwnTo},
			VestFrom: openapi_types.Date{Time: n.VestFrom}, VestTo: openapi_types.Date{Time: n.VestTo}}
	}
	return out
}
