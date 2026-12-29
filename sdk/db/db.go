package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is what modules receive. There is deliberately no way to get a raw pool or an unscoped
// transaction from it: every user-data statement runs under RLS with the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Scoped is the narrowest port: scoped transactions only. Most modules need nothing else.
type Scoped interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ErrUnsafeRole is returned when the app DSN connects as a role that can ignore row-level
// security: a superuser, a BYPASSRLS role, a member of one, or the schema/database owner (an owner
// can ALTER TABLE ... NO FORCE ROW LEVEL SECURITY).
var ErrUnsafeRole = errors.New("db: app role is superuser, bypasses RLS or owns the schema")

// ErrNoReason is returned by AsSystem without a reason; the reason is the audit trail.
var ErrNoReason = errors.New("db: AsSystem needs a reason")

// Pools holds the app pool (RLS enforced) and the small system pool (BYPASSRLS).
type Pools struct {
	app      *pgxpool.Pool
	system   *pgxpool.Pool
	logger   *slog.Logger
	onSystem func(reason string)
}

var _ DB = (*Pools)(nil)

// Options tune pool sizes; zero values pick defaults.
type Options struct {
	AppMaxConns    int32
	SystemMaxConns int32
	// OnSystem is called with the reason of every AsSystem use (a metric counter in production).
	OnSystem func(reason string)
}

// Open connects both pools and refuses to continue if the app role could bypass RLS.
func Open(ctx context.Context, appDSN, systemDSN string, logger *slog.Logger, opts Options) (*Pools, error) {
	app, err := newPool(ctx, appDSN, cmpOr(opts.AppMaxConns, 20))
	if err != nil {
		return nil, fmt.Errorf("db: app pool: %w", err)
	}
	if err := CheckAppRole(ctx, app); err != nil {
		app.Close()
		return nil, err
	}
	system, err := newPool(ctx, systemDSN, cmpOr(opts.SystemMaxConns, 2))
	if err != nil {
		app.Close()
		return nil, fmt.Errorf("db: system pool: %w", err)
	}
	return &Pools{app: app, system: system, logger: logger, onSystem: opts.OnSystem}, nil
}

func cmpOr(v, def int32) int32 {
	if v > 0 {
		return v
	}
	return def
}

func newPool(ctx context.Context, dsn string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = maxConns
	cfg.MaxConnIdleTime = 5 * time.Minute
	// No JIT: the app's queries are short reads of a household's few thousand rows, and a plan
	// whose estimate crosses jit_above_cost (a correlated subquery is enough) spent 1.8 s compiling
	// on the production CPU for a 110 ms query. A session setting, so a DSN or the database
	// configuration cannot turn it back on for these pools.
	cfg.ConnConfig.RuntimeParams["jit"] = "off"
	// Defence in depth: InScope only uses transaction-local settings, but any session-level SET a
	// bug introduces must not survive into the next borrower (the other spouse's request).
	cfg.AfterRelease = func(c *pgx.Conn) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := c.Exec(ctx, "RESET ALL")
		return err == nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// Querier is the subset of pgx used by CheckAppRole, so a pool or a conn both fit.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// checkRoleSQL looks at the connected role the way RLS would be defeated, not at its name: the
// DSN strings are not compared, so DATABASE_URL pointing at the owner through another host alias or
// an extra ?sslmode= is still caught.
const checkRoleSQL = `
SELECT r.rolname, r.rolsuper, r.rolbypassrls,
       EXISTS (SELECT 1 FROM pg_roles o
                WHERE o.oid <> r.oid AND (o.rolsuper OR o.rolbypassrls)
                  AND pg_has_role(r.oid, o.oid, 'MEMBER')) AS inherits_bypass,
       pg_has_role(r.oid, (SELECT datdba FROM pg_database WHERE datname = current_database()), 'MEMBER') AS owns_database,
       EXISTS (SELECT 1 FROM pg_class c
                WHERE c.relnamespace = 'public'::regnamespace
                  AND pg_has_role(r.oid, c.relowner, 'MEMBER')) AS owns_tables
  FROM pg_roles r WHERE r.rolname = current_user`

// CheckAppRole fails when the connected role can get around RLS (§9.1): a superuser or BYPASSRLS
// role skips every policy, membership in one inherits that, and the owner of the database or of
// any table can switch FORCE ROW LEVEL SECURITY off.
func CheckAppRole(ctx context.Context, q Querier) error {
	var super, bypass, inherits, ownsDB, ownsTables bool
	var name string
	if err := q.QueryRow(ctx, checkRoleSQL).Scan(&name, &super, &bypass, &inherits, &ownsDB, &ownsTables); err != nil {
		return fmt.Errorf("db: check app role: %w", err)
	}
	if super || bypass || inherits || ownsDB || ownsTables {
		return fmt.Errorf("%w: %s (superuser=%v bypassrls=%v member_of_bypass=%v owns_database=%v owns_tables=%v)",
			ErrUnsafeRole, name, super, bypass, inherits, ownsDB, ownsTables)
	}
	return nil
}

// InScope runs fn in a transaction on the app pool with app.user_id/app.household_id set for this
// transaction only (set_config(..., true) == SET LOCAL, but parameterised).
func (p *Pools) InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error {
	return inScope(ctx, p.app, s, fn)
}

// TxBeginner is satisfied by *pgxpool.Pool and pgx.Tx.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func inScope(ctx context.Context, b TxBeginner, s scope.Scope, fn func(pgx.Tx) error) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, b, func(tx pgx.Tx) error {
		if err := SetScope(ctx, tx, s); err != nil {
			return err
		}
		return fn(tx)
	})
}

