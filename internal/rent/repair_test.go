package rent

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// moveBookings: the previous flat's landlord paid until March 2025, the new one (a company the
// contract names by a three-letter acronym) from April.
func moveBookings(f *fixture, s scope.Scope, oldIBAN, newIBAN string) {
	pay := func(iban, name string, from time.Time, months int, amount string) {
		for i := range months {
			d := time.Date(from.Year(), from.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
			f.bookings.add(s, finport.Booking{ID: uuid.New(), BookingDate: d, Amount: decimal.RequireFromString(amount).Neg(),
				Currency: "EUR", CounterpartyIBAN: iban, CategoryKey: rentCategory, Name: name})
		}
	}
	pay(oldIBAN, "Hausverwaltung Altbau Schmidt", day("2024-04-01"), 12, "700")
	pay(newIBAN, "ABC Wohnen GmbH", day("2025-04-01"), 8, "950")
}

// TestCheckAcronymLandlordAndPreviousFlat (audit 2026-11): the contract tenancy takes the new
// landlord's IBAN by its acronym, never the previous flat's ended series, and no second tenancy is
// proposed from the bookings; an older run's wrong IBAN and duplicate tenancy are repaired.
func TestCheckAcronymLandlordAndPreviousFlat(t *testing.T) {
	const oldIBAN, newIBAN = "DE02100100100006820101", "DE02120300000000202051"
	t.Run("fresh", func(t *testing.T) {
		f := newFixture(t, at("2025-11-25"))
		a := f.hh.A
		f.contracts.by[a.UserID] = []RentContract{{ID: uuid.New(), Name: "Mietvertrag Neubau", Merchant: "ABC",
			Amount: decimal.NewFromInt(950), Start: dayPtr(day("2025-04-01"))}}
		moveBookings(f, a, oldIBAN, newIBAN)
		f.check(t, a)
		o := f.overview(t, a)
		if len(o.Leases) != 1 || o.Leases[0].LandlordIBAN != newIBAN || o.Leases[0].Source != SourceContract {
			t.Fatalf("leases %+v", o.Leases)
		}
		starts := 0
		for _, s := range o.Leases[0].Steps {
			if s.From.Before(day("2025-03-01")) {
				t.Errorf("step before the tenancy: %+v", s)
			}
			starts++
		}
		if starts != 1 {
			t.Errorf("steps %+v: one start, no step on the start's day", o.Leases[0].Steps)
		}
	})
	t.Run("repair", func(t *testing.T) {
		f := newFixture(t, at("2025-11-25"))
		a := f.hh.A
		ctx := context.Background()
		contract := uuid.New()
		f.contracts.by[a.UserID] = []RentContract{{ID: contract, Name: "Mietvertrag Neubau", Merchant: "ABC",
			Amount: decimal.NewFromInt(950), Start: dayPtr(day("2025-04-01"))}}
		moveBookings(f, a, oldIBAN, newIBAN)
		// What an older run stored: the contract tenancy with the previous landlord's IBAN, and a
		// second tenancy proposed from the new landlord's bookings.
		start := day("2025-04-01")
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			if _, err := insertLease(ctx, tx, a, Lease{Visibility: scope.Private, Status: LeaseProposed, Title: "Mietvertrag Neubau",
				Landlord: "ABC", LandlordIBAN: oldIBAN, ContractID: &contract, City: CityBerlin, RentKind: KindStandard,
				Source: SourceContract, SourceKey: "contract:" + contract.String(), StartOn: &start}); err != nil {
				return err
			}
			_, err := insertLease(ctx, tx, a, Lease{Visibility: scope.Private, Status: LeaseProposed, Title: "ABC Wohnen GmbH",
				Landlord: "ABC Wohnen GmbH", LandlordIBAN: newIBAN, City: CityBerlin, RentKind: KindStandard,
				Source: SourceBookings, SourceKey: "iban:" + newIBAN, StartOn: &start})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for range 2 { // idempotent
			f.check(t, a)
		}
		o := f.overview(t, a)
		if len(o.Leases) != 1 || o.Leases[0].LandlordIBAN != newIBAN || o.Leases[0].Source != SourceContract {
			t.Fatalf("leases %+v", o.Leases)
		}
	})
	t.Run("a person's edit is left alone", func(t *testing.T) {
		f := newFixture(t, at("2025-11-25"))
		a := f.hh.A
		ctx := context.Background()
		contract := uuid.New()
		f.contracts.by[a.UserID] = []RentContract{{ID: contract, Name: "Mietvertrag Neubau", Merchant: "ABC",
			Amount: decimal.NewFromInt(950), Start: dayPtr(day("2025-04-01"))}}
		moveBookings(f, a, oldIBAN, newIBAN)
		start := day("2025-04-01")
		var id uuid.UUID
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			var err error
			id, err = insertLease(ctx, tx, a, Lease{Visibility: scope.Private, Status: LeaseProposed, Title: "Mietvertrag Neubau",
				Landlord: "ABC", ContractID: &contract, City: CityBerlin, RentKind: KindStandard,
				Source: SourceContract, SourceKey: "contract:" + contract.String(), StartOn: &start})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		// The person types the IBAN they pay (here: one the bookings end before the start).
		if _, err := f.svc.UpdateLease(ctx, a, id, LeaseInput{Title: "Mietvertrag Neubau", Landlord: "ABC", LandlordIBAN: oldIBAN,
			ContractID: &contract, City: CityBerlin, RentKind: KindStandard, StartOn: &start}); err != nil {
			t.Fatal(err)
		}
		f.check(t, a)
		o := f.overview(t, a)
		for _, l := range o.Leases {
			if l.ID == id && l.LandlordIBAN != oldIBAN {
				t.Errorf("edited IBAN changed: %+v", l)
			}
		}
	})
}

func TestNamesMatchAcronyms(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"ABC", "ABC WOHNEN GMBH", true},
		{"ABC Wohnen GmbH", "ABC WOHNEN GMBH", true},
		{"WEG Lindenstraße 5", "WEG AHORNWEG 12", false},
		{"HAUSVERWALTUNG VON DER HEIDE", "VON DER LINDEN GBR", false},
		{"XYZ GBR", "XYZ GBR", true},
		{"SCHMIDT XYZ GBR", "XYZ HOLDING", false},
	} {
		if got := namesMatch(c.a, c.b); got != c.want {
			t.Errorf("namesMatch(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
