package documents

import (
	"context"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A document without a date of its own is on the day it was imported in the household zone: one
// uploaded at 00:30 in Berlin is shown, filtered and sorted on that day, not on the UTC day before.
func TestImportDayIsTheHouseholdDay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	f.svc.loc = berlin
	d := f.uploadAs(t, f.hh.A, "scan.pdf", scope.Private, SourceUpload, nil)
	imported := time.Date(2026, 1, 15, 23, 30, 0, 0, time.UTC) // 00:30 on the 16th in Berlin
	f.db.MustExec(t, f.hh.A, `UPDATE documents SET created_at = $2 WHERE id = $1`, d.ID, imported)
	day := func(y int, m time.Month, dd int) *time.Time {
		v := time.Date(y, m, dd, 0, 0, 0, 0, time.UTC)
		return &v
	}
	for _, c := range []struct {
		name     string
		from, to *time.Time
		want     int
	}{
		{"on the Berlin day", day(2026, 1, 16), day(2026, 1, 16), 1},
		{"not on the UTC day", day(2026, 1, 15), day(2026, 1, 15), 0},
	} {
		p, err := f.svc.List(ctx, f.hh.A, ListFilter{From: c.from, To: c.to})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Items) != c.want {
			t.Errorf("%s: %d documents, want %d", c.name, len(p.Items), c.want)
		}
	}

	got, err := f.svc.Get(ctx, f.hh.A, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(f.svc, f.svc.MaxUploadBytes())
	if srv.loc != berlin {
		t.Fatalf("server zone %v, want the service's %v", srv.loc, berlin)
	}
	if eff := toAPI(got, f.hh.A, srv.loc).EffectiveDate.Time; !eff.Equal(*day(2026, 1, 16)) {
		t.Errorf("effective date %v, want 2026-01-16", eff)
	}
	if eff := toAPI(got, f.hh.A, nil).EffectiveDate.Time; !eff.Equal(*day(2026, 1, 15)) {
		t.Errorf("effective date without a zone %v, want the UTC day 2026-01-15", eff)
	}
}
