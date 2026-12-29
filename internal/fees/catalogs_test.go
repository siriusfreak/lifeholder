package fees

import (
	"os"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The module's tests run with the German pack's fee words, read from the pack's data folder (a
// core package never imports a pack; ADR 0004 §6), bound as the composition root binds them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

func germanCatalogs() *catalog.Set {
	s, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/fees"), "packs/de/data/fees/")
	if err != nil {
		panic(err)
	}
	return s
}

// TestGermanFeeCatalogues: every pattern the reader uses, the bank charge code and the surcharges.
func TestGermanFeeCatalogues(t *testing.T) {
	l := lex()
	for k := range feePatterns {
		if _, ok := l.re[k]; !ok {
			t.Errorf("no pattern %s", k)
		}
	}
	if len(l.charges) != 1 || l.charges[0] != "805" || !l.instalments["monthly"].Equal(decimal.RequireFromString("0.05")) {
		t.Errorf("charges %v, instalments %v", l.charges, l.instalments)
	}
}

// TestNeutralFees: without a pack only finance's fee categories name a fee, and no instalment
// surcharge is estimated.
func TestNeutralFees(t *testing.T) {
	prev := active.Load()
	if err := UseCatalogs(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { active.Store(prev) })
	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	b := finport.FeeBooking{Currency: "EUR", Amount: decimal.RequireFromString("-4.95"), Name: "Entgelt Kontoführung",
		BankTxCode: "805+0", BookingDate: day}
	if f, ok := classify(b); ok {
		t.Errorf("a German fee without the German pack: %+v", f)
	}
	b.CategoryKey = "fees.bank"
	if f, ok := classify(b); !ok || f.Kind != KindAccount || f.Detail != "category" {
		t.Errorf("a categorised fee: %+v %v", f, ok)
	}
	if _, ok := instalmentSurcharge("monthly", decimal.NewFromInt(10)); ok {
		t.Error("an instalment surcharge without the pack")
	}
}
