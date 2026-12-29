package identity

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type nopInserter struct{}

func (nopInserter) InsertTx(context.Context, pgx.Tx, river.JobArgs, *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// householdEvents lists the identity.household_updated payloads visible in s, oldest first.
func householdEvents(t *testing.T, d *dbtest.DB, s scope.Scope) []map[string]string {
	t.Helper()
	ctx := context.Background()
	var out []map[string]string
	err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT payload FROM events WHERE kind = $1 ORDER BY created_at, id`, port.KindHouseholdUpdated)
		if err != nil {
			return err
		}
		raws, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		for _, r := range raws {
			var p map[string]string
			if err := json.Unmarshal(r, &p); err != nil {
				return err
			}
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func newHouseholdService(t *testing.T, d *dbtest.DB, now time.Time) *Service {
	t.Helper()
	catalog, err := events.NewCatalog((&Module{}).EventKinds()...)
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(now)
	return NewService(d, Config{Members: []string{owner}}, c, discard, WithPublisher(events.NewOutbox(catalog, nopInserter{}, c)))
}

func TestHistoryStartDefaultsAndBothMembersShareIt(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	other := d.SeedHousehold(t)
	svc := newHouseholdService(t, d, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))

	// Every household starts at 2025-01-01.
	for _, s := range []scope.Scope{hh.A, hh.B, other.A} {
		got, err := svc.HistoryStart(ctx, s)
		if err != nil || !got.Equal(port.DefaultHistoryStart) {
			t.Fatalf("default for %v = %v (%v)", s, got, err)
		}
	}
	me, err := svc.Me(ctx, hh.B)
	if err != nil || !me.Household.HistoryStart.Equal(port.DefaultHistoryStart) {
		t.Fatalf("me = %+v (%v)", me.Household, err)
	}

	// The spouse (member, not owner) moves it earlier: the household changes for both.
	earlier := date(2024, time.March, 1)
	me, err = svc.UpdateHousehold(ctx, hh.B, HouseholdPatch{HistoryStart: &earlier})
	if err != nil || !me.Household.HistoryStart.Equal(earlier) {
		t.Fatalf("spouse update = %+v (%v)", me.Household, err)
	}
	if got, _ := svc.HistoryStart(ctx, hh.A); !got.Equal(earlier) {
		t.Fatalf("owner sees %v", got)
	}
	// ... but not for another household.
	if got, _ := svc.HistoryStart(ctx, other.A); !got.Equal(port.DefaultHistoryStart) {
		t.Fatalf("other household changed to %v", got)
	}

	// The owner moves it later; the same date again changes nothing and publishes nothing.
	later := date(2025, time.June, 15)
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{HistoryStart: &later}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{HistoryStart: &later}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{}); err != nil {
		t.Fatal(err)
	}
	// Both members see both events (household visibility); the other household sees none.
	want := []map[string]string{{port.PayloadHistoryStart: port.HistoryStartEarlier}, {port.PayloadHistoryStart: port.HistoryStartLater}}
	for _, s := range []scope.Scope{hh.A, hh.B} {
		got := householdEvents(t, d, s)
		if len(got) != len(want) || got[0][port.PayloadHistoryStart] != port.HistoryStartEarlier ||
			got[1][port.PayloadHistoryStart] != port.HistoryStartLater {
			t.Fatalf("events for %v = %v, want %v", s, got, want)
		}
	}
	if got := householdEvents(t, d, other.A); len(got) != 0 {
		t.Fatalf("other household sees %v", got)
	}
}

func TestUpdateHouseholdValidatesTheDate(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	svc := newHouseholdService(t, d, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	for _, bad := range []time.Time{date(1999, time.December, 31), date(2026, time.November, 21)} {
		_, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{HistoryStart: &bad})
		var verr *ValidationError
		if !errors.As(err, &verr) || verr.Fields[0].Field != "history_start" {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
	// Today is fine; a time of day is cut to the date.
	today := time.Date(2026, 11, 20, 23, 30, 0, 0, time.UTC)
	me, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{HistoryStart: &today})
	if err != nil || !me.Household.HistoryStart.Equal(date(2026, time.November, 20)) {
		t.Fatalf("today = %+v (%v)", me.Household, err)
	}
}

func TestHouseholdRowIsolation(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	other := d.SeedHousehold(t)
	// Straight SQL as the app role: a member cannot read or change another household, whatever
	// the WHERE clause says; the spouse can update the shared one.
	err := d.InScope(ctx, hh.B, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM households WHERE id = $1`, other.ID).Scan(&n); err != nil || n != 0 {
			t.Errorf("other household visible: %d %v", n, err)
		}
		tag, err := tx.Exec(ctx, `UPDATE households SET history_start = '2020-01-01' WHERE id = $1`, other.ID)
		if err != nil || tag.RowsAffected() != 0 {
			t.Errorf("updated another household: %v %v", tag, err)
		}
		tag, err = tx.Exec(ctx, `UPDATE households SET history_start = '2020-01-01' WHERE id = $1`, hh.ID)
		if err != nil || tag.RowsAffected() != 1 {
			t.Errorf("spouse cannot update own household: %v %v", tag, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The service keys on the scope's household: a forged scope pointing at another household
	// with this user finds nothing there.
	svc := newHouseholdService(t, d, time.Now())
	forged := scope.Scope{UserID: hh.A.UserID, HouseholdID: other.ID}
	d1 := date(2021, time.January, 1)
	if _, err := svc.UpdateHousehold(ctx, forged, HouseholdPatch{HistoryStart: &d1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("forged scope update: %v", err)
	}
	if got, _ := svc.HistoryStart(ctx, other.A); !got.Equal(port.DefaultHistoryStart) {
		t.Fatalf("other household changed to %v", got)
	}
}

// TestMigrationDefaultsExistingHouseholds applies every migration but the history_start one,
// creates a household the way the deployed database has it, then migrates up and down.
func TestMigrationDefaultsExistingHouseholds(t *testing.T) {
	e := dbtest.NewUnmigrated(t)
	ctx := context.Background()
	const file = "20261120150000_identity_history_start.sql"
	before := fstest.MapFS{}
	err := fs.WalkDir(migrations.FS, ".", func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() || p == file || isContract(p) {
			return err
		}
		b, err := fs.ReadFile(migrations.FS, p)
		before[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before[file]; ok || len(before) == 0 {
		t.Fatal("migration file set is wrong")
	}
	if err := db.Migrate(ctx, e.OwnerDSN, before, discard); err != nil {
		t.Fatal(err)
	}
	// RLS is forced for the owner too; the superuser seeds like the deployed household.
	super, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	super.Path = "/" + e.Name
	conn, err := pgx.Connect(ctx, super.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	id := uuid.New()
	if _, err := conn.Exec(ctx, `INSERT INTO households (id, name) VALUES ($1, 'deployed')`, id); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, e.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}
	var got time.Time
	if err := conn.QueryRow(ctx, `SELECT history_start FROM households WHERE id = $1`, id).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(port.DefaultHistoryStart) {
		t.Fatalf("existing household history_start = %v", got)
	}
	// The Down section removes the column again.
	down := migrationSection(t, file, "-- +goose Down")
	if _, err := conn.Exec(ctx, down); err != nil {
		t.Fatalf("down: %v", err)
	}
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'households' AND column_name = 'history_start'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("column after down: %d %v", n, err)
	}
}

func migrationSection(t *testing.T, file, marker string) string {
	t.Helper()
	b, err := fs.ReadFile(migrations.FS, file)
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(b), marker)
	if !ok {
		t.Fatalf("%s has no %q", file, marker)
	}
	return after
}
