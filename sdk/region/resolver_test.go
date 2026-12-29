package region

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestResolve(t *testing.T) {
	withEmptyRegistry(t)
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	if cal, rules := Resolve(ctx, nil, sc); cal.Code() != NeutralCode || rules == nil {
		t.Errorf("nil resolver, empty registry: %s", cal.Code())
	}
	a := testRegion(t, "XX-A", "XX")
	Register(Country{Code: "XX", Default: "XX-A", Regions: []Region{a}})
	if cal, _ := Resolve(ctx, nil, sc); cal.Code() != "XX-A" {
		t.Errorf("nil resolver: %s, want the installation default", cal.Code())
	}
	if cal, _ := Resolve(ctx, Fixed(Neutral()), sc); cal.Code() != NeutralCode {
		t.Errorf("Fixed: %s", cal.Code())
	}
}

func TestHousehold(t *testing.T) {
	withEmptyRegistry(t)
	a, b := testRegion(t, "XX-A", "XX"), testRegion(t, "XX-B", "XX")
	Register(Country{Code: "XX", Default: "XX-A", Regions: []Region{a, b}})
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	for _, tc := range []struct {
		name, code, tz string
		err            error
		wantCode       string
		wantZone       string
		wantLog        string
	}{
		{"unset", "", "", nil, "XX-A", "Europe/Amsterdam", ""},
		{"own region", "XX-B", "", nil, "XX-B", "Europe/Amsterdam", ""},
		{"own zone", "XX-B", "America/New_York", nil, "XX-B", "America/New_York", ""},
		{"neutral", NeutralCode, "Europe/Lisbon", nil, NeutralCode, "Europe/Lisbon", ""},
		{"unknown region", "XX-Q", "", nil, "XX-A", "Europe/Amsterdam", "unknown household region"},
		{"country only", "XX", "", nil, "XX-A", "Europe/Amsterdam", ""},
		{"no such country", "QQ-A", "", nil, NeutralCode, "UTC", "no enabled pack"},
		{"unknown zone", "XX-B", "Nowhere/Atlantis", nil, "XX-B", "Europe/Amsterdam", "unknown household time zone"},
		{"read fails", "XX-B", "UTC", errors.New("db down"), "XX-A", "Europe/Amsterdam", "settings unavailable"},
	} {
		logs.Reset()
		res := Household(func(context.Context, scope.Scope) (string, string, error) { return tc.code, tc.tz, tc.err }, logger)
		cal, rules := res.For(ctx, sc)
		if cal.Code() != tc.wantCode || rules == nil || cal.Location().String() != tc.wantZone {
			t.Errorf("%s: %s in %s, want %s in %s", tc.name, cal.Code(), cal.Location(), tc.wantCode, tc.wantZone)
		}
		if got := logs.String(); (tc.wantLog == "") != (got == "") || !strings.Contains(got, tc.wantLog) {
			t.Errorf("%s: log %q, want %q", tc.name, got, tc.wantLog)
		}
	}
	if Household(func(context.Context, scope.Scope) (string, string, error) { return "", "", nil }, nil) == nil {
		t.Error("nil logger")
	}
	// A static setting is reported once per household, not on every lookup.
	logs.Reset()
	res := Household(func(context.Context, scope.Scope) (string, string, error) { return "QQ-A", "", nil }, logger)
	for range 3 {
		res.For(ctx, sc)
	}
	if n := strings.Count(logs.String(), "no enabled pack"); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
	// A country registered but not enabled is a country without a pack.
	Register(Country{Code: "YY", Default: "YY", Regions: []Region{testRegion(t, "YY", "YY")}})
	if err := Enable("XX"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(EnableAll)
	if cal, _ := Household(func(context.Context, scope.Scope) (string, string, error) { return "YY", "", nil }, logger).For(ctx, sc); cal.Code() != NeutralCode {
		t.Errorf("a household of a country whose pack is not enabled: %s", cal.Code())
	}
}

// TestHouseholdSeveralCountries: with two countries registered the installation default is the
// neutral region (Default), so a household whose region names only its country, or a region of
// its country this binary does not know, must get its country's default region instead.
func TestHouseholdSeveralCountries(t *testing.T) {
	withEmptyRegistry(t)
	Register(Country{Code: "XX", Default: "XX-A", Regions: []Region{testRegion(t, "XX-A", "XX"), testRegion(t, "XX-B", "XX")}})
	Register(Country{Code: "YY", Default: "YY", Regions: []Region{testRegion(t, "YY", "YY")}})
	if d := Default(); d.Code != NeutralCode {
		t.Fatalf("two countries: Default() = %s", d.Code)
	}
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	for _, tc := range []struct{ code, want, wantLog string }{
		{"XX-B", "XX-B", ""},
		{"XX", "XX-A", ""},
		{"XX-Q", "XX-A", "using its country's default"},
		{"YY", "YY", ""},
		{"YY-Q", "YY", "using its country's default"},
		{"QQ-A", NeutralCode, "no enabled pack"},
		{"", NeutralCode, ""},
	} {
		logs.Reset()
		res := Household(func(context.Context, scope.Scope) (string, string, error) { return tc.code, "", nil }, logger)
		if cal, _ := res.For(ctx, sc); cal.Code() != tc.want {
			t.Errorf("region %q: %s, want %s", tc.code, cal.Code(), tc.want)
		}
		if got := logs.String(); (tc.wantLog == "") != (got == "") || !strings.Contains(got, tc.wantLog) {
			t.Errorf("region %q: log %q, want %q", tc.code, got, tc.wantLog)
		}
	}
}

func TestWithLocation(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	base := Neutral().Calendar
	if WithLocation(base, nil) != base {
		t.Error("nil location wraps")
	}
	c := WithLocation(WithLocation(base, time.UTC), ny)
	if c.Location() != ny || c.Code() != NeutralCode || !c.IsWorkday(day("2026-11-20"), ForWork) {
		t.Errorf("WithLocation: %s %s", c.Code(), c.Location())
	}
	if _, nested := c.(withLocation).Calendar.(withLocation); nested {
		t.Error("WithLocation nests wrappers")
	}
}
