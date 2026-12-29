package tax

import (
	"context"
	"testing"
)

// PensionPolicies: the caller's own Riester / Rürup / bAV policies (policyholder, or owner without
// one) with the latest year's amount; other lines, dismissed policies and the spouse's are left out.
func TestPensionPolicies(t *testing.T) {
	f := newInsFixture(t)
	a, b := f.hh.A, f.hh.B
	ctx := context.Background()
	riester, err := f.svc.CreateInsurance(ctx, a, NewInsurance{Name: "Riester-Rente", Insurer: "Allianz", Type: InsRiester,
		Year: 2025, ManualEUR: ptr(dec("1200"))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateInsurance(ctx, a, NewInsurance{Name: "HUK-COBURG", Insurer: "HUK-COBURG", Type: InsKfz, Year: 2025}); err != nil {
		t.Fatal(err)
	}
	// The spouse's Rürup on a household policy names B as policyholder: not A's.
	if _, err := f.svc.CreateInsurance(ctx, a, NewInsurance{Name: "Basisrente", Insurer: "Muster", Type: InsRuerup,
		Policyholder: &b.UserID, Year: 2025}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.PensionPolicies(ctx, a, 2026)
	if err != nil || len(got) != 1 || got[0].ID != riester.ID || got[0].Yearly == nil || !got[0].Yearly.Equal(dec("1200")) {
		t.Fatalf("A: %+v %v", got, err)
	}
	gotB, err := f.svc.PensionPolicies(ctx, b, 2026)
	if err != nil || len(gotB) != 1 || gotB[0].Type != InsRuerup || gotB[0].Yearly != nil {
		t.Fatalf("B: %+v %v", gotB, err)
	}
}
