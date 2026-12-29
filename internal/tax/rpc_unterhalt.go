package tax

import (
	"context"

	"google.golang.org/protobuf/proto"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	taxunterhaltv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1/taxunterhaltv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The Connect handlers of lifeholder.taxunterhalt.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// UnterhaltRPC is lifeholder.taxunterhalt.v1.UnterhaltService, the Unterhalt register's service,
// which internal/taxunterhalt registers: every RPC runs the view its REST operation runs
// (views*.go) and answers with the same data.
type UnterhaltRPC struct{ v views }

var _ taxunterhaltv1connect.UnterhaltServiceHandler = UnterhaltRPC{}

// NewUnterhaltRPC builds UnterhaltService over the use cases.
func NewUnterhaltRPC(uc UseCases) UnterhaltRPC { return UnterhaltRPC{v: views{uc: uc}} }

// GetTaxUnterhalt implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) GetTaxUnterhalt(ctx context.Context, req *taxunterhaltv1.GetTaxUnterhaltRequest) (*taxunterhaltv1.GetTaxUnterhaltResponse, error) {
	out, err := r.v.GetTaxUnterhalt(ctx, api.GetTaxUnterhaltRequestObject{Year: req.GetYear()})
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.GetTaxUnterhaltResponse{})
}

// RefreshTaxUnterhalt implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) RefreshTaxUnterhalt(ctx context.Context, req *taxunterhaltv1.RefreshTaxUnterhaltRequest) (*taxunterhaltv1.RefreshTaxUnterhaltResponse, error) {
	out, err := r.v.RefreshTaxUnterhalt(ctx, api.RefreshTaxUnterhaltRequestObject{Year: req.GetYear()})
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.RefreshTaxUnterhaltResponse{})
}

// SetTaxUnterhaltSettings implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) SetTaxUnterhaltSettings(ctx context.Context, req *taxunterhaltv1.SetTaxUnterhaltSettingsRequest) (*taxunterhaltv1.SetTaxUnterhaltSettingsResponse, error) {
	in := api.SetTaxUnterhaltSettingsRequestObject{Year: req.GetYear(), Body: new(api.SetTaxUnterhaltSettingsJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.SetTaxUnterhaltSettings(ctx, in)
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.SetTaxUnterhaltSettingsResponse{})
}

// CreateTaxUnterhaltRecipient implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) CreateTaxUnterhaltRecipient(ctx context.Context, req *taxunterhaltv1.CreateTaxUnterhaltRecipientRequest) (*taxunterhaltv1.CreateTaxUnterhaltRecipientResponse, error) {
	in := api.CreateTaxUnterhaltRecipientRequestObject{Year: req.GetYear(), Body: new(api.CreateTaxUnterhaltRecipientJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.CreateTaxUnterhaltRecipient(ctx, in)
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.CreateTaxUnterhaltRecipientResponse{})
}

// UpdateTaxUnterhaltRecipient implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) UpdateTaxUnterhaltRecipient(ctx context.Context, req *taxunterhaltv1.UpdateTaxUnterhaltRecipientRequest) (*taxunterhaltv1.UpdateTaxUnterhaltRecipientResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxUnterhaltRecipientRequestObject{Year: req.GetYear(), Id: id, Body: new(api.UpdateTaxUnterhaltRecipientJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxUnterhaltRecipient(ctx, in)
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.UpdateTaxUnterhaltRecipientResponse{})
}

// DeleteTaxUnterhaltRecipient implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) DeleteTaxUnterhaltRecipient(ctx context.Context, req *taxunterhaltv1.DeleteTaxUnterhaltRecipientRequest) (*taxunterhaltv1.DeleteTaxUnterhaltRecipientResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.DeleteTaxUnterhaltRecipient(ctx, api.DeleteTaxUnterhaltRecipientRequestObject{Year: req.GetYear(), Id: id})
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.DeleteTaxUnterhaltRecipientResponse{})
}

// SetTaxUnterhaltYear implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) SetTaxUnterhaltYear(ctx context.Context, req *taxunterhaltv1.SetTaxUnterhaltYearRequest) (*taxunterhaltv1.SetTaxUnterhaltYearResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.SetTaxUnterhaltYearRequestObject{Year: req.GetYear(), Id: id, Body: new(api.SetTaxUnterhaltYearJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.SetTaxUnterhaltYear(ctx, in)
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.SetTaxUnterhaltYearResponse{})
}

// AcceptTaxUnterhalt implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) AcceptTaxUnterhalt(ctx context.Context, req *taxunterhaltv1.AcceptTaxUnterhaltRequest) (*taxunterhaltv1.AcceptTaxUnterhaltResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.AcceptTaxUnterhalt(ctx, api.AcceptTaxUnterhaltRequestObject{Year: req.GetYear(), Id: id})
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.AcceptTaxUnterhaltResponse{})
}

// WithdrawTaxUnterhalt implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) WithdrawTaxUnterhalt(ctx context.Context, req *taxunterhaltv1.WithdrawTaxUnterhaltRequest) (*taxunterhaltv1.WithdrawTaxUnterhaltResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.WithdrawTaxUnterhalt(ctx, api.WithdrawTaxUnterhaltRequestObject{Year: req.GetYear(), Id: id})
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.WithdrawTaxUnterhaltResponse{})
}

// CreateTaxUnterhaltPayment implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) CreateTaxUnterhaltPayment(ctx context.Context, req *taxunterhaltv1.CreateTaxUnterhaltPaymentRequest) (*taxunterhaltv1.CreateTaxUnterhaltPaymentResponse, error) {
	in := api.CreateTaxUnterhaltPaymentRequestObject{Year: req.GetYear(), Body: new(api.CreateTaxUnterhaltPaymentJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.CreateTaxUnterhaltPayment(ctx, in)
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.CreateTaxUnterhaltPaymentResponse{})
}

