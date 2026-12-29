package tax

import (
	"context"

	taxworkroomv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxworkroom/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxworkroom/v1/taxworkroomv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
)

// The Connect handlers of lifeholder.taxworkroom.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// ArbeitszimmerRPC is lifeholder.taxworkroom.v1.ArbeitszimmerService, the Arbeitszimmer's service,
// which internal/taxworkroom registers: every RPC runs the view its REST operation runs (views*.go)
// and answers with the same data.
type ArbeitszimmerRPC struct{ v views }

var _ taxworkroomv1connect.ArbeitszimmerServiceHandler = ArbeitszimmerRPC{}

// NewArbeitszimmerRPC builds ArbeitszimmerService over the use cases.
func NewArbeitszimmerRPC(uc UseCases) ArbeitszimmerRPC { return ArbeitszimmerRPC{v: views{uc: uc}} }

// GetTaxArbeitszimmer implements taxworkroomv1connect.ArbeitszimmerServiceHandler.
func (r ArbeitszimmerRPC) GetTaxArbeitszimmer(ctx context.Context, req *taxworkroomv1.GetTaxArbeitszimmerRequest) (*taxworkroomv1.GetTaxArbeitszimmerResponse, error) {
	out, err := r.v.GetTaxArbeitszimmer(ctx, api.GetTaxArbeitszimmerRequestObject{Year: req.GetYear()})
	return answer(out, err, "status", &taxworkroomv1.GetTaxArbeitszimmerResponse{})
}

// PutTaxArbeitszimmer implements taxworkroomv1connect.ArbeitszimmerServiceHandler.
func (r ArbeitszimmerRPC) PutTaxArbeitszimmer(ctx context.Context, req *taxworkroomv1.PutTaxArbeitszimmerRequest) (*taxworkroomv1.PutTaxArbeitszimmerResponse, error) {
	in := api.PutTaxArbeitszimmerRequestObject{Year: req.GetYear(), Body: new(api.PutTaxArbeitszimmerJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.PutTaxArbeitszimmer(ctx, in)
	return answer(out, err, "status", &taxworkroomv1.PutTaxArbeitszimmerResponse{})
}

// DeleteTaxArbeitszimmer implements taxworkroomv1connect.ArbeitszimmerServiceHandler.
func (r ArbeitszimmerRPC) DeleteTaxArbeitszimmer(ctx context.Context, req *taxworkroomv1.DeleteTaxArbeitszimmerRequest) (*taxworkroomv1.DeleteTaxArbeitszimmerResponse, error) {
	return done(r.v.DeleteTaxArbeitszimmer(ctx, api.DeleteTaxArbeitszimmerRequestObject{Year: req.GetYear()}), &taxworkroomv1.DeleteTaxArbeitszimmerResponse{})
}
