package dbtest

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

func adminConn(t *testing.T) (*pgx.Conn, string) {
	t.Helper()
	super := os.Getenv(EnvURL)
	if super == "" {
		t.Skip(EnvURL + " is not set (make test-db-up)")
	}
	c, err := pgx.Connect(t.Context(), withDB(super, "postgres", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	return c, super
}

func dbExists(t *testing.T, c *pgx.Conn, name string) bool {
	t.Helper()
	var ok bool
	if err := c.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// uniqueMigrations is the real schema plus a no-op migration, so its template is this test's own.
func uniqueMigrations(t *testing.T) (fs.FS, string) {
	t.Helper()
	m := fstest.MapFS{}
	err := fs.WalkDir(CoreFS(t), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(CoreFS(t), p)
		m[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	m["29991231000000_dbtest_marker.sql"] = &fstest.MapFile{Data: fmt.Appendf(nil,
		"-- %s\n-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n", uuid.NewString())}
	sum, err := hashSources([]db.Source{db.CoreSource(m)})
	if err != nil {
		t.Fatal(err)
	}
	return m, templatePrefix + sum[:16]
}

// An older checkout sharing the server drops templates without looking at leases; the next clone
// must rebuild instead of failing with "template database ... does not exist".
func TestNewRebuildsTemplateDroppedByAnotherProcess(t *testing.T) {
	admin, _ := adminConn(t)
	fsys, tmpl := uniqueMigrations(t)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{tmpl}.Sanitize()+" WITH (FORCE)")
	})

	New(t, WithMigrations(fsys))
	// IF EXISTS: an older checkout's test run may well have dropped it already, which is the point.
	if _, err := admin.Exec(t.Context(), "DROP DATABASE IF EXISTS "+pgx.Identifier{tmpl}.Sanitize()+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	d := New(t, WithMigrations(fsys))
	var n int
	if err := d.Unscoped(t.Context(), func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), "SELECT count(*) FROM goose_db_version").Scan(&n)
	}); err != nil || n == 0 {
		t.Fatalf("clone after rebuild: n=%d err=%v", n, err)
	}
}

func TestDropStaleTemplatesHonoursLeasesAndAge(t *testing.T) {
	admin, super := adminConn(t)
	ctx := t.Context()
	prefix := "lh_tmpl_zt" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	like := strings.ReplaceAll(prefix, "_", `\_`) + `%`
	leasedName, oldName, recentName, buildName := prefix+"_leased", prefix+"_old", prefix+"_recent", prefix+"_gone_build"
	// Built by older dbtest code: no last-use comment, no lease, maybe in use right now.
	legacyName := prefix + "_legacy"
	for _, n := range []string{leasedName, oldName, recentName, buildName, legacyName} {
		if err := createDB(ctx, admin, n, "template0"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{n}.Sanitize()+" WITH (FORCE)")
		})
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, n := range []string{leasedName, oldName} {
		if _, err := admin.Exec(ctx, fmt.Sprintf("COMMENT ON DATABASE %s IS '%d'", pgx.Identifier{n}.Sanitize(), old.Unix())); err != nil {
			t.Fatal(err)
		}
	}
	// The databases were all created just now, so the cutoff lies a minute ahead; "recent" was
	// used after it.
	cutoff := time.Now().Add(time.Minute)
	if _, err := admin.Exec(ctx, fmt.Sprintf("COMMENT ON DATABASE %s IS '%d'", pgx.Identifier{recentName}.Sanitize(), time.Now().Add(time.Hour).Unix())); err != nil {
		t.Fatal(err)
	}

	// Another process leases one template, exactly as leaseTemplate does.
	other, err := pgx.Connect(ctx, withDB(super, "postgres", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(ctx, "SELECT pg_advisory_lock_shared(hashtext($1), hashtext($2))", leaseClass, leasedName); err != nil {
		t.Fatal(err)
	}

	dropStaleTemplates(ctx, admin, like, prefix+"_keep", cutoff)
	for n, want := range map[string]bool{leasedName: true, oldName: false, recentName: true, buildName: false, legacyName: true} {
		if got := dbExists(t, admin, n); got != want {
			t.Errorf("%s exists=%v, want %v", n, got, want)
		}
	}

	// The process ends its lease (in real life by exiting; the backend then goes away
	// asynchronously, hence the explicit unlock here).
	if _, err := other.Exec(ctx, "SELECT pg_advisory_unlock_shared(hashtext($1), hashtext($2))", leaseClass, leasedName); err != nil {
		t.Fatal(err)
	}
	other.Close(ctx)
	dropStaleTemplates(ctx, admin, like, prefix+"_keep", cutoff)
	if dbExists(t, admin, leasedName) {
		t.Error("released template survived")
	}
	if !dbExists(t, admin, recentName) {
		t.Error("recently used template dropped")
	}
	if !dbExists(t, admin, legacyName) {
		t.Error("template of older dbtest code (no last-use comment) dropped")
	}
}

func TestTouchTemplate(t *testing.T) {
	admin, _ := adminConn(t)
	ctx := t.Context()
	name := "lh_tmpl_zt" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	if err := createDB(ctx, admin, name, "template0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize())
	})
	touchTemplate(ctx, admin, name)
	var c string
	if err := admin.QueryRow(ctx, "SELECT shobj_description(oid, 'pg_database') FROM pg_database WHERE datname = $1", name).Scan(&c); err != nil {
		t.Fatal(err)
	}
	if time.Since(lastUse(c)) > time.Minute {
		t.Errorf("comment %q is not now", c)
	}
}

