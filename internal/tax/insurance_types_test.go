package tax

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func insYear(amount string) *InsuranceYear {
	a := dec(amount)
	return &InsuranceYear{Year: 2025, PaidBookingsEUR: &a, AmountSource: "bookings", AmountEUR: a, BookingsCount: 12}
}

func testEnv() calcEnv {
	return calcEnv{members: map[uuid.UUID]bool{ownerID: true, spouseID: true}, pkv: map[uuid.UUID]bool{},
		lstbKV: map[uuid.UUID]bool{ownerID: true, spouseID: true}}
}

func TestInsuranceTypeTable(t *testing.T) {
	for _, typ := range InsuranceTypes {
		if !ValidInsuranceType(typ) {
			t.Errorf("%s not in the table", typ)
		}
	}
	if len(InsuranceTypes) != len(insTypes) {
		t.Errorf("%d types listed, %d in the table", len(InsuranceTypes), len(insTypes))
	}
	for typ, d := range insTypes {
		if d.Category != "" && !d.Category.Valid() {
			t.Errorf("%s: category %s not valid", typ, d.Category)
		}
	}
}

func TestCalcInsurance(t *testing.T) {
	start := func(y int, m time.Month) *time.Time { d := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC); return &d }
	parent := uuid.New()
	type part struct{ key, cat, kz, amount string }
	cases := []struct {
		name    string
		in      Insurance
		year    *InsuranceYear
		parts   []part
		pool    string
		missing []string
		explain string
	}{
		{"kfz 1,000 at 55 % Haftpflicht → 550 Kz 502, Kasko none",
			Insurance{Type: InsKfz, KfzHaftpflichtShare: ptr(dec("0.55"))}, insYear("1000"),
			[]part{{"main", "vors.versicherung", "502", "550"}}, PoolSonstige, nil, ExplainKfzPart},
		{"kfz without split → nothing, R038 asks", Insurance{Type: InsKfz}, insYear("1000"), nil, PoolSonstige,
			[]string{MissingKfzSplit}, ExplainKfzPart},
		{"unfall 200 → 100 Kz 502 + 100 wk.other", Insurance{Type: InsUnfall}, insYear("200"),
			[]part{{"main", "vors.versicherung", "502", "100"}, {"wk", "wk.other", "380", "100"}}, PoolSonstige, nil, ExplainUnfallSplit},
		{"rechtsschutz without share → no item", Insurance{Type: InsRechtsschutz}, insYear("358.80"), nil, PoolWK,
			[]string{MissingRechtsschutz}, ExplainRechtsschutz},
		{"rechtsschutz 40 % → wk.other", Insurance{Type: InsRechtsschutz, RechtsschutzWorkShare: ptr(dec("0.4"))},
			insYear("358.80"), []part{{"wk", "wk.other", "380", "143.52"}}, PoolWK, nil, ExplainRechtsschutz},
		{"kapital_lv started 2004-12 → Kz 503", Insurance{Type: InsKapitalLVAlt, ContractStart: start(2004, 12)},
			insYear("1000"), []part{{"main", "vors.kapital_lv_alt", "503", "1000"}}, PoolSonstige, nil, ExplainLVAlt88},
		{"kapital_lv started 2005-01 → none", Insurance{Type: InsKapitalLVAlt, ContractStart: start(2005, 1)},
			insYear("1000"), nil, PoolNone, nil, ExplainNewLV},
		{"kapital_lv without start → none, R038 asks", Insurance{Type: InsKapitalLVAlt}, insYear("1000"), nil, PoolNone,
			[]string{MissingContractStart}, ExplainNewLV},
		{"rente_alt without capital option → Kz 504 at 100 %", Insurance{Type: InsRenteAlt, ContractStart: start(2001, 3)},
			insYear("600"), []part{{"main", "vors.rente_alt", "504", "600"}}, PoolSonstige, nil, ExplainSonstige},
		{"berufshaftpflicht → wk.other, never Vorsorge", Insurance{Type: InsBerufsHP}, insYear("90"),
			[]part{{"wk", "wk.other", "380", "90"}}, PoolWK, nil, ExplainWK},
		{"a parent's policy → none", Insurance{Type: InsKfz, PolicyholderUserID: &parent, KfzHaftpflichtShare: ptr(dec("0.5"))},
			insYear("800"), nil, PoolNone, nil, ExplainNotHolder},
		{"gkv_statutory → never an item", Insurance{Type: InsGKVStatutory}, insYear("98"), nil, PoolPayroll, nil, ExplainPayroll},
		{"hausrat → not deductible", Insurance{Type: InsHausrat}, insYear("120"), nil, PoolNone, nil, ExplainNotDeductible},
		{"haftpflicht refunds reduce the year", Insurance{Type: InsHaftpflicht},
			func() *InsuranceYear { y := insYear("64.80"); y.RefundEUR = dec("10"); return y }(),
			[]part{{"main", "vors.versicherung", "502", "54.80"}}, PoolSonstige, nil, ExplainSonstige},
		{"pkv basis from the certificate + refund in the year received", Insurance{Type: InsPKVBasis},
			func() *InsuranceYear {
				y := insYear("6000")
				y.CertifiedBasisEUR, y.RefundEUR = ptr(dec("4800")), dec("300")
				return y
			}(),
			[]part{{"main", "vors.pkv_basis", "350", "4800"}, {"refund", "vors.kv_refund", "352", "300"}}, PoolBasis, nil, ExplainPKVBasis},
		{"pkv without certificate or share → no item", Insurance{Type: InsPKVBasis}, insYear("6000"), nil, PoolBasis,
			[]string{MissingPKVBasis}, ExplainPKVBasis},
		{"unknown → asks for the type", Insurance{Type: InsUnknown}, insYear("50"), nil, PoolUnknown, []string{MissingType}, ExplainUnknown},
		{"voluntary GKV → Basis self-paid", Insurance{Type: InsGKVVoluntary}, insYear("2400"),
			[]part{{"main", "vors.gkv_basis_self", "326", "2400"}}, PoolBasis, nil, ExplainBasis},
		{"riester → shown, no item", Insurance{Type: InsRiester}, insYear("600"), nil, PoolRiester, nil, ExplainRiester},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.in.OwnerID = ownerID
			got := calcInsurance(c.in, c.year, testEnv())
			if got.Pool != c.pool || got.Explain != c.explain || !slices.Equal(got.Missing, c.missing) {
				t.Fatalf("pool %s explain %s missing %v", got.Pool, got.Explain, got.Missing)
			}
			if len(got.Parts) != len(c.parts) {
				t.Fatalf("parts %+v", got.Parts)
			}
			for i, p := range c.parts {
				g := got.Parts[i]
				if g.Key != p.key || string(g.Category) != p.cat || g.Kz != p.kz || !g.Amount.Equal(dec(p.amount)) {
					t.Errorf("part %d: %+v, want %+v", i, g, p)
				}
			}
		})
	}
}