// UpdateTaxUnterhaltPayment implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) UpdateTaxUnterhaltPayment(ctx context.Context, req *taxunterhaltv1.UpdateTaxUnterhaltPaymentRequest) (*taxunterhaltv1.UpdateTaxUnterhaltPaymentResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxUnterhaltPaymentRequestObject{Year: req.GetYear(), Id: id, Body: new(api.UpdateTaxUnterhaltPaymentJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxUnterhaltPayment(ctx, in)
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.UpdateTaxUnterhaltPaymentResponse{})
}

// DeleteTaxUnterhaltPayment implements taxunterhaltv1connect.UnterhaltServiceHandler.
func (r UnterhaltRPC) DeleteTaxUnterhaltPayment(ctx context.Context, req *taxunterhaltv1.DeleteTaxUnterhaltPaymentRequest) (*taxunterhaltv1.DeleteTaxUnterhaltPaymentResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.DeleteTaxUnterhaltPayment(ctx, api.DeleteTaxUnterhaltPaymentRequestObject{Year: req.GetYear(), Id: id})
	return answer(r.donationsGated(ctx, req, out, err), err, "overview", &taxunterhaltv1.DeleteTaxUnterhaltPaymentResponse{})
}

// donationsGated is o with its deprecated donations (UnterhaltOverview.donations, an alias of
// DonationService.ListTaxDonations for one release) behind the donations register gate: a household
// whose tax system does not list the register for the request's year sees none, as DonationService
// answers it tax.not_applicable. The Unterhalt register itself is the German pack's and answers as
// before.
func (r UnterhaltRPC) donationsGated(ctx context.Context, req proto.Message, o api.UnterhaltOverview, err error) api.UnterhaltOverview {
	if err != nil {
		return o
	}
	if taxsys.IsNotApplicable(taxsys.CheckRequest(ctx, gateOf(r.v.uc), taxsys.RegisterDonations, req)) {
		o.Donations = []api.Donation{}
	}
	return o
}

// UpdateTaxDonation implements taxunterhaltv1connect.UnterhaltServiceHandler: the deprecated alias
// of DonationService.UpdateTaxDonation, behind the same donations register gate.
func (r UnterhaltRPC) UpdateTaxDonation(ctx context.Context, req *taxunterhaltv1.UpdateTaxDonationRequest) (*taxunterhaltv1.UpdateTaxDonationResponse, error) {
	if err := taxsys.CheckRequest(ctx, gateOf(r.v.uc), taxsys.RegisterDonations, req); err != nil {
		return nil, err
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxDonationRequestObject{Year: req.GetYear(), Id: id, Body: new(api.UpdateTaxDonationJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxDonation(ctx, in)
	return answer(out, err, "overview", &taxunterhaltv1.UpdateTaxDonationResponse{})
}

// DonationRPC is lifeholder.tax.v1.DonationService, the donations register of the tax core (ADR
// 0004 §6), which the core registers itself: donations are not German-only. It answers from the
// Unterhalt register's view of the year (the candidates are found with the Unterhalt detection, and
// the view knows which are covered or have a receipt), so its donations are exactly those of
// UnterhaltService.GetTaxUnterhalt, whose UpdateTaxDonation stays as an alias for one release. A
// household whose tax system does not list the register gets tax.not_applicable.
type DonationRPC struct{ v views }

var _ taxv1connect.DonationServiceHandler = DonationRPC{}

// NewDonationRPC builds DonationService over the use cases.
func NewDonationRPC(uc UseCases) DonationRPC { return DonationRPC{v: views{uc: uc}} }

// ListTaxDonations implements taxv1connect.DonationServiceHandler.
func (r DonationRPC) ListTaxDonations(ctx context.Context, req *taxv1.ListTaxDonationsRequest) (*taxv1.ListTaxDonationsResponse, error) {
	if err := taxsys.CheckRequest(ctx, r.RegisterGate(), taxsys.RegisterDonations, req); err != nil {
		return nil, err
	}
	out, err := r.v.unterhaltCall(ctx, int(req.GetYear()), nil)
	return answer(donationList(out), err, "donations", &taxv1.ListTaxDonationsResponse{})
}

// UpdateTaxDonation implements taxv1connect.DonationServiceHandler.
func (r DonationRPC) UpdateTaxDonation(ctx context.Context, req *taxv1.UpdateTaxDonationRequest) (*taxv1.UpdateTaxDonationResponse, error) {
	if err := taxsys.CheckRequest(ctx, r.RegisterGate(), taxsys.RegisterDonations, req); err != nil {
		return nil, err
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	status := protoconv.Short(req.GetStatus())
	out, err := r.v.UpdateTaxDonation(ctx, api.UpdateTaxDonationRequestObject{Year: req.GetYear(), Id: id,
		Body: &api.UpdateTaxDonationJSONRequestBody{Status: api.DonationPatchStatus(status)}})
	return answer(donationList(out), err, "donations", &taxv1.UpdateTaxDonationResponse{})
}

// donationListView is TaxDonationList in the REST shape of the views (protoconv.FromREST).
type donationListView struct {
	Year         int32          `json:"year"`
	Donations    []api.Donation `json:"donations"`
	ReceiptLimit string         `json:"receipt_limit"`
}

// donationList is the donations part of the Unterhalt register's view.
func donationList(o api.UnterhaltOverview) donationListView {
	return donationListView{Year: o.Year, Donations: o.Donations, ReceiptLimit: o.SpendenLimit}
}
