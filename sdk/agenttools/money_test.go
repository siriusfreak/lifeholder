package agenttools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

type testMoney struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

type testVariant struct {
	Assessment string            `json:"assessment"`
	Refund     string            `json:"refund" jsonschema:"positive = refund, EUR"`
	IncomeTax  string            `json:"income_tax" jsonschema:"Einkommensteuer, EUR"`
	Rate       string            `json:"marginal_rate" jsonschema:"a fraction"`
	Currency   string            `json:"currency" jsonschema:"ISO code, e.g. EUR"`
	Spent      map[string]string `json:"spent" jsonschema:"spent per envelope, EUR"`
	Price      testMoney         `json:"price_quote"`
	Note       string            `json:"note"`
	Count      int               `json:"count"`
}

type testOut struct {
	Variants []testVariant `json:"variants"`
	Payout   *string       `json:"payout,omitempty" jsonschema:"Auszahlungsbetrag in €"`
}

// Money fields come from the output type: described amounts (EUR, €), maps of them and Money
// shapes; the currency code, rates, counts and free text are not money.
const uuidKey = "0b6f5f1e-0000-4000-8000-000000000001"

func TestMoneyPaths(t *testing.T) {
	s, err := jsonschema.For[testOut](nil)
	if err != nil {
		t.Fatal(err)
	}
	got := MoneyPaths(s)
	want := []string{"payout", "variants[].income_tax", "variants[].price_quote", "variants[].refund", "variants[].spent"}
	if !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	out := map[string]any{"variants": []any{map[string]any{"assessment": "joint", "refund": "1234.50", "income_tax": "9876.00",
		"marginal_rate": "0.42", "currency": "EUR", "spent": map[string]any{"Lebensmittel": "300.00", "Kfz. Steuer": 120.0},
		"price_quote": map[string]any{"amount": "10.00", "currency": "EUR"}, "note": "about 1234.50 back", "count": 3.0}},
		"payout": "2500.00"}
	masked, counts := MaskResult(out, Envelope{}, Masking{Classes: []string{MaskAmount}, Money: got})
	b, _ := json.Marshal(masked)
	js := string(b)
	for _, leak := range []string{"1234.50\"", "9876", "300.00", "120", "10.00", "2500"} {
		if strings.Contains(js, `:"`+leak) || strings.Contains(js, ":"+leak) {
			t.Errorf("%s left in %s", leak, js)
		}
	}
	for _, keep := range []string{`"marginal_rate":"0.42"`, `"currency":"EUR"`, `"count":3`, `"note":"about 1234.50 back"`, `"assessment":"joint"`} {
		if !strings.Contains(js, keep) {
			t.Errorf("missing %s in %s", keep, js)
		}
	}
	if counts[MaskAmount] != 6 {
		t.Errorf("counts = %v", counts)
	}
	// Without a schema (an action's result in a plan preview) the names still catch the amounts,
	// a map of amounts under a money name included; a count stays.
	plain, _ := MaskResult(map[string]any{"refund": "1.00", "spent": map[string]any{uuidKey: "12.00"}, "changes": 2.0},
		Envelope{}, Masking{Classes: []string{MaskAmount}})
	b, _ = json.Marshal(plain)
	if strings.Contains(string(b), "1.00") || strings.Contains(string(b), "12.00") || !strings.Contains(string(b), `"changes":2`) {
		t.Errorf("by name: %s", b)
	}
}
