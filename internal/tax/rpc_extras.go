package tax

import (
	"context"

	taxextrasv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxextras/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxextras/v1/taxextrasv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
)

// The Connect handlers of lifeholder.taxextras.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// NebenkostenRPC is lifeholder.taxextras.v1.NebenkostenService, the Nebenkosten statements'
// service, which internal/taxextras registers: every RPC runs the view its REST operation runs
// (views*.go) and answers with the same data.
type NebenkostenRPC struct{ v views }

var _ taxextrasv1connect.NebenkostenServiceHandler = NebenkostenRPC{}

// NewNebenkostenRPC builds NebenkostenService over the use cases.
func NewNebenkostenRPC(uc UseCases) NebenkostenRPC { return NebenkostenRPC{v: views{uc: uc}} }

// ListTaxNebenkosten implements taxextrasv1connect.NebenkostenServiceHandler.
func (r NebenkostenRPC) ListTaxNebenkosten(ctx context.Context, req *taxextrasv1.ListTaxNebenkostenRequest) (*taxextrasv1.ListTaxNebenkostenResponse, error) {
	out, err := r.v.ListTaxNebenkosten(ctx, api.ListTaxNebenkostenRequestObject{})
	return answer(out, err, "list", &taxextrasv1.ListTaxNebenkostenResponse{})
}

// RefreshTaxNebenkosten implements taxextrasv1connect.NebenkostenServiceHandler.
func (r NebenkostenRPC) RefreshTaxNebenkosten(ctx context.Context, req *taxextrasv1.RefreshTaxNebenkostenRequest) (*taxextrasv1.RefreshTaxNebenkostenResponse, error) {
	out, err := r.v.RefreshTaxNebenkosten(ctx, api.RefreshTaxNebenkostenRequestObject{})
	return answer(out, err, "list", &taxextrasv1.RefreshTaxNebenkostenResponse{})
}

// UpdateTaxNebenkosten implements taxextrasv1connect.NebenkostenServiceHandler.
func (r NebenkostenRPC) UpdateTaxNebenkosten(ctx context.Context, req *taxextrasv1.UpdateTaxNebenkostenRequest) (*taxextrasv1.UpdateTaxNebenkostenResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxNebenkostenRequestObject{Id: id, Body: new(api.UpdateTaxNebenkostenJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxNebenkosten(ctx, in)
	return answer(out, err, "statement", &taxextrasv1.UpdateTaxNebenkostenResponse{})
}

// GetTaxNebenkostenLetter implements taxextrasv1connect.NebenkostenServiceHandler.
func (r NebenkostenRPC) GetTaxNebenkostenLetter(ctx context.Context, req *taxextrasv1.GetTaxNebenkostenLetterRequest) (*taxextrasv1.GetTaxNebenkostenLetterResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.GetTaxNebenkostenLetter(ctx, api.GetTaxNebenkostenLetterRequestObject{Id: id})
	return answer(out, err, "letter", &taxextrasv1.GetTaxNebenkostenLetterResponse{})
}

// MedicalRPC is lifeholder.taxextras.v1.MedicalService, the medical track's service, which
// internal/taxextras registers: every RPC runs the view its REST operation runs (views*.go) and
// answers with the same data.
type MedicalRPC struct{ v views }

var _ taxextrasv1connect.MedicalServiceHandler = MedicalRPC{}

// NewMedicalRPC builds MedicalService over the use cases.
func NewMedicalRPC(uc UseCases) MedicalRPC { return MedicalRPC{v: views{uc: uc}} }

// GetTaxMedical implements taxextrasv1connect.MedicalServiceHandler.
func (r MedicalRPC) GetTaxMedical(ctx context.Context, req *taxextrasv1.GetTaxMedicalRequest) (*taxextrasv1.GetTaxMedicalResponse, error) {
	out, err := r.v.GetTaxMedical(ctx, api.GetTaxMedicalRequestObject{Year: req.GetYear()})
	return answer(out, err, "overview", &taxextrasv1.GetTaxMedicalResponse{})
}

// ShareTaxMedical implements taxextrasv1connect.MedicalServiceHandler.
func (r MedicalRPC) ShareTaxMedical(ctx context.Context, req *taxextrasv1.ShareTaxMedicalRequest) (*taxextrasv1.ShareTaxMedicalResponse, error) {
	in := api.ShareTaxMedicalRequestObject{Year: req.GetYear(), Body: new(api.ShareTaxMedicalJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.ShareTaxMedical(ctx, in)
	return answer(out, err, "overview", &taxextrasv1.ShareTaxMedicalResponse{})
}

// CreateTaxCare implements taxextrasv1connect.MedicalServiceHandler.
func (r MedicalRPC) CreateTaxCare(ctx context.Context, req *taxextrasv1.CreateTaxCareRequest) (*taxextrasv1.CreateTaxCareResponse, error) {
	in := api.CreateTaxCareRequestObject{Year: req.GetYear(), Body: new(api.CreateTaxCareJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.CreateTaxCare(ctx, in)
	return answer(out, err, "entry", &taxextrasv1.CreateTaxCareResponse{})
}

// UpdateTaxCare implements taxextrasv1connect.MedicalServiceHandler.
func (r MedicalRPC) UpdateTaxCare(ctx context.Context, req *taxextrasv1.UpdateTaxCareRequest) (*taxextrasv1.UpdateTaxCareResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxCareRequestObject{Id: id, Body: new(api.UpdateTaxCareJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxCare(ctx, in)
	return answer(out, err, "entry", &taxextrasv1.UpdateTaxCareResponse{})
}

// DeleteTaxCare implements taxextrasv1connect.MedicalServiceHandler.
func (r MedicalRPC) DeleteTaxCare(ctx context.Context, req *taxextrasv1.DeleteTaxCareRequest) (*taxextrasv1.DeleteTaxCareResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	return done(r.v.DeleteTaxCare(ctx, api.DeleteTaxCareRequestObject{Id: id}), &taxextrasv1.DeleteTaxCareResponse{})
}
