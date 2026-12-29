package pack

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// HouseholdCountries lists the distinct countries of the installation's households, "" for those
// whose country is still empty, through the system role (the packs are chosen before any member
// scope exists; the role reads households, which identity seeds the same way). It is Select's
// households.
func HouseholdCountries(ctx context.Context, d db.DB) ([]string, error) {
	var out []string
	err := d.AsSystem(ctx, "pack: the countries of the households, to choose the packs", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT coalesce(country, '') FROM households ORDER BY 1`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return out, err
}
