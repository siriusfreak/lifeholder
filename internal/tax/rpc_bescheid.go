package tax

import (
	"context"

	taxbescheidv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1/taxbescheidv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
)

// The Connect handlers of lifeholder.taxbescheid.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// NoticeRPC is lifeholder.taxbescheid.v1.NoticeService, the Steuerbescheid check's service, which
// internal/taxbescheid registers: every RPC runs the view its REST operation runs (views*.go) and
// answers with the same data.
type NoticeRPC struct{ v views }

var _ taxbescheidv1connect.NoticeServiceHandler = NoticeRPC{}

// NewNoticeRPC builds NoticeService over the use cases.
func NewNoticeRPC(uc UseCases) NoticeRPC { return NoticeRPC{v: views{uc: uc}} }

// ListTaxNotices implements taxbescheidv1connect.NoticeServiceHandler.
func (r NoticeRPC) ListTaxNotices(ctx context.Context, req *taxbescheidv1.ListTaxNoticesRequest) (*taxbescheidv1.ListTaxNoticesResponse, error) {
	out, err := r.v.ListTaxNotices(ctx, api.ListTaxNoticesRequestObject{Year: req.GetYear()})
	return answer(out, err, "list", &taxbescheidv1.ListTaxNoticesResponse{})
}

// RefreshTaxNotices implements taxbescheidv1connect.NoticeServiceHandler.
func (r NoticeRPC) RefreshTaxNotices(ctx context.Context, req *taxbescheidv1.RefreshTaxNoticesRequest) (*taxbescheidv1.RefreshTaxNoticesResponse, error) {
	out, err := r.v.RefreshTaxNotices(ctx, api.RefreshTaxNoticesRequestObject{})
	return answer(out, err, "refresh", &taxbescheidv1.RefreshTaxNoticesResponse{})
}

// GetTaxEinspruchDraft implements taxbescheidv1connect.NoticeServiceHandler.
func (r NoticeRPC) GetTaxEinspruchDraft(ctx context.Context, req *taxbescheidv1.GetTaxEinspruchDraftRequest) (*taxbescheidv1.GetTaxEinspruchDraftResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.GetTaxEinspruchDraft(ctx, api.GetTaxEinspruchDraftRequestObject{Id: id})
	return answer(out, err, "draft", &taxbescheidv1.GetTaxEinspruchDraftResponse{})
}
