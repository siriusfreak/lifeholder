package de

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
)

// The accessors read the German keys only: another pack's summary (or a value without figures)
// reads zero, so German code never branches per country.
func TestAccessorsReadTheGermanKeys(t *testing.T) {
	d := decimal.RequireFromString
	w := port.WageSummary{Figures: map[string]decimal.Decimal{KeyLohnsteuer: d("100"), KeyRV: d("20"), Line("22a"): d("21"),
		KeyKirchensteuerOneOff: d("3")}}
	if !Lohnsteuer(w).Equal(d("100")) || !RV(w).Equal(d("20")) || !RVEmployer(w).Equal(d("21")) ||
		!KirchensteuerOneOff(w).Equal(d("3")) || !KV(w).IsZero() {
		t.Errorf("German summary: %s %s %s %s %s", Lohnsteuer(w), RV(w), RVEmployer(w), KirchensteuerOneOff(w), KV(w))
	}
	nl := port.WageSummary{TaxableGross: d("50000"), WithheldTax: d("12000"),
		Figures: map[string]decimal.Decimal{"nl:loonheffing": d("12000"), "nl:zvw": d("2900")}}
	for _, v := range []decimal.Decimal{Lohnsteuer(nl), Soli(nl), Kirchensteuer(nl), KV(nl), RV(nl), RVEmployer(nl), PKVReported(nl)} {
		if !v.IsZero() {
			t.Errorf("a Dutch summary reads %s", v)
		}
	}
	c := port.KVContribution{Figures: map[string]decimal.Decimal{KeyKV: d("450.12"), KeyBAV: d("200")}}
	if !KV(c).Equal(d("450.12")) || !BAV(c).Equal(d("200")) || !RV(c).IsZero() || !BAV(port.KVContribution{}).IsZero() {
		t.Errorf("month: kv %s bav %s rv %s", KV(c), BAV(c), RV(c))
	}
	if Line("28") != "de:lstb.28" {
		t.Error(Line("28"))
	}
}
