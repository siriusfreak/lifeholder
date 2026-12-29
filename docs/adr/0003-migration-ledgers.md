# ADR 0003: One migration ledger per source

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0001 (units), 0002 (vocabularies), 0011 (rollback and rehearsal)

## Context

- One embedded set of 138 SQL files (`migrations/migrations.go:9`) is applied at startup by the owner role
  (`cmd/lifeholder/app.go:209` → `internal/platform/db/migrate.go:54-113`): a session advisory lock (`migrate.go:66`),
  River's migrations first (`:75-85`), then goose with out-of-order allowed (`:93-97`), then grants that name
  `goose_db_version` (`:31-44`).
- `migrations/versions.txt` is the merge-order ledger: 145 lines, 7 of them comments, 138 entries; the first 122 are
  grandfathered, every later line reads `V after P`, so two branches that both append conflict on purpose
  (`internal/archtest/migrations_test.go:26-29,45-113`). Versions run ahead of the calendar (newest
  `20270203180000`), because a new version must sit above every merged one.
- The owner role is `NOBYPASSRLS` (`deploy/db-init.sql:53`) and tables use `FORCE ROW LEVEL SECURITY`, so a data
  migration sees no rows unless it lifts FORCE for the statement. Existing backfills do exactly that
  (`migrations/20261122040000_calendar_workday_rules.sql:24-33`, `20261121060000_invest_multi_ibkr.sql`).
- Tests clone a template database keyed by a hash of the migration set (`internal/platform/dbtest/dbtest.go`).
- goose v3.30.2 has `WithTableName` (`provider_options.go:52`) and computes pending versions from the file set only:
  database rows of versions without a file are ignored (`internal/gooseutil/resolve.go`). An older binary therefore
  starts on a database that a newer one migrated further.
- The historic chain has cross-module foreign keys between *core* tables, for example `workday_evidence → emails`
  (`20270120010000_workday_evidence.sql:23`), `comments → transactions, subscriptions` (`20270112030000_comments.sql`),
  and core tables that reference integration tables: `emails.account_id → google_accounts`
  (`20261120030000_mail_mail.sql:43`), `broker_imports.connection_id → ibkr_connections`
  (`20261121060000_invest_multi_ibkr.sql`).
- The German-only legacy tables are isolated: `pension_*`, `health_*`, `tax_unterhalt_*`, `tax_nebenkosten`,
  `tax_medical_care`, `tax_arbeitszimmer`, `broker_tax_statements`, `exemption_orders` are referenced by no other
  migration. Only three historic files mix German-only and core statements:
  `20261120060000_invest_broker.sql`, `20261220020000_tax_unterhalt.sql` (also creates the generic `tax_donations` and
  rebuilds core CHECKs) and `20261220030000_tax_medical.sql` (rebuilds core CHECKs).

## Decision

### 1. Sources and ledgers

```go
// sdk/migrate (contract) + internal/platform/db (runner)
type Source struct {
	Name         string   // "core", "pack.de", "plugin.dhl"
	Table        string   // "goose_db_version" for core (unchanged); "goose_pack_de_version"; "goose_plugin_dhl_version"
	FS           fs.FS    // *.sql at its root
	After        []string // sources applied first; "core" is implicit for every other source
	RequiresCore int64    // lowest core version this source's SQL relies on
	Adopt        []int64  // versions taken over from the core ledger (§4); usually empty
	Owns         []string // tables this source creates or adopts (checked by migtest, used by purge)
}

func Migrate(ctx context.Context, ownerDSN string, sources []Source, logger *slog.Logger) error
```

`Migrate` keeps today's structure: one advisory lock, River, then each source in order with
`goose.NewProvider(..., goose.WithTableName(s.Table), goose.WithAllowOutofOrder(true), goose.WithSessionLocker(l),
goose.WithDisableGlobalRegistry(true)).Up(ctx)`, then grants. **The core keeps `goose_db_version` and all 138 historic
files.** The first binary with the loop does exactly what today's does on an existing database: nothing is adopted,
and pack and plugin ledgers start empty and create only new tables. Today's `db.Migrate` signature stays as a wrapper
with the core source only, so the composition root does not change until the component graph supplies sources.

