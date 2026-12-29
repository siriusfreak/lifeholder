# Changelog

Notable changes of each release. Migrations, new configuration, API changes and deprecations of a
release are listed under it; plugins name theirs the same way ([plugin guide](docs/units/plugin-guide.md)).

## Unreleased: first public release (0.1.0)

The first public cut of lifeholder: one Go binary with the embedded web app, PostgreSQL with pgvector,
an S3-compatible store or a local folder for files.

- Core modules for mail, documents and scans, bank and broker accounts, payslips, parcels,
  subscriptions, contracts, tasks, search and the agent with its MCP server
  ([README](README.md), [architecture](docs/ARCHITECTURE.md)).
- Country packs: Germany (`packs/de`: tax rules, letters, deadlines, bank formats); the Netherlands as
  a draft (`packs/nl`, not enabled by default).
- Integrations as plugins (`plugins/`) on the SDK (`sdk/`, its own Go module, v0: no compatibility
  promise yet), and distributions that add plugins of their own without patching the core
  ([ADR 0010](docs/adr/0010-private-overlay.md)).
- Households of one or more members; the tax module reads a household as one or two people.
- Sign-in with an OpenID Connect provider (`AUTH_MODE=login`) or behind an authenticating proxy
  (`AUTH_MODE=proxy`); a demo mode with a synthetic household ([self-hosting](docs/self-hosting.md)).

### Upgrading an installation that predates this release

Installations built from the code before its publication upgrade through the contract release of R2
(migrations `20270204230000` … `20270204230600`), which is a rollback boundary:

1. **Take a dump right before** and check that it decrypts; it is the only way back
   ([backups and restore](docs/self-hosting.md#backups-and-restore)).
2. **The previous release must have started on this database at least once**: its start fills what the
   contract requires (tax units for every tax year, country and time zone for every household with a
   member).
3. **The preflight** (`20270204230100_platform_contract_preflight.sql`) stops the start with every problem
   in one message when a tax year has no tax unit, a household has no country or time zone, or a payslip's
   figures differ from its German columns (`internal/payroll/testdata/figures_parity.sql`). Start the
   previous release once, or fix the household, then start this release again. A refusal changes nothing.
4. **Rehearse** the upgrade on a copy of the newest dump ([rehearsal](docs/operations/rehearsal.md)).

**Rollback** is a restore of that dump (`pg_restore --clean --if-exists`, as the superuser, with the app
stopped), then the previous image. Starting the previous image on the migrated database is not a
rollback: plans and decisions, new tax years and newly parsed payslips fail or read empty there.
