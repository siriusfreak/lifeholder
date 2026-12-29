package dbtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// EnvURL names the superuser DSN of the test container (make test-db-up). It is only used to
// create and drop databases; tests run as lifeholder_app.
const EnvURL = "LIFEHOLDER_TEST_DATABASE_URL"

// Role passwords of the test container; override when pointing at another server.
var rolePasswords = map[string]string{
	"lifeholder_owner":  envOr("LIFEHOLDER_TEST_OWNER_PASSWORD", "owner"),
	"lifeholder_app":    envOr("LIFEHOLDER_TEST_APP_PASSWORD", "app"),
	"lifeholder_system": envOr("LIFEHOLDER_TEST_SYSTEM_PASSWORD", "system"),
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// DB is a fresh database cloned from the migrated template. It embeds *db.Pools, so it is a db.DB
// (InScope/AsSystem) exactly as production code sees it.
type DB struct {
	*db.Pools
	Name      string
	AppDSN    string
	OwnerDSN  string
	SystemDSN string
}

// Option adjusts New.
type Option func(*options)

type options struct {
	sources []db.Source
}

// DefaultSources are the migration sources a template is migrated with unless an Option says
// otherwise: the core ledger (CoreLedger: compiled in, named by EnvCoreLedger or the checkout's),
// none when there is no core ledger (New then fails, naming the ways to provide one). The units'
// ledgers join with Sources (plugintest.Database).
func DefaultSources() []db.Source {
	src, err := CoreLedger()
	if err != nil {
		return nil
	}
	return []db.Source{src}
}

// WithMigrations replaces the core ledger's files, e.g. to test a migration in isolation or to
// start from an older release's schema. Other sources stay.
func WithMigrations(fsys fs.FS) Option {
	return func(o *options) {
		for i := range o.sources {
			if o.sources[i].Name == db.CoreSourceName {
				o.sources[i] = db.CoreSource(fsys)
				return
			}
		}
		o.sources = append(o.sources, db.CoreSource(fsys))
	}
}

// Sources replaces the whole set of migration sources, the core included (CoreSource), e.g.
// to add a fake pack or plugin ledger. The template is keyed by all of them.
func Sources(sources ...db.Source) Option {
	return func(o *options) { o.sources = slices.Clone(sources) }
}

var templates sync.Map // template name -> *sync.Once-guarded result

type templateResult struct {
	once sync.Once
	err  error
}

// New returns a per-test database or skips the test when EnvURL is unset.
func New(t testing.TB, opts ...Option) *DB {
	t.Helper()
	super := os.Getenv(EnvURL)
	if super == "" {
		t.Skip(EnvURL + " is not set (make test-db-up)")
	}
	o := options{sources: DefaultSources()}
	for _, opt := range opts {
		opt(&o)
	}
	if !slices.ContainsFunc(o.sources, func(s db.Source) bool { return s.Name == db.CoreSourceName }) {
		if _, err := CoreLedger(); err != nil {
			t.Fatal(err)
		}
		t.Fatal("dbtest: the sources name no core ledger (dbtest.Sources without dbtest.CoreSource)")
	}
	acquireSlot(t, super)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Admin work happens on the maintenance database: CREATE DATABASE ... TEMPLATE fails while
	// anyone (including us) is connected to the source.
	admin, err := connectAdmin(ctx, super)
	if err != nil {
		t.Fatalf("dbtest: connect admin: %v", err)
	}
	defer admin.Close(context.Background())

	name := "lh_t_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	if err := cloneTemplate(ctx, admin, super, dbName(super), name, o.sources); err != nil {
		t.Fatalf("dbtest: create %s: %v", name, err)
	}
	t.Cleanup(func() { dropDB(t, super, name) })

	d := &DB{
		Name:      name,
		AppDSN:    withDB(super, name, "lifeholder_app", rolePasswords["lifeholder_app"]),
		OwnerDSN:  withDB(super, name, "lifeholder_owner", rolePasswords["lifeholder_owner"]),
		SystemDSN: withDB(super, name, "lifeholder_system", rolePasswords["lifeholder_system"]),
	}
	pools, err := retryBusy(ctx, func() (*db.Pools, error) {
		return db.Open(ctx, d.AppDSN, d.SystemDSN, slog.New(slog.NewTextHandler(io.Discard, nil)), db.Options{AppMaxConns: appConns, SystemMaxConns: systemConns})
	})
	if err != nil {
		t.Fatalf("dbtest: open pools: %v", err)
	}
	t.Cleanup(pools.Close)
	d.Pools = pools
	if err := warmPool(ctx, pools.App(), appConns); err != nil {
		t.Fatalf("dbtest: fill app pool: %v", err)
	}
	if err := warmPool(ctx, pools.System(), systemConns); err != nil {
		t.Fatalf("dbtest: fill system pool: %v", err)
	}
	return d
}

