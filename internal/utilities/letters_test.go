package utilities

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func letterFixture(t *testing.T, name string) (string, []byte) {
	t.Helper()
	text, err := os.ReadFile("testdata/letters/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := os.ReadFile("testdata/letters/" + name + ".json")
	return string(text), answer
}

func facts(t *testing.T, name string) Facts {
	t.Helper()
	text, answer := letterFixture(t, name)
	f, err := validateFacts(answer, text, nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPrefilter(t *testing.T) {
	for _, c := range []struct {
		name string
		want bool
	}{{"basic_welcome", true}, {"portal_confirmation", true}, {"supply_start", true}, {"basic_cancellation", true},
		{"final_bill_refund", true}, {"final_bill_nachzahlung", true}, {"price_change_late", true}, {"substitute", true},
		{"not_energy", false}} {
		text, _ := letterFixture(t, c.name)
		if got := Prefilter(text, "", nil); got != c.want {
			t.Errorf("%s: prefilter %v (hits %d)", c.name, got, markerHits(text))
		}
	}
	// One marker is enough when the issuer is a known supplier; never without any marker.
	one := "Ihr neuer Abschlag beträgt 50 Euro."
	if Prefilter(one, "", nil) || !Prefilter(one, "Stromdiscount Beispiel GmbH", []string{"stromdiscount"}) {
		t.Error("single marker with/without the supplier word")
	}
	if Prefilter("Rechnung der Stromdiscount Beispiel GmbH", "Stromdiscount Beispiel GmbH", []string{"stromdiscount"}) {
		t.Error("a supplier letter without any marker passed")
	}
	if providerWord("Stadtwerke Musterstadt") != "musterstadt" || providerWord("Stromdiscount Beispiel GmbH") != "stromdiscount" {
		t.Errorf("provider words %q %q", providerWord("Stadtwerke Musterstadt"), providerWord("Stromdiscount Beispiel GmbH"))
	}
}

func TestValidateLetters(t *testing.T) {
	f := facts(t, "basic_welcome")
	if f.Kind != LetterBasicSupply || f.supplyType() != SupplyBasic || f.MaLo != "50000000000" || f.SupplyStart == nil ||
		!f.SupplyStart.Equal(day("2027-04-01")) || f.Prices == nil || !f.Prices.UnitCt.Equal(decimal.NewFromInt(40)) ||
		f.Notice == nil || !f.Notice.Anytime {
		t.Errorf("basic welcome %+v", f)
	}
	if p := f.previousSupplyTo(); p == nil || !p.Equal(day("2027-03-31")) {
		t.Errorf("previous supply end %v", p)
	}
	f = facts(t, "portal_confirmation")
	if f.Kind != LetterContractConfirmation || *f.MinTermMonths != 18 || *f.GuaranteeMonths != 24 || f.GuaranteeScope != "excluding_levies" ||
		f.BonusAmount == nil || *f.BonusMonths != 12 {
		t.Errorf("confirmation %+v", f)
	}
	// Go derives the dates: 18 months from 05.05.2027 end on 04.11.2028, the guarantee on 04.05.2029, the bonus
	// 12 months + 8 weeks after the start.
	if m := minTermUntil(f.SupplyStart, f.MinTermMonths); m == nil || !m.Equal(day("2028-11-04")) {
		t.Errorf("min term %v", m)
	}
	if g := f.guaranteeUntil(); g == nil || !g.Equal(day("2029-05-04")) {
		t.Errorf("guarantee %v", g)
	}
	if b := f.bonusDue(); b == nil || !b.Equal(day("2028-06-30")) {
		t.Errorf("bonus due %v", b)
	}
	// The model said nachzahlung, the bill says Guthaben: the regex wins and the letter is flagged.
	f = facts(t, "final_bill_refund")
	if f.Bill == nil || f.Bill.Balance == nil || !f.Bill.Balance.Equal(decimal.NewFromInt(120)) || !f.Conflict {
		t.Errorf("refund bill %+v conflict %v", f.Bill, f.Conflict)
	}
	if len(f.Readings) != 1 || f.Readings[0].Kind != ReadingSupplierEstimate {
		t.Errorf("bill readings %+v", f.Readings)
	}
	f = facts(t, "final_bill_nachzahlung")
	if f.Bill == nil || !f.Bill.Balance.Equal(decimal.NewFromInt(-40)) || f.Conflict {
		t.Errorf("nachzahlung %+v", f.Bill)
	}
	f = facts(t, "price_change_late")
	if f.Kind != LetterPriceChange || f.PriceEffective == nil || f.SpecialUntil == nil || f.PreviousPrices == nil {
		t.Errorf("price change %+v", f)
	}
	// A MaLo that is not 11 digits is dropped; the substitute supply is named by the letter.
	f = facts(t, "substitute")
	if f.MaLo != "" || f.supplyType() != SupplySubstitute || f.Commodity != KindGas {
		t.Errorf("substitute %+v", f)
	}
	// Out-of-range prices and far dates are dropped.
	bad := []byte(`{"kind": "contract_confirmation", "commodity": "electricity", "supplier": {"name": "X", "is_basic_supplier": null},
		"prices": {"unit_price_ct": "0.30", "base_price_month": null, "base_price_year": "144", "valid_from": null, "net": false},
		"supply_start": "2035-01-01", "letter_date": "2027-01-01", "meter_readings": []}`)
	f, err := validateFacts(bad, "", nil)
	if err != nil || f.SupplyStart != nil || f.Prices == nil || f.Prices.UnitCt != nil || !f.Prices.BaseMonth.Equal(decimal.NewFromInt(12)) {
		t.Errorf("bad facts %+v %v", f, err)
	}
}

func TestMatchAndDiff(t *testing.T) {
	today := day("2027-04-15")
	old := Contract{ID: uuid.New(), Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", CustomerNumber: "4000001",
		MeterID: uuid.New(), MeterNumber: "ZN-0000123456", SupplyType: SupplyNormal, CreatedAt: day("2026-01-01")}
	m := Meter{ID: old.MeterID, Kind: KindElectricity, MeterNumber: old.MeterNumber, MeterNorm: normNumber(old.MeterNumber)}
	other := Meter{ID: uuid.New(), Kind: KindGas, MeterNorm: "gz-0000555"}
	// The welcome letter of the basic supplier matches the meter, no contract: a new one.
	f := facts(t, "basic_welcome")
	mt := matchLetter(f, []Meter{m, other}, []Contract{old}, today)
	if mt.MeterID == nil || *mt.MeterID != m.ID || mt.ContractID != nil || mt.By != "meter" {
		t.Fatalf("welcome match %+v", mt)
	}
	d := diffLetter(f, nil, nil, nil)
	fields := map[string]bool{}
	for _, x := range d {
		fields[x.Field] = true
	}
	for _, want := range []string{FieldSupplier, FieldSupplyType, FieldSupplyFrom, FieldPrevSupplyTo, FieldConfirmed, FieldPrices,
		FieldAbschlag, FieldNotice, FieldMaLo} {
		if !fields[want] {
			t.Errorf("welcome diff lacks %s: %+v", want, d)
		}
	}
	// The old supplier's final bill matches the contract by meter and customer number.
	f = facts(t, "final_bill_refund")
	mt = matchLetter(f, []Meter{m}, []Contract{old}, today)
	if mt.ContractID == nil || *mt.ContractID != old.ID {
		t.Fatalf("bill match %+v", mt)
	}
	d = diffLetter(f, &old, nil, nil)
	if !slices.ContainsFunc(d, func(x Diff) bool { return x.Field == FieldFinalBill && x.Proposed == "120" }) ||
		!slices.ContainsFunc(d, func(x Diff) bool { return x.Field == FieldSupplyTo && x.Proposed == "2027-03-31" }) {
		t.Errorf("bill diff %+v", d)
	}
	// A meter number on meters of two owners matches nothing by the meter (then the supplier decides).
	twin := m
	twin.ID = uuid.New()
	if mt := matchLetter(Facts{MeterNumber: "ZN-0000123456"}, []Meter{m, twin}, nil, today); mt.MeterID != nil {
		t.Errorf("ambiguous meter matched %+v", mt)
	}
	// Unknown meter and supplier: unmatched.
	if mt := matchLetter(facts(t, "substitute"), []Meter{m}, []Contract{old}, today); mt.MeterID != nil {
		t.Errorf("substitute matched %+v", mt)
	}
	_ = time.Now
}

// A price line leaves out what the letter does not state; a bonus without a due day has no trailing comma.
func TestDiffPriceAndBonusStrings(t *testing.T) {
	ct := decimal.RequireFromString("35.4")
	base := decimal.RequireFromString("12.5")
	from := day("2026-12-01")
	for _, c := range []struct {
		unit, base *decimal.Decimal
		from       *time.Time
		want       string
	}{
		{&ct, &base, &from, "35.4 ct/kWh, 12.5 €/Monat ab 2026-12-01"},
		{&ct, nil, &from, "35.4 ct/kWh ab 2026-12-01"},
		{nil, &base, nil, "12.5 €/Monat"},
		{nil, nil, &from, ""},
	} {
		if got := priceStr(c.unit, c.base, c.from); got != c.want {
			t.Errorf("priceStr = %q, want %q", got, c.want)
		}
	}
	amount := decimal.RequireFromString("250")
	d := diffLetter(Facts{Kind: LetterBonus, BonusAmount: &amount}, &Contract{}, nil, nil)
	if !slices.ContainsFunc(d, func(x Diff) bool { return x.Field == FieldBonus && x.Proposed == "250 €" }) {
		t.Errorf("bonus diff %+v", d)
	}
}
