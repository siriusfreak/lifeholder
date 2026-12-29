package invest

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// upcomingCSV is an invented «Upcoming asset availability» download as the stand-in reads it
// (testdata/eqp/schedule.json): quarterly vests, one already past (the test clock is 20 Nov 2026).
var upcomingCSV = testdata("eqp/schedule.json")

// firstVests is the schedule with only its first n vests.
func firstVests(t *testing.T, n int) []byte {
	t.Helper()
	p := readPlanFixture([]byte(upcomingCSV))
	b, err := json.Marshal(planStandIn{Schedule: p.Schedule[:n]})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestUpcomingVests(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	// Without a plan account: the file's own values.
	u, err := f.svc.ImportUpcomingVests(ctx, a, ImportFile{Filename: "UPCOMING_ASSET_AVAILABILITY.csv", Data: []byte(upcomingCSV)})
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Items) != 3 || u.Past != 1 || u.Filename != "UPCOMING_ASSET_AVAILABILITY.csv" || u.PriceEUR != nil ||
		u.Items[0].ValueSource != "file" || u.Unvalued != 0 {
		t.Fatalf("schedule %+v", u)
	}
	eqDec(t, "shares", u.Shares, "1145")
	eqDec(t, "value", u.ValueEUR, "103050")

	// With the plan's security priced: shares × the latest price.
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(eqpPayslips(a.UserID))
	vd := eqpDay("2026-02-28")
	if _, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: allocVest("66.0000", "US$ 6,600.00", "225"), Date: &vd, ISIN: eqpISIN}); err != nil {
		t.Fatal(err)
	}
	var inst uuid.UUID
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM instruments WHERE isin = $1`, eqpISIN).Scan(&inst)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetPrice(ctx, a, inst, eqpDay("2026-11-18"), d("80")); err != nil {
		t.Fatal(err)
	}
	u, err = f.svc.UpcomingVests(ctx, a)
	if err != nil || u.ISIN != eqpISIN || u.PriceEUR == nil || !u.PriceEUR.Equal(d("80")) || u.Items[0].ValueSource != "price" {
		t.Fatalf("priced %+v %v", u, err)
	}
	eqDec(t, "value at the price", u.ValueEUR, "91600")
	// Not part of the portfolio's value.
	ps, _ := f.svc.Positions(ctx, a, ListAll, nil)
	if len(ps) != 1 || !ps[0].Quantity.Equal(d("125")) {
		t.Errorf("positions %+v", ps)
	}

	// A new snapshot replaces the old one.
	if u, err = f.svc.ImportUpcomingVests(ctx, a, ImportFile{Data: firstVests(t, 2)}); err != nil || len(u.Items) != 1 || u.Past != 1 {
		t.Fatalf("replaced %+v %v", u, err)
	}
	// Private: the spouse sees nothing, and her own import does not touch the owner's.
	if ub, err := f.svc.UpcomingVests(ctx, b); err != nil || len(ub.Items) != 0 || ub.ImportedAt != nil {
		t.Errorf("spouse %+v %v", ub, err)
	}
	if _, err := f.svc.ImportUpcomingVests(ctx, b, ImportFile{Data: []byte(upcomingCSV)}); err != nil {
		t.Fatal(err)
	}
	if u, _ = f.svc.UpcomingVests(ctx, a); len(u.Items) != 1 {
		t.Errorf("owner's after the spouse's import %+v", u)
	}
	if _, err := f.svc.ImportUpcomingVests(ctx, a, ImportFile{Data: []byte(allocTransfer)}); !errors.Is(err, ErrBadFile) {
		t.Errorf("other file: %v", err)
	}
}
