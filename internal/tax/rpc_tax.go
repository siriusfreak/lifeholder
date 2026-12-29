package tax

import (
	"context"

	"google.golang.org/protobuf/proto"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The Connect handlers of lifeholder.tax.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// TaxRPC is lifeholder.tax.v1.TaxService, the tax core's own service: every RPC runs the view its
// REST operation runs (views*.go) and answers with the same data.
type TaxRPC struct{ v views }

var _ taxv1connect.TaxServiceHandler = TaxRPC{}

// NewTaxRPC builds TaxService over the use cases.
func NewTaxRPC(uc UseCases) TaxRPC { return TaxRPC{v: views{uc: uc}} }

// ListTaxYears implements taxv1connect.TaxServiceHandler.
// Each year carries its choices by key (rpc_catalogue.go).
func (r TaxRPC) ListTaxYears(ctx context.Context, req *taxv1.ListTaxYearsRequest) (*taxv1.ListTaxYearsResponse, error) {
	out, err := r.v.ListTaxYears(ctx, api.ListTaxYearsRequestObject{})
	resp, err := answer(out, err, "years", &taxv1.ListTaxYearsResponse{})
	if err != nil {
		return nil, err
	}
	for i, y := range resp.GetYears() {
		if i < len(out) {
			if err := keyYear(y, out[i]); err != nil {
				return nil, err
			}
		}
	}
	return resp, nil
}

// UpdateTaxYear implements taxv1connect.TaxServiceHandler.
// choices set the fields of the same names (rpc_catalogue.go); the answer carries them by key.
func (r TaxRPC) UpdateTaxYear(ctx context.Context, req *taxv1.UpdateTaxYearRequest) (*taxv1.UpdateTaxYearResponse, error) {
	in := api.UpdateTaxYearRequestObject{Year: req.GetYear(), Body: new(api.UpdateTaxYearJSONRequestBody)}
	rest := proto.CloneOf(req)
	rest.Choices = nil
	if err := request(rest, &in); err != nil {
		return nil, err
	}
	if err := applyChoices(int(req.GetYear()), taxsys.ScopeYear, req.GetChoices(), in.Body); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxYear(ctx, in)
	resp, err := answer(out, err, "tax_year", &taxv1.UpdateTaxYearResponse{})
	if err != nil {
		return nil, err
	}
	return resp, keyYear(resp.GetTaxYear(), out)
}

// GetTaxOverview implements taxv1connect.TaxServiceHandler.
// The answer carries what the view has no field for: the variants' keys, lines and choices, the
// string keys of the deadlines and sources and the choices of the year and its persons by key
// (rpc_catalogue.go).
func (r TaxRPC) GetTaxOverview(ctx context.Context, req *taxv1.GetTaxOverviewRequest) (*taxv1.GetTaxOverviewResponse, error) {
	out, ov, err := r.v.overview(ctx, req.GetYear())
	if err != nil {
		return nil, rpcError(err)
	}
	resp, err := answer(overviewForEnum(out), nil, "overview", &taxv1.GetTaxOverviewResponse{})
	if err != nil {
		return nil, err
	}
	pb := resp.GetOverview()
	if err := keyYear(pb.GetYear(), out.Year); err != nil {
		return nil, err
	}
	for i, p := range pb.GetPersons() {
		if i < len(out.Persons) {
			if err := keyPerson(p, out.Year.Year, out.Persons[i]); err != nil {
				return nil, err
			}
		}
	}
	return resp, fillOverview(pb, out, ov)
}

// UpdateTaxPerson implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) UpdateTaxPerson(ctx context.Context, req *taxv1.UpdateTaxPersonRequest) (*taxv1.UpdateTaxPersonResponse, error) {
	user, err := parseID("user_id", req.GetUserId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxPersonRequestObject{Year: req.GetYear(), UserId: user, Body: new(api.UpdateTaxPersonJSONRequestBody)}
	rest := proto.CloneOf(req)
	rest.Choices = nil
	if err := request(rest, &in); err != nil {
		return nil, err
	}
	if err := applyChoices(int(req.GetYear()), taxsys.ScopePerson, req.GetChoices(), in.Body); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxPerson(ctx, in)
	resp, err := answer(out, err, "person", &taxv1.UpdateTaxPersonResponse{})
	if err != nil {
		return nil, err
	}
	return resp, keyPerson(resp.GetPerson(), req.GetYear(), out)
}

// EvaluateTaxYear implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) EvaluateTaxYear(ctx context.Context, req *taxv1.EvaluateTaxYearRequest) (*taxv1.EvaluateTaxYearResponse, error) {
	out, err := r.v.EvaluateTaxYear(ctx, api.EvaluateTaxYearRequestObject{Year: req.GetYear()})
	return answer(out, err, "evaluation", &taxv1.EvaluateTaxYearResponse{})
}

