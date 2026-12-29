package region

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver returns the calendar and deadline rules of the caller's household (households.region,
// ADR 0004 §4). Modules take one in their dependencies; nil means the installation default
// (Resolve).
type Resolver interface {
	For(ctx context.Context, sc scope.Scope) (Calendar, DeadlineRules)
}

// ResolverFunc adapts a function to Resolver.
type ResolverFunc func(ctx context.Context, sc scope.Scope) (Calendar, DeadlineRules)

func (f ResolverFunc) For(ctx context.Context, sc scope.Scope) (Calendar, DeadlineRules) {
	return f(ctx, sc)
}

// Fixed is a Resolver that answers r for every household.
func Fixed(r Region) Resolver {
	return ResolverFunc(func(context.Context, scope.Scope) (Calendar, DeadlineRules) { return r.Calendar, r.Rules })
}

// Resolve is res.For, or the installation default (Default) when res is nil: the strangler step
// of ADR 0005 §3 R-3, where a module's resolver stays unset until the root wires the household one,
// so behaviour is today's until then.
func Resolve(ctx context.Context, res Resolver, sc scope.Scope) (Calendar, DeadlineRules) {
	if res == nil {
		d := Default()
		return d.Calendar, d.Rules
	}
	return res.For(ctx, sc)
}

// HouseholdSettings reads the region code and the time zone of the caller's household (the
// identity settings port, K2); empty values mean "not set".
type HouseholdSettings func(ctx context.Context, sc scope.Scope) (regionCode, timeZone string, err error)

// Household is the Resolver over the households' own settings: the household's region, with its
// time zone when it has one. A household without a region gets Default. A region code that names
// only a country ("DE", which the household settings allow for a country without a chosen region)
// gets that country's default region (CountryDefault), and so does a region of an enabled country
// this binary does not know (a newer release's, logged): a German household never falls onto
// another country's or the neutral calendar because several countries are enabled. A region of a
// country without an enabled pack gets the neutral region (ADR 0004 §4: such a household runs on
// the country-neutral defaults), logged once per household and code. A failed read gets Default
// and is logged (nil logger: slog.Default), because a deadline computed with the installation
// calendar is better than none while the settings cannot be read (they are validated when
// written).
func Household(settings HouseholdSettings, logger *slog.Logger) Resolver {
	if logger == nil {
		logger = slog.Default()
	}
	var warned sync.Map // household id + code → true: a static setting is reported once
	warnOnce := func(ctx context.Context, sc scope.Scope, code, msg string, args ...any) {
		if _, dup := warned.LoadOrStore(sc.HouseholdID.String()+" "+code+" "+msg, true); dup {
			return
		}
		logger.WarnContext(ctx, msg, append([]any{"household", sc.HouseholdID}, args...)...)
	}
	return ResolverFunc(func(ctx context.Context, sc scope.Scope) (Calendar, DeadlineRules) {
		def := Default()
		code, tz, err := settings(ctx, sc)
		if err != nil {
			logger.WarnContext(ctx, "region: household settings unavailable, using the installation default",
				"household", sc.HouseholdID, "default", def.Code, "err", err)
			return def.Calendar, def.Rules
		}
		r := def
		if code != "" {
			if found, ok := Lookup(code); ok {
				r = found
			} else if found, ok := countryOf(code); ok {
				if code != found.Country {
					warnOnce(ctx, sc, code, "region: unknown household region, using its country's default",
						"region", code, "default", found.Code)
				}
				r = found
			} else {
				r = Neutral()
				warnOnce(ctx, sc, code, "region: no enabled pack for the household's country, using the neutral region",
					"region", code)
			}
		}
		cal := r.Calendar
		if tz != "" {
			if loc, err := loadLocation(tz); err != nil {
				warnOnce(ctx, sc, tz, "region: unknown household time zone, using the region's",
					"timezone", tz, "err", err)
			} else {
				cal = WithLocation(cal, loc)
			}
		}
		return cal, r.Rules
	})
}

// countryOf is the default region of the registered country a region code belongs to ("DE" and
// "DE-XX" both name DE); false for a code of no registered country.
func countryOf(code string) (Region, bool) {
	country, _, _ := strings.Cut(code, "-")
	if !reCountry.MatchString(country) {
		return Region{}, false
	}
	return CountryDefault(country)
}

var locations sync.Map // IANA name → *time.Location

// loadLocation is time.LoadLocation with a cache: a zone file is read once per process.
func loadLocation(name string) (*time.Location, error) {
	if v, ok := locations.Load(name); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	locations.Store(name, loc)
	return loc, nil
}

// WithLocation returns c with loc as its time zone (the household's own zone); nil loc returns c.
func WithLocation(c Calendar, loc *time.Location) Calendar {
	if loc == nil {
		return c
	}
	if w, ok := c.(withLocation); ok {
		c = w.Calendar
	}
	return withLocation{Calendar: c, loc: loc}
}

type withLocation struct {
	Calendar
	loc *time.Location
}

func (w withLocation) Location() *time.Location { return w.loc }