// SetScope sets the RLS scope for the rest of tx. Exposed for jobs and tests that already hold a
// transaction (e.g. River's InsertTx path); modules use InScope.
func SetScope(ctx context.Context, tx pgx.Tx, s scope.Scope) error {
	if err := s.Validate(); err != nil {
		return err
	}
	// The writer and run for the change history (§9.55) go with the scope, in the same round trip.
	actor, run, label := history.Settings(ctx)
	_, err := tx.Exec(ctx, `SELECT set_config('app.user_id', $1, true), set_config('app.household_id', $2, true),
		set_config('lh.actor', $3, true), set_config('lh.run_id', $4, true), set_config('lh.run_label', $5, true)`,
		s.UserID.String(), s.HouseholdID.String(), actor, run, label)
	if err != nil {
		return fmt.Errorf("db: set scope: %w", err)
	}
	return nil
}

// AsSystem runs fn on the BYPASSRLS pool. It exists for fan-out (periodic jobs enumerate
// (id, owner_id, household_id) and enqueue scoped jobs) and dispatch bookkeeping; reading content
// here is a review blocker. reason is logged so every use is visible. It is installation-wide: fn
// sees every household, and only the role's grants (no writes on tables with an owner), not RLS,
// keep it from crossing between them.
func (p *Pools) AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error {
	if reason == "" {
		return ErrNoReason
	}
	// Info, not Debug: the reason is the audit trail of every RLS bypass and must survive the
	// production log level.
	p.logger.InfoContext(ctx, "system tx", "reason", reason)
	if p.onSystem != nil {
		p.onSystem(reason)
	}
	return pgx.BeginFunc(ctx, p.system, fn)
}

// ForModule returns the pools as a DB that carries nothing else. Modules get this (or Scoped)
// instead of *Pools, so a type assertion cannot reach the raw BYPASSRLS pool through App/System.
func (p *Pools) ForModule() DB { return moduleDB{p: p} }

// ScopedOnly returns the pools as a Scoped port for modules that never fan out.
func (p *Pools) ScopedOnly() Scoped { return scopedDB{p: p} }

type moduleDB struct{ p *Pools }

func (m moduleDB) InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error {
	return m.p.InScope(ctx, s, fn)
}

func (m moduleDB) AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error {
	return m.p.AsSystem(ctx, reason, fn)
}

type scopedDB struct{ p *Pools }

func (s scopedDB) InScope(ctx context.Context, sc scope.Scope, fn func(pgx.Tx) error) error {
	return s.p.InScope(ctx, sc, fn)
}

// App returns the app pool for platform wiring only (River driver, SSE LISTEN connection,
// tests). Do not hand it to modules.
func (p *Pools) App() *pgxpool.Pool { return p.app }

// System returns the system pool for platform wiring only.
func (p *Pools) System() *pgxpool.Pool { return p.system }

// Close closes both pools.
func (p *Pools) Close() {
	p.app.Close()
	p.system.Close()
}
