package tax

import (
	"context"

	taxinsurancev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1/taxinsurancev1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
)

// The Connect handlers of lifeholder.taxinsurance.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// InsuranceRPC is lifeholder.taxinsurance.v1.InsuranceService, the insurance register's service,
// which internal/taxinsurance registers: every RPC runs the view its REST operation runs
// (views*.go) and answers with the same data.
type InsuranceRPC struct{ v views }

var _ taxinsurancev1connect.InsuranceServiceHandler = InsuranceRPC{}

// NewInsuranceRPC builds InsuranceService over the use cases.
func NewInsuranceRPC(uc UseCases) InsuranceRPC { return InsuranceRPC{v: views{uc: uc}} }

// ListTaxInsurances implements taxinsurancev1connect.InsuranceServiceHandler.
func (r InsuranceRPC) ListTaxInsurances(ctx context.Context, req *taxinsurancev1.ListTaxInsurancesRequest) (*taxinsurancev1.ListTaxInsurancesResponse, error) {
	out, err := r.v.ListTaxInsurances(ctx, api.ListTaxInsurancesRequestObject{Year: req.GetYear()})
	return answer(out, err, "overview", &taxinsurancev1.ListTaxInsurancesResponse{})
}

// CreateTaxInsurance implements taxinsurancev1connect.InsuranceServiceHandler.
func (r InsuranceRPC) CreateTaxInsurance(ctx context.Context, req *taxinsurancev1.CreateTaxInsuranceRequest) (*taxinsurancev1.CreateTaxInsuranceResponse, error) {
	in := api.CreateTaxInsuranceRequestObject{Body: new(api.CreateTaxInsuranceJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.CreateTaxInsurance(ctx, in)
	return answer(out, err, "insurance", &taxinsurancev1.CreateTaxInsuranceResponse{})
}

// UpdateTaxInsurance implements taxinsurancev1connect.InsuranceServiceHandler.
func (r InsuranceRPC) UpdateTaxInsurance(ctx context.Context, req *taxinsurancev1.UpdateTaxInsuranceRequest) (*taxinsurancev1.UpdateTaxInsuranceResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxInsuranceRequestObject{Id: id, Body: new(api.UpdateTaxInsuranceJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxInsurance(ctx, in)
	return answer(out, err, "insurance", &taxinsurancev1.UpdateTaxInsuranceResponse{})
}

// DeleteTaxInsurance implements taxinsurancev1connect.InsuranceServiceHandler.
func (r InsuranceRPC) DeleteTaxInsurance(ctx context.Context, req *taxinsurancev1.DeleteTaxInsuranceRequest) (*taxinsurancev1.DeleteTaxInsuranceResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	return done(r.v.DeleteTaxInsurance(ctx, api.DeleteTaxInsuranceRequestObject{Id: id}), &taxinsurancev1.DeleteTaxInsuranceResponse{})
}

// SetTaxInsuranceYear implements taxinsurancev1connect.InsuranceServiceHandler.
func (r InsuranceRPC) SetTaxInsuranceYear(ctx context.Context, req *taxinsurancev1.SetTaxInsuranceYearRequest) (*taxinsurancev1.SetTaxInsuranceYearResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.SetTaxInsuranceYearRequestObject{Id: id, Year: req.GetYear(), Body: new(api.SetTaxInsuranceYearJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.SetTaxInsuranceYear(ctx, in)
	return answer(out, err, "insurance", &taxinsurancev1.SetTaxInsuranceYearResponse{})
}
