package scope

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestCanSee(t *testing.T) {
	a, b, h, other := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	sa := Scope{UserID: a, HouseholdID: h}
	tests := []struct {
		name  string
		s     Scope
		owner uuid.UUID
		hh    uuid.UUID
		vis   Visibility
		want  bool
	}{
		{"own private", sa, a, h, Private, true},
		{"own household", sa, a, h, Household, true},
		{"spouse private", sa, b, h, Private, false},
		{"spouse household", sa, b, h, Household, true},
		{"other household shared", sa, b, other, Household, false},
		{"own id but other household", sa, a, other, Private, false},
		{"empty scope", Scope{}, a, h, Household, false},
		{"unknown visibility", sa, b, h, Visibility("public"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.CanSee(tc.owner, tc.hh, tc.vis); got != tc.want {
				t.Fatalf("CanSee = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestContext(t *testing.T) {
	ctx := context.Background()
	if _, err := Require(ctx); !errors.Is(err, ErrMissing) {
		t.Fatalf("Require on empty ctx: %v", err)
	}
	if _, ok := From(With(ctx, Scope{})); ok {
		t.Fatal("zero scope must not count as present")
	}
	s := Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	got, err := Require(With(ctx, s))
	if err != nil || got != s {
		t.Fatalf("Require = %v, %v", got, err)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		s    Scope
		want error
	}{
		{Scope{}, ErrInvalid},
		{Scope{UserID: uuid.New()}, ErrInvalid},
		{Scope{UserID: uuid.New(), HouseholdID: uuid.New()}, nil},
	}
	for _, tc := range tests {
		if err := tc.s.Validate(); !errors.Is(err, tc.want) {
			t.Fatalf("Validate(%v) = %v, want %v", tc.s, err, tc.want)
		}
	}
	if !Private.Valid() || !Household.Valid() || Visibility("x").Valid() {
		t.Fatal("Visibility.Valid wrong")
	}
}
