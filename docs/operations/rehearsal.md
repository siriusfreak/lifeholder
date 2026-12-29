# Rehearsing a release on a restored dump

A release that changes the schema is tried on a copy of real data before it reaches an
installation: restore the newest dump, take `lifeholder verify` with the build that runs today,
migrate with the new build, check the schema, take `verify` again, compare the two against the
release's list of expected differences, then start the old build again on the migrated copy, since
that is what a rollback does ([ADR 0011](../adr/0011-schema-evolution-and-rollback.md) §3 step 4).
`make rehearse` does all of it in a scratch Postgres and writes a report.

The kit is `scripts/rehearse/`: `rehearse.sh` (the rehearsal), `demo.sh` (a synthetic dump, then
the rehearsal), `lib.sh`, the catalogue queries in `sql/` and the schema check in `schemacheck/`.

## Contents

1. [When](#when)
2. [What you need](#what-you-need)
3. [Running it](#running-it)
4. [What it does](#what-it-does)
5. [The report](#the-report)
6. [The real dump (the operator's step)](#the-real-dump-the-operators-step)
7. [Allowlists](#allowlists)
8. [What the kit relies on](#what-the-kit-relies-on)
9. [Limits](#limits)

## When

- **A work package marked *rehearse*** ([roadmap](../roadmap.md) §0.2): on the synthetic dump
  (`make rehearse-demo` with builds of the pull request's base and head), with its allowlist
  `allowlists/<wp>.yaml`, before merge.
- **A release**: the operator rehearses the release on the newest dump of the reference deployment
  before it upgrades (roadmap §0.3), with the allowlists of every work package in the release.
- **Any installation** before an upgrade across a schema change, with its own dump.

## What you need

| Tool | For |
|---|---|
| Docker | the scratch Postgres (`PG_IMAGE`, default the image of `make test-db-up`), images given as `OLD`/`NEW` |
| `jq`, `curl`, `perl` | reading the logs, the readiness check, timings |
| Go | the schema check (`go test` in this checkout); without it that step is skipped |
| `age` | an encrypted dump (`*.age`) |

Two builds: the **old** one (what the installation runs now) and the **new** one (the candidate),
each either an image (`OLD=`, `NEW=`) or a local binary (`OLD_BIN=`, `NEW_BIN=`), mixed as you like.
Binaries need no image build:

```bash
git worktree add --detach /tmp/lh-old <old commit>
(cd /tmp/lh-old && go build -o /tmp/lifeholder-old ./cmd/lifeholder)   # a distribution: its own checkout and main package
git worktree remove /tmp/lh-old
go build -o /tmp/lifeholder-new ./cmd/lifeholder
```

Run `make rehearse` from the checkout of the **new** release: its schema check and its `deploy/db-init.sql`
are the ones used. Disk: the restored database inside Docker, several times the size of the
compressed dump.

## Running it

On a synthetic dump (the old build migrates a fresh database and `lifeholder seed-demo` fills it
with the demo household, dumped as production dumps):

```bash
make rehearse-demo OLD_BIN=/tmp/lifeholder-old NEW_BIN=/tmp/lifeholder-new \
  ALLOW=docs/operations/allowlists/<wp>.yaml
```

On a dump (`pg_dump -Fc` as `lifeholder_backup`, the format of [self-hosting.md](../self-hosting.md#backups-and-restore)):

```bash
make rehearse DUMP=lifeholder-<stamp>.dump OLD=<registry>/lifeholder:<running tag> NEW=<registry>/lifeholder:<new tag> \
  ALLOW="docs/operations/allowlists/<wp-a>.yaml docs/operations/allowlists/<wp-b>.yaml"
```

| Name | Meaning |
|---|---|
| `DUMP` | the dump, custom format; `*.age` is decrypted on the fly with `AGE_IDENTITY` (never written out) |
| `OLD`, `OLD_BIN` | the build the installation runs now: an image or a binary |
| `NEW`, `NEW_BIN` | the candidate |
| `ALLOW` | allowlists of expected `verify` differences, space-separated; none = every difference fails |
| `OUT` | the report folder; default `~/.cache/lifeholder/rehearsals/<run>` (outside the checkout on purpose) |
| `OLD_VERIFY`, `OLD_VERIFY_BIN` | the build that takes the old snapshots, when `OLD` has no `verify` (see [below](#the-real-dump-the-operators-step)); default `OLD` |
| `AGE_IDENTITY` | the age identity of an encrypted `DUMP` |
| `APP_ENV` | a file of `KEY=VALUE` lines added to every run: the installation's non-secret settings that shape results (`HOUSEHOLD_TZ`, `HOUSEHOLD_COUNTRY`, ...). Keys, tokens, passwords and the names the kit sets are refused. When it sets `GOOGLE_CLIENT_ID`, the kit adds a random `GOOGLE_CLIENT_SECRET` beside it, so the Google plugins start configured (no request reaches Google) |
| `MIGRATE_OPTIONS` | session settings of the migrating connection, `-c name=value` words, as the installation puts them into `MIGRATE_DATABASE_URL`'s `options` (which `APP_ENV` may not set): `-c lifeholder.chunks_tsv=rewrite` rehearses and times the table rewrite of wave 1's `chunks.tsv` migration; the report names them |
| `REHEARSE_SEAL_KEYS`, `REHEARSE_SEAL_ACTIVE_KEY` | environment only, never on the command line: the installation's `SEAL_KEYS`, given to the `verify` runs alone, for results computed from sealed values (the settle split by income) |
| `DEMO_MEMBERS` | `rehearse-demo`: members of the demo household, 1-3 (default 2) |
| `SERVE_CHECKS` | `0` skips the two steps that start a build for real |
| `SERVE_TIMEOUT` | seconds a serving build has to become ready (default 180) |
| `VERIFY_ARGS` | the words of the snapshot call (default `verify`) |
| `VERIFY_AT` | the day all three snapshots are taken as of (`verify --at`); default the day the run starts, so a run past midnight still compares like with like; empty leaves `verify`'s own default |
| `KEEP` | `1` keeps the scratch Postgres (and the demo dump) for a look afterwards |
| `PG_IMAGE` | the Postgres image with pgvector; use the one production runs |

The scripts' exit status is 0 when every step passed, 1 when one failed, 2 when the rehearsal could
not run. `make` turns any failure into its own status 2 and prints the script's as `Error 1` or
`Error 2`; call `scripts/rehearse/rehearse.sh` (or `demo.sh`) with the same names to branch on it.
A step that needs another one's result (a diff needs its two snapshots) is skipped when that one did
not pass; after a failed `restore` or `old-boot` nothing else runs.

## What it does

| # | Step | ADR 0011 §3.4 | Fails when |
|---|---|---|---|
| 1 | `restore`: a fresh server, `deploy/db-init.sql` (the four roles, random passwords), `pg_restore --single-transaction` as the superuser without `--no-owner`, so objects keep the owners and grants of production; `ANALYZE` | 2 | any restore error |
| 2 | `old-boot`: the old build starts on the copy, as it does in production | — | it does not start; a note when it still had migrations to apply (the dump is older than `OLD`) |
| 3 | `catalogue-before`: rows and size per table, policies and RLS switches, grants (tables, columns, functions), owners, ledger versions, `pg_dump --schema-only` | 5 | a query fails |
| 4 | `verify-a`: `lifeholder verify` of the old build: snapshot A | 3 | the build has no `verify`, exits non-zero, or prints no single JSON document |
| 5 | `migrate`: the new build starts, as `lifeholder_owner` (`MIGRATE_DATABASE_URL`), and is stopped before it serves; every migration's duration from its log | 4 | it does not start. The rollback steps still run: goose commits file by file, so the copy is what a failed upgrade leaves, and the old build must start on that too |
| 6 | `catalogue-after`, `owners` | 5 | an object in `public` not owned by `lifeholder_owner` (before or after) |
| 7 | `schema-check`: `dbtest.SchemaRLSCheck` on the upgraded copy | 5 | any finding |
| 8 | `verify-b`, `diff-a-b`: snapshot B of the new build; the new build's `verify --diff A B --allow ...` | 6 | a difference no allowlist covers |
| 9 | `old-reboot`: the rollback start, the old build starting on the migrated copy (its start-up writes included) and stopped before it serves | 7 | it does not start |
| 10 | `verify-c`, `diff-a-c`: the old build's snapshot of the migrated copy, against A with the same allowlists | 7 | the old build cannot read the new schema, or computes something else |
| 11 | `old-serves`, `new-serves`: each build starts for real (HTTP, job workers), answers `/readyz` and stops cleanly on SIGTERM | 7 | not ready within `SERVE_TIMEOUT` (180 s), or a non-zero exit |

How the runs are kept apart from anything real:

- A run gets only the environment the kit writes: the scratch database's three DSNs, `AUTH_MODE=proxy`
  with an issuer nobody answers (keys are fetched on a first request, and none comes), a throwaway
  `SEAL_KEYS`, blobs in a scratch folder, `LLM_PRIMARY_PROVIDER=none`, an HTTP proxy that is not
  there. Nothing of the operator's shell gets in (an exported API key stays outside).
- `HOUSEHOLD_MEMBERS` is every user of the dump, owners first, so identity's seeding at start adds
  nobody. It lives only in the scratch folder, deleted at the end.
- A run that must not serve gets `HTTP_ADDR=127.0.0.1:65536`: the build does everything production
  does at start (River's and goose's migrations, module start hooks, startup backfills), fails at its
  first listen and exits before its job workers start. A build asked for a subcommand it does not
  have ends the same way, instead of serving.
- Images run on an internal Docker network that reaches the database and nothing else.
- The serve steps run the job workers for a few seconds. Without the real seal keys no stored
  credential opens, so no bank, mailbox or provider is called; binaries are not network-isolated,
  so a job that needs no credential (a public calendar feed) could fetch. `SERVE_CHECKS=0` skips them.

## The report

`OUT/report.md`: the verdict, every step with its result and duration, the migrations of the new
build with their durations (and the time the start took beyond them: module start hooks and startup
backfills), the ledger versions it applied, the tables whose row counts changed, that were rewritten
(a new file node: `ALTER TABLE` that rewrites, `TRUNCATE`) or that grew like an `UPDATE` of every
row, and the changed policies, grants and schema. It holds counts, durations and names only.

Next to it: `steps.tsv`, `logs/` (every run), `catalogue/`, the snapshots `verify-{a,b,c}.json`, the
diffs `diff-a-b.txt` (the upgrade) and `diff-a-c.txt` (the rollback) and the allowlists used. **The
snapshots, diffs and logs of a real dump hold its figures**: they stay on the operator's machine and
go with the dump.

A failed step names its log. The usual causes:

| Step | Look at |
|---|---|
| `restore` | `logs/restore.log`: roles missing from `db-init.sql`, a `pg_restore` older than the dump |
| `migrate` | `logs/new-boot.log`: the failing migration and its error |
| `schema-check` | `logs/schema-check.log`: a new table without RLS or policies, a grant to the system role |
| `diff-a-b` | `diff-a-b.txt`: an intended change missing from the allowlist, a regression, or a SQL backfill that wrote nothing (under forced RLS a statement touches no rows, ADR 0011 §2) |
| `old-reboot`, `verify-c`, `diff-a-c`, `old-serves` | the release is not expand-only: the old build cannot read what it migrated (ADR 0011 §1) |

## The real dump (the operator's step)

Production dumps are best encrypted with a key that only the operator holds, so this step is the
operator's. Once per release (and once per work package marked
*rehearse*, when its rehearsal on the synthetic dump is not enough):

1. Copy the newest dump from where the backups are kept (the deployment's restore drill names the
   place). Keep it encrypted: the kit decrypts it on the fly.
2. Pick the builds: `OLD` is the image tag the installation runs (or a binary built from its commit
   with the same build tags); `NEW` is the candidate, same tags.
3. Run, with the identity from the secret manager (a process substitution, so it never touches the
   disk) and the release's allowlists:

   ```bash
   AGE_IDENTITY=<(<your secret manager's read command for the age identity>) \
     make rehearse DUMP=lifeholder-<stamp>.dump.age \
       OLD=<registry>/lifeholder:<running tag> NEW=<registry>/lifeholder:<new tag> \
       ALLOW="docs/operations/allowlists/<wp-a>.yaml ..." APP_ENV=<settings file>
   ```

   `APP_ENV` carries the settings of the deployment that shape results, for example
   `HOUSEHOLD_TZ=<zone>`, and `GOOGLE_CLIENT_ID` when the deployment links Google accounts:
   the kit pairs it with a throwaway secret (the report names it), so `google`, `gmail`, `gdrive`
   and `gcalendar` are built as on the deployment and their allowlist rules are exercised. Outbound
   HTTP goes nowhere, and the throwaway seal key opens no stored refresh token in the runs that start
   the jobs (`verify`, which may get the real seal keys, starts none), so nothing reaches Google. When a household splits settle by income, `verify` needs the seal
   keys too, exported before the call:
   `export REHEARSE_SEAL_KEYS="<the seal keys, read from your secret manager>" REHEARSE_SEAL_ACTIVE_KEY=<active id>`.
4. First run of the kit on an installation: rehearse with the **same** build as old and new and no
   allowlist (`OLD=<tag> NEW=<tag>`), a build that has `verify` (not the R1 image: `OLD_VERIFY`
   stands in for the old side only, and snapshot B is always the new build's). The expected result
   is an empty diff; anything else is a `verify` that is not deterministic yet.
5. Keep `report.md` with the deployment's release record (it is private: the row counts are the
   household's), note the migration durations, then delete the report folder
   and the dump.

**Builds from before `lifeholder verify`.** The R1 image has no `verify`. Rehearsing from it, take
the old snapshots with a build that has `verify` and the same schema, for example `main` right after
`verify` landed (no migration came between them): `OLD=<R1 tag> OLD_VERIFY_BIN=<that binary>`. `OLD`
itself still does the old start, the rollback start and the serve check.

## Allowlists

`docs/operations/allowlists/<wp>.yaml`, one per work package marked *rehearse*: the differences
between snapshot A and B the work package means. The format is in
[allowlists/README.md](allowlists/README.md). A release rehearsal passes the allowlists of all its
work packages.

## What the kit relies on

Of `lifeholder verify` (G3) and the start of the app; `scripts/rehearse/rehearse.sh` keeps these in
`snapshot` and `vdiff`, and in `lib.sh` `boot` and `serve`:

- `lifeholder verify --at <date>` writes one JSON document, the snapshot, to stdout and its logs to
  stderr, and exits 0. `VERIFY_ARGS` (default `verify`) replaces the first words of that call,
  `VERIFY_AT` the date.
- `lifeholder verify --diff <a> <b> [--allow <file> ...]` exits 0 when every difference is explained
  by an allowlist, 1 when one is not, anything else on an error (it refuses snapshots of different
  days). Without `--allow` every difference counts: the kit writes no allowlist of its own, so the
  format ([allowlists/README.md](allowlists/README.md)) is `verify`'s alone.
- The app logs JSON lines: `migration applied` with `source` and `duration_ms`, `river migration
  applied` with `version`, `listen` with `addr` when a listener cannot open, `startup failed`, and
  `lifeholder serving` with `addr` and `version`.

## Limits

- **Blobs** are not restored: a scratch folder stands in for the bucket. Whatever reads a document's
  file fails there; `verify` computes from the database.
- **Durations** come from a scratch server under Docker, not the production disk: they show which
  migration dominates and roughly how long, not the exact downtime.
- **The builds' own settings** are the kit's, not the deployment's, except what `APP_ENV` adds: a
  startup backfill that reads a setting needs it there.
- **Jobs queued in the dump** stay queued until the serve steps, which run them for seconds without
  credentials; their results are not compared.
