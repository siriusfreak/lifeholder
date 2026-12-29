package tax

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// viewsJSON is the retired REST twin of the tax services, kept for the tests only: every JSON
// operation of api/tax.yaml served by the view it runs (views*.go), as REST served it until wave 3
// of R2 (ADR 0006 §6). The RPCs run the same views (rpc*.go), so the contract tests
// (contract*_test.go) compare each RPC with its view rendered here: an RPC field the bridge drops
// or a view field it cannot carry shows. Production serves only the sheet downloads (http.go),
// which this adapter takes from downloads.
type viewsJSON struct {
	downloads
	uc UseCases
	v  views
}

var _ api.StrictServerInterface = viewsJSON{}

// newViewsJSON builds the adapter over uc.
func newViewsJSON(uc UseCases) viewsJSON {
	return viewsJSON{downloads: downloads{uc: uc}, uc: uc, v: views{uc: uc}}
}

// mountViewsJSON registers every operation of api/tax.yaml under /api on mux behind mw plus a
// body limit, as the retired Mount did.
func mountViewsJSON(mux *http.ServeMux, mw httpx.Chain, uc UseCases, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(newViewsJSON(uc), nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// failU is fail with the Unterhalt register's own problems.
func failU[R any](err error, wrap func(problem) R) (R, error) {
	if pr, ok := unterhaltProblem(err); ok {
		return wrap(pr), nil
	}
	var zero R
	return zero, err
}

// ListTaxYears implements api.StrictServerInterface.
func (s viewsJSON) ListTaxYears(ctx context.Context, req api.ListTaxYearsRequestObject) (api.ListTaxYearsResponseObject, error) {
	out, err := s.v.ListTaxYears(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxYearsResponseObject {
			return api.ListTaxYearsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxYears200JSONResponse(out), nil
}

// UpdateTaxYear implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxYear(ctx context.Context, req api.UpdateTaxYearRequestObject) (api.UpdateTaxYearResponseObject, error) {
	out, err := s.v.UpdateTaxYear(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxYearResponseObject {
			return api.UpdateTaxYeardefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxYear200JSONResponse(out), nil
}

// UpdateTaxPerson implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxPerson(ctx context.Context, req api.UpdateTaxPersonRequestObject) (api.UpdateTaxPersonResponseObject, error) {
	out, err := s.v.UpdateTaxPerson(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxPersonResponseObject {
			return api.UpdateTaxPersondefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxPerson200JSONResponse(out), nil
}

// GetTaxOverview implements api.StrictServerInterface.
func (s viewsJSON) GetTaxOverview(ctx context.Context, req api.GetTaxOverviewRequestObject) (api.GetTaxOverviewResponseObject, error) {
	out, err := s.v.GetTaxOverview(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxOverviewResponseObject {
			return api.GetTaxOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxOverview200JSONResponse(out), nil
}

// EvaluateTaxYear implements api.StrictServerInterface.
func (s viewsJSON) EvaluateTaxYear(ctx context.Context, req api.EvaluateTaxYearRequestObject) (api.EvaluateTaxYearResponseObject, error) {
	out, err := s.v.EvaluateTaxYear(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.EvaluateTaxYearResponseObject {
			return api.EvaluateTaxYeardefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.EvaluateTaxYear200JSONResponse(out), nil
}

// ListTaxFindings implements api.StrictServerInterface.
func (s viewsJSON) ListTaxFindings(ctx context.Context, req api.ListTaxFindingsRequestObject) (api.ListTaxFindingsResponseObject, error) {
	out, err := s.v.ListTaxFindings(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxFindingsResponseObject {
			return api.ListTaxFindingsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxFindings200JSONResponse(out), nil
}

// UpdateTaxFinding implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxFinding(ctx context.Context, req api.UpdateTaxFindingRequestObject) (api.UpdateTaxFindingResponseObject, error) {
	out, err := s.v.UpdateTaxFinding(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxFindingResponseObject {
			return api.UpdateTaxFindingdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxFinding200JSONResponse(out), nil
}

// ListTaxItems implements api.StrictServerInterface.
func (s viewsJSON) ListTaxItems(ctx context.Context, req api.ListTaxItemsRequestObject) (api.ListTaxItemsResponseObject, error) {
	out, err := s.v.ListTaxItems(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxItemsResponseObject {
			return api.ListTaxItemsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxItems200JSONResponse(out), nil
}

// CreateTaxItem implements api.StrictServerInterface.
func (s viewsJSON) CreateTaxItem(ctx context.Context, req api.CreateTaxItemRequestObject) (api.CreateTaxItemResponseObject, error) {
	out, err := s.v.CreateTaxItem(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.CreateTaxItemResponseObject {
			return api.CreateTaxItemdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.CreateTaxItem201JSONResponse(out), nil
}

// UpdateTaxItem implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxItem(ctx context.Context, req api.UpdateTaxItemRequestObject) (api.UpdateTaxItemResponseObject, error) {
	out, err := s.v.UpdateTaxItem(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxItemResponseObject {
			return api.UpdateTaxItemdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxItem200JSONResponse(out), nil
}

// GetTaxSheet implements api.StrictServerInterface.
func (s viewsJSON) GetTaxSheet(ctx context.Context, req api.GetTaxSheetRequestObject) (api.GetTaxSheetResponseObject, error) {
	out, err := s.v.GetTaxSheet(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxSheetResponseObject {
			return api.GetTaxSheetdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxSheet200JSONResponse(out), nil
}

// ListTaxParams implements api.StrictServerInterface.
func (s viewsJSON) ListTaxParams(ctx context.Context, req api.ListTaxParamsRequestObject) (api.ListTaxParamsResponseObject, error) {
	out, err := s.v.ListTaxParams(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxParamsResponseObject {
			return api.ListTaxParamsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxParams200JSONResponse(out), nil
}

// ListTaxTrips implements api.StrictServerInterface.
func (s viewsJSON) ListTaxTrips(ctx context.Context, req api.ListTaxTripsRequestObject) (api.ListTaxTripsResponseObject, error) {
	out, err := s.v.ListTaxTrips(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxTripsResponseObject {
			return api.ListTaxTripsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxTrips200JSONResponse(out), nil
}

// RefreshTaxTrips implements api.StrictServerInterface.
func (s viewsJSON) RefreshTaxTrips(ctx context.Context, req api.RefreshTaxTripsRequestObject) (api.RefreshTaxTripsResponseObject, error) {
	out, err := s.v.RefreshTaxTrips(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.RefreshTaxTripsResponseObject {
			return api.RefreshTaxTripsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.RefreshTaxTrips200JSONResponse(out), nil
}

// CreateTaxTrip implements api.StrictServerInterface.
func (s viewsJSON) CreateTaxTrip(ctx context.Context, req api.CreateTaxTripRequestObject) (api.CreateTaxTripResponseObject, error) {
	out, err := s.v.CreateTaxTrip(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.CreateTaxTripResponseObject {
			return api.CreateTaxTripdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.CreateTaxTrip201JSONResponse(out), nil
}

// UpdateTaxTrip implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxTrip(ctx context.Context, req api.UpdateTaxTripRequestObject) (api.UpdateTaxTripResponseObject, error) {
	out, err := s.v.UpdateTaxTrip(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxTripResponseObject {
			return api.UpdateTaxTripdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxTrip200JSONResponse(out), nil
}

// DeleteTaxTrip implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxTrip(ctx context.Context, req api.DeleteTaxTripRequestObject) (api.DeleteTaxTripResponseObject, error) {
	out, err := s.v.DeleteTaxTrip(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.DeleteTaxTripResponseObject {
			return api.DeleteTaxTripdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxTrip200JSONResponse(out), nil
}

// AddTaxTripCost implements api.StrictServerInterface.
func (s viewsJSON) AddTaxTripCost(ctx context.Context, req api.AddTaxTripCostRequestObject) (api.AddTaxTripCostResponseObject, error) {
	out, err := s.v.AddTaxTripCost(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.AddTaxTripCostResponseObject {
			return api.AddTaxTripCostdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.AddTaxTripCost201JSONResponse(out), nil
}

// UpdateTaxTripCost implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxTripCost(ctx context.Context, req api.UpdateTaxTripCostRequestObject) (api.UpdateTaxTripCostResponseObject, error) {
	out, err := s.v.UpdateTaxTripCost(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxTripCostResponseObject {
			return api.UpdateTaxTripCostdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxTripCost200JSONResponse(out), nil
}

// DeleteTaxTripCost implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxTripCost(ctx context.Context, req api.DeleteTaxTripCostRequestObject) (api.DeleteTaxTripCostResponseObject, error) {
	out, err := s.v.DeleteTaxTripCost(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.DeleteTaxTripCostResponseObject {
			return api.DeleteTaxTripCostdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxTripCost200JSONResponse(out), nil
}

// SetTaxWorkClaim implements api.StrictServerInterface.
func (s viewsJSON) SetTaxWorkClaim(ctx context.Context, req api.SetTaxWorkClaimRequestObject) (api.SetTaxWorkClaimResponseObject, error) {
	out, err := s.v.SetTaxWorkClaim(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.SetTaxWorkClaimResponseObject {
			return api.SetTaxWorkClaimdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.SetTaxWorkClaim200JSONResponse(out), nil
}

// SetTaxTripApplication implements api.StrictServerInterface.
func (s viewsJSON) SetTaxTripApplication(ctx context.Context, req api.SetTaxTripApplicationRequestObject) (api.SetTaxTripApplicationResponseObject, error) {
	out, err := s.v.SetTaxTripApplication(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.SetTaxTripApplicationResponseObject {
			return api.SetTaxTripApplicationdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.SetTaxTripApplication200JSONResponse(out), nil
}

// GetTaxPurchaseBackfill implements api.StrictServerInterface.
func (s viewsJSON) GetTaxPurchaseBackfill(ctx context.Context, req api.GetTaxPurchaseBackfillRequestObject) (api.GetTaxPurchaseBackfillResponseObject, error) {
	out, err := s.v.GetTaxPurchaseBackfill(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxPurchaseBackfillResponseObject {
			return api.GetTaxPurchaseBackfilldefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxPurchaseBackfill200JSONResponse(out), nil
}

// StartTaxPurchaseBackfill implements api.StrictServerInterface.
func (s viewsJSON) StartTaxPurchaseBackfill(ctx context.Context, req api.StartTaxPurchaseBackfillRequestObject) (api.StartTaxPurchaseBackfillResponseObject, error) {
	out, err := s.v.StartTaxPurchaseBackfill(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.StartTaxPurchaseBackfillResponseObject {
			return api.StartTaxPurchaseBackfilldefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.StartTaxPurchaseBackfill202JSONResponse(out), nil
}

// ListTaxPurchases implements api.StrictServerInterface.
func (s viewsJSON) ListTaxPurchases(ctx context.Context, req api.ListTaxPurchasesRequestObject) (api.ListTaxPurchasesResponseObject, error) {
	out, err := s.v.ListTaxPurchases(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxPurchasesResponseObject {
			return api.ListTaxPurchasesdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxPurchases200JSONResponse(out), nil
}

// UpdateTaxPurchaseLine implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxPurchaseLine(ctx context.Context, req api.UpdateTaxPurchaseLineRequestObject) (api.UpdateTaxPurchaseLineResponseObject, error) {
	out, err := s.v.UpdateTaxPurchaseLine(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxPurchaseLineResponseObject {
			return api.UpdateTaxPurchaseLinedefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxPurchaseLine200JSONResponse(out), nil
}

// ReclassifyTaxPurchaseLine implements api.StrictServerInterface.
func (s viewsJSON) ReclassifyTaxPurchaseLine(ctx context.Context, req api.ReclassifyTaxPurchaseLineRequestObject) (api.ReclassifyTaxPurchaseLineResponseObject, error) {
	out, err := s.v.ReclassifyTaxPurchaseLine(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ReclassifyTaxPurchaseLineResponseObject {
			return api.ReclassifyTaxPurchaseLinedefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ReclassifyTaxPurchaseLine200JSONResponse(out), nil
}

// BulkTaxPurchases implements api.StrictServerInterface.
func (s viewsJSON) BulkTaxPurchases(ctx context.Context, req api.BulkTaxPurchasesRequestObject) (api.BulkTaxPurchasesResponseObject, error) {
	out, err := s.v.BulkTaxPurchases(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.BulkTaxPurchasesResponseObject {
			return api.BulkTaxPurchasesdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.BulkTaxPurchases200JSONResponse(out), nil
}

// ListTaxPurchasePrefs implements api.StrictServerInterface.
func (s viewsJSON) ListTaxPurchasePrefs(ctx context.Context, req api.ListTaxPurchasePrefsRequestObject) (api.ListTaxPurchasePrefsResponseObject, error) {
	out, err := s.v.ListTaxPurchasePrefs(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxPurchasePrefsResponseObject {
			return api.ListTaxPurchasePrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxPurchasePrefs200JSONResponse(out), nil
}

// DeleteTaxPurchasePref implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxPurchasePref(ctx context.Context, req api.DeleteTaxPurchasePrefRequestObject) (api.DeleteTaxPurchasePrefResponseObject, error) {
	if err := s.v.DeleteTaxPurchasePref(ctx, req); err != nil {
		return fail(err, func(p problem) api.DeleteTaxPurchasePrefResponseObject {
			return api.DeleteTaxPurchasePrefdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxPurchasePref204Response{}, nil
}

// ListTaxInsurances implements api.StrictServerInterface.
func (s viewsJSON) ListTaxInsurances(ctx context.Context, req api.ListTaxInsurancesRequestObject) (api.ListTaxInsurancesResponseObject, error) {
	out, err := s.v.ListTaxInsurances(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxInsurancesResponseObject {
			return api.ListTaxInsurancesdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxInsurances200JSONResponse(out), nil
}

// CreateTaxInsurance implements api.StrictServerInterface.
func (s viewsJSON) CreateTaxInsurance(ctx context.Context, req api.CreateTaxInsuranceRequestObject) (api.CreateTaxInsuranceResponseObject, error) {
	out, err := s.v.CreateTaxInsurance(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.CreateTaxInsuranceResponseObject {
			return api.CreateTaxInsurancedefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.CreateTaxInsurance201JSONResponse(out), nil
}

// UpdateTaxInsurance implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxInsurance(ctx context.Context, req api.UpdateTaxInsuranceRequestObject) (api.UpdateTaxInsuranceResponseObject, error) {
	out, err := s.v.UpdateTaxInsurance(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxInsuranceResponseObject {
			return api.UpdateTaxInsurancedefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxInsurance200JSONResponse(out), nil
}

// SetTaxInsuranceYear implements api.StrictServerInterface.
func (s viewsJSON) SetTaxInsuranceYear(ctx context.Context, req api.SetTaxInsuranceYearRequestObject) (api.SetTaxInsuranceYearResponseObject, error) {
	out, err := s.v.SetTaxInsuranceYear(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.SetTaxInsuranceYearResponseObject {
			return api.SetTaxInsuranceYeardefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.SetTaxInsuranceYear200JSONResponse(out), nil
}

// DeleteTaxInsurance implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxInsurance(ctx context.Context, req api.DeleteTaxInsuranceRequestObject) (api.DeleteTaxInsuranceResponseObject, error) {
	if err := s.v.DeleteTaxInsurance(ctx, req); err != nil {
		return fail(err, func(p problem) api.DeleteTaxInsuranceResponseObject {
			return api.DeleteTaxInsurancedefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxInsurance204Response{}, nil
}

// GetTaxMedical implements api.StrictServerInterface.
func (s viewsJSON) GetTaxMedical(ctx context.Context, req api.GetTaxMedicalRequestObject) (api.GetTaxMedicalResponseObject, error) {
	out, err := s.v.GetTaxMedical(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxMedicalResponseObject {
			return api.GetTaxMedicaldefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxMedical200JSONResponse(out), nil
}

// ShareTaxMedical implements api.StrictServerInterface.
func (s viewsJSON) ShareTaxMedical(ctx context.Context, req api.ShareTaxMedicalRequestObject) (api.ShareTaxMedicalResponseObject, error) {
	out, err := s.v.ShareTaxMedical(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ShareTaxMedicalResponseObject {
			return api.ShareTaxMedicaldefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ShareTaxMedical200JSONResponse(out), nil
}

// CreateTaxCare implements api.StrictServerInterface.
func (s viewsJSON) CreateTaxCare(ctx context.Context, req api.CreateTaxCareRequestObject) (api.CreateTaxCareResponseObject, error) {
	out, err := s.v.CreateTaxCare(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.CreateTaxCareResponseObject {
			return api.CreateTaxCaredefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.CreateTaxCare201JSONResponse(out), nil
}

// UpdateTaxCare implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxCare(ctx context.Context, req api.UpdateTaxCareRequestObject) (api.UpdateTaxCareResponseObject, error) {
	out, err := s.v.UpdateTaxCare(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxCareResponseObject {
			return api.UpdateTaxCaredefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxCare200JSONResponse(out), nil
}

// DeleteTaxCare implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxCare(ctx context.Context, req api.DeleteTaxCareRequestObject) (api.DeleteTaxCareResponseObject, error) {
	if err := s.v.DeleteTaxCare(ctx, req); err != nil {
		return fail(err, func(p problem) api.DeleteTaxCareResponseObject {
			return api.DeleteTaxCaredefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxCare204Response{}, nil
}

// ListTaxNotices implements api.StrictServerInterface.
func (s viewsJSON) ListTaxNotices(ctx context.Context, req api.ListTaxNoticesRequestObject) (api.ListTaxNoticesResponseObject, error) {
	out, err := s.v.ListTaxNotices(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxNoticesResponseObject {
			return api.ListTaxNoticesdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxNotices200JSONResponse(out), nil
}

// RefreshTaxNotices implements api.StrictServerInterface.
func (s viewsJSON) RefreshTaxNotices(ctx context.Context, req api.RefreshTaxNoticesRequestObject) (api.RefreshTaxNoticesResponseObject, error) {
	out, err := s.v.RefreshTaxNotices(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.RefreshTaxNoticesResponseObject {
			return api.RefreshTaxNoticesdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.RefreshTaxNotices202JSONResponse(out), nil
}

// GetTaxEinspruchDraft implements api.StrictServerInterface.
func (s viewsJSON) GetTaxEinspruchDraft(ctx context.Context, req api.GetTaxEinspruchDraftRequestObject) (api.GetTaxEinspruchDraftResponseObject, error) {
	out, err := s.v.GetTaxEinspruchDraft(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxEinspruchDraftResponseObject {
			return api.GetTaxEinspruchDraftdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxEinspruchDraft200JSONResponse(out), nil
}

// SimulateTaxYear implements api.StrictServerInterface.
func (s viewsJSON) SimulateTaxYear(ctx context.Context, req api.SimulateTaxYearRequestObject) (api.SimulateTaxYearResponseObject, error) {
	out, err := s.v.SimulateTaxYear(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.SimulateTaxYearResponseObject {
			return api.SimulateTaxYeardefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.SimulateTaxYear200JSONResponse(out), nil
}

// GetTaxArbeitszimmer implements api.StrictServerInterface.
func (s viewsJSON) GetTaxArbeitszimmer(ctx context.Context, req api.GetTaxArbeitszimmerRequestObject) (api.GetTaxArbeitszimmerResponseObject, error) {
	out, err := s.v.GetTaxArbeitszimmer(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxArbeitszimmerResponseObject {
			return api.GetTaxArbeitszimmerdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxArbeitszimmer200JSONResponse(out), nil
}

// PutTaxArbeitszimmer implements api.StrictServerInterface.
func (s viewsJSON) PutTaxArbeitszimmer(ctx context.Context, req api.PutTaxArbeitszimmerRequestObject) (api.PutTaxArbeitszimmerResponseObject, error) {
	out, err := s.v.PutTaxArbeitszimmer(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.PutTaxArbeitszimmerResponseObject {
			return api.PutTaxArbeitszimmerdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.PutTaxArbeitszimmer200JSONResponse(out), nil
}

// DeleteTaxArbeitszimmer implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxArbeitszimmer(ctx context.Context, req api.DeleteTaxArbeitszimmerRequestObject) (api.DeleteTaxArbeitszimmerResponseObject, error) {
	if err := s.v.DeleteTaxArbeitszimmer(ctx, req); err != nil {
		return fail(err, func(p problem) api.DeleteTaxArbeitszimmerResponseObject {
			return api.DeleteTaxArbeitszimmerdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxArbeitszimmer204Response{}, nil
}

// ListTaxNebenkosten implements api.StrictServerInterface.
func (s viewsJSON) ListTaxNebenkosten(ctx context.Context, req api.ListTaxNebenkostenRequestObject) (api.ListTaxNebenkostenResponseObject, error) {
	out, err := s.v.ListTaxNebenkosten(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.ListTaxNebenkostenResponseObject {
			return api.ListTaxNebenkostendefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.ListTaxNebenkosten200JSONResponse(out), nil
}

// RefreshTaxNebenkosten implements api.StrictServerInterface.
func (s viewsJSON) RefreshTaxNebenkosten(ctx context.Context, req api.RefreshTaxNebenkostenRequestObject) (api.RefreshTaxNebenkostenResponseObject, error) {
	out, err := s.v.RefreshTaxNebenkosten(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.RefreshTaxNebenkostenResponseObject {
			return api.RefreshTaxNebenkostendefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.RefreshTaxNebenkosten200JSONResponse(out), nil
}

// UpdateTaxNebenkosten implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxNebenkosten(ctx context.Context, req api.UpdateTaxNebenkostenRequestObject) (api.UpdateTaxNebenkostenResponseObject, error) {
	out, err := s.v.UpdateTaxNebenkosten(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.UpdateTaxNebenkostenResponseObject {
			return api.UpdateTaxNebenkostendefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxNebenkosten200JSONResponse(out), nil
}

// GetTaxNebenkostenLetter implements api.StrictServerInterface.
func (s viewsJSON) GetTaxNebenkostenLetter(ctx context.Context, req api.GetTaxNebenkostenLetterRequestObject) (api.GetTaxNebenkostenLetterResponseObject, error) {
	out, err := s.v.GetTaxNebenkostenLetter(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxNebenkostenLetterResponseObject {
			return api.GetTaxNebenkostenLetterdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxNebenkostenLetter200JSONResponse(out), nil
}

// GetTaxUnterhalt implements api.StrictServerInterface.
func (s viewsJSON) GetTaxUnterhalt(ctx context.Context, req api.GetTaxUnterhaltRequestObject) (api.GetTaxUnterhaltResponseObject, error) {
	out, err := s.v.GetTaxUnterhalt(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.GetTaxUnterhaltResponseObject {
			return api.GetTaxUnterhaltdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxUnterhalt200JSONResponse(out), nil
}

// RefreshTaxUnterhalt implements api.StrictServerInterface.
func (s viewsJSON) RefreshTaxUnterhalt(ctx context.Context, req api.RefreshTaxUnterhaltRequestObject) (api.RefreshTaxUnterhaltResponseObject, error) {
	out, err := s.v.RefreshTaxUnterhalt(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.RefreshTaxUnterhaltResponseObject {
			return api.RefreshTaxUnterhaltdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.RefreshTaxUnterhalt200JSONResponse(out), nil
}

// SetTaxUnterhaltSettings implements api.StrictServerInterface.
func (s viewsJSON) SetTaxUnterhaltSettings(ctx context.Context, req api.SetTaxUnterhaltSettingsRequestObject) (api.SetTaxUnterhaltSettingsResponseObject, error) {
	out, err := s.v.SetTaxUnterhaltSettings(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.SetTaxUnterhaltSettingsResponseObject {
			return api.SetTaxUnterhaltSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.SetTaxUnterhaltSettings200JSONResponse(out), nil
}

// CreateTaxUnterhaltRecipient implements api.StrictServerInterface.
func (s viewsJSON) CreateTaxUnterhaltRecipient(ctx context.Context, req api.CreateTaxUnterhaltRecipientRequestObject) (api.CreateTaxUnterhaltRecipientResponseObject, error) {
	out, err := s.v.CreateTaxUnterhaltRecipient(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.CreateTaxUnterhaltRecipientResponseObject {
			return api.CreateTaxUnterhaltRecipientdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.CreateTaxUnterhaltRecipient201JSONResponse(out), nil
}

// UpdateTaxUnterhaltRecipient implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxUnterhaltRecipient(ctx context.Context, req api.UpdateTaxUnterhaltRecipientRequestObject) (api.UpdateTaxUnterhaltRecipientResponseObject, error) {
	out, err := s.v.UpdateTaxUnterhaltRecipient(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.UpdateTaxUnterhaltRecipientResponseObject {
			return api.UpdateTaxUnterhaltRecipientdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxUnterhaltRecipient200JSONResponse(out), nil
}

// DeleteTaxUnterhaltRecipient implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxUnterhaltRecipient(ctx context.Context, req api.DeleteTaxUnterhaltRecipientRequestObject) (api.DeleteTaxUnterhaltRecipientResponseObject, error) {
	out, err := s.v.DeleteTaxUnterhaltRecipient(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.DeleteTaxUnterhaltRecipientResponseObject {
			return api.DeleteTaxUnterhaltRecipientdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxUnterhaltRecipient200JSONResponse(out), nil
}

// SetTaxUnterhaltYear implements api.StrictServerInterface.
func (s viewsJSON) SetTaxUnterhaltYear(ctx context.Context, req api.SetTaxUnterhaltYearRequestObject) (api.SetTaxUnterhaltYearResponseObject, error) {
	out, err := s.v.SetTaxUnterhaltYear(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.SetTaxUnterhaltYearResponseObject {
			return api.SetTaxUnterhaltYeardefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.SetTaxUnterhaltYear200JSONResponse(out), nil
}

// AcceptTaxUnterhalt implements api.StrictServerInterface.
func (s viewsJSON) AcceptTaxUnterhalt(ctx context.Context, req api.AcceptTaxUnterhaltRequestObject) (api.AcceptTaxUnterhaltResponseObject, error) {
	out, err := s.v.AcceptTaxUnterhalt(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.AcceptTaxUnterhaltResponseObject {
			return api.AcceptTaxUnterhaltdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.AcceptTaxUnterhalt200JSONResponse(out), nil
}

// WithdrawTaxUnterhalt implements api.StrictServerInterface.
func (s viewsJSON) WithdrawTaxUnterhalt(ctx context.Context, req api.WithdrawTaxUnterhaltRequestObject) (api.WithdrawTaxUnterhaltResponseObject, error) {
	out, err := s.v.WithdrawTaxUnterhalt(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.WithdrawTaxUnterhaltResponseObject {
			return api.WithdrawTaxUnterhaltdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.WithdrawTaxUnterhalt200JSONResponse(out), nil
}

// CreateTaxUnterhaltPayment implements api.StrictServerInterface.
func (s viewsJSON) CreateTaxUnterhaltPayment(ctx context.Context, req api.CreateTaxUnterhaltPaymentRequestObject) (api.CreateTaxUnterhaltPaymentResponseObject, error) {
	out, err := s.v.CreateTaxUnterhaltPayment(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.CreateTaxUnterhaltPaymentResponseObject {
			return api.CreateTaxUnterhaltPaymentdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.CreateTaxUnterhaltPayment201JSONResponse(out), nil
}

// UpdateTaxUnterhaltPayment implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxUnterhaltPayment(ctx context.Context, req api.UpdateTaxUnterhaltPaymentRequestObject) (api.UpdateTaxUnterhaltPaymentResponseObject, error) {
	out, err := s.v.UpdateTaxUnterhaltPayment(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.UpdateTaxUnterhaltPaymentResponseObject {
			return api.UpdateTaxUnterhaltPaymentdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxUnterhaltPayment200JSONResponse(out), nil
}

// DeleteTaxUnterhaltPayment implements api.StrictServerInterface.
func (s viewsJSON) DeleteTaxUnterhaltPayment(ctx context.Context, req api.DeleteTaxUnterhaltPaymentRequestObject) (api.DeleteTaxUnterhaltPaymentResponseObject, error) {
	out, err := s.v.DeleteTaxUnterhaltPayment(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.DeleteTaxUnterhaltPaymentResponseObject {
			return api.DeleteTaxUnterhaltPaymentdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.DeleteTaxUnterhaltPayment200JSONResponse(out), nil
}

// UpdateTaxDonation implements api.StrictServerInterface.
func (s viewsJSON) UpdateTaxDonation(ctx context.Context, req api.UpdateTaxDonationRequestObject) (api.UpdateTaxDonationResponseObject, error) {
	out, err := s.v.UpdateTaxDonation(ctx, req)
	if err != nil {
		return failU(err, func(p problem) api.UpdateTaxDonationResponseObject {
			return api.UpdateTaxDonationdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.UpdateTaxDonation200JSONResponse(out), nil
}

// GetTaxChecks implements api.StrictServerInterface.
func (s viewsJSON) GetTaxChecks(ctx context.Context, req api.GetTaxChecksRequestObject) (api.GetTaxChecksResponseObject, error) {
	out, err := s.v.GetTaxChecks(ctx, req)
	if err != nil {
		return fail(err, func(p problem) api.GetTaxChecksResponseObject {
			return api.GetTaxChecksdefaultApplicationProblemPlusJSONResponse{StatusCode: p.status, Body: p.body}
		})
	}
	return api.GetTaxChecks200JSONResponse(out), nil
}
