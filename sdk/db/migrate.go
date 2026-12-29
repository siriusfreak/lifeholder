package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// migrateLockKey is the session advisory lock held for the whole Migrate run. River's migrator
// takes no lock of its own and runs each version in its own transaction, so two pods starting
// together would both try to CREATE its tables and all but one would crash on a duplicate
// pg_class row. Goose's own session locker uses a different key and still applies inside.
const migrateLockKey int64 = 0x6c69666568_01 // "lifeh" + 1

// grantsSQL runs after every migration, as the owner, so it also converges databases migrated by
// an older binary:
//   - migration bookkeeping is read-only for app and system: a role that could delete a ledger
//     row would make the next start re-run (or skip) migrations, including the RLS ones. Every
//     ledger table (goose_db_version and the goose_<kind>_<id>_version of packs and plugins,
//     IsLedgerTable) and River's river_migration are matched by name, so a new ledger is covered
//     the moment its source creates it;
//   - the system role (no default table privileges, §9.1) needs DML on River's job tables, because
//     fan-out inserts jobs on the system transaction; River adds tables in new versions, so this is
//     granted by pattern rather than listed.
//
// On a database whose only ledger is the core's this grants and revokes exactly what the
// single-ledger binary did.
const grantsSQL = `
DO $$
DECLARE t text;
BEGIN
    FOR t IN SELECT c.relname FROM pg_class c
              WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p')
                AND (c.relname LIKE 'goose\_%\_version' OR c.relname = 'river_migration')
              ORDER BY c.relname
    LOOP
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON %I FROM lifeholder_app, lifeholder_system', t);
        EXECUTE format('GRANT SELECT ON %I TO lifeholder_app, lifeholder_system', t);
    END LOOP;
    FOR t IN SELECT c.relname FROM pg_class c
              WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p')
                AND c.relname LIKE 'river\_%' AND c.relname <> 'river_migration'
              ORDER BY c.relname
    LOOP
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %I TO lifeholder_system', t);
    END LOOP;
END
$$;`

// Migrate brings the core schema up to date: MigrateSources with the core ledger alone over
// migrations (migrations.FS in the binary). It keeps the signature of the single-ledger binary,
// so the composition root does not change until units supply sources of their own.
func Migrate(ctx context.Context, ownerDSN string, migrations fs.FS, logger *slog.Logger) error {
	return MigrateSources(ctx, ownerDSN, []Source{CoreSource(migrations)}, logger)
}

// MigrateSources brings the schema up to date as the owner role (ADR 0003 §1): River's tables
// first (module migrations may reference them, and the River client must not start on an old
// schema), then every source's ledger in OrderSources order, then the bookkeeping grants.
//
// Each ledger runs goose with its own table and out-of-order allowed, so a database missing an
// older version still gets it (TestMigrateAppliesOlderMissingVersions); new versions must still
// go above the newest merged one of their ledger (migrations/README.md, enforced by
// internal/archtest and migtest.CheckLedger), because an out-of-order file runs last here and in
// version order on a fresh database. A source with Adopt first records the versions the core
// ledger already applied (adopt), so a moved file never runs twice. One advisory lock covers all
// of it, so concurrent starts (two replicas, a rollout surge) wait for each other instead of
// racing.
//
// The sources are checked before connecting: a missing core, a bad After or a RequiresCore this
// binary lacks stops the start with nothing changed. On a database migrated by the single-ledger
// binary, MigrateSources with the core alone executes no DDL: no file is pending, no table is
// created and nothing is adopted; only the grants are applied again.
func MigrateSources(ctx context.Context, ownerDSN string, sources []Source, logger *slog.Logger) error {
	ordered, err := OrderSources(sources)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	pool, err := pgxpool.New(ctx, ownerDSN)
	if err != nil {
		return fmt.Errorf("migrate: connect: %w", err)
	}
	defer pool.Close()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("migrate: acquire lock connection: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrateLockKey); err != nil {
		return fmt.Errorf("migrate: lock: %w", err)
	}
	defer func() {
		// A failed unlock is harmless: the lock is session-level and dies with the connection,
		// which is closed with the pool right after.
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrateLockKey)
	}()

	rm, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Logger: logger})
	if err != nil {
		return fmt.Errorf("migrate: river: %w", err)
	}
	res, err := rm.Migrate(ctx, rivermigrate.DirectionUp, nil)
	if err != nil {
		return fmt.Errorf("migrate: river up: %w", err)
	}
	for _, v := range res.Versions {
		logger.InfoContext(ctx, "river migration applied", "version", v.Version)
	}

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("migrate: locker: %w", err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	for _, s := range ordered {
		if err := migrateSource(ctx, sqlDB, locker, s, logger); err != nil {
			return fmt.Errorf("migrate: %s: %w", s.Name, err)
		}
	}

	if _, err := conn.Exec(ctx, grantsSQL); err != nil {
		return fmt.Errorf("migrate: bookkeeping grants: %w", err)
	}
	return nil
}

