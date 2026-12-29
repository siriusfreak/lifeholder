package tax

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// GetTaxPurchaseBackfill serves the RPC PurchaseService.GetTaxPurchaseBackfill
// (lifeholder.taxpurchases.v1).
func (o views) GetTaxPurchaseBackfill(ctx context.Context, req api.GetTaxPurchaseBackfillRequestObject) (api.PurchaseBackfillEstimate, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.PurchaseBackfillEstimate{}, err
	}
	est, err := o.uc.PurchaseBackfillEstimate(ctx, sc, int(req.Year))
	if err != nil {
		return api.PurchaseBackfillEstimate{}, err
	}
	return estimateToAPI(est), nil
}

// StartTaxPurchaseBackfill serves the RPC PurchaseService.StartTaxPurchaseBackfill
// (lifeholder.taxpurchases.v1).
func (o views) StartTaxPurchaseBackfill(ctx context.Context, req api.StartTaxPurchaseBackfillRequestObject) (api.PurchaseBackfillStarted, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.PurchaseBackfillStarted{}, err
	}
	if req.Body == nil {
		return api.PurchaseBackfillStarted{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	if err := o.uc.StartPurchaseBackfill(ctx, sc, int(req.Year), req.Body.Confirm); err != nil {
		return api.PurchaseBackfillStarted{}, err
	}
	return api.PurchaseBackfillStarted{Year: req.Year, Queued: true}, nil
}

func estimateToAPI(e BackfillEstimate) api.PurchaseBackfillEstimate {
	out := api.PurchaseBackfillEstimate{Year: int32(e.Year), Purchases: int32(e.Purchases), Lines: int32(e.Lines),
		Existing: int32(e.Existing), LinesNeedingLlm: int32(e.LinesNeedingLLM), LlmCalls: int32(e.LLMCalls),
		EstUsd: e.EstUSD, BudgetLeftTodayUsd: e.BudgetLeftUSD, ClassifyEnabled: e.ClassifyEnabled, Confirmed: e.Confirmed}
	out.Sources.Mail, out.Sources.Documents = int32(e.Sources.Mail), int32(e.Sources.Documents)
	out.Sources.Transactions = int32(e.Sources.Transactions)
	return out
}

// groupOrder is the order of the Purchases view's category groups.
var groupOrder = []LineCategory{LineArbeitsmittel, LineFortbildung, LineGewerkschaft, LineWKOther, LineSpende,
	LineHandwerker, LineHaushaltsnah, LineKrankheit, LineUnclassified, LineInsurance, LineNone}

// ListTaxPurchases serves the RPC PurchaseService.ListTaxPurchases (lifeholder.taxpurchases.v1).
func (o views) ListTaxPurchases(ctx context.Context, req api.ListTaxPurchasesRequestObject) (api.PurchaseOverview, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.PurchaseOverview{}, err
	}
	q := req.Params
	f := PurchaseFilter{Person: q.Person}
	if q.Decision != nil {
		f.Decision = string(*q.Decision)
	}
	if q.Category != nil {
		f.Category = string(*q.Category)
	}
	if q.Merchant != nil {
		f.Merchant = *q.Merchant
	}
	if q.Q != nil {
		f.Query = *q.Q
	}
	if q.MinConfidence != nil {
		f.MinConfidence = ptr(decimal.NewFromFloat(*q.MinConfidence))
	}
	if q.IncludeNone != nil {
		f.IncludeNone = *q.IncludeNone
	}
	ov, err := o.uc.PurchasesOverview(ctx, sc, int(req.Year), f)
	if err != nil {
		return api.PurchaseOverview{}, err
	}
	return purchaseOverviewToAPI(ov, sc), nil
}