// Pool sizes of New. warmPool opens all of them up front, where a full server is retried, so a
// test never meets "too many clients" in the middle (pgxpool otherwise dials lazily, on the
// first SeedHousehold or the first concurrent InScope).
const appConns, systemConns = 4, 2

func warmPool(ctx context.Context, pool *pgxpool.Pool, n int) error {
	conns := make([]*pgxpool.Conn, 0, n)
	defer func() {
		for _, c := range conns {
			c.Release()
		}
	}()
	for range n {
		c, err := retryBusy(ctx, func() (*pgxpool.Conn, error) { return pool.Acquire(ctx) })
		if err != nil {
			return err
		}
		conns = append(conns, c)
	}
	return nil
}

// cloneTemplate creates database name from the migrated template of sources. Another process that
// does not lease its templates (an older checkout sharing the test server) may still drop the
// template between our build and the clone; the clone then sees 3D000 and rebuilds it.
func cloneTemplate(ctx context.Context, admin *pgx.Conn, super, source, name string, sources []db.Source) error {
	var err error
	for range 3 {
		var tmpl string
		tmpl, err = ensureTemplate(ctx, admin, super, source, sources)
		if err != nil {
			return fmt.Errorf("template: %w", err)
		}
		if err = createDB(ctx, admin, name, tmpl); !isCode(err, "3D000") {
			return err
		}
		forgetTemplate(tmpl)
	}
	return err
}

// ensureTemplate creates (once per content hash, across processes) a database cloned from the
// db-init'ed source database and migrated as the owner. The hash covers every source (its name,
// ledger, order constraints, adopted versions and goose files), the River schema version this
// binary applies and the post-migration grants, so editing a migration, adding a ledger or
// upgrading River produces a new template instead of reusing a stale one.
//
// Several checkouts with different migrations share one test server, so each process leases the
// templates it uses (leaseTemplate) before checking for them; dropStaleTemplates never drops a
// leased template.
func ensureTemplate(ctx context.Context, admin *pgx.Conn, super, source string, sources []db.Source) (string, error) {
	sum, err := hashSources(sources)
	if err != nil {
		return "", err
	}
	name := templatePrefix + sum[:16]
	// Lease on every use, not only before the build: a no-op while the lease is held, and after a
	// lost coordination connection (which took the lease with it) it leases again.
	if err := leaseTemplate(ctx, super, name); err != nil {
		return name, err
	}
	v, _ := templates.LoadOrStore(name, &templateResult{})
	res := v.(*templateResult)
	res.once.Do(func() {
		res.err = buildTemplate(ctx, admin, super, source, name, sources)
	})
	if res.err != nil {
		// A failed build (timeout under load, a lost lease connection) is retried by the next test
		// instead of failing every remaining test of the package.
		templates.CompareAndDelete(name, res)
	}
	return name, res.err
}

func forgetTemplate(name string) {
	if v, ok := templates.Load(name); ok {
		templates.CompareAndDelete(name, v)
	}
}

// Template leases are shared advisory locks in their own key space (the two-int4 form), held for
// the life of the test process on the coordination connection (coord.go). Postgres releases them
// when the process exits or crashes, so a lease never outlives its user.
const leaseClass = "lifeholder.dbtest.template"