func TestCalcInsuranceGKVGuard(t *testing.T) {
	in := Insurance{Type: InsGKVStatutory, OwnerID: ownerID}
	env := testEnv()
	if got := calcInsurance(in, insYear("98"), env); len(got.Missing) != 0 || len(got.Parts) != 0 {
		t.Fatalf("with KV on the LStB: %+v", got)
	}
	env.lstbKV = map[uuid.UUID]bool{}
	if got := calcInsurance(in, insYear("98"), env); !slices.Equal(got.Missing, []string{MissingGKVCheck}) || len(got.Parts) != 0 {
		t.Fatalf("without KV on the LStB: %+v", got)
	}
}

func TestCalcInsuranceKfzEstimate(t *testing.T) {
	got := calcInsurance(Insurance{Type: InsKfz, OwnerID: ownerID}, insYear("612"), testEnv())
	if got.Estimate == nil || !got.Estimate.Equal(dec("367.2")) || got.Deductible().IsPositive() {
		t.Fatalf("%+v", got)
	}
}

func TestCalcInsuranceZusatzForPKVPerson(t *testing.T) {
	env := testEnv()
	env.pkv[ownerID] = true
	got := calcInsurance(Insurance{Type: InsKVZusatz, OwnerID: ownerID}, insYear("240"), env)
	if len(got.Parts) != 1 || got.Parts[0].Kz != "354" {
		t.Fatalf("%+v", got.Parts)
	}
}

func TestDetectInsuranceType(t *testing.T) {
	cases := []struct{ insurer, name, want string }{
		{"ARAG SE", "", InsRechtsschutz},
		{"ARAG Schutzbrief", "", InsKfz},
		{"ADAC Autoversicherung AG", "", InsKfz},
		{"Getsafe Digital GmbH", "Haftpflicht", InsHaftpflicht},
		{"Getsafe Digital GmbH", "", InsUnknown},
		{"DAK-Gesundheit", "Zahnzusatz", InsGKVStatutory},
		{"AOK Nordost", "", InsGKVStatutory},
		{"Allianz Versicherungs-AG", "Privathaftpflicht", InsHaftpflicht},
		{"Allianz Versicherungs-AG", "Hausratversicherung", InsHausrat},
		{"HUK-COBURG", "Kfz-Versicherung", InsKfz},
		{"AppleCare", "", InsGeraete},
		{"Hanse Merkur", "Berufsunfähigkeit", InsBU},
		{"Dr. Walter", "", InsReiseKV},
	}
	for _, c := range cases {
		if got, _ := detectInsuranceType(c.insurer, c.name); got != c.want {
			t.Errorf("%s / %s: %s, want %s", c.insurer, c.name, got, c.want)
		}
	}
	if _, cands := detectInsuranceType("Getsafe Digital GmbH"); !slices.Contains(cands, InsHaftpflicht) {
		t.Errorf("getsafe candidates %v", cands)
	}
	if insuranceOutflow(Outflow{Name: "TK Maxx Berlin", Amount: dec("-39")}) {
		t.Error("TK Maxx is no insurance")
	}
	if !insuranceOutflow(Outflow{Name: "BARMER", Amount: dec("-98")}) {
		t.Error("BARMER is an insurer")
	}
	if !insuranceOutflow(Outflow{Name: "x", CategoryKey: "insurance.health", Amount: dec("-10")}) {
		t.Error("insurance category")
	}
}

func TestEconomicYear(t *testing.T) {
	d := func(y int, m time.Month, day int) time.Time { return time.Date(y, m, day, 0, 0, 0, 0, time.UTC) }
	if economicYear(d(2025, 12, 28), true) != 2026 {
		t.Error("a Dec-28 monthly debit belongs to the next year")
	}
	if economicYear(d(2025, 12, 28), false) != 2025 {
		t.Error("a one-off payment stays in its year")
	}
	if economicYear(d(2025, 12, 21), true) != 2025 || economicYear(d(2026, 1, 5), true) != 2026 {
		t.Error("outside the window")
	}
}

func TestFormLine(t *testing.T) {
	if got := formLine("338", true, true); got != "Vorsorgeaufwand Z.22 · Kz 438" {
		t.Errorf("%q", got)
	}
	if got := formLine("502", false, true); got != "Vorsorgeaufwand Z.46 · Kz 502" {
		t.Errorf("%q", got)
	}
	_ = decimal.Zero
}
