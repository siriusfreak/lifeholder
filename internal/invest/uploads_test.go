package invest

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// An upload is its owner's alone, sealed, and gone after an hour: the owner's next upload drops
// the owner's expired ones, the nightly upkeep everybody's.
func TestUploadStore(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	store := NewUploadStore(f.db, f.sealer, f.clock.Now)
	data := []byte("Datum;Typ;Wert\n")
	up, err := store.Put(ctx, a, "export.csv", data)
	if err != nil || up.Size != int64(len(data)) || len(up.SHA256) != 64 || !up.ExpiresAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("put = %+v %v", up, err)
	}
	if got, back, err := store.Get(ctx, a, up.ID); err != nil || got.Filename != "export.csv" || string(back) != string(data) {
		t.Fatalf("get = %+v %q %v", got, back, err)
	}
	if _, _, err := store.Get(ctx, b, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the spouse reads the upload: %v", err)
	}
	if _, err := store.Put(ctx, a, "empty.csv", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty upload: %v", err)
	}
	var sealed string
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT sealed_data FROM invest_import_uploads WHERE id = $1`, up.ID).Scan(&sealed)
	}); err != nil || sealed == string(data) {
		t.Fatalf("stored unsealed: %q %v", sealed, err)
	}
	// An hour on the upload has expired; the owner's next one drops it.
	f.clock.Advance(time.Hour)
	if _, _, err := store.Get(ctx, a, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired upload read: %v", err)
	}
	if _, err := store.Put(ctx, a, "next.csv", data); err != nil {
		t.Fatal(err)
	}
	if n := countUploads(t, f, a); n != 1 {
		t.Errorf("Anna's uploads after the next one = %d", n)
	}

	// The upkeep (on the wall clock, which is after the test clock's day) reaches the members with
	// expired uploads and deletes theirs.
	if _, err := store.Put(ctx, b, "boris.csv", data); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, f.db, NewUploadUpkeepWorker(f.db, f.jobs), UploadUpkeepArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	users := jobsOf[UploadUpkeepUserArgs](f.jobs)
	if len(users) != 2 {
		t.Fatalf("fan-out = %+v", users)
	}
	for _, u := range users {
		if _, err := jobstest.Run(t, f.db, NewUploadUpkeepUserWorker(f.db), u, nil); err != nil {
			t.Fatal(err)
		}
	}
	if countUploads(t, f, a) != 0 || countUploads(t, f, b) != 0 {
		t.Errorf("uploads left: Anna %d, Boris %d", countUploads(t, f, a), countUploads(t, f, b))
	}
}

func countUploads(t *testing.T, f *fixture, sc scope.Scope) int {
	t.Helper()
	var n int
	if err := f.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM invest_import_uploads WHERE owner_id = $1`, sc.UserID).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// An import claims its upload: of two commits of one upload sent at once only one gets it; a failed
// import puts it back for the next try. The spouse claims nothing.
func TestUploadClaim(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	store := NewUploadStore(f.db, f.sealer, f.clock.Now)
	up, err := store.Put(ctx, a, "export.csv", []byte("Datum;Typ;Wert\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, b, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the spouse claims the upload: %v", err)
	}
	restore, err := store.Claim(ctx, a, up.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, a, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a second claim: %v", err)
	}
	if err := restore(ctx); err != nil {
		t.Fatal(err)
	}
	if got, back, err := store.Get(ctx, a, up.ID); err != nil || got.Filename != "export.csv" || string(back) != "Datum;Typ;Wert\n" {
		t.Fatalf("restored = %+v %q %v", got, back, err)
	}
}
