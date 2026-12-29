package prices

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

func useShops(t *testing.T, set *catalog.Set) {
	t.Helper()
	if err := UseCatalogs(set); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		de, err := germanMerchants()
		if err == nil {
			err = UseCatalogs(de)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
}

// Without a pack prices knows no chain: a receipt's merchant groups by its own words, and only a
// line's own service words make it a service.
func TestNeutralShops(t *testing.T) {
	if sh := shopOf("REWE Markt GmbH"); sh.Key != "rewe" || !sh.Everyday {
		t.Fatalf("German chain %+v", sh)
	}
	if !isService(Shop{}, "YouTube Premium") || len(CatalogSources()) != 1 {
		t.Fatal("German in-line service names")
	}
	useShops(t, nil)
	if sh := shopOf("REWE Markt GmbH"); sh.Key != "rewe" || sh.Name != "REWE" || sh.Everyday || sh.Service || sh.Travel {
		t.Errorf("no chain without a pack: %+v", sh)
	}
	if sh := shopOf("Hotel Beispielhof"); !sh.Travel {
		t.Errorf("travel words stay: %+v", sh)
	}
	if isService(Shop{}, "YouTube Premium") || !isService(Shop{}, "Jahresabo") || len(shopDirectory()) != 0 ||
		len(CatalogSources()) != 0 {
		t.Error("service names without a pack")
	}
}

// A pattern prices could never match is refused, naming the file and the entry; nothing changes.
func TestUseShopsRefuses(t *testing.T) {
	before := shops()
	set, err := catalog.Kinds.Load(fstest.MapFS{"m.yaml": {Data: []byte("catalog: merchants\nschema: 1\nversion: 2026-12-26\n" +
		"source: {label: test}\nentries:\n  - {key: oebb, name: ÖBB, prices: {sells: travel, patterns: [öbb]}}\n")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := UseCatalogs(set); err == nil || !strings.Contains(err.Error(), `m.yaml: entry "oebb": prices: "öbb" is not folded ("oebb")`) {
		t.Errorf("UseCatalogs = %v", err)
	}
	if shops() != before {
		t.Error("a refused catalogue was installed")
	}
}