func purchaseOverviewToAPI(ov PurchaseOverview, sc scope.Scope) api.PurchaseOverview {
	out := api.PurchaseOverview{Year: int32(ov.Year), Groups: []api.PurchaseGroup{}, Persons: []api.PurchasePerson{}}
	out.Backfill.State = api.PurchaseOverviewBackfillState(ov.Backfill.State)
	out.Backfill.Unclassified = int32(ov.Backfill.Unclassified)
	groups := map[LineCategory]*api.PurchaseGroup{}
	gross, ded := map[LineCategory]decimal.Decimal{}, map[LineCategory]decimal.Decimal{}
	for _, v := range ov.Lines {
		c := v.Line.Class.Category
		g := groups[c]
		if g == nil {
			g = &api.PurchaseGroup{Category: api.LineCategory(c), Lines: []api.PurchaseLine{}}
			groups[c] = g
		}
		g.Lines = append(g.Lines, purchaseLineToAPI(v, sc, ov.Year))
		g.Count++
		gross[c] = gross[c].Add(v.Calc.Base)
		if !rejectLike(v.Line.Decision) && v.Calc.TaxYear == ov.Year {
			ded[c] = ded[c].Add(v.Calc.Deductible)
		}
	}
	for _, c := range groupOrder {
		if g := groups[c]; g != nil {
			g.GrossEur, g.DeductibleEur = money(gross[c]), money(ded[c])
			out.Groups = append(out.Groups, *g)
		}
	}
	for _, p := range ov.Persons {
		out.Persons = append(out.Persons, api.PurchasePerson{UserId: p.UserID, WkConfirmedEur: money(p.Confirmed),
			WkSuggestedEur: money(p.Suggested), CommuteEur: money(p.Commute), HomeofficeEur: money(p.Homeoffice),
			PauschbetragEur: money(p.Pauschbetrag), ItemizingBeats: api.PurchasePersonItemizingBeats(p.Beats),
			GainEur: money(p.Gain), GainIfAcceptedEur: money(p.GainIfAccepted)})
	}
	return out
}

func purchaseLineToAPI(v PurchaseLineView, sc scope.Scope, year int) api.PurchaseLine {
	p, l, lc := v.Purchase, v.Line, v.Calc
	out := api.PurchaseLine{Id: l.ID, PurchaseId: p.ID, Merchant: p.Merchant, MerchantNorm: p.MerchantNorm,
		Description: l.Description, Currency: p.Currency, PaidOn: openapi_types.Date{Time: lc.PaidOn},
		AcquiredOn: openapi_types.Date{Time: lc.AcquiredOn}, PaymentChannel: api.PurchaseLinePaymentChannel(p.PaymentChannel),
		PurchaseStatus: api.PurchaseLinePurchaseStatus(p.Status), Category: api.LineCategory(l.Class.Category),
		Decision: api.LineDecision(l.Decision), PersonUserId: linePerson(p, l, lc), WorkShare: lc.Share.StringFixed(4),
		WorkShareDefault: lc.ShareDefault, ConfirmWorkUse: lc.ConfirmWorkUse, TaxYear: int32(lc.TaxYear),
		Visibility: apicommon.Visibility(l.Visibility), IsMine: l.OwnerID == sc.UserID,
		Evidence: make([]api.Evidence, len(v.Evidence)), Flags: make([]api.LineFlag, 0, len(lc.Flags)),
		DeductibleThisYearEur: money(decimal.Zero)}
	if lc.TaxYear == year || year == 0 {
		out.DeductibleThisYearEur = money(lc.Deductible)
	}
	if l.Qty != nil {
		out.Qty = ptr(l.Qty.String())
	}
	if lc.KnownAmount {
		out.AmountEur = ptr(money(lc.Base))
	}
	if l.AmountOrig != nil {
		out.AmountOrig = ptr(money(*l.AmountOrig))
	}
	out.FxSource, out.FxRate, out.FxRateDay = lineFXToAPI(p, l)
	if l.Class.Subcategory != "" {
		out.Subcategory = ptr(l.Class.Subcategory)
	}
	if l.Class.Confidence != nil {
		f, _ := l.Class.Confidence.Float64()
		out.Confidence = &f
	}
	if l.Class.Classifier != "" {
		out.Classifier = ptr(l.Class.Classifier)
	}
	if l.Class.Reason != "" {
		out.Reason = ptr(l.Class.Reason)
	}
	if l.Depreciation != "" {
		out.Depreciation = ptr(api.Depreciation(l.Depreciation))
	}
	if lc.Life > 0 {
		out.UsefulLifeMonths = ptr(int32(lc.Life))
	}
	if lc.Labour != nil {
		out.LabourEur = ptr(money(*lc.Labour))
	} else if l.LabourEUR != nil {
		out.LabourEur = ptr(money(*l.LabourEUR))
	}
	if lc.Method != "" {
		in := DeprInput{Subcategory: l.Class.Subcategory, AmountEUR: lc.Base, Qty: l.Qty, VATRate: l.VATRate}
		out.GwgStatus = &struct {
			Method  api.Depreciation `json:"method"`
			UnitNet api.Decimal      `json:"unit_net"`
		}{Method: api.Depreciation(lc.Method), UnitNet: money(in.UnitNet())}
	}
	if v.Item != nil {
		out.ItemId, out.ItemStatus = ptr(v.Item.ID), ptr(api.ItemStatus(v.Item.Status))
		out.ItemVisibility = ptr(apicommon.Visibility(v.Item.Visibility))
	}
	for i, e := range v.Evidence {
		out.Evidence[i] = evidenceToAPI(e)
	}
	for _, f := range lc.Flags {
		out.Flags = append(out.Flags, api.LineFlag(f))
	}
	return out
}

