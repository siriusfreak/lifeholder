package pack

import (
	"context"
	"log/slog"
	"sync"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver returns the enabled pack of the caller's household (ADR 0004 §1: lookups always go
// through the household). false is a normal state: the household's country has no enabled pack.
type Resolver interface {
	For(ctx context.Context, sc scope.Scope) (*Enabled, bool)
}

// ResolverFunc adapts a function to Resolver.
type ResolverFunc func(ctx context.Context, sc scope.Scope) (*Enabled, bool)

func (f ResolverFunc) For(ctx context.Context, sc scope.Scope) (*Enabled, bool) { return f(ctx, sc) }

// Fixed is a Resolver that answers p for every household; nil p answers no pack.
func Fixed(p *Enabled) Resolver {
	return ResolverFunc(func(context.Context, scope.Scope) (*Enabled, bool) { return p, p != nil })
}

// HouseholdCountry reads the country of the caller's household (the identity settings port);
// "" for none set.
type HouseholdCountry func(ctx context.Context, sc scope.Scope) (string, error)

// Household is the Resolver over the households' own settings: the enabled pack of the
// household's country, none when its country has no enabled pack (logged once per household and
// country: it runs on the country-neutral defaults). A household without a country, and one whose
// settings cannot be read (logged), get the installation's only enabled pack, as the region
// resolver gives them the installation default (nil logger: slog.Default).
func (s *Set) Household(country HouseholdCountry, logger *slog.Logger) Resolver {
	if logger == nil {
		logger = slog.Default()
	}
	var warned sync.Map
	return ResolverFunc(func(ctx context.Context, sc scope.Scope) (*Enabled, bool) {
		c, err := country(ctx, sc)
		if err != nil {
			only, ok := s.Only()
			logger.WarnContext(ctx, "pack: household settings unavailable, using the installation's pack",
				"household", sc.HouseholdID, "pack", only.ID(), "err", err)
			return only, ok
		}
		if c == "" {
			return s.Only()
		}
		if p, ok := s.ForCountry(c); ok {
			return p, true
		}
		if _, dup := warned.LoadOrStore(sc.HouseholdID.String()+" "+c, true); !dup {
			logger.InfoContext(ctx, "pack: no enabled pack for the household's country, using the country-neutral defaults",
				"household", sc.HouseholdID, "country", c, "enabled", s.IDs())
		}
		return nil, false
	})
}

// Get returns the contribution of type T of the caller's household's pack (ADR 0004 §1). false is
// a normal state: no resolver (a module the root has not wired yet), no enabled pack for the
// household's country, or a pack that does not implement T. Every consumer has a country-neutral
// default for it (GetOr).
func Get[T any](ctx context.Context, r Resolver, sc scope.Scope) (T, bool) {
	var zero T
	if r == nil {
		return zero, false
	}
	p, ok := r.For(ctx, sc)
	if !ok {
		return zero, false
	}
	return Contribution[T](p)
}

// GetOr is Get with the consumer's country-neutral default.
func GetOr[T any](ctx context.Context, r Resolver, sc scope.Scope, neutral T) T {
	if v, ok := Get[T](ctx, r, sc); ok {
		return v
	}
	return neutral
}
