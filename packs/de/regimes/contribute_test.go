package regimes_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	de "github.com/siriusfreak/lifeholder/packs/de"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/contracts"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/dunning"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/inventory"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/permits"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/rent"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/utilities"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// resolved is the regime T a household of country gets from the enabled set, as the root builds it
// (regimes.FromPacks over the households' pack resolver).
func resolved[T any](t *testing.T, set *pack.Set, country string) (T, bool) {
	t.Helper()
	res := set.Household(func(context.Context, scope.Scope) (string, error) { return country, nil }, nil)
	return regimes.Of(context.Background(), regimes.FromPacks[T](res), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
}

// TestEnabledPackContributesEveryRegime: enabling the German pack hands a German household the German
// law of every register K9 and K9b cut (a regime the pack forgets to contribute would silently run that
// register without legal checks), and a household of another country none of them.
func TestEnabledPackContributesEveryRegime(t *testing.T) {
	t.Cleanup(region.EnableAll)
	set, err := pack.Enable([]string{de.ID}, pack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, got any, ok bool, want any) {
		t.Helper()
		if !ok || reflect.TypeOf(got) != reflect.TypeOf(want) {
			t.Errorf("%s: a German household got %T (%v), want %T", name, got, ok, want)
		}
	}
	c, ok := resolved[contents.Check](t, set, "DE")
	check("contents.Check", c, ok, inventory.Check{})
	cl, ok := resolved[contractlaw.Law](t, set, "DE")
	check("contractlaw.Law", cl, ok, contracts.Law{})
	dl, ok := resolved[dunninglaw.Law](t, set, "DE")
	check("dunninglaw.Law", dl, ok, dunning.Law{})
	rl, ok := resolved[rentlaw.Law](t, set, "DE")
	check("rentlaw.Law", rl, ok, rent.Law{})
	pl, ok := resolved[residencelaw.Law](t, set, "DE")
	check("residencelaw.Law", pl, ok, permits.Law{})
	ul, ok := resolved[utilitylaw.Law](t, set, "DE")
	check("utilitylaw.Law", ul, ok, utilities.Law{})

	if _, ok := resolved[rentlaw.Law](t, set, "NL"); ok {
		t.Error("a Dutch household got the German rent law")
	}
	if _, ok := resolved[dunninglaw.Law](t, set, "NL"); ok {
		t.Error("a Dutch household got the German dunning law")
	}
	if _, ok := resolved[residencelaw.Law](t, set, "NL"); ok {
		t.Error("a Dutch household got the German residence law")
	}
}