// migrateSource runs one ledger: adopt, then goose up on the source's own table. A source without
// files is skipped and gets no ledger table.
func migrateSource(ctx context.Context, sqlDB *sql.DB, locker lock.SessionLocker, s Source, logger *slog.Logger) error {
	versions, err := Versions(s.FS)
	if err != nil {
		return err
	}
	if len(versions) == 0 {
		return nil
	}
	start := time.Now()
	if len(s.Adopt) > 0 {
		n, err := adopt(ctx, sqlDB, s)
		if err != nil {
			return fmt.Errorf("adopt: %w", err)
		}
		if n > 0 {
			logger.InfoContext(ctx, "migrations adopted from the core ledger", "ledger", s.Name, "table", s.Table, "versions", n)
		}
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, s.FS,
		goose.WithTableName(s.Table),
		goose.WithAllowOutofOrder(true),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("goose: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("goose up: %w", err)
	}
	for _, r := range results {
		logger.InfoContext(ctx, "migration applied", "ledger", s.Name, "source", r.Source.Path, "duration_ms", r.Duration.Milliseconds())
	}
	if len(results) > 0 {
		logger.InfoContext(ctx, "ledger migrated", "ledger", s.Name, "applied", len(results), "duration_ms", time.Since(start).Milliseconds())
	}
	return nil
}

// adopt records in s's ledger every version of s.Adopt that the core ledger has applied (ADR 0003
// §4), in one transaction, before s's provider runs. It is idempotent: a version already in s's
// ledger is skipped, so the next start adopts nothing. The core rows stay, so an older image rolled
// back onto this database still finds its files applied. The ledger table is made through goose's
// own store (with goose's zero row) when it does not exist yet, so its shape is goose's. On a fresh
// database the core ledger has none of these versions and the files simply run in s's ledger.
func adopt(ctx context.Context, sqlDB *sql.DB, s Source) (int64, error) {
	store, err := database.NewStore(database.DialectPostgres, s.Table)
	if err != nil {
		return 0, err
	}
	ext, ok := store.(database.StoreExtender)
	if !ok {
		return 0, fmt.Errorf("goose store for %s cannot check its table", s.Table)
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	exists, err := ext.TableExists(ctx, tx)
	if err != nil {
		return 0, err
	}
	if !exists {
		if err := store.CreateVersionTable(ctx, tx); err != nil {
			return 0, fmt.Errorf("create %s: %w", s.Table, err)
		}
		if err := store.Insert(ctx, tx, database.InsertRequest{Version: 0}); err != nil {
			return 0, fmt.Errorf("zero version of %s: %w", s.Table, err)
		}
	}
	table := pgx.Identifier{s.Table}.Sanitize()
	res, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (version_id, is_applied)
		SELECT c.version_id, true
		  FROM `+pgx.Identifier{CoreLedgerTable}.Sanitize()+` c
		 WHERE c.version_id = ANY ($1)
		   AND c.is_applied
		   AND NOT EXISTS (SELECT 1 FROM `+table+` p WHERE p.version_id = c.version_id)
		 GROUP BY c.version_id
		 ORDER BY c.version_id`, s.Adopt)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// RiverSchemaVersion is the newest River migration version this binary applies. Test templates
// include it in their cache key so a River upgrade never reuses a template built on an older
// River schema.
func RiverSchemaVersion() (int, error) {
	rm, err := rivermigrate.New(riverpgxv5.New(nil), nil)
	if err != nil {
		return 0, err
	}
	all := rm.AllVersions()
	if len(all) == 0 {
		return 0, nil
	}
	return all[len(all)-1].Version, nil
}

// GrantsFingerprint identifies the post-migration grants, for test template cache keys.
func GrantsFingerprint() string { return grantsSQL }
