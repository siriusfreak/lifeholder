package regimes

import (
	"context"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type law interface{ Name() string }

type german struct{}

func (german) Name() string { return "de" }

func TestOf(t *testing.T) {
	ctx, sc := context.Background(), scope.Scope{}
	if _, ok := Of[law](ctx, nil, sc); ok {
		t.Error("a nil resolver answers a law")
	}
	if _, ok := Of(ctx, None[law](), sc); ok {
		t.Error("None answers a law")
	}
	if _, ok := Of(ctx, Fixed[law](nil), sc); ok {
		t.Error("Fixed(nil) answers a law")
	}
	var nilPtr *german
	if _, ok := Of(ctx, Fixed[*german](nilPtr), sc); ok {
		t.Error("a nil pointer answers a law")
	}
	if l, ok := Of(ctx, Fixed[law](german{}), sc); !ok || l.Name() != "de" {
		t.Errorf("Fixed: %v %v", l, ok)
	}
	neutral := neutralLaw{}
	if got := OrNeutral[law](ctx, nil, sc, neutral); got.Name() != "neutral" {
		t.Errorf("OrNeutral: %s", got.Name())
	}
	if got := OrNeutral(ctx, Fixed[law](german{}), sc, law(neutral)); got.Name() != "de" {
		t.Errorf("OrNeutral with a law: %s", got.Name())
	}
}

type neutralLaw struct{}

func (neutralLaw) Name() string { return "neutral" }

func TestFromPacks(t *testing.T) {
	if FromPacks[law](nil) != nil {
		t.Error("nil packs give a resolver")
	}
	// A household without an enabled pack: no law.
	r := FromPacks[law](pack.Fixed(nil))
	if _, ok := Of(context.Background(), r, scope.Scope{}); ok {
		t.Error("no pack answers a law")
	}
}
