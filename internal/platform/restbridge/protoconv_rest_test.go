package restbridge

// protoconv's REST conversion on this module's messages (a trip cost and a claim, the
// Arbeitszimmer's request) as the bridge uses it. It lived in sdk/protoconv until the SDK became a
// module that imports nothing of the core (roadmap F10b).

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	taxtripsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1"
	taxworkroomv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxworkroom/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// A REST view (here a trip cost and a claim as encoding/json writes them) becomes the message:
// enum strings their values, decimals Money in the currency given, null and "" enums unset,
// nested and repeated messages alike; a field the message lacks is an error.
func TestFromREST(t *testing.T) {
	type cost struct {
		ID     string  `json:"id"`
		Kind   string  `json:"kind"`
		URL    *string `json:"url"`
		On     string  `json:"on"`
		Amount string  `json:"amount"`
		Status string  `json:"status"`
	}
	view := map[string]any{"overview": map[string]any{
		"year": 2025,
		"trips": []map[string]any{{"id": "t1", "kind": "business", "costs": []cost{
			{ID: "c1", Kind: "lodging", On: "2025-04-07", Amount: "238.00", Status: "linked"},
			{ID: "c2", Kind: "transport", Amount: "-12.50", Status: ""}}}},
		"trips_claim": map[string]any{"exists": false, "status": "suggested", "share": false, "extra": "0.00", "id": nil},
	}}
	var got taxtripsv1.ListTaxTripsResponse
	if err := protoconv.FromREST(view, &got, "EUR"); err != nil {
		t.Fatal(err)
	}
	ov := got.GetOverview()
	c := ov.GetTrips()[0].GetCosts()
	if ov.GetYear() != 2025 || ov.GetTrips()[0].GetKind() != taxtripsv1.TripKind_TRIP_KIND_BUSINESS || len(c) != 2 ||
		c[0].GetKind() != taxtripsv1.TripCostKind_TRIP_COST_KIND_LODGING || c[0].GetAmount().GetAmount() != "238.00" ||
		c[0].GetAmount().GetCurrency() != "EUR" || c[0].GetStatus() != taxtripsv1.TripCostStatus_TRIP_COST_STATUS_LINKED ||
		c[0].Url != nil || c[1].GetStatus() != 0 || c[1].GetAmount().GetAmount() != "-12.50" {
		t.Errorf("trips %v", ov)
	}
	if cl := ov.GetTripsClaim(); cl.Id != nil || cl.GetStatus() != taxtripsv1.WorkClaimStatus_WORK_CLAIM_STATUS_SUGGESTED ||
		cl.GetExtra().GetAmount() != "0.00" {
		t.Errorf("claim %v", cl)
	}
	for _, bad := range []map[string]any{
		{"overview": map[string]any{"year": 2025, "surprise": 1}},
		{"overview": map[string]any{"trips": []any{map[string]any{"kind": "holiday"}}}},
	} {
		if err := protoconv.FromREST(bad, &taxtripsv1.ListTaxTripsResponse{}, "EUR"); err == nil || !strings.Contains(err.Error(), "ListTaxTripsResponse") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

// A request becomes the REST body: the fields it sets, enum values as their strings, Money as its
// amount; the path values the caller names are left to it, and a field the body has no place for
// is an error.
func TestToREST(t *testing.T) {
	req := &taxworkroomv1.PutTaxArbeitszimmerRequest{Year: 2025, Mittelpunkt: "yes", SharedPct: 50,
		ExclusiveUse: proto.Bool(true), Costs: []*taxworkroomv1.ArbeitszimmerCost{{Id: "strom",
			Kind: taxworkroomv1.ArbeitszimmerCostKind_ARBEITSZIMMER_COST_KIND_ENERGY, Description: "Strom",
			Amount: &commonv1.Money{Amount: "960.00", Currency: "EUR"}, Room: false}}}
	var body struct {
		Periods      []json.RawMessage `json:"periods"`
		ExclusiveUse *bool             `json:"exclusive_use"`
		NotPassage   *bool             `json:"not_passage"`
		Mittelpunkt  string            `json:"mittelpunkt"`
		SharedPct    int32             `json:"shared_pct"`
		Costs        []struct {
			ID          string `json:"id"`
			Kind        string `json:"kind"`
			Description string `json:"description"`
			Amount      string `json:"amount"`
		} `json:"costs"`
	}
	if err := protoconv.ToREST(req, []string{"year"}, &body); err != nil {
		t.Fatal(err)
	}
	if body.ExclusiveUse == nil || !*body.ExclusiveUse || body.NotPassage != nil || body.Mittelpunkt != "yes" || body.SharedPct != 50 ||
		len(body.Costs) != 1 || body.Costs[0].Kind != "energy" || body.Costs[0].Amount != "960.00" || body.Periods != nil {
		t.Errorf("body %+v", body)
	}
	// A body that lost a field (here the cost's description, and the year without a path) refuses.
	var short struct {
		Mittelpunkt  string `json:"mittelpunkt"`
		SharedPct    int32  `json:"shared_pct"`
		ExclusiveUse *bool  `json:"exclusive_use"`
		Costs        []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Amount string `json:"amount"`
		} `json:"costs"`
	}
	err := protoconv.ToREST(req, nil, &short)
	if err == nil || !strings.Contains(err.Error(), "costs.0.description, year") {
		t.Errorf("dropped fields: %v", err)
	}
	// Parts: a field lands in the part that has it (query parameters and a body).
	var params struct {
		Mittelpunkt string `json:"mittelpunkt"`
	}
	var rest struct {
		SharedPct    int32           `json:"shared_pct"`
		ExclusiveUse *bool           `json:"exclusive_use"`
		Costs        json.RawMessage `json:"costs"`
	}
	if err := protoconv.ToREST(req, []string{"year"}, &params, &rest); err != nil || params.Mittelpunkt != "yes" || rest.SharedPct != 50 {
		t.Errorf("parts %+v %+v: %v", params, rest, err)
	}
}
