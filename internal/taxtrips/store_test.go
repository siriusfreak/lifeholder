package taxtrips

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/taxtrips/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func readRow(table string) dbtest.ReadFunc {
	return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = $1", id).Scan(&n)
		return n == 1, err
	}
}

// The trips register's tables are private only: the spouse and strangers never read a row, and a
// household row cannot be written (CHECK visibility = 'private').
func TestTripsIsolation(t *testing.T) {
	d := dbtest.New(t)
	var st Store
	newTrip := func(ctx context.Context, tx pgx.Tx, s scope.Scope, _ scope.Visibility) (uuid.UUID, error) {
		return st.InsertTrip(ctx, tx, s, port.Trip{Year: 2025, Kind: port.TripBusiness, StartOn: day(2025, 3, 3), EndOn: day(2025, 3, 4),
			Status: port.TripAccepted, CarKm: decimal.Zero, ReimbursedTravel: decimal.Zero, ReimbursedMeals: decimal.Zero})
	}
	tests := []struct {
		table  string
		insert dbtest.InsertFunc
	}{
		{"tax_trips", newTrip},
		{"tax_trip_costs", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			trip, err := newTrip(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			if _, err := st.InsertCost(ctx, tx, s, port.TripCost{TripID: &trip, Kind: port.CostLodging, SourceKind: port.CostSourceManual,
				On: day(2025, 3, 4), Amount: dec("99")}); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `SELECT id FROM tax_trip_costs WHERE trip_id = $1`, trip).Scan(&id)
			return id, err
		}},
		{"tax_work_claims", func(ctx context.Context, tx pgx.Tx, s scope.Scope, _ scope.Visibility) (uuid.UUID, error) {
			c, err := st.EnsureClaim(ctx, tx, s, 2025, port.ClaimApplication, "", nil, nil)
			return c.ID, err
		}},
		{"tax_applications", func(ctx context.Context, tx pgx.Tx, s scope.Scope, _ scope.Visibility) (uuid.UUID, error) {
			email := uuid.New()
			if _, err := st.InsertApplication(ctx, tx, s, 2025, port.ApplicationSignal{EmailID: email, ReceivedOn: day(2025, 2, 1),
				Kind: port.ApplicationSent, Portal: "stepstone.de"}); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM tax_applications WHERE email_id = $1`, email).Scan(&id)
			return id, err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			// The store writes private rows only; a household row must be refused by the table itself.
			insert := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
				id, err := tc.insert(ctx, tx, s, v)
				if err != nil || v == scope.Private {
					return id, err
				}
				_, err = tx.Exec(ctx, "UPDATE "+tc.table+" SET visibility = 'household' WHERE id = $1", id)
				return id, err
			}
			dbtest.AssertIsolation(t, d, insert, readRow(tc.table), dbtest.PrivateOnly())
		})
	}
	h := d.SeedHousehold(t)
	if err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO tax_applications (owner_id, household_id, visibility, year, email_id,
			received_on, kind) VALUES (lh_user_id(), lh_household_id(), 'household', 2025, gen_random_uuid(), '2025-01-01', 'sent')`)
		return err
	}); err == nil {
		t.Error("a household application row was accepted")
	}
}
