package taxpurchases

import (
	"context"

	"google.golang.org/protobuf/proto"

	taxpurchasesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// gatedPurchaseService is the purchase register's PurchaseService behind the register gate (ADR 0004 §6): every
// call of a household whose tax system does not list the register (taxsys.RegisterPurchases) answers
// tax.not_applicable before it reaches the handler; the year a request names picks the
// catalogue. A handler without a gate (taxsys.RegisterGate) is served as it is.
type gatedPurchaseService struct {
	h    taxpurchasesv1connect.PurchaseServiceHandler
	gate taxsys.RegisterGate
}

var _ taxpurchasesv1connect.PurchaseServiceHandler = gatedPurchaseService{}

// gateHandler wraps h in the gate the handler carries (RegisterGate() taxsys.RegisterGate, as the
// tax core's handlers do); h itself when it carries none.
func gateHandler(h taxpurchasesv1connect.PurchaseServiceHandler) taxpurchasesv1connect.PurchaseServiceHandler {
	g, ok := h.(interface{ RegisterGate() taxsys.RegisterGate })
	if !ok || g.RegisterGate() == nil {
		return h
	}
	return gatedPurchaseService{h: h, gate: g.RegisterGate()}
}

// check is the gate for one call.
func (g gatedPurchaseService) check(ctx context.Context, req proto.Message) error {
	return taxsys.CheckRequest(ctx, g.gate, taxsys.RegisterPurchases, req)
}

// GetTaxPurchaseBackfill implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) GetTaxPurchaseBackfill(ctx context.Context, req *taxpurchasesv1.GetTaxPurchaseBackfillRequest) (*taxpurchasesv1.GetTaxPurchaseBackfillResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.GetTaxPurchaseBackfill(ctx, req)
}

// StartTaxPurchaseBackfill implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) StartTaxPurchaseBackfill(ctx context.Context, req *taxpurchasesv1.StartTaxPurchaseBackfillRequest) (*taxpurchasesv1.StartTaxPurchaseBackfillResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.StartTaxPurchaseBackfill(ctx, req)
}

// ListTaxPurchases implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) ListTaxPurchases(ctx context.Context, req *taxpurchasesv1.ListTaxPurchasesRequest) (*taxpurchasesv1.ListTaxPurchasesResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.ListTaxPurchases(ctx, req)
}

// BulkTaxPurchases implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) BulkTaxPurchases(ctx context.Context, req *taxpurchasesv1.BulkTaxPurchasesRequest) (*taxpurchasesv1.BulkTaxPurchasesResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.BulkTaxPurchases(ctx, req)
}

// UpdateTaxPurchaseLine implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) UpdateTaxPurchaseLine(ctx context.Context, req *taxpurchasesv1.UpdateTaxPurchaseLineRequest) (*taxpurchasesv1.UpdateTaxPurchaseLineResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.UpdateTaxPurchaseLine(ctx, req)
}

// ReclassifyTaxPurchaseLine implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) ReclassifyTaxPurchaseLine(ctx context.Context, req *taxpurchasesv1.ReclassifyTaxPurchaseLineRequest) (*taxpurchasesv1.ReclassifyTaxPurchaseLineResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.ReclassifyTaxPurchaseLine(ctx, req)
}

// ListTaxPurchasePrefs implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) ListTaxPurchasePrefs(ctx context.Context, req *taxpurchasesv1.ListTaxPurchasePrefsRequest) (*taxpurchasesv1.ListTaxPurchasePrefsResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.ListTaxPurchasePrefs(ctx, req)
}

// DeleteTaxPurchasePref implements taxpurchasesv1connect.PurchaseServiceHandler.
func (g gatedPurchaseService) DeleteTaxPurchasePref(ctx context.Context, req *taxpurchasesv1.DeleteTaxPurchasePrefRequest) (*taxpurchasesv1.DeleteTaxPurchasePrefResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.DeleteTaxPurchasePref(ctx, req)
}