func leaseTemplate(ctx context.Context, super, name string) error {
	return withCoord(ctx, super, func(c *coordConn) error {
		if c.leased[name] {
			return nil
		}
		// Blocks only while another process holds the exclusive lock to drop this very template;
		// it then finds the template gone and rebuilds it.
		if _, err := c.conn.Exec(ctx, "SELECT pg_advisory_lock_shared(hashtext($1), hashtext($2))", leaseClass, name); err != nil {
			return fmt.Errorf("lease %s: %w", name, err)
		}
		c.leased[name] = true
		return nil
	})
}

func buildTemplate(ctx context.Context, admin *pgx.Conn, super, source, name string, sources []db.Source) error {
	// go test runs packages as separate processes; an advisory lock serialises template builds.
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1))", name); err != nil {
		return err
	}
	defer admin.Exec(context.Background(), "SELECT pg_advisory_unlock(hashtext($1))", name) //nolint:errcheck

	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		touchTemplate(ctx, admin, name)
		return nil
	}
	building := name + "_build"
	if _, err := admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", pgx.Identifier{building}.Sanitize())); err != nil {
		return err
	}
	if err := createDB(ctx, admin, building, source); err != nil {
		return err
	}
	ownerDSN := withDB(super, building, "lifeholder_owner", rolePasswords["lifeholder_owner"])
	if err := db.MigrateSources(ctx, ownerDSN, sources, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		return fmt.Errorf("migrate template: %w", err)
	}
	// Rename only after a complete migration so a crashed build is never cloned.
	if _, err := admin.Exec(ctx, fmt.Sprintf("ALTER DATABASE %s RENAME TO %s",
		pgx.Identifier{building}.Sanitize(), pgx.Identifier{name}.Sanitize())); err != nil {
		return err
	}
	touchTemplate(ctx, admin, name)
	dropStaleTemplates(ctx, admin, `lh\_tmpl\_%`, name, time.Now().Add(-staleAfter))
	return nil
}

// templatePrefix names migrated templates; the rest of the name is the content hash.
const templatePrefix = "lh_tmpl_"

// staleAfter keeps an unleased template around for a while, so two checkouts whose test runs
// alternate do not rebuild each other's template every time.
const staleAfter = 6 * time.Hour

// touchTemplate records the last use as the database comment (unix seconds). Best effort.
func touchTemplate(ctx context.Context, admin *pgx.Conn, name string) {
	_, _ = admin.Exec(ctx, fmt.Sprintf("COMMENT ON DATABASE %s IS '%d'", pgx.Identifier{name}.Sanitize(), time.Now().Unix()))
}

// dropStaleTemplates removes templates of other schema versions so the long-lived test container
// does not collect one database per migration edit. A template is dropped only when no live
// process leases it (the exclusive lock is free) and its last-use comment is older than cutoff;
// leftover "_build" databases of crashed builds go when their build lock is free. Best effort.
//
// A template without a last-use comment was built by older dbtest code, which never leases: its
// users cannot be seen, so it is left alone (that code cleans up after itself on its own builds).
func dropStaleTemplates(ctx context.Context, admin *pgx.Conn, like, keep string, cutoff time.Time) {
	rows, err := admin.Query(ctx, `SELECT datname, COALESCE(shobj_description(oid, 'pg_database'), '')
		FROM pg_database WHERE datname LIKE $1 AND datname <> $2 AND datname <> $2 || '_build'`, like, keep)
	if err != nil {
		return
	}
	type tmpl struct{ name, comment string }
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tmpl, error) {
		var x tmpl
		err := r.Scan(&x.name, &x.comment)
		return x, err
	})
	if err != nil {
		return
	}
	for _, x := range list {
		if base, ok := strings.CutSuffix(x.name, "_build"); ok {
			dropIfLocked(ctx, admin, x.name, "SELECT pg_try_advisory_lock(hashtext($1))", "SELECT pg_advisory_unlock(hashtext($1))", base)
			continue
		}
		if last := lastUse(x.comment); last.IsZero() || last.After(cutoff) {
			continue
		}
		dropIfLocked(ctx, admin, x.name, "SELECT pg_try_advisory_lock(hashtext($1), hashtext($2))",
			"SELECT pg_advisory_unlock(hashtext($1), hashtext($2))", leaseClass, x.name)
	}
}

