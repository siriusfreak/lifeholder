// Package regimes is the contribution point of a country's law inside the core registers (ADR 0004
// §5): rent, dunning, consumer contracts, utilities, residence permits and the contents-insurance
// check are core registers, and the law that judges what they hold is a pack's contribution that
// the module asks for. Each regime is an interface in its own package below this one, next to the
// values the law reads and returns:
//
//	internal/platform/regimes/rentlaw       rentlaw.Law       rent increases, the start rent cap, the
//	                                                           statement checks, deposit refund, letters
//	internal/platform/regimes/dunninglaw    dunninglaw.Law    the reading of dunning letters, the checks
//	                                                           of a claim, the reply letters
//	internal/platform/regimes/contractlaw   contractlaw.Law   notice periods and renewal of consumer
//	                                                           contracts, the cancellation letter, the
//	                                                           warranty after a purchase
//	internal/platform/regimes/utilitylaw    utilitylaw.Law    the dated deadlines of an energy supply, the
//	                                                           supply kinds, meter-point ids
//	internal/platform/regimes/residencelaw  residencelaw.Law  residence-permit readiness, the reading of
//	                                                           identity documents, stays abroad, lead times
//	internal/platform/regimes/contents      contents.Check    the contents-insurance sum check
//
// A pack contributes a regime with pack.Provide[T] from its Contribute (the German ones are
// packs/de/regimes); a module reads the one of the caller's household through a Resolver, which the
// composition root builds over the host's pack resolver (FromPacks). No regime is a normal state:
// the household's country has no enabled pack, or its pack does not cover that law. The register
// then works without legal checks: it stores, lists, edits, links and reminds as before, and
// reports no legal finding, no statutory deadline and no letter (the "nil regime" of ADR 0004 §5).
//
// In R2 each cut is mechanical: the German code moved behind its interface unchanged, so an
// interface may still change when its second implementation (NL-2) arrives.
package regimes

import (
	"context"
	"reflect"

	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver hands a module the regime T of the caller's household: false when there is none, and
// the module runs its register without legal checks.
type Resolver[T any] interface {
	For(ctx context.Context, sc scope.Scope) (T, bool)
}

// Func adapts a function to Resolver.
type Func[T any] func(ctx context.Context, sc scope.Scope) (T, bool)

// For implements Resolver.
func (f Func[T]) For(ctx context.Context, sc scope.Scope) (T, bool) { return f(ctx, sc) }

// FromPacks is the regime T of the household's enabled pack (pack.Get over the host's pack
// resolver, ADR 0004 §1); nil packs give a nil Resolver, which answers none.
func FromPacks[T any](packs pack.Resolver) Resolver[T] {
	if packs == nil {
		return nil
	}
	return Func[T](func(ctx context.Context, sc scope.Scope) (T, bool) { return pack.Get[T](ctx, packs, sc) })
}

// Fixed answers v for every household (tests, and a root that chooses a law itself); a nil v
// answers none.
func Fixed[T any](v T) Resolver[T] {
	ok := !isNil(reflect.ValueOf(&v).Elem())
	return Func[T](func(context.Context, scope.Scope) (T, bool) { return v, ok })
}

// None answers no regime for every household.
func None[T any]() Resolver[T] {
	return Func[T](func(context.Context, scope.Scope) (T, bool) {
		var zero T
		return zero, false
	})
}

// Of returns the regime T of the caller's household; false with a nil resolver, none for the
// household, or a nil value.
func Of[T any](ctx context.Context, r Resolver[T], sc scope.Scope) (T, bool) {
	var zero T
	if r == nil {
		return zero, false
	}
	v, ok := r.For(ctx, sc)
	if !ok || isNil(reflect.ValueOf(&v).Elem()) {
		return zero, false
	}
	return v, true
}

// OrNeutral returns the household's regime, else neutral: the module's law without legal checks.
func OrNeutral[T any](ctx context.Context, r Resolver[T], sc scope.Scope, neutral T) T {
	if v, ok := Of(ctx, r, sc); ok {
		return v
	}
	return neutral
}

// isNil reports whether v is nil or holds a nil pointer, map, slice, func or channel.
func isNil(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return true
		}
		return isNil(v.Elem())
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}
