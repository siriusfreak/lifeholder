package invest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeKap struct {
	fakeTransfers
	sg LotSuggestions
}

func (f *fakeKap) SuggestTransferLots(context.Context, scope.Scope, uuid.UUID) (LotSuggestions, error) {
	return f.sg, f.err
}

func (f *fakeKap) Income(_ context.Context, _ scope.Scope, _ ListScope, year int) (IncomeReport, error) {
	acct := Account{ID: uuid.New(), OwnerID: me.UserID, Broker: BrokerTradeRepublic, Label: "TR", Domestic: true}
	deadline := time.Date(2029, 12, 31, 0, 0, 0, 0, time.UTC)
	rep := IncomeReport{Year: year, Accounts: []AccountReport{{Account: acct, Income: port.AccountIncome{
		WithholdingReclaims: []port.WithholdingReclaim{{ISIN: "CH0038863350", Country: "CH", Gross: d("1000"), Withheld: d("350"),
			Rate: d("0.35"), TreatyRate: d("0.15"), Reclaimable: d("200"), Form: "Formular 86", Deadline: &deadline}},
		VorabpauschaleChecks: []port.VorabpauschaleCheck{{ISIN: "IE00BK5BQT80", Category: port.Aktienfonds, ForYear: 2025,
			Status: port.VPMismatch, Basiszins: d("0.0253"), Computed: d("17.71"), Teilfreistellung: d("0.3")}},
	}}},
		LossCertificates: []port.LossCertificateHint{{AccountID: acct.ID, OwnerID: me.UserID, Label: "TR", Pot: "stock",
			Loss: d("500"), Offsettable: d("500"), TaxEffect: d("131.88"), Deadline: day("2026-12-15")}},
		Exemption: &port.ExemptionPlan{Year: year, Allowance: d("2000"), Joint: true, NeedsChange: true,
			Accounts: []port.ExemptionAllocation{{AccountID: acct.ID, OwnerID: uuid.New(), Label: "TR", Current: d("1000"), Suggested: d("214")}}},
	}
	return rep, f.err
}

func TestHTTPKapChecks(t *testing.T) {
	q := d("1950")
	uc := &fakeKap{sg: LotSuggestions{Available: true, Transferred: d("1230"), Estimated: d("1950"), Unestimated: 1,
		Lots: []LotSuggestion{{PayslipID: uuid.New(), Period: day("2026-05-01"), AcquiredOn: day("2026-05-31"), CostEUR: d("196000"),
			Quantity: &q, EmployerMatch: true, Note: "RSU"}}}}
	h := newHTTP(uc, me)
	rec := do(h, "GET", "/api/invest/transfers/"+uuid.NewString()+"/lot-suggestions", nil, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"cost_eur":"196000.00"`) ||
		!strings.Contains(rec.Body.String(), `"acquired_on":"2026-05-31"`) || !strings.Contains(rec.Body.String(), `"quantity":"1950"`) {
		t.Fatalf("suggestions: %d %s", rec.Code, rec.Body)
	}
	uc.err = ErrForbidden
	if rec := do(h, "GET", "/api/invest/transfers/"+uuid.NewString()+"/lot-suggestions", nil, ""); rec.Code != 403 {
		t.Errorf("forbidden: %d", rec.Code)
	}
	uc.err = nil

	rec = do(h, "GET", "/api/invest/income?year=2026", nil, "")
	if rec.Code != 200 {
		t.Fatalf("income: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Accounts []struct {
			WithholdingReclaims []map[string]any `json:"withholding_reclaims"`
			VPChecks            []map[string]any `json:"vp_checks"`
		} `json:"accounts"`
		LossCertificates []map[string]any `json:"loss_certificates"`
		Exemption        struct {
			Accounts []map[string]any `json:"accounts"`
		} `json:"exemption"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	a := out.Accounts[0]
	if len(a.WithholdingReclaims) != 1 || a.WithholdingReclaims[0]["reclaimable"] != "200.00" || a.WithholdingReclaims[0]["deadline"] != "2029-12-31" ||
		len(a.VPChecks) != 1 || a.VPChecks[0]["status"] != "mismatch" {
		t.Errorf("account = %+v", a)
	}
	if len(out.LossCertificates) != 1 || out.LossCertificates[0]["is_mine"] != true || out.LossCertificates[0]["deadline"] != "2026-12-15" {
		t.Errorf("loss = %+v", out.LossCertificates)
	}
	if len(out.Exemption.Accounts) != 1 || out.Exemption.Accounts[0]["is_mine"] != false || out.Exemption.Accounts[0]["suggested"] != "214.00" {
		t.Errorf("exemption = %+v", out.Exemption)
	}
}
