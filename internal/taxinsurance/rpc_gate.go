package taxinsurance

import (
	"context"

	"google.golang.org/protobuf/proto"

	taxinsurancev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1/taxinsurancev1connect"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// gatedInsuranceService is the insurance register's InsuranceService behind the register gate (ADR 0004 §6): every
// call of a household whose tax system does not list the register (taxsys.RegisterInsurances) answers
// tax.not_applicable before it reaches the handler; the year a request names picks the
// catalogue. A handler without a gate (taxsys.RegisterGate) is served as it is.
type gatedInsuranceService struct {
	h    taxinsurancev1connect.InsuranceServiceHandler
	gate taxsys.RegisterGate
}

var _ taxinsurancev1connect.InsuranceServiceHandler = gatedInsuranceService{}

// gateHandler wraps h in the gate the handler carries (RegisterGate() taxsys.RegisterGate, as the
// tax core's handlers do); h itself when it carries none.
func gateHandler(h taxinsurancev1connect.InsuranceServiceHandler) taxinsurancev1connect.InsuranceServiceHandler {
	g, ok := h.(interface{ RegisterGate() taxsys.RegisterGate })
	if !ok || g.RegisterGate() == nil {
		return h
	}
	return gatedInsuranceService{h: h, gate: g.RegisterGate()}
}

// check is the gate for one call.
func (g gatedInsuranceService) check(ctx context.Context, req proto.Message) error {
	return taxsys.CheckRequest(ctx, g.gate, taxsys.RegisterInsurances, req)
}

// ListTaxInsurances implements taxinsurancev1connect.InsuranceServiceHandler.
func (g gatedInsuranceService) ListTaxInsurances(ctx context.Context, req *taxinsurancev1.ListTaxInsurancesRequest) (*taxinsurancev1.ListTaxInsurancesResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.ListTaxInsurances(ctx, req)
}

// CreateTaxInsurance implements taxinsurancev1connect.InsuranceServiceHandler.
func (g gatedInsuranceService) CreateTaxInsurance(ctx context.Context, req *taxinsurancev1.CreateTaxInsuranceRequest) (*taxinsurancev1.CreateTaxInsuranceResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.CreateTaxInsurance(ctx, req)
}

// UpdateTaxInsurance implements taxinsurancev1connect.InsuranceServiceHandler.
func (g gatedInsuranceService) UpdateTaxInsurance(ctx context.Context, req *taxinsurancev1.UpdateTaxInsuranceRequest) (*taxinsurancev1.UpdateTaxInsuranceResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.UpdateTaxInsurance(ctx, req)
}

// DeleteTaxInsurance implements taxinsurancev1connect.InsuranceServiceHandler.
func (g gatedInsuranceService) DeleteTaxInsurance(ctx context.Context, req *taxinsurancev1.DeleteTaxInsuranceRequest) (*taxinsurancev1.DeleteTaxInsuranceResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.DeleteTaxInsurance(ctx, req)
}

// SetTaxInsuranceYear implements taxinsurancev1connect.InsuranceServiceHandler.
func (g gatedInsuranceService) SetTaxInsuranceYear(ctx context.Context, req *taxinsurancev1.SetTaxInsuranceYearRequest) (*taxinsurancev1.SetTaxInsuranceYearResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.SetTaxInsuranceYear(ctx, req)
}
