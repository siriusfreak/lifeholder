package shipments

import (
	"os"
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The module's tests run with the German pack's carrier data, read from the pack's data folder (a
// core package never imports a pack; ADR 0004 §6), bound as the composition root binds them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

func germanCatalogs() *catalog.Set {
	s, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/shipments"), "packs/de/data/shipments/")
	if err != nil {
		panic(err)
	}
	return s
}

// TestGermanCarrierData: the German pack knows every carrier's formats and tracking page.
func TestGermanCarrierData(t *testing.T) {
	l := lex()
	if len(l.patterns) != 19 || len(l.senders) != 16 || len(l.labelled) != 1 || l.uniqueInText == nil {
		t.Fatalf("%d patterns, %d senders, %d labels", len(l.patterns), len(l.senders), len(l.labelled))
	}
	for _, c := range AllCarriers {
		if _, ok := l.links[c]; !ok && c != OtherCarrier {
			t.Errorf("%s has no tracking page", c)
		}
	}
	if got := DPD.TrackingURL("0123 4567"); got != "https://tracking.dpd.de/status/de_DE/parcel/0123%204567" {
		t.Errorf("DPD %q", got)
	}
	if got := DHL.TrackingURL("JJD 1"); got != "https://www.dhl.de/de/privatkunden/pakete-empfangen/verfolgen.html?piececode=JJD+1" {
		t.Errorf("DHL %q", got)
	}
}

// TestNeutralShipments: without a pack no number is recognised in a mail, no sender speaks for a
// carrier and no carrier has a tracking page; the user names the carrier.
func TestNeutralShipments(t *testing.T) {
	prev := active.Load()
	if err := UseCatalogs(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { active.Store(prev) })
	if got := Detect("1Z999AA10123456784", ""); len(got) != 0 {
		t.Errorf("detect %v", got)
	}
	if got := FindInText("noreply@dhl.de", "Sendungsnummer: 00340434161094000501"); len(got) != 0 {
		t.Errorf("found %v", got)
	}
	if SenderHint("noreply@dhl.de") != "" || DHL.TrackingURL("x") != "" {
		t.Error("carrier data without a pack")
	}
	if !slices.Contains(AllCarriers, DHL) {
		t.Error("the carriers are the column's values in every installation")
	}
}
