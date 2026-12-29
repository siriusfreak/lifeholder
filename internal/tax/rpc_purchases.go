package tax

import (
	"context"

	taxpurchasesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
)

// The Connect handlers of lifeholder.taxpurchases.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// PurchaseRPC is lifeholder.taxpurchases.v1.PurchaseService, the purchase register's service, which
// internal/taxpurchases registers: every RPC runs the view its REST operation runs (views*.go) and
// answers with the same data.
type PurchaseRPC struct{ v views }

var _ taxpurchasesv1connect.PurchaseServiceHandler = PurchaseRPC{}

// NewPurchaseRPC builds PurchaseService over the use cases.
func NewPurchaseRPC(uc UseCases) PurchaseRPC { return PurchaseRPC{v: views{uc: uc}} }

// GetTaxPurchaseBackfill implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) GetTaxPurchaseBackfill(ctx context.Context, req *taxpurchasesv1.GetTaxPurchaseBackfillRequest) (*taxpurchasesv1.GetTaxPurchaseBackfillResponse, error) {
	out, err := r.v.GetTaxPurchaseBackfill(ctx, api.GetTaxPurchaseBackfillRequestObject{Year: req.GetYear()})
	return answer(out, err, "estimate", &taxpurchasesv1.GetTaxPurchaseBackfillResponse{})
}

// StartTaxPurchaseBackfill implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) StartTaxPurchaseBackfill(ctx context.Context, req *taxpurchasesv1.StartTaxPurchaseBackfillRequest) (*taxpurchasesv1.StartTaxPurchaseBackfillResponse, error) {
	in := api.StartTaxPurchaseBackfillRequestObject{Year: req.GetYear(), Body: new(api.StartTaxPurchaseBackfillJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.StartTaxPurchaseBackfill(ctx, in)
	return answer(out, err, "started", &taxpurchasesv1.StartTaxPurchaseBackfillResponse{})
}

// ListTaxPurchases implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) ListTaxPurchases(ctx context.Context, req *taxpurchasesv1.ListTaxPurchasesRequest) (*taxpurchasesv1.ListTaxPurchasesResponse, error) {
	in := api.ListTaxPurchasesRequestObject{Year: req.GetYear()}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.ListTaxPurchases(ctx, in)
	return answer(out, err, "overview", &taxpurchasesv1.ListTaxPurchasesResponse{})
}

// BulkTaxPurchases implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) BulkTaxPurchases(ctx context.Context, req *taxpurchasesv1.BulkTaxPurchasesRequest) (*taxpurchasesv1.BulkTaxPurchasesResponse, error) {
	in := api.BulkTaxPurchasesRequestObject{Year: req.GetYear(), Body: new(api.BulkTaxPurchasesJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.BulkTaxPurchases(ctx, in)
	return answer(out, err, "result", &taxpurchasesv1.BulkTaxPurchasesResponse{})
}

// UpdateTaxPurchaseLine implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) UpdateTaxPurchaseLine(ctx context.Context, req *taxpurchasesv1.UpdateTaxPurchaseLineRequest) (*taxpurchasesv1.UpdateTaxPurchaseLineResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxPurchaseLineRequestObject{Id: id, Body: new(api.UpdateTaxPurchaseLineJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxPurchaseLine(ctx, in)
	return answer(out, err, "line", &taxpurchasesv1.UpdateTaxPurchaseLineResponse{})
}

// ReclassifyTaxPurchaseLine implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) ReclassifyTaxPurchaseLine(ctx context.Context, req *taxpurchasesv1.ReclassifyTaxPurchaseLineRequest) (*taxpurchasesv1.ReclassifyTaxPurchaseLineResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.ReclassifyTaxPurchaseLine(ctx, api.ReclassifyTaxPurchaseLineRequestObject{Id: id})
	return answer(out, err, "line", &taxpurchasesv1.ReclassifyTaxPurchaseLineResponse{})
}

// ListTaxPurchasePrefs implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) ListTaxPurchasePrefs(ctx context.Context, req *taxpurchasesv1.ListTaxPurchasePrefsRequest) (*taxpurchasesv1.ListTaxPurchasePrefsResponse, error) {
	out, err := r.v.ListTaxPurchasePrefs(ctx, api.ListTaxPurchasePrefsRequestObject{})
	return answer(out, err, "prefs", &taxpurchasesv1.ListTaxPurchasePrefsResponse{})
}

// DeleteTaxPurchasePref implements taxpurchasesv1connect.PurchaseServiceHandler.
func (r PurchaseRPC) DeleteTaxPurchasePref(ctx context.Context, req *taxpurchasesv1.DeleteTaxPurchasePrefRequest) (*taxpurchasesv1.DeleteTaxPurchasePrefResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	return done(r.v.DeleteTaxPurchasePref(ctx, api.DeleteTaxPurchasePrefRequestObject{Id: id}), &taxpurchasesv1.DeleteTaxPurchasePrefResponse{})
}
