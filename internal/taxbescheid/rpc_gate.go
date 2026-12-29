package taxbescheid

import (
	"context"

	"google.golang.org/protobuf/proto"

	taxbescheidv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1/taxbescheidv1connect"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// gatedNoticeService is the notice register's NoticeService behind the register gate (ADR 0004 §6): every
// call of a household whose tax system does not list the register (taxsys.RegisterNotices) answers
// tax.not_applicable before it reaches the handler; the year a request names picks the
// catalogue. A handler without a gate (taxsys.RegisterGate) is served as it is.
type gatedNoticeService struct {
	h    taxbescheidv1connect.NoticeServiceHandler
	gate taxsys.RegisterGate
}

var _ taxbescheidv1connect.NoticeServiceHandler = gatedNoticeService{}

// gateHandler wraps h in the gate the handler carries (RegisterGate() taxsys.RegisterGate, as the
// tax core's handlers do); h itself when it carries none.
func gateHandler(h taxbescheidv1connect.NoticeServiceHandler) taxbescheidv1connect.NoticeServiceHandler {
	g, ok := h.(interface{ RegisterGate() taxsys.RegisterGate })
	if !ok || g.RegisterGate() == nil {
		return h
	}
	return gatedNoticeService{h: h, gate: g.RegisterGate()}
}

// check is the gate for one call.
func (g gatedNoticeService) check(ctx context.Context, req proto.Message) error {
	return taxsys.CheckRequest(ctx, g.gate, taxsys.RegisterNotices, req)
}

// ListTaxNotices implements taxbescheidv1connect.NoticeServiceHandler.
func (g gatedNoticeService) ListTaxNotices(ctx context.Context, req *taxbescheidv1.ListTaxNoticesRequest) (*taxbescheidv1.ListTaxNoticesResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.ListTaxNotices(ctx, req)
}

// RefreshTaxNotices implements taxbescheidv1connect.NoticeServiceHandler.
func (g gatedNoticeService) RefreshTaxNotices(ctx context.Context, req *taxbescheidv1.RefreshTaxNoticesRequest) (*taxbescheidv1.RefreshTaxNoticesResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.RefreshTaxNotices(ctx, req)
}

// GetTaxEinspruchDraft implements taxbescheidv1connect.NoticeServiceHandler.
func (g gatedNoticeService) GetTaxEinspruchDraft(ctx context.Context, req *taxbescheidv1.GetTaxEinspruchDraftRequest) (*taxbescheidv1.GetTaxEinspruchDraftResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.GetTaxEinspruchDraft(ctx, req)
}
