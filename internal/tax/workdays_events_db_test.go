package tax

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
)

// Imported workday evidence (§9.73) and a day's correction (§9.80) re-evaluate this and last year
// for the owner.
func TestWorkdaysImportedReevaluates(t *testing.T) {
	for _, kind := range []string{evCalendarImported, evCalendarCorrected} {
		t.Run(kind, func(t *testing.T) { testWorkdaysReevaluate(t, kind) })
	}
}

func testWorkdaysReevaluate(t *testing.T, kind string) {
	f := newRegisterFixture(t)
	h := NewEventHandler(f.db, f.jobs, f.svc.sources, func() time.Time { return today }, discard)
	if err := h.HandleEvent(context.Background(), events.Event{Kind: kind, OwnerID: f.hh.A.UserID,
		HouseholdID: f.hh.A.HouseholdID, SubjectID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	years := map[int]bool{}
	for _, a := range f.jobs.args {
		if e, ok := a.(EvaluateArgs); ok {
			if e.UserID != f.hh.A.UserID {
				t.Errorf("evaluation for %v", e.UserID)
			}
			var y int
			if err := f.db.InScope(context.Background(), f.hh.A, func(tx pgx.Tx) error {
				return tx.QueryRow(context.Background(), `SELECT year FROM tax_years WHERE id = $1`, e.YearID).Scan(&y)
			}); err != nil {
				t.Fatal(err)
			}
			years[y] = true
		}
	}
	if !years[2025] || !years[2026] {
		t.Errorf("evaluated years = %v", years)
	}
}