Only enabled packs and plugins run their ledgers (ADR 0001). A disabled unit's tables stay.

### 2. Order, floors and references

- **Order:** core first and completely, then packs (topologically by `After`, then by name), then plugins (by
  `requires`, then by name). One binary carries all its sources, so a pack may rely on any core version of its release.
- **Floors:** an out-of-repo plugin built against a newer core states `RequiresCore`; the runner stops with "plugin X
  needs core migration V; this binary has W" instead of failing halfway on a missing column.
- **The core never depends on a pack or plugin migration.** Core SQL never names a pack or plugin table. Backfills of
  core-owned tables live in the core ledger or run in Go at startup (ADR 0011), never in a pack ledger.
- **Foreign keys across sources** point only to **anchor tables** with a compatibility promise (never dropped or
  renamed; columns only added): `users`, `households`, `household_persons`, `documents`, `accounts`, `transactions`,
  `emails`, `tax_years`, `tax_units`. Anything else uses a polymorphic reference `(subject_kind, subject_id)` with the
  derived-record hooks for visibility and deletion, as `evidence_links` and `chunks` already do.
- **Tables that core tables reference stay core-owned**, even when the integration that fills them becomes a plugin:
  `google_accounts` (referenced by `emails.account_id`) and `ibkr_connections` (referenced by
  `broker_imports.connection_id`). The Google and IBKR plugins use them through core ports. A generic replacement
  (for example `mail_accounts`) would be a later expand/contract change.
- `sdk/migtest.CheckReferences` scans `REFERENCES`, `ALTER TABLE`, `CREATE INDEX … ON`, `INSERT INTO` and `UPDATE` of
  new files against the `Owns` lists. Historic core files are exempt.

### 3. Conventions for pack and plugin tables