// UpdateTaxPurchaseLine serves the RPC PurchaseService.UpdateTaxPurchaseLine
// (lifeholder.taxpurchases.v1).
func (o views) UpdateTaxPurchaseLine(ctx context.Context, req api.UpdateTaxPurchaseLineRequestObject) (api.PurchaseLine, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.PurchaseLine{}, err
	}
	var pt LinePatch
	if b := req.Body; b != nil {
		if b.Decision != nil {
			pt.Decision = ptr(LineDecision(*b.Decision))
		}
		if b.Category != nil {
			pt.Category = ptr(LineCategory(*b.Category))
		}
		pt.Subcategory, pt.PrivateUse, pt.PersonUserID = b.Subcategory, b.PrivateUse, b.PersonUserId
		pt.ShareToHousehold, pt.ShareReceipt = b.ShareToHousehold, b.ShareReceipt
		if pt.WorkShare, err = parseDecimal(b.WorkShare, "work_share"); err != nil {
			return api.PurchaseLine{}, err
		}
		if pt.AmountEUR, err = parseDecimal(b.AmountEur, "amount_eur"); err != nil {
			return api.PurchaseLine{}, err
		}
		if pt.LabourEUR, err = parseDecimal(b.LabourEur, "labour_eur"); err != nil {
			return api.PurchaseLine{}, err
		}
		if b.Depreciation != nil {
			pt.Depreciation = ptr(string(*b.Depreciation))
		}
		if b.UsefulLifeMonths != nil {
			pt.UsefulLifeMonths = ptr(int(*b.UsefulLifeMonths))
		}
	}
	v, err := o.uc.UpdatePurchaseLine(ctx, sc, req.Id, pt)
	if err != nil {
		return api.PurchaseLine{}, err
	}
	return purchaseLineToAPI(v, sc, 0), nil
}

// ReclassifyTaxPurchaseLine serves the RPC PurchaseService.ReclassifyTaxPurchaseLine
// (lifeholder.taxpurchases.v1).
func (o views) ReclassifyTaxPurchaseLine(ctx context.Context, req api.ReclassifyTaxPurchaseLineRequestObject) (api.PurchaseLine, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.PurchaseLine{}, err
	}
	v, err := o.uc.ReclassifyLine(ctx, sc, req.Id)
	if err != nil {
		return api.PurchaseLine{}, err
	}
	return purchaseLineToAPI(v, sc, 0), nil
}