// ListTaxFindings implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) ListTaxFindings(ctx context.Context, req *taxv1.ListTaxFindingsRequest) (*taxv1.ListTaxFindingsResponse, error) {
	in := api.ListTaxFindingsRequestObject{Year: req.GetYear()}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.ListTaxFindings(ctx, in)
	return answer(out, err, "findings", &taxv1.ListTaxFindingsResponse{})
}

// UpdateTaxFinding implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) UpdateTaxFinding(ctx context.Context, req *taxv1.UpdateTaxFindingRequest) (*taxv1.UpdateTaxFindingResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxFindingRequestObject{Id: id, Body: new(api.UpdateTaxFindingJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxFinding(ctx, in)
	return answer(out, err, "finding", &taxv1.UpdateTaxFindingResponse{})
}

// ListTaxItems implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) ListTaxItems(ctx context.Context, req *taxv1.ListTaxItemsRequest) (*taxv1.ListTaxItemsResponse, error) {
	out, err := r.v.ListTaxItems(ctx, api.ListTaxItemsRequestObject{Year: req.GetYear()})
	return answer(out, err, "items", &taxv1.ListTaxItemsResponse{})
}

// CreateTaxItem implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) CreateTaxItem(ctx context.Context, req *taxv1.CreateTaxItemRequest) (*taxv1.CreateTaxItemResponse, error) {
	in := api.CreateTaxItemRequestObject{Year: req.GetYear(), Body: new(api.CreateTaxItemJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.CreateTaxItem(ctx, in)
	return answer(out, err, "item", &taxv1.CreateTaxItemResponse{})
}

// UpdateTaxItem implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) UpdateTaxItem(ctx context.Context, req *taxv1.UpdateTaxItemRequest) (*taxv1.UpdateTaxItemResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxItemRequestObject{Id: id, Body: new(api.UpdateTaxItemJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxItem(ctx, in)
	return answer(out, err, "item", &taxv1.UpdateTaxItemResponse{})
}

// GetTaxSheet implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) GetTaxSheet(ctx context.Context, req *taxv1.GetTaxSheetRequest) (*taxv1.GetTaxSheetResponse, error) {
	out, err := r.v.GetTaxSheet(ctx, api.GetTaxSheetRequestObject{Year: req.GetYear()})
	return answer(out, err, "sheet", &taxv1.GetTaxSheetResponse{})
}

// ListTaxParams implements taxv1connect.TaxServiceHandler.
// The deadlines carry their kind_key beyond the view; the catalogue labels the parameters.
func (r TaxRPC) ListTaxParams(ctx context.Context, req *taxv1.ListTaxParamsRequest) (*taxv1.ListTaxParamsResponse, error) {
	out, err := r.v.ListTaxParams(ctx, api.ListTaxParamsRequestObject{Year: req.GetYear()})
	if err != nil {
		return nil, rpcError(err)
	}
	kinds := out.Deadlines
	out.Deadlines = deadlinesForEnum(kinds)
	resp, err := answer(out, nil, "params", &taxv1.ListTaxParamsResponse{})
	if err != nil {
		return nil, err
	}
	keyDeadlines(resp.GetParams().GetDeadlines(), kinds)
	return resp, nil
}

// SimulateTaxYear implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) SimulateTaxYear(ctx context.Context, req *taxv1.SimulateTaxYearRequest) (*taxv1.SimulateTaxYearResponse, error) {
	in := api.SimulateTaxYearRequestObject{Year: req.GetYear(), Body: new(api.SimulateTaxYearJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.SimulateTaxYear(ctx, in)
	return answer(out, err, "simulation", &taxv1.SimulateTaxYearResponse{})
}

// GetTaxChecks implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) GetTaxChecks(ctx context.Context, req *taxv1.GetTaxChecksRequest) (*taxv1.GetTaxChecksResponse, error) {
	out, err := r.v.GetTaxChecks(ctx, api.GetTaxChecksRequestObject{Year: req.GetYear()})
	return answer(out, err, "checks", &taxv1.GetTaxChecksResponse{})
}