1. Names carry the source id as prefix: `dhl_*` for plugins, `nl_*` or a pack module's name for packs. Historic tables
   keep their names. `goose_*_version` and `river_*` are the runner's: the bookkeeping grants (§7) match them by name
   (read for app and system, DML for the system role on River's), so no pack or plugin creates a table so named
   (`CheckReferences`, review of wave 0).
2. User data has `owner_id`, `household_id`, `visibility` and calls `SELECT lh_enable_rls('<table>')`
   (`migrations/20261120000000_platform_helpers.sql:61-91`; 214 tables in 85 files use it today). Co-owned rows use the
   documented extra UPDATE policy pattern (`20261120070000_tax_core.sql:5-7,107-119`).
3. Columns granted to the system role beyond `(id, owner_id, household_id)` are declared in a header line
   (`-- +lh system-columns: status, due_at`) that migtest compares with the file's `GRANT SELECT (…)`.
4. Tables without `owner_id` need an allowlist entry with a reason, passed to `SchemaRLSCheck`
   (`internal/platform/dbtest/isolation.go:116-125`).
5. Forbidden in pack and plugin SQL: `SECURITY DEFINER`, `BYPASSRLS`, `CREATE ROLE`, `ALTER DEFAULT PRIVILEGES`,
   `DISABLE ROW LEVEL SECURITY`, `CREATE SCHEMA` (the RLS check scans `public` only), writes to another source's
   tables, and `NO FORCE ROW LEVEL SECURITY` without the matching `FORCE` on the same table in the same file.
6. The four role names `lifeholder_owner/app/system/backup` (`deploy/db-init.sql:48-56`) are part of the contract.
7. Removal is never automatic: `lifeholder units purge <id>` (after an export) drops the tables in the unit's `Owns`
   and its ledger table in one transaction, refuses tables created by the core ledger, and refuses while the unit is
   enabled or while the vocabulary orphan report (ADR 0002) lists its keys.

### 4. Moving a file between ledgers: adopt

R2 moves no historic file by default. Adopt exists for two cases: a migration merged into the core ledger during the
transition for a table that a later change assigns to a pack, and the optional legacy split (§5).

- Only self-contained files may be adopted: they touch only tables in the adopting source's `Owns` and reference only
  anchor tables (`migtest.CheckAdoptable`).
- The file moves with its version; the core `versions.txt` keeps the line and marks it: `V moved pack.de` (a line after
  the grandfathered part keeps its `after` too: `V after P moved pack.de`). The ledger check accepts that instead of
  "lists V but no migration has that version", and fails when the file is still in the core or (given the sources)
  missing from `pack.de` or not in its `Adopt`.
- The runner adopts inside the lock, idempotently, before the source's provider runs. The ledger table is created
  through goose's own store, so its shape is goose's:

```sql
-- after database.NewStore(DialectPostgres, "goose_pack_de_version").CreateVersionTable() and goose's zero row:
INSERT INTO goose_pack_de_version (version_id, is_applied)
SELECT c.version_id, true
  FROM goose_db_version c
 WHERE c.version_id = ANY ($1)          -- Source.Adopt
   AND c.is_applied
   AND NOT EXISTS (SELECT 1 FROM goose_pack_de_version p WHERE p.version_id = c.version_id);
```

- The core rows stay, so an older image rolled back onto this database still starts. On a fresh database the adopted
  files simply run in the pack's ledger after the core.

### 5. Optional later step: the German legacy tables into the DE ledger

After the German code has moved into `packs/de` (ADR 0004), and only if it is still wanted, the isolated German tables
(§Context) move into `goose_pack_de_version`:

- the files that create only German tables move with their versions (`V moved pack.de` lines);
- the three mixed files are split by hand into a core half and a DE half with the same version, each half byte-wise
  the original statements in the original order;
- adopt covers versions up to the freeze version only;
- a CI test proves **schema equality**: `pg_dump --schema-only` of a fresh database migrated by the old single chain
  equals core + DE ledgers (ledger tables excluded), and a core-only fresh database migrates cleanly without the DE
  tables;
- the rehearsal (ADR 0011) must show zero DDL executed and only ledger rows added.

Fallback: the tables simply stay core-owned. An installation without the German pack then carries a handful of empty
German tables with RLS on, which is harmless. This step is not on any critical path.

### 6. `versions.txt` per ledger

- The core keeps `migrations/versions.txt` and its rule exactly (122 grandfathered, `V after P`).
- Every other source has `<dir>/versions.txt` with the `V after P` rule from its first line. New ledgers start at
  real UTC timestamps; the ahead-of-calendar versions stay confined to the core ledger.
- `sdk/migtest.CheckLedger(t, fsys, ledger, opts)` is `checkMigrationVersions` exported and parameterised by the
  grandfathered count; plugin repositories run the same function.
- `lhgen migration new <source> <name>` (M2, wave 7; source `core`, `pack.<id>` or `plugin.<id>`) picks
  `max(now, newest+1s)` UTC, or a pinned `-version` above the newest, writes the file and appends the ledger line;
  `lhgen migration rebase [-onto main] [-dry-run]` renumbers a branch's own files (the ones the target branch lacks by
  name) above the target branch's newest and rewrites their lines, also in a `versions.txt` git left conflicted.
  The deliberate "two branches append, one fails" property stays; the fix is one command.

### 7. Grants, templates, checks

- `grantsSQL` (`migrate.go:31-44`) revokes writes on every `goose\_%version` table by pattern, as it already does for
  River's tables.
- `PlatformAllowlist` (`isolation.go:119-125`) allows the `goose_` prefix as it allows `river_`.
- `dbtest.New(t, dbtest.Sources(...))`: the template key hashes all sources; the default is every compiled-in source.
- **`TestFreshVsUpgrade(profile)`**: a database migrated from the previous release's schema and then upgraded equals a
  fresh install of the same profile (`pg_dump -s`, ledgers excluded), for the profiles `official`, `core`, `de`, `nl`
  and `de+nl`.
- `lifeholder migrate status` prints every ledger with its applied and pending versions.

### 8. Implementation (M1)

What landed, and where it settles details the sections above leave open:

