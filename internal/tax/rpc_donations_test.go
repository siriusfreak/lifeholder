package tax

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	uv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1/taxunterhaltv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// TestDonationService: lifeholder.tax.v1.DonationService, the core's donations register (ADR 0004
// §6), answers the donations of the Unterhalt register's overview, which keeps its UpdateTaxDonation
// as an alias for one release: a change through either is seen by both.
func TestDonationService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	f.reg.out = append(f.reg.out,
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 4, 2), Amount: dec("-50"), Currency: "EUR",
			Name: "Muster Kinderhilfe e.V.", Purpose: "Spende", Shared: true},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 5, 2), Amount: dec("-500"), Currency: "EUR",
			Name: "Tierheim Muster e.V.", Purpose: "Spende"})
	who := a
	h := rpctest.Mount(t, &who, func(*http.ServeMux, httpx.Chain) {}, func(s *rpc.Servers) {
		taxv1connect.RegisterDonationServiceHandler(s.Public, NewDonationRPC(f.svc))
		taxunterhaltv1connect.RegisterUnterhaltServiceHandler(s.Public, NewUnterhaltRPC(f.svc))
	})
	overview := func() []any {
		t.Helper()
		resp := &uv1.GetTaxUnterhaltResponse{}
		if code, reason := rpctest.Call(t, h, taxunterhaltv1connect.UnterhaltServiceGetTaxUnterhaltProcedure,
			&uv1.GetTaxUnterhaltRequest{Year: 2025}, resp); code != http.StatusOK {
			t.Fatalf("GetTaxUnterhalt: %d %s", code, reason)
		}
		return list(obj(obj(rpctest.RESTShape(t, resp))["overview"])["donations"])
	}
	donations := func() map[string]any {
		t.Helper()
		resp := &taxv1.ListTaxDonationsResponse{}
		if code, reason := rpctest.Call(t, h, taxv1connect.DonationServiceListTaxDonationsProcedure,
			&taxv1.ListTaxDonationsRequest{Year: 2025}, resp); code != http.StatusOK {
			t.Fatalf("ListTaxDonations: %d %s", code, reason)
		}
		return obj(obj(rpctest.RESTShape(t, resp))["donations"])
	}
	refresh := &uv1.RefreshTaxUnterhaltResponse{}
	if code, reason := rpctest.Call(t, h, taxunterhaltv1connect.UnterhaltServiceRefreshTaxUnterhaltProcedure,
		&uv1.RefreshTaxUnterhaltRequest{Year: 2025}, refresh); code != http.StatusOK {
		t.Fatalf("RefreshTaxUnterhalt: %d %s", code, reason)
	}
	got := donations()
	rpctest.Equal(t, "ListTaxDonations", rpctest.Normalize(overview(), nil), rpctest.Normalize(got["donations"], nil))
	if len(list(got["donations"])) != 2 || got["year"] != float64(2025) || got["receipt_limit"] == nil {
		t.Fatalf("ListTaxDonations = %v", got)
	}
	var private string
	for _, d := range list(got["donations"]) {
		if m := obj(d); m["visibility"] == string(scope.Private) {
			private = m["id"].(string)
		}
	}
	if private == "" {
		t.Fatalf("no private donation in %v", got)
	}
	status := func(id string) string {
		for _, d := range list(donations()["donations"]) {
			if m := obj(d); m["id"] == id {
				return m["status"].(string)
			}
		}
		return ""
	}
	// Dismissed through the core's service, brought back through the alias.
	upd := &taxv1.UpdateTaxDonationResponse{}
	if code, reason := rpctest.Call(t, h, taxv1connect.DonationServiceUpdateTaxDonationProcedure,
		&taxv1.UpdateTaxDonationRequest{Year: 2025, Id: private, Status: taxv1.TaxDonationStatus_TAX_DONATION_STATUS_DISMISSED}, upd); code != http.StatusOK {
		t.Fatalf("UpdateTaxDonation: %d %s", code, reason)
	}
	if s := status(private); s != "dismissed" {
		t.Errorf("after UpdateTaxDonation: %s, want dismissed", s)
	}
	rpctest.Equal(t, "UpdateTaxDonation answers the list", rpctest.Normalize(donations(), nil),
		rpctest.Normalize(obj(rpctest.RESTShape(t, upd))["donations"], nil))
	if code, reason := rpctest.Call(t, h, taxunterhaltv1connect.UnterhaltServiceUpdateTaxDonationProcedure,
		&uv1.UpdateTaxDonationRequest{Year: 2025, Id: private, Status: uv1.UpdateTaxDonationRequestStatus_UPDATE_TAX_DONATION_REQUEST_STATUS_DETECTED},
		&uv1.UpdateTaxDonationResponse{}); code != http.StatusOK {
		t.Fatalf("alias UpdateTaxDonation: %d %s", code, reason)
	}
	if s := status(private); s != "detected" {
		t.Errorf("after the alias: %s, want detected", s)
	}
	// Boris reaches nothing of Anna's private donation.
	who = b
	if code, reason := rpctest.Call(t, h, taxv1connect.DonationServiceUpdateTaxDonationProcedure,
		&taxv1.UpdateTaxDonationRequest{Year: 2025, Id: private, Status: taxv1.TaxDonationStatus_TAX_DONATION_STATUS_DISMISSED},
		&taxv1.UpdateTaxDonationResponse{}); code == http.StatusOK || reason != "not_found" {
		t.Errorf("Boris dismisses Anna's: %d %q, want not_found", code, reason)
	}
	// A household whose tax system does not list the donations register (the neutral region) gets
	// tax.not_applicable from DonationService and no donations in the Unterhalt overview's
	// deprecated alias; the overview itself still answers.
	who = a
	f.svc.WithRegions(region.Fixed(region.Neutral()))
	if code, reason := rpctest.Call(t, h, taxv1connect.DonationServiceListTaxDonationsProcedure,
		&taxv1.ListTaxDonationsRequest{Year: 2025}, &taxv1.ListTaxDonationsResponse{}); code != http.StatusBadRequest ||
		!strings.Contains(reason, taxsys.ReasonNotApplicable.Code) {
		t.Errorf("neutral ListTaxDonations: %d %q, want 400 %s", code, reason, taxsys.ReasonNotApplicable)
	}
	if got := overview(); len(got) != 0 {
		t.Errorf("neutral overview donations = %v, want none", got)
	}
}