func dropIfLocked(ctx context.Context, admin *pgx.Conn, name, lock, unlock string, args ...any) {
	var ok bool
	if err := admin.QueryRow(ctx, lock, args...).Scan(&ok); err != nil || !ok {
		return
	}
	defer admin.Exec(context.Background(), unlock, args...) //nolint:errcheck
	_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize())
}

// lastUse parses touchTemplate's comment; zero when there is none (a template of older code).
func lastUse(comment string) time.Time {
	sec, err := strconv.ParseInt(strings.TrimSpace(comment), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// connectAdmin connects as the superuser to the maintenance database.
func connectAdmin(ctx context.Context, super string) (*pgx.Conn, error) {
	return retryBusy(ctx, func() (*pgx.Conn, error) { return pgx.Connect(ctx, withDB(super, "postgres", "", "")) })
}

// retryBusy retries fn while the server refuses connections for being full (53300) or starting
// up (57P03). Every checkout's `go test ./...` runs a process per package against the one shared
// test server, so a burst of package starts can briefly exhaust max_connections; waiting for
// another test's cleanup beats failing the test. Gives up at the caller's deadline.
func retryBusy[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	for delay := 100 * time.Millisecond; ; delay = min(2*delay, 2*time.Second) {
		v, err := fn()
		if err == nil || !(isCode(err, "53300") || isCode(err, "57P03")) {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, fmt.Errorf("%w (gave up: %w)", err, ctx.Err())
		case <-time.After(delay):
		}
	}
}

func isCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func createDB(ctx context.Context, admin *pgx.Conn, name, template string) error {
	// OWNER matters: the owner role owns schema public through pg_database_owner (see docs/development.md, Tests).
	stmt := fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s OWNER lifeholder_owner",
		pgx.Identifier{name}.Sanitize(), pgx.Identifier{template}.Sanitize())
	for delay := 50 * time.Millisecond; ; delay = min(2*delay, time.Second) {
		_, err := admin.Exec(ctx, stmt)
		// 55006: source database is being accessed by other users (a lingering connection that is
		// about to close, or a build connected to it). Under load that can take a while, so retry
		// until the caller's deadline rather than a fixed count.
		if err == nil || !isCode(err, "55006") {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (gave up: %w)", err, ctx.Err())
		case <-time.After(delay):
		}
	}
}

// hashSources is the template key of a set of sources: River's schema version, the grants, and
// per source in run order its name, ledger table, After, RequiresCore and Adopt (they change what
// the runner does) and its goose files. Owns only feeds checks and is left out.
func hashSources(sources []db.Source) (string, error) {
	ordered, err := db.OrderSources(sources)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	riverVersion, err := db.RiverSchemaVersion()
	if err != nil {
		return "", err
	}
	fmt.Fprintf(h, "river\x00%d\x00grants\x00%s\x00", riverVersion, db.GrantsFingerprint())
	for _, s := range ordered {
		fmt.Fprintf(h, "source\x00%s\x00%s\x00%q\x00%d\x00%v\x00", s.Name, s.Table, slices.Sorted(slices.Values(s.After)), s.RequiresCore, slices.Sorted(slices.Values(s.Adopt)))
		if err := hashFiles(h, s.FS); err != nil {
			return "", fmt.Errorf("source %s: %w", s.Name, err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashFiles writes every *.sql file of fsys (name, length, content) in name order.
func hashFiles(h io.Writer, fsys fs.FS) error {
	var names []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".sql") {
			names = append(names, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, n := range names {
		b, err := fs.ReadFile(fsys, n)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", n, len(b))
		if _, err := h.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func dbName(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || strings.TrimPrefix(u.Path, "/") == "" {
		return "lifeholder"
	}
	return strings.TrimPrefix(u.Path, "/")
}

// withDB rewrites a URL DSN to another database and, when user is set, another role.
func withDB(dsn, name, user, password string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = "/" + name
	if user != "" {
		u.User = url.UserPassword(user, password)
	}
	return u.String()
}

// Unmigrated is a fresh database cloned from the db-init'ed source, with no River or goose schema:
// for tests of db.Migrate itself.
type Unmigrated struct {
	Name     string
	OwnerDSN string
	AppDSN   string
	// SuperDSN connects to this database as the test server's superuser, for what only a
	// superuser may set up around a migration (an event trigger that records DDL). Never for
	// the statements under test.
	SuperDSN string
}

// NewUnmigrated creates an empty database (dropped at cleanup) or skips when EnvURL is unset.
func NewUnmigrated(t testing.TB) Unmigrated {
	t.Helper()
	super := os.Getenv(EnvURL)
	if super == "" {
		t.Skip(EnvURL + " is not set (make test-db-up)")
	}
	acquireSlot(t, super)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := connectAdmin(ctx, super)
	if err != nil {
		t.Fatalf("dbtest: connect admin: %v", err)
	}
	defer admin.Close(context.Background())
	name := "lh_e_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	if err := createDB(ctx, admin, name, dbName(super)); err != nil {
		t.Fatalf("dbtest: create %s: %v", name, err)
	}
	t.Cleanup(func() { dropDB(t, super, name) })
	return Unmigrated{
		Name:     name,
		OwnerDSN: withDB(super, name, "lifeholder_owner", rolePasswords["lifeholder_owner"]),
		AppDSN:   withDB(super, name, "lifeholder_app", rolePasswords["lifeholder_app"]),
		SuperDSN: withDB(super, name, "", ""),
	}
}

func dropDB(t testing.TB, super, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := connectAdmin(ctx, super)
	if err != nil {
		t.Logf("dbtest: cleanup connect: %v", err)
		return
	}
	defer c.Close(ctx)
	if _, err := c.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", pgx.Identifier{name}.Sanitize())); err != nil {
		t.Logf("dbtest: drop %s: %v", name, err)
	}
}

// Household is a seeded household with two members.
type Household struct {
	ID   uuid.UUID
	A, B scope.Scope
}

// SeedHousehold inserts a household with users A and B (via the system role, as the identity
// module's first-login binding does) and returns their scopes. Both store locale ru: the module
// tests were written against the Russian texts, and the users.locale default is en.
func (d *DB) SeedHousehold(t testing.TB) Household {
	t.Helper()
	id, members := d.seedMembers(t, 2, "ru")
	return Household{ID: id, A: members[0], B: members[1]}
}

// MaxSeedPersons bounds SeedHouseholdN's adults and children each.
const MaxSeedPersons = 20

// HouseholdN is a seeded household of any size (ADR 0008 §9).
type HouseholdN struct {
	ID uuid.UUID
	// Adults are the members with a login, in order; Adults[0] has the owner role, the others
	// are members. Their display names are "A", "B", "C", ...
	Adults []scope.Scope
	// AdultPersons are the household_persons rows of Adults, by index; nil while the schema has
	// no household_persons table.
	AdultPersons []uuid.UUID
	// Children are the household_persons rows of the children (no login), "Child 1", ...
	Children []uuid.UUID
}

// Owner is the member with the owner role.
func (h HouseholdN) Owner() scope.Scope { return h.Adults[0] }

// Others are the adults other than s, in order: the members a quorum, a settlement or a
// visibility rule of s's has to consider.
func (h HouseholdN) Others(s scope.Scope) []scope.Scope {
	var out []scope.Scope
	for _, a := range h.Adults {
		if a.UserID != s.UserID {
			out = append(out, a)
		}
	}
	return out
}

// SeedHouseholdN inserts a household with adults members with a login (1 to MaxSeedPersons; the
// first has the owner role) and children persons without one (0 to MaxSeedPersons), for the
// one-, two- and three-member suites of the household features. The users get the column
// defaults, locale included (en), unlike SeedHousehold's ru; SeedHousehold stays the N = 2 case
// of the older tests.
//
// Persons (ADR 0008 §1) exist from the release that adds household_persons on: when the table is
// there, every adult gets an adult person bound to their login, written in their own scope, and
// every child a child person written in the owner's scope. Children need that table; asking for
// them on an older schema fails the test.
func (d *DB) SeedHouseholdN(t testing.TB, adults, children int) HouseholdN {
	t.Helper()
	if adults < 1 || adults > MaxSeedPersons || children < 0 || children > MaxSeedPersons {
		t.Fatalf("dbtest: SeedHouseholdN(%d, %d): 1 to %d adults and 0 to %d children", adults, children, MaxSeedPersons, MaxSeedPersons)
	}
	ctx := context.Background()
	id, members := d.seedMembers(t, adults, "")
	h := HouseholdN{ID: id, Adults: members}
	var persons bool
	if err := d.AsSystem(ctx, "dbtest seed", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT to_regclass('public.household_persons') IS NOT NULL`).Scan(&persons)
	}); err != nil {
		t.Fatalf("dbtest: seed household: %v", err)
	}
	if !persons {
		if children > 0 {
			t.Fatalf("dbtest: SeedHouseholdN with %d children: children are household_persons rows, and this schema has no household_persons table", children)
		}
		return h
	}
	addPerson := func(s scope.Scope, user *uuid.UUID, kind, name string) uuid.UUID {
		t.Helper()
		var pid uuid.UUID
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO household_persons (owner_id, household_id, user_id, kind, display_name)
				VALUES ($1, $2, $3, $4, $5) RETURNING id`, s.UserID, s.HouseholdID, user, kind, name).Scan(&pid)
		}); err != nil {
			t.Fatalf("dbtest: seed %s person %q: %v", kind, name, err)
		}
		return pid
	}
	for i, m := range members {
		h.AdultPersons = append(h.AdultPersons, addPerson(m, &m.UserID, "adult", memberName(i)))
	}
	for i := range children {
		h.Children = append(h.Children, addPerson(h.Owner(), nil, "child", fmt.Sprintf("Child %d", i+1)))
	}
	return h
}

func memberName(i int) string { return string(rune('A' + i)) }

// seedMembers inserts a household and n users through the system role, the first as owner, the
// rest as members, each with locale (the column default when empty), and returns their scopes.
func (d *DB) seedMembers(t testing.TB, n int, locale string) (uuid.UUID, []scope.Scope) {
	t.Helper()
	ctx := context.Background()
	hh := uuid.New()
	members := make([]scope.Scope, n)
	err := d.AsSystem(ctx, "dbtest seed", func(tx pgx.Tx) error {
		// From the contract release on (T10) a household's country and zone are NOT NULL: the seed
		// writes what an installation without settings fills in (identity.FallbackDefaults). An older
		// schema keeps them empty, as identity's start left them before it filled them.
		var contracted bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'households'::regclass
			AND attname = 'country' AND attnotnull)`).Scan(&contracted); err != nil {
			return err
		}
		insert := `INSERT INTO households (id, name) VALUES ($1, 'test household')`
		if contracted {
			insert = `INSERT INTO households (id, name, country, timezone) VALUES ($1, 'test household', 'DE', 'Europe/Berlin')`
		}
		if _, err := tx.Exec(ctx, insert, hh); err != nil {
			return err
		}
		for i := range members {
			id := uuid.New()
			members[i] = scope.Scope{UserID: id, HouseholdID: hh}
			role := "member"
			if i == 0 {
				role = "owner"
			}
			email := fmt.Sprintf("%s@example.test", id)
			var err error
			if locale == "" {
				_, err = tx.Exec(ctx, `INSERT INTO users (id, household_id, email, display_name, role) VALUES ($1, $2, $3, $4, $5)`,
					id, hh, email, memberName(i), role)
			} else {
				_, err = tx.Exec(ctx, `INSERT INTO users (id, household_id, email, display_name, role, locale) VALUES ($1, $2, $3, $4, $5, $6)`,
					id, hh, email, memberName(i), role, locale)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("dbtest: seed household: %v", err)
	}
	return hh, members
}

// Unscoped runs fn in an app-pool transaction without any scope, the way a forgotten InScope
// would. RLS must make it see nothing.
func (d *DB) Unscoped(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, d.App(), fn)
}

// AppPool exposes the app pool for platform tests (River drivers, LISTEN). Module tests use InScope.
func (d *DB) AppPool() *pgxpool.Pool { return d.App() }
