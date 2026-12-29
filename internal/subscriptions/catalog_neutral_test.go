package subscriptions

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

func useBrands(t *testing.T, set *catalog.Set) {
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

// Without a pack no brand, category word, tax hint or payroll insurer is known: a subscription is
// identified by its name's own words and takes the category of its bookings in finance.
func TestNeutralBrands(t *testing.T) {
	if brandOf("NETFLIX.COM") != "netflix" || platformOf("Patreon* Membership") != "patreon" || !platformBrands["patreon"] {
		t.Fatal("German brands")
	}
	useBrands(t, nil)
	if brandOf("NETFLIX.COM") != "" || identityKey("Netflix International B.V.") != "netflix" || len(brands()) != 0 {
		t.Errorf("brands without a pack: %q %q", brandOf("NETFLIX.COM"), identityKey("Netflix International B.V."))
	}
	if platformOf("Patreon* Membership") != "" || len(platformBrands) != 0 || len(platformNames) != 0 {
		t.Error("platforms without a pack")
	}
	if GuessCategory("Hausverwaltung Miete", "") != "other" || GuessCategory("Spotify", "subscriptions.streaming") != "streaming" {
		t.Error("categories without a pack: only finance's category")
	}
	if k, _ := TaxHint("insurance", "Haftpflicht"); k != "" || TaxHintReason("", "Techniker Krankenkasse") != "" {
		t.Error("tax hints without a pack")
	}
	if len(CatalogSources()) != 0 {
		t.Error("sources without a pack")
	}
}

// A brand key given twice and a category subscriptions does not have are refused, naming the file
// and the entry; nothing changes.
func TestUseBrandsRefuses(t *testing.T) {
	before := brandsCatalog()
	const head = "schema: 1\nversion: 2026-12-26\nsource: {label: test}\n"
	for _, tc := range []struct{ name, file, want string }{
		{"brand twice", "catalog: merchants\n" + head + "entries:\n" +
			"  - {key: a, name: A, subscriptions: {brand: x, patterns: [a]}}\n  - {key: b, name: B, subscriptions: {brand: x, patterns: [b]}}\n",
			`entry "b": subscriptions: brand "x" is entry "a"'s already`},
		{"key not a brand", "catalog: merchants\n" + head + "entries:\n  - {key: a-b, name: A, subscriptions: {patterns: [a]}}\n",
			`brand "a-b" is not [a-z0-9]`},
		{"unfolded", "catalog: merchants\n" + head + "entries:\n  - {key: a, name: A, subscriptions: {patterns: [disney+]}}\n",
			`"disney+" is not folded`},
		{"category", "catalog: subscription_rules\n" + head + "categories:\n  - {key: pets, category: pets, pattern: tierarzt}\n",
			`entry "pets": category "pets" is not a subscription category`},
	} {
		set, err := catalog.Kinds.Load(fstest.MapFS{"f.yaml": {Data: []byte(tc.file)}}, "")
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err := UseCatalogs(set); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
		if brandsCatalog() != before {
			t.Fatalf("%s: a refused catalogue was installed", tc.name)
		}
	}
}

// Installing the same catalogues again (every start does, so does each test server of a process)
// leaves the maps other files read alone: a server reading them in another goroutine sees no write
// (go test -race).
func TestUseBrandsAgain(t *testing.T) {
	set, err := germanMerchants()
	if err != nil {
		t.Fatal(err)
	}
	if !platformBrands["patreon"] {
		t.Fatal("German brands")
	}
	read := make(chan int)
	go func() {
		n := 0
		for range 200 {
			if platformBrands["patreon"] && platformNames["patreon"] != "" {
				n++
			}
		}
		read <- n
	}()
	if err := UseCatalogs(set); err != nil {
		t.Fatal(err)
	}
	if n := <-read; n == 0 {
		t.Error("Patreon is no platform")
	}
}