- **Runner** (`internal/platform/db`): `Source` as in §1, `MigrateSources(ctx, ownerDSN, sources, logger)` the loop, and
  `Migrate(ctx, ownerDSN, fsys, logger)` unchanged as the core-only wrapper (`MigrateSources` with `CoreSource(fsys)`;
  `migrations.Core()` is the binary's core). `OrderSources` checks the set and orders it before anything connects:
  exactly one `core`, names `pack.<id>` / `plugin.<id>`, `Table` empty (derived by `LedgerTable`: `pack.de` →
  `goose_pack_de_version`, `plugin.equate-plus` → `goose_plugin_equate_plus_version`) or equal to the derived name,
  `After` naming only sources of this run and never a later kind, no cycles. `RequiresCore` must be a version the
  binary's core has ("plugin.dhl needs core migration V; this binary has W"). `Adopt` versions must be files of the
  source and no longer of the core. A source without files gets no ledger table. Each ledger is logged as `ledger
  migrated` with its count and duration, each file as `migration applied` with `ledger`.
- **Grants**: the bookkeeping revoke and read grant loop over `goose\_%\_version` (`db.IsLedgerTable`) and
  `river_migration`; on a core-only database that is exactly what the single-ledger binary granted.
- **Status**: `db.Status` / `db.RunStatus` read every ledger in a read-only transaction and create nothing (a missing
  ledger table shows as not created, its files pending); a core version adopted by another source shows as moved,
  a version without a file as unknown (a newer release applied it). Any role that may read the ledgers runs it.
  `lifeholder migrate status` is the composition root's subcommand around `RunStatus`.
- **Tests** (`internal/platform/dbtest`): `dbtest.New(t, dbtest.Sources(...))` replaces the source set (the core
  included), `WithMigrations` replaces only the core's files, `DefaultSources()` is the core until units add theirs;
  the template key hashes every source's name, table, `After`, `RequiresCore`, `Adopt` and files. `SchemaRLSCheck`
  allows every ledger table and refuses app/system writes on each. `SchemaSnapshot` and `LedgerRows` compare a
  database before and after a run; `SeedHouseholdN(t, adults, children)` seeds households of any size (ADR 0008 §9).
- **Static checks** (`internal/platform/migtest`, exported through `sdk/` by F7): `CheckLedger(t, fsys, ledger,
  LedgerOptions)` (the core passes its 122 grandfathered lines and `AheadOfCalendar`; any other ledger uses the zero
  value and fails a version more than a day ahead of the UTC clock), `CheckReferences`, `CheckAdoptable`,
  `CheckStatements` (FORCE pairing for every source, the forbidden list of §3.5 for packs and plugins, also inside
  string literals, `CREATE USER`/`GROUP` counting as `CREATE ROLE`, and no `CREATE OR REPLACE`, `ALTER` or `DROP` of
  the core's `lh_*` helper functions, which every RLS policy calls), `CheckSystemColumns` (the header lines of a file
  together declare its extra columns; a whole-table `SELECT` for `lifeholder_system` fails) and `CheckSource` for all
  of them. `CheckReferences` also covers `MERGE`, `DELETE`, `TRUNCATE`, `DROP TABLE`, triggers, policies,
  `lh_enable_rls`, grants and comments, the plugin table prefix (`<id>_`), and Owns entries no file creates; core files
  up to `20270203230000` are historic. The scan is textual: dynamic SQL is not seen; a dollar-quoted body ends at its
  delimiter, as in Postgres, so a stray quote inside it cannot hide the statements after it.
- **Not yet**: `TestFreshVsUpgrade` and its profile matrix wait for the first pack with a ledger (there is no profile
  but `core` to compare); `units purge` is F7's.

## Consequences

- Existing installations see no ledger change: the core ledger is untouched and nothing is adopted until a deliberate
  step chooses to.
- Pack and plugin contributors no longer collide on the core ledger's last line; only core schema changes do.
- A fresh install still replays the 138 historic files. That is acceptable: they contain no personal data and replay
  in seconds.
- The German tables exist on non-German installations until the optional split; they are empty and protected by RLS.

## Alternatives considered

- **Freeze the chain and generate per-source baselines with an adopt step now.** Production applied the historic files
  in merge order and fresh databases in version order; any drift found in a rehearsal would need fix migrations, and
  the baseline tooling (dump filtering by ownership) is large for the gain of not replaying 138 files.
- **One Postgres schema per pack.** Query churn everywhere, and the RLS check scans only `public`.
- **Version ranges per pack in one ledger.** Fights the merge-order rule.
- **Keep one ledger forever.** Every pack and plugin PR would conflict on one line, and out-of-repo plugins could not
  ship schema.
- **A statement-level split tool for legacy files.** Three files can be split by hand and reviewed; a tool is not
  worth its maintenance.