func TestLastUse(t *testing.T) {
	if !lastUse("").IsZero() || !lastUse("junk").IsZero() {
		t.Error("unparsable comment must count as never used")
	}
	if got := lastUse(" 1700000000 "); got.Unix() != 1700000000 {
		t.Errorf("lastUse = %v", got)
	}
}

func TestSlotHeldWhileDatabasesLive(t *testing.T) {
	admin, _ := adminConn(t)
	held := func() int {
		t.Helper()
		var n int
		if err := admin.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks
			WHERE locktype = 'advisory' AND granted AND classid::int = hashtext($1) AND pid = $2`,
			slotClass, coordPID(t)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	t.Run("two databases share one slot", func(t *testing.T) {
		New(t)
		New(t)
		if n := held(); n != 1 {
			t.Errorf("slots held = %d, want 1", n)
		}
	})
	if n := held(); n != 0 {
		t.Errorf("slot not released after cleanup: %d held", n)
	}
}

func coordPID(t *testing.T) uint32 {
	t.Helper()
	coordMu.Lock()
	defer coordMu.Unlock()
	if coord == nil {
		t.Fatal("no coordination connection")
	}
	return coord.conn.PgConn().PID()
}

func TestSlotCountOverride(t *testing.T) {
	t.Setenv(EnvSlots, "3")
	if n := slotCount(t.Context(), nil); n != 3 {
		t.Errorf("slotCount = %d", n)
	}
}

// A process that frees its slot between tests must not grab it straight back while another
// process waits for it (the waiter would otherwise only get a slot once a whole package ends).
func TestSlotWaitersAreServedBeforeRetakes(t *testing.T) {
	admin, super := adminConn(t)
	t.Setenv(EnvSlots, "1")
	saved := slotClass
	slotClass = "lifeholder.dbtest.slot.test." + uuid.NewString()
	t.Cleanup(func() { slotClass = saved })
	resetCoord(t)

	// This process holds the only slot.
	var holder *coordConn
	if err := withCoord(t.Context(), super, func(c *coordConn) error {
		ok, err := c.takeSlot(t.Context(), 0)
		if !ok {
			t.Fatal("no slot for the first process")
		}
		holder = c
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Another process queues for it.
	other, err := pgx.Connect(t.Context(), withDB(super, "postgres", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := other.Exec(context.Background(), "SELECT pg_advisory_lock(hashtext($1), 0)", slotClass)
		got <- err
	}()
	waitFor(t, func() bool {
		var n int
		if err := admin.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'
			AND NOT granted AND classid::int = hashtext($1) AND pid = $2`, slotClass, other.PgConn().PID()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	})

	// The test ends and the next one starts at once: the waiter gets the slot, the retake waits.
	releaseSlot(holder)
	if err := <-got; err != nil {
		t.Fatalf("waiter: %v", err)
	}
	if err := withCoord(t.Context(), super, func(c *coordConn) error {
		ok, err := c.takeSlot(t.Context(), 0)
		if ok {
			t.Error("slot retaken while another process had queued for it")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(t.Context(), "SELECT pg_advisory_unlock(hashtext($1), 0)", slotClass); err != nil {
		t.Fatal(err)
	}
	if err := withCoord(t.Context(), super, func(c *coordConn) error {
		ok, err := c.takeSlot(t.Context(), 0)
		if !ok {
			t.Error("free slot not taken")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	releaseSlot(coordNow(t))
}

// Losing the coordination connection loses its leases; the next use of the template leases it
// again, and a release left over from the old connection does not touch the new slot count.
func TestLeaseAndSlotSurviveCoordReconnect(t *testing.T) {
	admin, _ := adminConn(t)
	resetCoord(t)
	New(t) // leases the template and takes a slot (released at cleanup)
	before := coordNow(t)
	tmpl := ""
	for k := range before.leased {
		tmpl = k
	}
	if tmpl == "" {
		t.Fatal("no template leased")
	}
	leaseHeld := func(pid uint32) bool {
		var n int
		if err := admin.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted
			AND classid::int = hashtext($1) AND objid::int = hashtext($2) AND pid = $3`, leaseClass, tmpl, pid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	_ = before.conn.Close(context.Background()) // the server restarted, say
	New(t)
	after := coordNow(t)
	if after == before {
		t.Fatal("coordination connection not replaced")
	}
	if !leaseHeld(after.conn.PgConn().PID()) {
		t.Error("template not leased again on the new connection")
	}
	releaseSlot(before) // the first New's cleanup, run early
	if after.slot < 0 || after.refs != 1 {
		t.Errorf("stale release changed the new slot: slot=%d refs=%d", after.slot, after.refs)
	}
}

func coordNow(t *testing.T) *coordConn {
	t.Helper()
	coordMu.Lock()
	defer coordMu.Unlock()
	if coord == nil {
		t.Fatal("no coordination connection")
	}
	return coord
}

// resetCoord starts the test on a fresh coordination connection and closes it afterwards, so the
// test's slot count and locks do not leak into other tests of the package.
func resetCoord(t *testing.T) {
	t.Helper()
	drop := func() {
		coordMu.Lock()
		defer coordMu.Unlock()
		if coord != nil {
			_ = coord.conn.Close(context.Background())
			coord = nil
		}
	}
	drop()
	t.Cleanup(drop)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in 30s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