// BulkTaxPurchases serves the RPC PurchaseService.BulkTaxPurchases (lifeholder.taxpurchases.v1).
func (o views) BulkTaxPurchases(ctx context.Context, req api.BulkTaxPurchasesRequestObject) (api.PurchaseBulkResult, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.PurchaseBulkResult{}, err
	}
	b := req.Body
	if b == nil {
		return api.PurchaseBulkResult{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	in := BulkInput{MerchantNorm: b.MerchantNorm, Action: string(b.Action), Subcategory: b.Subcategory,
		Remember: b.Remember != nil && *b.Remember, AutoAcceptFuture: b.AutoAcceptFuture != nil && *b.AutoAcceptFuture}
	if b.Category != nil {
		in.Category = ptr(LineCategory(*b.Category))
	}
	if in.WorkShare, err = parseDecimal(b.WorkShare, "work_share"); err != nil {
		return api.PurchaseBulkResult{}, err
	}
	res, err := o.uc.BulkPurchases(ctx, sc, int(req.Year), in)
	if err != nil {
		return api.PurchaseBulkResult{}, err
	}
	out := api.PurchaseBulkResult{Changed: int32(res.Changed), Skipped: res.Skipped}
	if out.Skipped == nil {
		out.Skipped = []uuid.UUID{}
	}
	return out, nil
}

// ListTaxPurchasePrefs serves the RPC PurchaseService.ListTaxPurchasePrefs
// (lifeholder.taxpurchases.v1).
func (o views) ListTaxPurchasePrefs(ctx context.Context, _ api.ListTaxPurchasePrefsRequestObject) ([]api.PurchasePref, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, err
	}
	prefs, err := o.uc.PurchasePrefs(ctx, sc)
	if err != nil {
		return nil, err
	}
	out := make([]api.PurchasePref, len(prefs))
	for i, p := range prefs {
		out[i] = api.PurchasePref{Id: p.ID, MerchantNorm: p.MerchantNorm, Action: api.PurchasePrefAction(p.Action),
			AutoAccept: p.AutoAccept, UpdatedAt: p.UpdatedAt}
		if p.Category != "" {
			out[i].Category = ptr(api.LineCategory(p.Category))
		}
		if p.Subcategory != "" {
			out[i].Subcategory = ptr(p.Subcategory)
		}
		if p.WorkShare != nil {
			out[i].WorkShare = ptr(p.WorkShare.StringFixed(4))
		}
	}
	return out, nil
}

// DeleteTaxPurchasePref serves the RPC PurchaseService.DeleteTaxPurchasePref
// (lifeholder.taxpurchases.v1).
func (o views) DeleteTaxPurchasePref(ctx context.Context, req api.DeleteTaxPurchasePrefRequestObject) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return err
	}
	if err := o.uc.DeletePurchasePref(ctx, sc, req.Id); err != nil {
		return err
	}
	return nil
}

// lineFXToAPI says where a foreign line's EUR amount comes from (§9.72): the owner's own amount
// first (it wins over every conversion), then the purchase's booking or ECB fixing.
func lineFXToAPI(p Purchase, l PurchaseLine) (*api.PurchaseLineFxSource, *api.Decimal, *openapi_types.Date) {
	if fxport.IsEUR(p.Currency) || l.AmountEUR == nil {
		return nil, nil, nil
	}
	if l.AmountUser {
		return ptr(api.PurchaseLineFxSourceUser), nil, nil
	}
	switch p.FXSource {
	case fxSourceECB:
		if p.FXRateDay == nil {
			return nil, nil, nil
		}
		return ptr(api.PurchaseLineFxSourceEcb), ptr(p.FXRate.String()), &openapi_types.Date{Time: *p.FXRateDay}
	case "booking", "user":
		return ptr(api.PurchaseLineFxSource(p.FXSource)), nil, nil
	}
	return nil, nil, nil
}
