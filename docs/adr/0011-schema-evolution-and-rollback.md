# ADR 0011: Schema evolution, rollback and rehearsal

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0003 (ledgers), 0006, 0007, 0008 (the data changes of R2), 0010 (image tags)

## Context

- The application migrates at startup (`cmd/lifeholder/app.go:209`). A production deployment runs one replica with
  the `Recreate` strategy, so a release is "stop, start the new image, migrate, serve"; there is no second version
  running side by side.
- Rolling back means starting the previous image on the already-migrated database. goose Down migrations never run in
  that case. goose ignores database versions it has no file for, so the previous image starts (ADR 0003); whether it
  then *works* depends only on the schema being compatible with it.
- The owner role that runs migrations is `NOBYPASSRLS` (`deploy/db-init.sql:53`) and tables `FORCE ROW LEVEL
  SECURITY`, so a plain `UPDATE` in a migration touches no rows. The established pattern lifts FORCE for the statement
  (`migrations/20261122040000_calendar_workday_rules.sql:24-33`).
- History triggers record nothing for writes without a scope (`migrations/20270105040000_entity_history.sql:121-129`);
  `updated_at` triggers move the timestamp of every rewritten row.
- Some tables are large or expensive to rewrite: `transactions` (with history and touch triggers) and `chunks` (rows
  carry embeddings).
- R2 changes the schema of the owner's database many times: household settings, persons and relationships, rule-id
  namespacing, tax units, payroll figures, approval quorum, vocabularies, full-text search.

## Decision

### 1. The invariant

**After every release, the previous release's image starts and works on the migrated database.** Every schema change
is therefore split:

| Kind | What it may do | When |
|---|---|---|
| **Expand** | add tables, nullable columns or columns with defaults, indexes; widen CHECKs; replace functions and triggers with versions that also handle the old shape | any release |
| **Backfill** | fill new columns or tables from old ones | the same or a later release; idempotent |
| **Contract** | drop columns, defaults and constraints the previous release needs; tighten CHECKs; stop writing old columns | at least one release after the expand it contracts, after the expand was deployed; the release notes mark it as a **rollback boundary** |

Things that are never done in an expand release: renaming a column or a proto field in place, dropping a default the
previous release relies on, tightening a CHECK the previous release can violate, rewriting a stored value the
previous release branches on (for example a payslip parser id, ADR 0007).

### 2. Backfills

- **Prefer Go at startup** for data that a previous release could create again after a rollback (household settings,
  persons, tax-unit links): idempotent, scoped to each household's member where RLS allows it, logged, repeated on
  every start until nothing is left.
- **SQL backfills only on small tables** (tax findings and items, payslips), always inside the same file as
  `ALTER TABLE … NO FORCE ROW LEVEL SECURITY` and the matching `FORCE` for every table the statement reads or writes;
  `migtest` fails a file whose `NO FORCE` has no matching `FORCE`.
- **Large tables keep legacy values** instead of being rewritten (unprefixed tax tags in `transactions`, ADR 0002).
  The one deliberate large rewrite (the `chunks` search column, ADR 0009) is timed in the rehearsal and has a
  trigger-plus-backfill fallback.

### 3. Verification before a schema-changing release

1. **Composition golden** (ADR 0002) and **German tax golden** (ADR 0006): unchanged unless the change means it.
2. **`TestFreshVsUpgrade`** and the **profile matrix** (ADR 0003): a fresh install equals an upgraded one. Not built
   in wave 0: it waits for the first pack with a ledger, the first profile besides `core` (ADR 0003 §8). Until then
   the rehearsal's schema listing before and after (step 5) and archtest's `TestSchemaRLS` on a fresh database stand
   in for it.
3. **`lifeholder verify`**: a read-only command that writes canonical JSON per household of what the application
   computes: tax estimates, findings and sheets for every year, wage summaries, invest ledger totals, retention
   decisions, task and deadline due dates, settle balances, net-worth totals, enabled units, ledger versions. It runs
   per member scope (system role only for the fan-out) and sorts everything, so two runs on the same data are
   byte-identical.
4. **Rehearsal on a restored dump**, an A/B comparison:
   1. decrypt the newest backup on the operator's machine (the decryption key is not in the cluster);
   2. restore it into a scratch Postgres with pgvector, **with the four roles from `deploy/db-init.sql`**, owned as in
      production (not restored and migrated as a superuser);
   3. run `lifeholder verify` with the **current** image (snapshot A);
   4. run the **new** image's migrations **as `lifeholder_owner`**, recording the duration of each ledger and of any
      table rewrite;
   5. run `SchemaRLSCheck`, row counts per table, policy and grant listings;
   6. run `lifeholder verify` with the new image (snapshot B) and diff A and B against the release's **allowlist of
      expected differences** (for example the `de:` prefix on rule ids);
   7. start the **current** image again on the migrated copy and run `verify` once more: the rollback check;
   8. archive the report with the release notes.

The rehearsal needs real data and therefore runs on the operator's side, never in public CI. Public CI runs steps
1-2 and the rehearsal script against the synthetic demo database.

### 4. Releases and rollback

- Deployments reference immutable, dated image tags (ADR 0010); rollback is a revert to the previous tag.
- Each release note lists: new configuration names (with aliases), new household settings and their filled values,
  migrations with their kind (expand, backfill, contract), rewrite durations from the rehearsal, and the oldest tag
  it can roll back to.
- Contract migrations ship in releases of their own, so a rollback boundary never coincides with a large feature.

### 5. The first rollback boundary (T10, as built)

The contract release of R2 starts with a **preflight** migration that writes nothing and refuses, with every problem in
one message, while a row would break a later contract file (a year without its unit, a household without its country or
zone, a payslip whose figures differ from its columns); it runs before the first file the previous image cannot use, so
a refusal leaves a database the previous image still runs on. The rehearsal's rollback steps (7) pass on that release:
the previous image starts, computes what `verify` reads and serves, but its plans and new tax years fail. On a rollback
boundary they are not evidence of a rollback; the release notes name the dump taken right before as the only way back.

## Consequences

- Every schema step costs an extra release for its contract; features that need the contracted shape (several tax
  years per owner and year, NOT NULL household country) wait for it.
- The previous image is always a working rollback, which makes upgrading a production installation routine.
- Two code paths exist briefly for each expand (read both, write both); they are removed by the contract.
- `verify` doubles as a regression tool for refactors that should not change results.

## Alternatives considered

- **Rely on goose Down migrations.** They never run when an image is rolled back.
- **Blue-green or rolling deployments.** One replica with `Recreate` is deliberate (one scheduler, one SSE hub); a
  rolling update would run two versions on one database.
- **Rehearsal only, without expand/contract.** Finds breakage but cannot undo it once deployed.
- **Data rewrites in SQL everywhere.** Needs FORCE lifts on many tables, skips history, moves `updated_at` and blocks
  large tables.
