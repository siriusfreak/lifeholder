package invest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A name stored before the import learned to reject date fragments is replaced by the next real
// one, and reads as no name (the ISIN shows) until then.
func TestUpsertInstrumentReplacesDateFragment(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sc := f.hh.A
	const isin = "IE0000000001"
	err := f.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO instruments (owner_id, household_id, isin, symbol, name, kind)
			VALUES ($1, $2, $3, '', 'Dez. 2026', 'other') RETURNING id`, sc.UserID, sc.HouseholdID, isin).Scan(&id); err != nil {
			return err
		}
		in, err := getInstrument(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.Name != "" {
			t.Errorf("stored fragment reads as %q, want no name", in.Name)
		}
		if _, err := upsertInstrument(ctx, tx, sc, InstrumentInfo{ISIN: isin, Name: "Example World UCITS ETF"}); err != nil {
			return err
		}
		if in, err = getInstrument(ctx, tx, id); err != nil {
			return err
		}
		if in.Name != "Example World UCITS ETF" {
			t.Errorf("name after a real one = %q", in.Name)
		}
		// A real name is never replaced.
		if _, err := upsertInstrument(ctx, tx, sc, InstrumentInfo{ISIN: isin, Name: "Other Name"}); err != nil {
			return err
		}
		if in, err = getInstrument(ctx, tx, id); err != nil {
			return err
		}
		if in.Name != "Example World UCITS ETF" {
			t.Errorf("real name replaced: %q", in.Name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
