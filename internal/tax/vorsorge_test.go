package tax

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func vorsInput(persons ...PersonInput) Input { return Input{Persons: persons} }

func TestVorsorgeAbsorbedByStatutoryKV(t *testing.T) {
	p, _ := ParamsFor(2025)
	r := Compute(p, vorsInput(PersonInput{UserID: ownerID, Gross: dec("60000"), KVEmployee: dec("4200"),
		PVEmployee: dec("900"), OtherInsurance: dec("80")}))
	v := r.Separate.Vorsorge
	if !v.Basis.Equal(dec("4932")) || !v.Absorbed || !v.Deductible.Equal(dec("4932")) || !v.Headroom.IsZero() {
		t.Fatalf("%+v", v)
	}
}

func TestVorsorgeJointPoolsTheCap(t *testing.T) {
	p, _ := ParamsFor(2025)
	in := vorsInput(PersonInput{UserID: ownerID, Gross: dec("60000"), PVEmployee: dec("3000")},
		PersonInput{UserID: spouseID, Gross: dec("20000"), PVEmployee: dec("500"), OtherInsurance: dec("1500")})
	r := Compute(p, in)
	if got := r.Joint.Vorsorge.Deductible; !got.Equal(dec("3800")) {
		t.Errorf("joint %s, want 3800 (max(3500, min(3800, 5000)))", got)
	}
	if got := r.Separate.Vorsorge.Deductible; !got.Equal(dec("4900")) {
		t.Errorf("separate %s, want 4900 (3000 + max(500, min(1900, 2000)))", got)
	}
	if r.Joint.Vorsorge.Absorbed || !r.Joint.Vorsorge.Headroom.Equal(dec("300")) {
		t.Errorf("%+v", r.Joint.Vorsorge)
	}
}

func TestVorsorgeSpouseWithoutBasisStillAbsorbed(t *testing.T) {
	p, _ := ParamsFor(2025)
	in := vorsInput(PersonInput{UserID: ownerID, Gross: dec("60000"), KVEmployee: dec("4200"), PVEmployee: dec("900")},
		PersonInput{UserID: spouseID, OtherInsurance: dec("300")})
	v := Compute(p, in).Joint.Vorsorge
	if !v.Cap.Equal(dec("3800")) || !v.Basis.Equal(dec("4932")) || !v.Absorbed {
		t.Fatalf("%+v", v)
	}
}

func TestVorsorgePKV(t *testing.T) {
	p, _ := ParamsFor(2025)
	// PKV employee: basis from the certificate minus the tax-free subsidy; cap 1,900 (subsidy).
	r := Compute(p, vorsInput(PersonInput{UserID: ownerID, Gross: dec("80000"), PKVBasis: dec("5000"), KVSubsidy: dec("2000")}))
	if b, c := r.Persons[0].VorsBasis, r.Persons[0].VorsCap; !b.Equal(dec("3000")) || !c.Equal(dec("1900")) {
		t.Fatalf("basis %s cap %s", b, c)
	}
	// A self-payer without any subsidy: 2,800.
	r = Compute(p, vorsInput(PersonInput{UserID: ownerID, PKVBasis: dec("1500"), OtherInsurance: dec("2000")}))
	if c, d := r.Persons[0].VorsCap, r.Persons[0].SonstigeVors; !c.Equal(dec("2800")) || !d.Equal(dec("2800")) {
		t.Fatalf("cap %s deductible %s", c, d)
	}
	// A refund reduces the basis of the year it is received.
	r = Compute(p, vorsInput(PersonInput{UserID: ownerID, PKVBasis: dec("3000"), KVRefund: dec("200"), KVSubsidy: dec("1")}))
	if b := r.Persons[0].VorsBasis; !b.Equal(dec("2799")) {
		t.Fatalf("basis %s", b)
	}
}

func TestVorsorgeItemsEnterCompute(t *testing.T) {
	s := snapshot(2025)
	add := func(cat Category, amount string) {
		s.Items = append(s.Items, Item{ID: uuid.New(), Category: cat, Amount: dec(amount), DeductibleShare: decimal.NewFromInt(1),
			Status: ItemConfirmed, PersonUserID: uid(ownerID)})
	}
	add(CatKapitalLVAlt, "1000")
	add(CatVersicherung, "100")
	add(CatKVZusatz, "240")
	add(CatGKVBasisSelf, "2400")
	add(CatKVRefund, "50")
	in := s.Input()
	pi := in.Persons[0]
	if !pi.OtherInsurance.Equal(dec("980")) || !pi.KVZusatz.Equal(dec("240")) || !pi.GKVBasisSelf.Equal(dec("2400")) ||
		!pi.KVRefund.Equal(dec("50")) {
		t.Fatalf("%+v", pi)
	}
}

// Review fix: voluntary GKV paid directly loses 4 % (Krankengeld) for an employee.
func TestVorsorgeGKVSelfKrankengeld(t *testing.T) {
	p, _ := ParamsFor(2025)
	r := Compute(p, vorsInput(PersonInput{UserID: ownerID, Gross: dec("90000"), RVEmployee: dec("8000"),
		GKVBasisSelf: dec("10000"), KVSubsidy: dec("4000")}))
	if b := r.Persons[0].VorsBasis; !b.Equal(dec("5600")) {
		t.Fatalf("basis %s, want 5600 (10000 × 0.96 − 4000)", b)
	}
	if !r.Persons[0].KVSubsidyEstimate.IsZero() {
		t.Fatalf("estimate %s with a known subsidy", r.Persons[0].KVSubsidyEstimate)
	}
}

// Review fix: an employee's certificate without lines 24a–c (stored before they were read) must
// not leave the Basis unreduced nor switch the cap to 2,800 €.
func TestVorsorgeSubsidyUnknown(t *testing.T) {
	p, _ := ParamsFor(2025)
	r := Compute(p, vorsInput(PersonInput{UserID: ownerID, Gross: dec("90000"), RVEmployee: dec("8000"),
		PKVBasis: dec("6000"), PPVBasis: dec("500")}))
	pr := r.Persons[0]
	if !pr.VorsBasis.Equal(dec("3250")) || !pr.VorsCap.Equal(dec("1900")) || !pr.KVSubsidyEstimate.Equal(dec("3250")) {
		t.Fatalf("basis %s cap %s est %s", pr.VorsBasis, pr.VorsCap, pr.KVSubsidyEstimate)
	}
	// A civil servant (no RV) gets Beihilfe, not a subsidy: full Basis, still the 1,900 € cap.
	r = Compute(p, vorsInput(PersonInput{UserID: ownerID, Gross: dec("60000"), PKVBasis: dec("3000")}))
	if pr := r.Persons[0]; !pr.VorsBasis.Equal(dec("3000")) || !pr.VorsCap.Equal(dec("1900")) || !pr.KVSubsidyEstimate.IsZero() {
		t.Fatalf("beamter basis %s cap %s est %s", pr.VorsBasis, pr.VorsCap, pr.KVSubsidyEstimate)
	}
}
