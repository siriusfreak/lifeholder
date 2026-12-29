# Implementation plan: R2 (plugins, country packs, households 1..N) and R3 (the Netherlands)

- Status: Proposed, 2026-12-24
- Decisions: [adr/](adr/README.md) (ADR 0001-0011)
- Starting point: the first public release (R1) has landed: public module path, generic OIDC and built-in login,
  trusted proxies, fail-closed agent authorisation, per-household LLM budget, filesystem blob backend, LLM provider
  registry, configurable embedding model, English default locale, demo mode with a synthetic household seed (1-3
  members), CI, a build tag for downstream additions (replaced by distributions in wave 7, ADR 0010).

Effort is in person-days (d) for one engineer who knows the code and works agent-assisted. Ranges are low-high.
"Reference deployment" means a production installation like the maintainer's: one replica, `Recreate` strategy,
migrations at start, nightly encrypted `pg_dump`, an external deployment repository.

---

## 0. How the waves run

Each **wave** is one batch of work packages (WPs) that run in parallel, one agent per WP, each in its own git
worktree on a branch `r2/<wp>-<slug>`. A wave starts when the previous wave's WPs it depends on are merged. A long WP
may continue into the next wave; it keeps its ownership until it merges.

### 0.1 Ownership rules

1. A WP edits only the paths in its **Owns** list. It may create new files only under owned paths or the new paths
   named in its list. It may read anything.
2. **Composition root** (`cmd/lifeholder/*.go`, later `server/`): exactly one **root owner** per wave edits existing
   files. Other WPs add only the new files named in their list, or the specific `wire_<module>.go` file named there.
   Wiring a WP needs in the root goes into its **root requests** line; the root owner applies them and merges last.
3. **Protos:** one WP per proto package per wave. `gen/**` and `web/src/gen/**` are never hand-merged: after a rebase,
   run `make gen`.
4. **Goldens** (`server/testdata/composition.golden.json`, in `cmd/lifeholder/testdata` before F9;
   `internal/mcp/testdata/tools.golden.json`; `sdk/apperr/testdata/app_errors.golden`, in `internal/platform/apperr`
   before F10; `internal/tax/testdata/golden/**`) are regenerated after the rebase, and only by a WP whose description
   says it changes them; the diff is part of the review.
5. **Core migration ledger** (`migrations/versions.txt`): before a wave starts the integrator reserves, for each
   schema-changing WP in merge order, a block of versions above the newest on `main` (block *k* = base + *k* hours).
   A WP uses versions inside its block. At merge the only conflict is the last line of `versions.txt`; the integrator
   re-chains `after`. Pack and plugin ledgers (after M1) have their own `versions.txt` and do not collide.
6. **Single-owner files** per wave: `Makefile`, `Dockerfile`, `buf.gen.yaml`, `web/biome.json`, `.github/**`,
   `web/package.json`. The owner is named in the wave header.
7. **Archtest:** a new rule goes into a new file `internal/archtest/<rule>_test.go`.
8. **Sweeps** are mechanical codemods run by the integrator at a wave boundary, when no WP is open, with a tool written
   by a WP of that wave (S1 server texts, S3 web dictionaries, S7 root move and SDK flip).
9. **Private hook points** (R1's `private_on.go` hooks) are a compatibility surface until O2a (ADR 0010 §2). A WP that
   changes a hook's signature, or the code a hook attaches to, names it in its release note. A distribution's build
   runs green before the reference deployment upgrades. The WPs concerned are K7 and X6 (mail workday rules),
   X2 (carriers) and X8 (time-off sources).
10. **Proto field numbers** of shared messages are reserved here, so WPs of different waves never collide:
    - `identity.Household`: 5-10 (K2), 11 (I1 `content_languages`), 12 (H4 `persons`);
    - `identity.Me`: 8-9 (K2), 10 (I1 `locale_tag`).

### 0.2 Definition of done for every WP

- `go test ./... github.com/siriusfreak/lifeholder/sdk/...` (`make test-db`: with the Postgres 18 + pgvector test database; since F10
  `./...` stops at the SDK's own module), web lint, unit tests and the e2e specs the WP names; `make gen-check`;
  archtest.
- The composition golden and the German tax golden are unchanged, or their diff is the intended one and reviewed.
- A release-note entry: new configuration names (with aliases), new household settings, migrations with their kind
  (expand, backfill, rewrite, contract), API additions and deprecations.
- **Schema-changing WPs** (marked *rehearse*): a rehearsal report (ADR 0011 §3) on a restored dump, with an allowlist
  file `docs/operations/allowlists/<wp>.yaml` of expected `verify` differences, before merge. Until G4 lands, such WPs
  merge after it.
- ADRs touched by the WP are updated (Status stays Proposed until the owner accepts them).
- **WPs that create a unit (X, NL, K12):** `sdk/plugintest` passes. That covers manifest vs code, the tools golden,
  ledger, RLS check, export coverage, egress declaration, and the scope and autonomy rules (ADR 0001 §7). The unit's
  page in `docs/` is updated.
- **WPs that touch a pack's legal values:** the catalogue validation and the tax cases of the touched years pass
  (ADR 0004 §9, ADR 0006 §10). New values ship `verified: false` unless a second reviewer signed them.

### 0.3 Deployment cadence

The reference deployment upgrades once per wave, after the wave's rehearsal on the newest dump, in a quiet hour.
Rollback = the previous dated image tag (O1). Contract migrations appear only in wave 7 (T10), in a release of their
own, marked as a rollback boundary.

---

## 1. Waves at a glance

| Wave | Theme | Work packages | R2 effort (d) | Release |
|---|---|---|---|---|
| 0 | Safety nets and first seams (starts right after R1) | G1 G2 G3 G4 O1 K1 K2 M1 T1 H1 F1 · NL-R | 42-65 | — |
| 1 | Composition, vocabularies, expand only | F2 F3 K3 T2 T3 H2 H3 I1 I2 · sweep S1 | 43-69 | — |
| 2 | Optional modules, registries, tax API, persons | F4 F5 K4 K5 T4 T5 T6 T7 H4 | 58-93 | **r2.0 "seams"** |
| 3 | German data and law into the pack, web surface | F6 I3 K6 K7 K8 K9 H5 (H6 opt) · T4 continues · sweep S3 | 53-81 | — |
| 4 | Plugin contract, SDK facade, tax units, DE pack modules, author docs | F7 F8 T8 K10 I4 D1 (H7 opt) | 34-56 | **r2.1 "packs inside"** |
| 5 | First integrations as plugins, private hooks as plugins | X1 X2 X3 X4 T9 O2a · NL-0 | 17-27 | — |
| 6 | Remaining integrations, module moves | X5 X6 X7 X8 K12 · NL-1 NL-1b | 27-45 | — |
| 7 | Distributions, contract release, SDK module | F9 O2b T10 F10 M2 · sweep S7 (K11 M3 T11 opt) | 17-28 | **r2.2 = R2** |
| 8+ | Netherlands, remaining | NL-1 (cont.) NL-2 | — | R3 |

**R2 mandatory: 291-464 d. Optional R2: 41-73 d** (H6 4-8, H7 6-10, K11 12-18, M3 4-7, T11 15-30).
**R3: 84-132 d** (NL-0 11-17, NL-1 38-60 including the research NL-R, NL-1b 10-15, NL-2 25-40).

The completeness review of 2026-12-24 added these items to the totals:

- new WPs: D1 (author docs), X8 (time-off sources), O2a (private hooks as plugins, split from O2);
- wider scope: G2 (case-file format), T2 and F5 (more value sets), K7 (links, language data), K8 (full prompt
  inventory), K9 (more value sets, letters, permits data), H5 (emergency recipients), K10 (register gate), T8 (all
  member-count sites);
- NL-0: Atw vectors and its docs page;
- NL-1: box 3 asset classification, 1 January values, case suite.

With one agent per WP, wave durations are set by their longest WP: roughly 8-12, 8-12, 10-15, 11-16, 8-12, 4-6,
10-15 and 6-10 working days, so about 66-101 working days of calendar time for R2. Review by one maintainer is the
real bottleneck; the waves are sized so that each has at most about ten open pull requests at once.

### 1.1 Dependency graph (hard edges)

```
R1 ─► G1 ─► F1 ─► F2 ─► F4 ─► F6 ─► F7 ─► F8 ─► X1..X8 ─► F9 ─► O2b
                                    F7 ─► O2a ─► O2b ;  F7 ─► D1 ;  X6 ─► X8
R1 ─► G2 ─► T1 ─► T2 ─► T4 ─► T8 ─► T9 ─► NL-1
                  T2 ═► T7 (after T2 is deployed) ─► T10 (contract, after one more release)
R1 ─► G3 ─► G4 (rehearsal for every schema-changing WP)
R1 ─► K1 ─► K2 ─► K3, T2(frist sites), H3(frist sites) ─► K5
            K1 ─► K4 ─► K6, K7, K8, K9 ─► K10 ─► NL-0 ─► NL-1, NL-1b ─► NL-2
            X4 ─► NL-0 ;  T10 ─► NL-1 for a household that moved in during the tax year (ADR 0006 §8.12)
R1 ─► M1 ─► (every pack and plugin ledger)
R1 ─► H1 ─► H2, H3 ;  H4 (needs K2) ─► T8 ;  H4 ─► H5
T1 ─► T3 ─► T5 ─► NL-1b ;  T1 ─► T6 ─► T9
I1 ─► S1 ─► I3 ─► S3 ─► I4 ;  I2 (FTS) ─► NL-0
F7 ─► F10 ;  F9 ─► K11 (opt)
```

---

## 2. Wave 0: safety nets and first seams

- **Start:** right after R1 lands. Every WP depends only on R1, except the merge-order constraints below.
- **Root owner:** F1. Named exceptions: G1 (new test files), G3 (`cmd/lifeholder/main.go` subcommand dispatch lines
  and new files).
- **Single-owner files:** `Makefile` → G4.
- **Merge order:** G1, G2, G3, G4, K1, M1, K2, T1, H1, F1 (O1 is in the deployment repository).
- **Core-ledger blocks:** M1 (none), K2 (block 1), T1 (block 2).
- **Rehearse:** M1, K2, T1.

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| G1 | Composition golden | 1-2 | R1 | none |
| G2 | German tax golden and the tax case format | 3-4 | R1 | none |
| G3 | `lifeholder verify` | 3-5 | R1 | new read-only command |
| G4 | Rehearsal kit | 2-3 | G3 (merge after) | none |
| O1 | Pin image tags, fix the restore drill | 1 | — | deployment repo only |
| K1 | Region kernel (R-1, R-2) | 4-6 | R1 | none |
| K2 | Household settings | 5-8 | K1 (merge after) | expand + startup fill · *rehearse* |
| M1 | One ledger per source: runner and migtest | 4-6 | R1 | first multi-ledger binary · *rehearse* |
| T1 | Tax seam phase A | 6-10 | G2, G4 (merge after) | expand · *rehearse* |
| H1 | Household API renames with aliases, settle gate | 5-8 | R1 | additive API |
| F1 | Capability interfaces and collectors | 8-12 | G1 (merge after) | none |
| NL-R | NL research verification (R3 budget) | (in NL-1) | — | none |

**G1 Composition golden.**
Scope: a test that builds the app the way `newE2E` does (`cmd/lifeholder/wiring_test.go:42`) and writes a sorted JSON
of every registry: modules; event handlers; public and API routes; multipart prefixes; RPC procedures (Public, Agent);
tools with scopes, taint and autonomy defaults; job and periodic kinds; event kinds; triggers; record and chunker
kinds; health sources; system rules; subject-facts kinds. `-update` rewrites it.
Owns: new `cmd/lifeholder/composition_test.go`, `cmd/lifeholder/testdata/composition.golden.json`.
Verify: three consecutive runs byte-identical; CI job.

**G2 German tax golden and the tax case format.**
Scope:
- evaluation drafts, the sheet, the estimate (both variants), deadlines and announced kinds for 2025 and 2026 over
  R1's demo seed and the existing tax fixtures, as JSON;
- a normaliser that strips a `de:` prefix from rule ids (for T2, T7);
- the case-file format and runner of ADR 0006 §10 (`internal/platform/taxsys/taxtest`, aliased into `sdk/` by F7),
  with the German `own` edge cases the golden already exercises written as the first case files.
Owns: new `internal/tax/golden_test.go`, `internal/tax/testdata/golden/**`, `internal/tax/testdata/cases/**`, new
`internal/platform/taxsys/taxtest/**`.
Verify: stable across runs; fails on any changed amount, finding or date; the case runner passes on the German
cases.

**G3 `lifeholder verify`.**
Scope: the read-only command of ADR 0011 §3 (canonical JSON per household: tax estimates, findings and sheets, wage
summaries, invest ledger totals, retention decisions, task and deadline due dates, settle balances, net-worth totals,
enabled units, ledger versions), per member scope, system role only for the fan-out; `--diff a.json b.json
--allow <file>`.
Owns: new `internal/platform/verify/**`, new `cmd/lifeholder/cmd_verify.go`, dispatch lines in
`cmd/lifeholder/main.go`.
Verify: two runs on the demo database identical; diff tool tests.

**G4 Rehearsal kit.**
Scope: `make rehearse DUMP=<file> NEW=<image> OLD=<image>` implementing ADR 0011 §3 step 4 (restore with the four
roles of `deploy/db-init.sql`, verify A with the old image, migrate with the new image as `lifeholder_owner` with
timings, `SchemaRLSCheck`, row counts, policies, grants, verify B, allowlisted diff, rollback start of the old image,
report); `docs/operations/rehearsal.md`; allowlist format.
Owns: new `scripts/rehearse/**`, `docs/operations/**`; the `rehearse` target in `Makefile`.
Verify: CI runs it against a dump of the synthetic demo database; the operator runs it once on the real newest dump
with identical images (expected: empty diff).

**O1 Pin image tags, fix the restore drill** (deployment repository).
Scope: reference the dated image tag that the build already pushes (`Makefile:223`) instead of `latest`;
`imagePullPolicy: IfNotPresent`; record the R1 tag as the first rollback point; the documented restore drill restores
with the four roles and migrates as `lifeholder_owner`.
Verify: a deploy of the same tag is a no-op; a revert to the previous tag is one line.

**K1 Region kernel (R-1, R-2).** ADR 0005.
Scope: `region.Calendar` with holiday purposes, `DeadlineRules`, `Resolver`, the neutral calendar, the German
implementation (today's `frist` bodies; Länder holiday data with DE-BE verified, the others `verified: false`);
`frist` and `calendar.Berlin*` become delegates; parity test 1990-2100 and 2020-2035 issue days; an archtest rule
forbidding new `frist` imports.
Owns: new `internal/platform/region/**`; `internal/tasks/port/frist/**`; `internal/calendar/holidays.go`; new
`internal/archtest/frist_imports_test.go`.
Verify: parity test; all module tests unchanged; composition and tax goldens unchanged.

**K2 Household settings.** ADR 0004 §4.
Scope: migration adding `households.country, region, timezone, currency, locale_default, address` (no data in SQL);
startup fill in identity (enumerate households, write in a member's scope; values from `HOUSEHOLD_COUNTRY`,
`HOUSEHOLD_REGION`, `HOUSEHOLD_TZ`, `SHIPMENTS_RECIPIENT_PLZ`, else `region.Default()`); settings port with 30 s cache
and invalidation on `identity.household_updated`; `UpdateHousehold` fields for the owner role; proto `Household`
fields 5-10, `Me` fields 8-9 (`enabled_modules`, `packs`, filled with all built modules and `["de"]` until F4/K4); a
Household section in Settings. The documented rule of ADR 0004 §4: an existing household with an empty country counts
as `DE`, so the first start of this release fills every existing household with `DE`.
Owns: `internal/identity/**`; `proto/lifeholder/identity/**`; new `web/src/modules/settings/Household*.tsx`;
migration in block 1.
Verify: identity tests; GetMe contract test; rehearsal: existing households get DE / DE-BE / the configured zone / EUR
(allowlist: the new fields).

**M1 One ledger per source.** ADR 0003.
Scope: `db.Source` and the multi-source runner with `WithTableName`, adopt (idempotent), grants by pattern over
`goose_%version`; `db.Migrate` keeps its signature as a core-only wrapper; `dbtest` sources and the `goose_` allowlist;
`internal/platform/migtest` (CheckLedger, CheckReferences, CheckAdoptable, `NO FORCE`/`FORCE` pairing, the
system-columns header); `versions.txt` accepts `V moved <source>`; `lifeholder migrate status`;
`dbtest.SeedHouseholdN(t, adults, children)` next to the two-member seed, for the household suites of H1-H4.
Owns: `internal/platform/db/**`; `internal/platform/dbtest/**`; new `internal/platform/migtest/**`;
`migrations/migrations.go`; `internal/archtest/migrations_test.go`.
Verify: unit tests with a fake second source; adopt idempotency; rehearsal: core ledger unchanged, nothing adopted,
zero DDL.

**T1 Tax seam phase A.** ADR 0006 §1-2.
Scope: `taxsys` interfaces; `deSystem` adapter in package `tax` (Evaluate, variants, Choice codec onto `assessment`,
Deadlines, Wanted lifted out of `announceDeadlines`, Prepayments); `Service.system(y)`; migration adding
`tax_years.jurisdiction` (compat default `'DE'`), `settings`, `params_version`, `params_state`.
Owns: new `internal/platform/taxsys/**` except G2's `taxtest/`; `internal/tax/**` except G2's files; migration in
block 2.
Verify: G2 unchanged; composition golden unchanged; rehearsal (expand only, `verify` A = B).

**H1 Household API renames with aliases, settle gate.** ADR 0008 §5, §7.
Scope: `WHOSE_OTHERS`, `ASSIGNEE_OTHER`/`ASSIGN_TO_MEMBER`/`ROTATION_ROUND_ROBIN` aliases (member-id fields come in
H3), `PERSON_OTHER` + `member_id`, `TAX_PERSON_ROLE_PARTNER` alias, home's `GetBriefResponse.others_shared_changes = 8` (both filled),
new AppError values for the two spouse reasons (old ones still returned for one release where clients need them; web
maps both), the agent tool output field `hidden_from_spouse` emitted under both names, settle gated to exactly two adults with an explicit error, web
settle hidden otherwise.
Owns: `proto/lifeholder/{actions,tasks,budget,home,settle}/**`; in `proto/lifeholder/tax/v1/tax.proto` only the
`TaxPersonRole` enum; `proto/lifeholder/common/v1/errors.proto`; `internal/finance/tools.go`,
`internal/finance/port/cash.go`; `internal/home/**`; `internal/settle/**`; `web/src/i18n/errors.ts`;
`web/src/modules/{settle,home}/**`. Changes the MCP and AppError goldens.
Verify: `buf breaking` (`FILE`, `WIRE_JSON`) passes; a test sends the old JSON names and enum names and gets the same
results; MCP golden diff reviewed; settle 1-, 2- and 3-member tests.
As built (review of wave 0): budget got the `PERSON_OTHER` alias only. Its `member_id` next to `payday_person` needs
`internal/budget` (`http.go`, `rpc.go`, the payday settings), which H1 did not own, and ADR 0008 §7 leaves it to "whoever
next owns `internal/budget`": no WP of waves 1-2 does yet. The integrator assigns it before the switch release
flips `PERSON_OTHER` first (H3 is the natural owner: the same member-id pattern, and nobody else holds
`proto/lifeholder/budget/**` in wave 1).

**F1 Capability interfaces and collectors.** ADR 0002 §1-2.
Scope: lists 2-7 and 11-14 of ADR 0002 become capabilities, one list per PR, each with today's values; the job-kind
namespace check with a grandfather table. Capabilities that packages owned by other wave-0 WPs would implement
(`internal/tax`, `internal/identity`, `internal/home`, `internal/settle`) are supplied temporarily by a core provider
`internal/platform/module/legacy_lists.go` and moved by their owners later. Fan-ins (list 15) are F2's.
Owns: `internal/platform/module/**`; root files `cmd/lifeholder/{app.go,wire_modules.go,wire_mcp.go,multipart_test.go}`;
the `module.go` (or a new `capabilities.go`) of notify, share, mcp, documents, finance, invest, mail, calendar, drive,
shipments, payroll, fx, syshealth, pipelines.
Verify: composition golden byte-identical after every PR; full e2e.

**NL-R NL research verification** (starts now; counted in NL-1).
Scope: close the open items before any NL value is marked verified: 2025 bracket bounds; 2027 IACK and 2026 AK maxima;
2027 box 3 allowance and other-assets rate; final 2025/2026 bank and debt rates; box 2 2027; whether the 1 May 2027
filing deadline rolls; the exact list of allocable items (art. 2.17 Wet IB 2001); the own-home allocation condition for
fiscal partners; whether box 3 income and personal deductions enter the general tax credit's phase-out base; the AHK
payout phase-down; rent-notice and telecom article numbers; bank CSV and MT940 layouts.
Added by the completeness review:
- whether 30 % ruling holders from before 2023 keep the partial non-resident option for boxes 2 and 3 in 2025-2026;
- the M-form due date and what it requires;
- which annual statements (jaaroverzicht) of NL banks and brokers state the 1 January value;
- the reisaftrek OV distance table;
- Belastingdienst worked examples usable as tax cases (ADR 0006 §10).
Output: sourced notes and draft catalogues.
Owns: new `docs/research/nl/**`, new `packs/nl/data/**` (drafts; not compiled until NL-0).

---

## 3. Wave 1: composition, vocabularies, expand only

- **Start:** G1, F1 merged (F2); G2, T1 merged (T2, T3); K1, K2 merged (K3); H1 merged (H2, H3); G4 merged (all
  schema WPs).
- **Root owner:** F2 (merges last and applies the root requests of K3, T2, H3). Named exception: F3
  (`cmd/lifeholder/refkinds_test.go`).
- **Single-owner files:** `Makefile` → I2 (none expected).
- **Merge order:** F3, K3, T2, T3, H2, H3, I1, I2, F2; then sweep **S1**.
- **Core-ledger blocks:** T2 (1), T3 (2), H2 (3), H3 (4), I1 (5), I2 (6).
- **Rehearse:** T2, T3, H2, H3, I1, I2 (I2 timed).

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| F2 | Component graph, host, Bind, fan-ins | 8-12 | F1 | none |
| F3 | Record kinds and AppError extension | 2-3 | F1, H1 | additive API |
| K3 | Region call sites in seven modules | 3-5 | K1, K2 | none |
| T2 | Tax vocabulary expand | 6-11 | T1, K1 | expand · *rehearse* |
| T3 | Payroll expand | 8-12 | T1 | expand + backfill · *rehearse* |
| H2 | Approval quorum | 3-5 | H1 | expand · *rehearse* |
| H3 | Tasks by member id | 3-5 | H1, K1 | expand · *rehearse* |
| I1 | Locale registry and server catalogue | 6-9 | K2 | expand · *rehearse* |
| I2 | Full-text search configuration | 3-5 | G4 | **table rewrite** · *timed rehearsal* |

**F2 Component graph, host, Bind, fan-ins.** ADR 0001 §3-5.
Scope: `component` entries for every module in today's order; `Host` over `wireDeps`; `Provide/Require/Use/Lazy/
Contribute/All`; `Bind` replaces the 18 late bindings and forward closures (`wire_modules.go:168-403`); list 1 and the
fan-ins of list 15 (notify subjects, export and emergency parts, home cards) become contributions; wires
`host.Regions()` into the modules that K3, T2 and H3 converted.
Owns: `cmd/lifeholder/**` (exclusive); new `internal/platform/host/**`, `internal/platform/plugin/**`;
`internal/platform/module/**`; `internal/home/**`; the contribution sides in `internal/{notify,export,emergency}`.
Verify: composition golden identical; full e2e; a test that `Lazy` cycles resolve.

**F3 Record kinds and AppError extension.** ADR 0002 §4.
Scope: `Ref.kind_name` and `RECORD_KIND_EXTENSION = 100`; `APP_ERROR_EXTENSION` with `<unit>.<code>` reasons and
per-unit error goldens; the web error mapper accepts extension reasons.
Owns: `proto/lifeholder/common/**`; `internal/platform/apperr/**`; `internal/platform/refs/**`;
`cmd/lifeholder/refkinds_test.go`; `web/src/i18n/errors.ts`.
Verify: `refkinds_test`; apperr golden; `buf breaking`.

**K3 Region call sites in seven modules.** ADR 0005 §3 R-3.
Scope: budget (2), cases (2), dunning (1), forecast (3), receivables (3), retention (1), shipments (28): 40 sites move
to `deps.Regions.For(ctx, sc)`; each module's existing dependency struct gains an optional `Regions` (nil = the
installation default, unchanged behaviour). Root request to F2: pass `host.Regions()`.
Owns: in `internal/{budget,cases,dunning,forecast,receivables,retention,shipments}` only the files with `frist` calls
and the file declaring the dependency struct.
Verify: module tests unchanged; composition and tax goldens unchanged.

**T2 Tax vocabulary expand.** ADR 0006 §3 step 1, §6 (database part).
Scope: rule-id and origin CHECKs accept both forms; the store reads both, matches both on write, writes bare ids;
`markPrivateDeadlineAnnounced` and announcement checks query both; `taxsys.NormalizeRuleID`; category, form,
tax-class, state and church CHECKs become shapes with `Validate`, and so do the register sets
`tax_purchases.category`, `.depreciation` and `tax_insurances.ins_type` (ADR 0002 §3); `tax_items.form_ref` (dual-written, read with
`COALESCE(form_ref, kz)`); `tax_persons.attrs`; tax's 13 `frist` call sites move to the region rules.
Owns: `internal/tax/**`; `internal/{taxpurchases,taxinsurance,taxtrips,taxbescheid,taxextras,taxunterhalt,taxworkroom}/**`
where validation moves; `internal/platform/taxsys/**`; migration in block 1. Root request to F2: regions into tax.
Verify: G2 unchanged; a test per formerly rejected value (now rejected in Go); rehearsal: `verify` A = B.

**T3 Payroll expand.** ADR 0007 §1-2.
Scope: `payrollsys` interfaces; the German parser implements them and writes both columns and `figures`,
`withheld_tax`, `social_contrib`; `Summarize` moves behind the pack interface; migration with the new columns, the
parser shape CHECK (stored `datev` unchanged) and the backfill under a FORCE lift.
Owns: new `internal/platform/payrollsys/**`; `internal/payroll/**` except `port/`; migration in block 2.
Verify: every payroll fixture re-parsed: figures equal columns; rehearsal: row-by-row parity, `verify` A = B.

**H2 Approval quorum.** ADR 0008 §2.
Scope: `households.approval_policy`; `proposed_actions` and `action_shared` `approvals_needed` + `approvers`; the
replaced `lh_action_shared_sync()`; computation at plan time with the clamp; completion and veto by policy;
compatibility read of rows written by the previous release; `needs_second` dual-written; a `SetApprovalPolicy` RPC in
the actions service that is itself a shared C3 action under the current policy (ADR 0008 §2); `Decision` fields; the decision card shows "n of m approved"; the Russian-only hint at
`internal/platform/actions/policy.go:67` becomes a text key.
Owns: `internal/platform/actions/**`; `proto/lifeholder/actions/**`; `web/src/components/decisions/**`; migration in
block 3.
Verify: 1-, 2- and 3-member suites; the one-member plan completes on the author's approval; a test with rows written
in the previous release's shape; a test that one adult of two cannot weaken the policy alone; rehearsal.

**H3 Tasks by member id.** ADR 0008 §4.
Scope: member-id fields, round-robin rotation over `tasks.rotation_members` (stored `alternate` read as round-robin; no
CHECK change), `nextAssignee`, the ambiguity error,
template wording made neutral, tasks' 6 `frist` call sites to the region rules; member chips in the tasks page.
Owns: `internal/tasks/**` except `port/frist/`; `proto/lifeholder/tasks/**`; `web/src/modules/tasks/**`; migration in
block 4. Root request to F2: regions into tasks.
Verify: tasks suites with 1 and 3 members; two-member behaviour unchanged; rehearsal.

**I1 Locale registry and server catalogue.** ADR 0009 §1-3.
Scope: `i18n` package (Text, Bundle, Localizer, CLDR plurals), locale registry and fallback chain, `users.locale`
shape CHECK, `Me.locale_tag = 10`, `identity.Locale` through the registry; the household's content languages
(`households.content_languages text[]`, `Household.content_languages = 11`, default pack languages ∪ members' locales ∪
`en`, ADR 0009 §1; existing households are filled once with today's fixed set `de, en, ru`, so search does not lose
Russian); a codemod `cmd/lhcodemod i18n` that converts
`texts{ru, en}` structs and `pick(locale, ru, en)` helpers to `Text`; conversion of the packages it owns; share and
export languages become registry-validated strings (`share_bundles.lang` shape CHECK).
Owns: new `internal/platform/i18n/**`, new `cmd/lhcodemod/**`; `internal/identity/**`; `proto/lifeholder/identity/**`;
`proto/lifeholder/{share,export}/**` and their language handling in `internal/{share,export}`;
`web/src/i18n/I18nProvider.tsx` (adopt `locale_tag`); migration in block 5.
Verify: coverage test (en and ru complete); server texts golden in en and ru unchanged; rehearsal.

**S1 Sweep: server texts** (integrator, after every wave-1 merge).
Run `lhcodemod i18n` over the remaining packages; one mechanical PR; texts golden unchanged.

**I2 Full-text search configuration.** ADR 0009 §5.
Scope: `lh_fts_config()` over every built-in Snowball configuration; `documents_lang_config` as a wrapper;
`documents_query(groups, configs)` with the old signature kept; `chunks.tsv` re-created over the function; `chunks.lang`
shape CHECK; Go `FTSConfig` and `GuessLang` from one table, with a test against `pg_ts_config`; query expansion as
`map[lang][]string` over the household's content languages, its schema rendered from them and the language set in
its cache key (the instruction text moves into the prompt registry in K8); the trigger plus backfill fallback ready
behind a flag. Root request to F2: the content languages reach search through the identity settings port.
Owns: `internal/platform/index/**`; `internal/search/**`; the files in `internal/documents` that call
`documents_query`; migration in block 6.
Verify: search tests in de, en, ru; a `GuessLang` corpus with nl/de and ru/uk pairs; rehearsal with the rewrite's
duration recorded; the fallback decided by that duration.

---

## 4. Wave 2: optional modules, registries, tax API, persons → release r2.0

- **Start:** F2 merged (F4, K4); F2, F3 merged (F5); T2 merged (T4, T6); T3 merged (T5); T2 **deployed** to the
  reference deployment for one release (T7); K3, T2, H3 merged (K5); K2, I1 merged (H4).
- **Root owner:** F4 (applies the root requests of K4, T7).
- **Single-owner files:** `web/biome.json`, `web/package.json` → T4.
- **Merge order:** K5, F5, K4, T6, T5, H4, T7, F4; T4 may merge in wave 3.
- **Core-ledger blocks:** F5 (1), K4 (2), T6 (3), H4 (4), T7 (5).
- **Rehearse:** F5, K4, H4, T7 (allowlist: `de:` prefix), T6.
- **Release r2.0** after the wave: rehearsal of the whole release on the newest dump; release notes.

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| F4 | Optional modules: nil tolerance, disable list, gating test | 10-15 | F2 | none |
| F5 | Vocabularies: open CHECKs, registry, orphan report | 6-9 | F2, F3 | expand · *rehearse* |
| K4 | Pack registry, catalogues, `packs/de` skeleton | 5-8 | F2, K1 | expand · *rehearse* |
| K5 | Remove `frist` | 1-2 | K3, T2, H3 | none |
| T4 | Tax API and web de-enumeration (spans into wave 3) | 15-25 | T2, I1 | additive API |
| T5 | Payroll readers and one surcharge table | 6-10 | T3 | none |
| T6 | Facts and the capital-tax ledger | 8-12 | T2 | expand · *rehearse* |
| T7 | Rule-id rewrite | 1-2 | T2 deployed | data rewrite · *rehearse* |
| H4 | Persons, relationships, N-member wording | 6-10 | K2, I1 | expand + startup backfill · *rehearse* |

**F4 Optional modules: nil tolerance, disable list, gating test.** ADR 0001 §6.
Scope: every `uses` edge nil-tolerant (one consumer per PR); `LIFEHOLDER_DISABLE` with validation and dependency
propagation; `gating_test.go` (per optional component: routes 404, RPC `UnknownService`, no tools, jobs, handlers or
system rules, golden minus its entries); `TestProfiles` with `official` and `core` (K4 and K10 add `de`, `nl`);
`Me.enabled_modules` computed from the enabled set (identity reads it through a port).
Owns: `cmd/lifeholder/**` (exclusive); the constructors of `internal/{emergency,retention,fees,share,export}`.
Verify: gating test per optional component; profile matrix; e2e.

**F5 Vocabularies.** ADR 0002 §3-4.
Scope: `vocab` registry and write-time checks; shape CHECKs for bank providers, account and transaction sources,
document sources, brokers and import sources, carriers, notification channel kinds, workday evidence sources,
subscription categories and tax kinds, and tax tags (`transactions`, `finance_rules`, `finance_tx_split_parts`;
unprefixed = legacy German); `case_items.subject_kind`, `comments.subject_kind` and `cases.kind` (list 25 of ADR
0002); `refs.KindSpec.PrivateOnly`, enforced by the shared writers of chunks, case items, comments and evidence links
(ADR 0002 §5a); proto string keys next to those enums; the syshealth "vocabulary orphans" check.
Owns: new `internal/platform/vocab/**`; `internal/syshealth/**`; the write-path files that store those values in
`internal/{finance,documents,invest,shipments,notify,calendar,subscriptions,cases,comments}` and the chunk writer in
`internal/platform/index` (listed in the PR; not `finance/port/`,
`invest/rsu.go`, `invest/equitybasis.go`, `invest/ledger.go`, `documents/extract.go`, `calendar/holidays.go`,
`calendar/classify.go`); `proto/lifeholder/{finance,documents,invest,shipments,notify,calendar,subscriptions}/**`;
migrations in block 1.
Verify: write-path tests per set; orphan report empty on the rehearsal; `buf breaking`.

**K4 Pack registry, catalogues, `packs/de` skeleton.** ADR 0004 §1, §3, §4.
Scope: `pack.Pack`, `Registrar`, `pack.Get[T]` with neutral defaults; `catalog` loader with schemas, validation,
versions and `Source{Label, URL, Verified, Checked}` plus `status`; `catalog_overrides`; `LIFEHOLDER_PACKS` and its
derivation from household countries, where an existing household with an empty country counts as `DE` (ADR 0004
§4); `region.Default()` from the only enabled pack; the German region and holiday
data move from `internal/platform/region/de` to `packs/de/region` and `packs/de/data/holidays`;
`lifeholder.unit.yaml` of the German pack (Go manifest until F7 generates it); the hard-coded zones in pipelines and
agent schedules (`internal/pipelines/module.go:60`, `internal/agent/schedules.go:23`) read the installation zone, whose
default comes from the enabled pack instead of `Europe/Berlin`. Root requests to F4: `host.Packs()`, the blank import
of `packs/de`, and the `HOUSEHOLD_TZ` default from the pack (`app.go:181`).
Owns: new `internal/platform/pack/**`, `internal/platform/catalog/**`, `packs/de/**`; `internal/platform/region/**`;
`internal/pipelines/module.go`; `internal/agent/schedules.go`; migration in block 2.
Verify: catalogue schema tests; a broken file stops startup naming it; profile `core` boots with no pack; rehearsal.

**K5 Remove `frist`.** ADR 0005 §3 R-5.
Scope: delete `internal/tasks/port/frist`; calendar's 11 uses of its duplicate holidays move to the region; delete the
duplicate.
Owns: `internal/tasks/port/frist/**`; `internal/calendar/{holidays.go,classify.go,tools_workdays.go}`;
`internal/archtest/frist_imports_test.go`.
Verify: build; calendar tests; parity test now runs against recorded vectors.

**T4 Tax API and web de-enumeration.** ADR 0006 §6.
Scope: retire the tax REST twin first if the owner agrees (otherwise widen its enums to strings in the same PR, +5 d);
`GetTaxCatalogue`; `Variant` fields 13-17 and `PersonTax.lines`; string keys for `DeadlineKind` and
`SourceStatusName`; proto string validation lists removed in favour of `Validate`; the web reads the catalogue and
lines; German cards move to `web/src/packs/de/tax/` behind a jurisdiction slot; catalogue labels come from the tax
texts that sweep S1 converted.
Owns: `proto/lifeholder/tax/**`; `internal/tax/{rpc*.go,http.go,views*.go,texts*.go}` and new
`internal/tax/catalogue*.go`; `internal/platform/taxsys/catalogue.go`; `api/tax.yaml`; `web/src/modules/tax/**`; new
`web/src/packs/de/tax/**`; `web/biome.json`, `web/package.json` (wave 2).
Verify: `buf breaking`; tax e2e in en and ru unchanged for DE; G2 unchanged; MCP golden diff reviewed.

**T5 Payroll readers and one surcharge table.** ADR 0007 §2-4.
Scope: `WageSummary` gains generic fields and `Figures`; readers move one per PR (reports, forecast, budget, invest RSU
equity, then health, pension, permits through German accessors); the three copies of the surcharge parameters become
one German catalogue entry.
Owns: `internal/payroll/port/**`; `internal/{health,pension,reports}/**`; the payroll-reading files of
`internal/permits`, `internal/forecast/service.go`, `internal/budget/check.go`, `internal/invest/{rsu.go,equitybasis.go}`;
`internal/payroll/voluntary.go`; `internal/tax/params_payroll.go`; new `packs/de/data/social_insurance/**`.
Verify: reports totals unchanged on the demo data; per-reader tests; `verify` A = B on the rehearsal dump.

**T6 Facts and the capital-tax ledger.** ADR 0006 §5.
Scope: `FactKind`, `FactRequest`, `FactSource` contributions replacing the fixed source struct; generic
`finance.BalanceAt` and `invest.ValuationAt` ports, each value with its origin; a core table
`balance_statements` for values a person enters or takes from an annual statement (`(subject_kind, subject_id)`,
date, amount, origin; `lh_enable_rls`), which override computed values (ADR 0006 §5); "unknown" instead of a guess;
`investtax.Ledger` with the German ledger behind it, including the broker tax-certificate extractor
(`internal/invest/pdf.go`), registered through `Registrar.CapitalTax` of the German pack (K4); parameter state (ADR
0006 §7): years whose system reports a new parameter version are re-evaluated at start, with the findings
`core:PARAMS_PROVISIONAL`, `core:PARAMS_FINAL` and `core:PARAMS_MISSING` (ADR 0004 §10).
Owns: `internal/platform/taxsys/facts.go`; `internal/tax/{sources*.go,build.go,service.go}` and new
`internal/tax/facts*.go`; new
`internal/finance/port/balances.go`, `internal/finance/balance_at.go`; `internal/invest/port/valuation.go`,
`internal/invest/{ledger.go,pdf.go}`; new `internal/platform/investtax/**`; migration in block 3.
Verify: G2 unchanged; `BalanceAt` equals net worth's snapshot for the same day on the demo seed; an entered value
wins over a computed one; invest ledger tests; rehearsal (expand only).

**T7 Rule-id rewrite.** ADR 0006 §3 step 2.
Scope: the rewrite migration with FORCE lifted on `tax_years`, `tax_findings`, `tax_items`; new rows written
qualified; readers of `proposed_actions.cites` and of tax event payloads normalise ids. Root request to F4:
`adapters_deadlines.go` normalises ids in deadline payloads.
Owns: `internal/tax/store.go`; the cites readers in `internal/platform/actions/**`; migration in block 5.
Verify: rehearsal: findings per local id and year unchanged, allowlist = `de:` prefix only; the previous release
(T2's) started on the rewritten copy works (rollback check).

**H4 Persons, relationships, N-member wording.** ADR 0008 §1, §6.
Scope: `household_persons`, `household_relationships`, the startup backfill (persons per user; `married`,
`source = migrated` for two-user households with tax years) and a one-time confirmation; persons and relationships in
the identity port and API (`Household.persons = 12`); export by member name with a members manifest; the agent's
household sentence from data; `document_extraction` v2 person mapping; workroom default share 100 / adults; member
names instead of "partner" in the payroll agent's answers and the export wiring (ADR 0008 §6); web member palette and
pickers, including the comment reviewers. Root request to F4: the person label in `cmd/lifeholder/wire_export.go:296-301`.
Owns: `internal/identity/**`; `proto/lifeholder/identity/**`; `internal/export/{store.go,archive.go}`;
`internal/payroll/agent.go`; `web/src/components/comments/**`;
`internal/agent/prompt.go`; `internal/documents/extract.go`; `internal/taxworkroom/port/port.go`; `web/src/app/me.ts`,
`web/src/ui/kit/Avatar.tsx`, `web/src/modules/documents/parts.tsx` and the other member-picker sites (listed in the
PR, not in `web/src/modules/tax`); migration in block 4.
Verify: 1-, 2- and 3-member suites; export golden; prompt snapshot; rehearsal (allowlist: persons and the migrated
relationship).

---

## 5. Wave 3: German data and law into the pack, web surface

- **Start:** F4, K4 merged (F6, K6-K9); I1 and S1 done (I3); H4 merged (H5, H6).
- **Root owner:** none; H5 owns `cmd/lifeholder/main.go` dispatch lines and a new `cmd_household.go`.
- **Single-owner files:** `web/biome.json`, `web/package.json` → F6 (T4 hands them over at the wave start).
- **Merge order:** K6, K7, K8, K9, F6, I3, H5, H6, T4; then sweep **S3**.
- **Core-ledger blocks:** K9 (1), H5 (2), H6 (3).
- **Rehearse:** K9, H5, H6.

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| F6 | Web plugin surface and render-time gating | 5-8 | F4, K4 | none |
| I3 | Web dictionaries per locale | 5-8 | I1, S1 | none |
| K6 | German catalogues A: finance side | 8-12 | K4 | none |
| K7 | German catalogues B: documents, mail, tasks and the rest | 11-16 | K4 | none |
| K8 | Prompt fragments, redaction recognisers, glossary | 6-10 | K4, H4, I2 | none |
| K9 | Regimes: rent, dunning, contracts, utilities, permits, inventory | 11-16 | K4 | expand · *rehearse* |
| H5 | Invites, household administration, emergency recipients | 6-9 | H4 | expand · *rehearse* |
| H6 | Hide a booking from some members (optional) | 4-8 | H4 | expand · *rehearse* |

**F6 Web plugin surface and render-time gating.** ADR 0001 §10.
Scope: manifest `requires`, `settings` slots and `health` labels; the six Settings → Connections cards move into
their modules' manifests in today's order; `ModuleGate` and navigation filtering by `GetMe.enabled_modules`; three
static globs over `modules/`, `plugins/`, `packs/`; the module boundary lint with an exemptions file; syshealth labels
from manifests; web dates use the household's time zone from `GetMe` instead of the constant
(`web/src/ui/kit/dates.ts:11`); the server fills `Me.enabled_modules` and `Me.packs` from F4's enabled set.
Owns: `web/src/app/**`; `web/src/modules/registry.ts`; `web/src/modules/settings/**`; the `index.ts` manifests of every
web module except `tax`; `web/src/modules/syshealth/labels.ts`; `web/src/ui/kit/dates.ts`; the GetMe handler file in
`internal/identity`; `web/biome.json`, `web/package.json`.
Verify: DOM snapshot of Settings unchanged; e2e: a disabled module has no route, navigation entry or chunk fetch;
bundle budget.

**I3 Web dictionaries per locale.** ADR 0009 §4.
Scope: `en` as the eager reference, lazy per-locale loaders, `translate` accepting both shapes, `INTL_LOCALE`, plural
and decimal helpers replacing the binary branches, `<html lang>` and a per-locale PWA manifest; the codemod for module
dictionaries.
Owns: `web/src/i18n/**`; new `scripts/codemods/web-i18n/**`; `web/public/manifest*.json`; `web/index.html`.
Verify: i18n tests over every manifest; en and ru e2e unchanged; bundle budget.

**S3 Sweep: web dictionaries** (integrator, after every wave-3 merge).
Run the web codemod over all `web/src/**/i18n.ts`; one mechanical PR; e2e unchanged.

**K6 German catalogues A: finance side.** ADR 0004 §3.
Scope: bank CSV profiles and the DK MT940 dialect; the merged merchant and institution catalogue (finance merchants,
receipt aliases, subscription identities and detection patterns, prices shops, account kinds); category tree and tax
tags; keyword rules and bank transaction codes; consumers read them through `pack.Get`/`catalog.For`.
Owns: `internal/finance/{csvimport.go,mt940.go,importer.go,merchant.go,receiptalias.go,kinds.go,category.go,rules.go,rules_union.go,pairs.go,pairsignals.go}`;
`internal/prices/shop.go`; `internal/subscriptions/{identity.go,detect.go}`; new `packs/de/data/{finance,merchants}/**`.
Verify: each consumer's existing tests pass with the German data loaded from YAML; categorisation outputs equal on the
fixtures.

**K7 German catalogues B.** ADR 0004 §3, §6.
Scope: mail wordlists and known senders; document classifiers and reference patterns; task templates and the
assessment-notice appeal detector; the broadcasting levy check becomes the generic levies check over pack data;
retention rules; case steps; emergency first steps; fee wordlists; carrier tracking patterns and sender domains;
portal deep links (gesetze-im-internet, authority and carrier pages) in the files it owns become a `links` catalogue
with sources; the language-keyed core catalogues `data/lang/<tag>/` (mail forward headers, ADR 0004 §3).
Owns: `internal/mail/{rules.go,subsignals.go,payables.go,applications.go,forward.go}`; new `data/lang/*/mail/**`; `internal/documents/{references.go,deadlines.go,identity.go,payments.go,dunning.go,nebenkosten.go,pension.go}`;
`internal/tasks/{templates.go,docplan.go,rundfunk.go}` (→ `levies.go`); `internal/retention/rules.go`;
`internal/cases/steps.go`; `internal/emergency/binder_texts.go`; `internal/fees/{detect.go,hints.go}`;
`internal/shipments/{carrier.go,detect.go}`; new `packs/de/data/{mail,documents,tasks,retention,cases,emergency,fees,shipments,levies}/**`.
Verify: module tests unchanged with YAML data; a levies test with two levy-like payments.

**K8 Prompt fragments, redaction recognisers, glossary.** ADR 0004 §1, ADR 0002 §5, ADR 0009 §1, §3.
Scope:
- a prompt fragment registry keyed by task and locale, with prompt versions recorded in the LLM log;
- the core base prompts made country-neutral, plus German fragments;
- redaction recognisers per pack for the existing classes, with the Russian labels moved to `data/lang/ru`;
- the German glossary and the "legal terms stay in the pack language" rule, in prompts and in the web tooltip
  component;
- the country- and language-shaped enums of extraction schemas, rendered from the household's content languages and
  tax catalogue: `language` (`internal/documents/extract.go:74`, `internal/mail/classify.go:60`) and
  `tax_relevance.category` (`extract.go:99`), with task schema versions bumped (one bump together with H4's person
  mapping if H4 has not shipped).

The complete LLM task inventory, so that none keeps German or Russian text in core code:

| Task | File | Goes to |
|---|---|---|
| agent system and schedule prompts | `internal/agent/{prompt.go,instructions.go}` | K8: core base + DE fragment |
| `finance_categorize` | `internal/finance/categorize.go` | K8 |
| `mail_classification.v1` | `internal/mail/classify.go` | K8 |
| `document_extraction.v1`, `document_pages.v2` | `internal/documents/{extract.go,pages_job.go}` | K8 |
| `search_query_expansion.v1` | `internal/search/expand.go` ("an archive in Germany") | K8 (I2 already parameterised the languages) |
| `subscription_terms.v2` | `internal/subscriptions/extract.go:52` ("a German contract") | K8: core + DE fragment |
| `energy_letter.v1`, `meter_reading.v1` | `internal/utilities/{letters.go,scan.go:42}` ("Germany") | K8 |
| `tax_purchase_class.v1`, `tax_insurance_doc.v1` | `internal/tax/{texts_prompts.go,insurance_doc.go}` | T8: German tax system content, unit wording from data |
| `payroll_payslip.v1`, `payroll_certificate.v1` | `internal/payroll/extract.go` | T3/T5: `payrollsys.Pack.LLMSchemas` (ADR 0007) |
| `broker_pdf.v1` | `internal/invest/pdf.go:70` ("the German broker") | T6: German capital-tax ledger |
| `equateplus_pdf.v1` | `internal/invest/eqppdf.go` | X5: the EquatePlus plugin |
| `mail_workday_trip.v2` | `internal/mail/workdays.go` | X8 |

Owns: new `internal/platform/prompts/**`; `internal/platform/llm/redact*.go`; prompt texts in
`internal/finance/categorize.go`, `internal/mail/classify.go`, the prompt sections of
`internal/documents/{extract.go,pages_job.go}`, `internal/search/expand.go`, `internal/subscriptions/extract.go`,
`internal/agent/{prompt.go,instructions.go}`, `internal/utilities/{letters.go,scan.go}`; new
`packs/de/data/{prompts,glossary.yaml}`, `packs/de/redact.go`, `data/lang/ru/redact.yaml`; new
`web/src/ui/kit/Term.tsx`.
Verify: prompt snapshots (German text unchanged except the household sentence); redaction corpus test; an archtest
that core prompt files contain no country name outside fragments.

**K9 Regimes.** ADR 0004 §5.
Scope: `rent.Law`, `dunning.Law`, `subscriptions.ContractLaw`, `utilities.Law`, `permits.ResidenceLaw`,
`inventory.ContentsCheck`; the German code moves behind them unchanged into `packs/de/regimes`; nil = register without
legal checks; deposit-refund and warranty periods via regimes; `rent_leases.city` replaced by the household region and
lease attributes (expand: new `attrs`, CHECK dropped later); the shape CHECKs of `rent_leases.rent_kind`,
`rent_steps.kind`, `rent_requests.kind`, `permit_documents.kind` and `utility_contracts.supply_type`, whose values
stay as legacy German keys (ADR 0002 §3); letters to third parties in the pack's legal language instead of the literal
"German" (ADR 0009 §1); the Berlin immigration-office notes and the AufenthG source list as `regions/DE-BE` and
`legal/permits` data.
Owns: `internal/rent/{legal.go,params.go,letters.go,check.go}`; `internal/dunning/{legal.go,parse.go,reply.go}` and the
check files; `internal/subscriptions/{terms.go,cancellation.go,letter.go,upkeep.go}`;
`internal/utilities/{legal.go,switches_svc.go,projection.go}`;
`internal/permits/{readiness.go,parse.go,trips.go,plan.go,texts.go,http.go}`;
`internal/inventory/hausrat.go`; `internal/receivables/legal.go`; `internal/shipments/purchases.go`; new
`internal/platform/regimes/**`, `packs/de/regimes/**`; migration in block 1.
Verify: module tests unchanged; a test per module with a nil regime (register works, no legal findings); rehearsal.

**H5 Invites and household administration.** ADR 0008 §8.
Scope: `household_invites`, `InviteMember`/`AcceptInvite` binding the OIDC subject on first login, `lifeholder
household create --country <cc>`, a first-run setup form on a fresh install that lists the compiled packs plus "no
country pack" and restarts the process after the choice (packs are enabled only at startup, ADR 0004 §4), a Settings
invite card through the slot (after F6 merges); the emergency release recipients (ADR 0008 §6a: all other adults by
default, confirmation with more than two adults, subsets refused until H6).
Owns: new `internal/identity/invites*.go`; `internal/identity/service.go` (seeding); invite RPCs in
`proto/lifeholder/identity/**`; new `cmd/lifeholder/cmd_household.go`; dispatch lines in `cmd/lifeholder/main.go`; new
`web/src/modules/settings/InviteMember.tsx`; `internal/emergency/{service.go,texts.go}` and `web/src/modules/emergency/**` except `index.ts` (F6's);
migration in block 2.
Verify: e2e with an invite accepted on a second login; two households in one database; the setup form's restart
enables the chosen pack; emergency release to two of two other adults, and a refused subset; an invite in a household
with other adults is a C3 plan under the approval policy, and one adult of two cannot add a member alone (ADR 0008
§8, owner decision 17); rehearsal.
Added by the final review of wave 2: person editing keeps a person's login identity's (`user_id` bound only by the fill
and an invite's acceptance, never changed by a member, also by a trigger) and refuses a private person with a login;
relationship editing follows T8's rule for corrections (ADR 0008 §1, review notes).

**H6 Hide a booking from some members (optional).** ADR 0008 §3.
Scope: `transactions.hidden_from`, the relaxed `transactions_hidden_private` CHECK, `lh_enable_hiding` and the
RESTRICTIVE policy, per-member undisclosed sums with the replaced trigger, hide rules with a member list, a member
multi-select in the web.
Owns: `internal/finance/hide.go`; the hide messages in `proto/lifeholder/finance/**`;
`web/src/modules/money/{hideMessages.ts,drawers/TxHide.tsx}`; migration in block 3.
Verify: RLS isolation suite with three adults; two-member data unchanged; rollback check (the previous release on the
migrated copy cannot see subset-hidden rows as a hidden member).

---

## 6. Wave 4: plugin contract, SDK facade, tax units, German pack modules → release r2.1

- **Start:** F6 merged (F7); T4 merged (T8, K10); H4 merged (T8); K9 merged (K10); S3 done (I4).
- **Root owner:** F7. Named exceptions: F8 (`cmd/lifeholder/wire_mcp.go`), K10 (cases in `TestProfiles`).
- **Single-owner files:** `buf.gen.yaml` → F8; `.github/**` → F7.
- **Merge order:** F8, T8, K10, I4, H7, F7, D1 (D1 may finish in wave 5).
- **Core-ledger blocks:** T8 (1), H7 (2).
- **Rehearse:** T8, H7.
- **Continuing from wave 3** (§0: a WP keeps its ownership until it merges; added by the final review of wave 3):
  - **K9b**, the dunning cut: `dunning.Law` behind `internal/platform/regimes/dunninglaw`, the German law into new
    `packs/de/regimes/dunning/**`, the reply letter in the pack's legal language instead of "German"; owns
    `internal/dunning/{legal.go,parse.go,reply.go}` and the check files, as K9 did. Merges before K10.
  - **H5b**, the first-run setup form (ADR 0004 §4, ADR 0008 §8): the fresh-install marker and the restart hook are
    root requests to F7; the form is `web/src/app/**`, which no other wave-4 WP owns. Its check is H5's unmet one:
    the setup form's restart enables the chosen pack.
- **Release r2.1** after the wave.

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| F7 | Plugin contract, manifests and the SDK facade | 8-12 | F4, F5, F6 | none |
| F8 | Taint in proto options, tools per plugin | 3-5 | F3 | none |
| T8 | Tax units | 7-12 | H4, T4, T7 | expand + startup backfill · *rehearse* |
| K10 | German-only modules as pack modules; tax registers gated by jurisdiction | 7-11 | F4, K4, K9, T4, T6 | none |
| I4 | German UI locale | 5-10 | I3, S3 | none |
| D1 | Author documentation and generated reference | 4-6 | F7 (draft from K4) | none |
| H7 | N-way settle (optional) | 6-10 | H1 | expand · *rehearse* |

**F7 Plugin contract, manifests and the SDK facade.** ADR 0001 §2-3, §7-8, §11.
Scope: `lifeholder.unit.yaml` and `lhgen unit` generating `unit_gen.go`; the startup check of declared vs implemented
capabilities; `plugin.Register`, `ErrNotConfigured`; `AsSystem` only with `system_fanout`; the startup report and the
Settings → System "Units" card; the `sdk/` alias facade for platform packages and the published ports (identity, fx,
finance, tasks, documents, mail readers, shipments, calendar); `sdk/plugintest`, exported migtest and archtest rules;
an archtest rule that `plugins/**` and `private/**` import only `sdk/**`; migration sources collected from the units'
`MigrationsProvider` and passed to M1's runner; the generic upload endpoint (`POST /api/uploads` → blob token) so
plugins need no multipart routes; `CallbackRoutes` with the legacy paths `/api/bank/callback` and
`/api/google/callback` kept by the host (ADR 0001 §9); the trust rules of ADR 0001 §7 in the host and in
`sdk/plugintest` (egress-checked HTTP clients, `Host.ParseBox()`, LLM calls tagged with the unit, export coverage,
units and versions in the startup report); an example plugin built from outside the module in CI.
Owns: new `sdk/**`, `cmd/lhgen/**` except D1's `docs*.go`, `plugins/example/**`; `internal/platform/plugin/**`, `internal/platform/host/**`;
`cmd/lifeholder/**` (except `wire_mcp.go`); new `web/src/modules/syshealth/UnitsCard.tsx`; new
`internal/archtest/sdk_imports_test.go`; `.github/**`.
Verify: composition golden unchanged; the example plugin's CI job; a manifest mismatch fails startup in a test; the
example plugin fails `plugintest` when it dials an undeclared host or leaves an owned table out of export.
Added by the final review of wave 2: the SDK's evidence port applies the private-only rule (ADR 0002 §5a; F5 found no
shared evidence-link writer), and mail and dunning declare `email` and `dunning_letter` `PrivateOnly` (F5 owned
neither; the database checks stay the backstop), which owns their record-kind declarations in `internal/{mail,dunning}`;
the agent reads the household's persons through identity's published port (ADR 0008 §1, review notes).

**F8 Taint in proto options, tools per plugin.** ADR 0001 §9.
Scope: tool options `untrusted_sources` and `reads_mail`; generation fails without a declaration; today's hand table
(`wire_mcp.go:139-160`) becomes the declarations; `protoc-gen-lh-tools` gains `agenttools_import=` and
`registry_package=`; per-plugin `buf.gen.yaml` support. For plugin registries generation also enforces the rules of
ADR 0001 §7: the tool name prefix `<unit>_`, scopes from the core vocabulary only, `MODE_HUMAN_IN_APP` as the default
from class C2 up, and `mail:read:self`/`reads_mail` only with the manifest's `mail` capability.
Owns: `cmd/protoc-gen-lh-tools/**`; `proto/lifeholder/agent/**`; the tool option lines in every tool-bearing proto
(other WPs of the wave rebase onto them); `buf.gen.yaml`; `cmd/lifeholder/wire_mcp.go`.
Verify: MCP golden unchanged (same taint per tool); test protos without a declaration, with an unknown scope, with a
C3 `agent_apply` default and with an unprefixed name each fail generation.

**T8 Tax units.** ADR 0006 §4.
Scope: `tax_units`, `tax_unit_members`, `tax_years.tax_unit_id` with the partial unique index, `tax_persons.person_id`;
the idempotent startup backfill; German units read relationships instead of member counts at all 20 lines of ADR
0006 §4, with the archtest rule against `len(…Persons) == 2`; the tax prompts (`tax_purchase_class.v1`,
`tax_insurance_doc.v1`) describe the unit from data; `de:UNIT_CONFIRM`; the engine detects the old uniqueness
constraint and keeps multi-unit features off.
Owns: `internal/tax/{store.go,compute.go,rules_unterhalt.go,rules.go,rules_small.go,rules_medical.go,medical.go,rules_trips.go,rules_vorsorge.go,bescheid_sim.go,bescheid_compare.go,sheet_kz.go,texts_prompts.go,insurance_doc.go}`
and new `internal/tax/units*.go`; `internal/platform/taxsys/units.go`; new `internal/archtest/tax_units_test.go`;
migration in block 1.
Verify: G2 unchanged; 1-, 2- and 3-member derivation tests; rehearsal: one unit per household with tax years, every
year linked; rollback check (the previous release creates a year on the migrated copy without a duplicate).
Added by the final review of wave 2: before units read relationships, decide whether correcting a confirmed
relationship (open to every member since H4) is a plan its other person approves, and build it so (ADR 0008 §1,
review notes); a two-member household whose persons were filled before its first tax year has no migrated
relationship, which is not "not married".
Added by the final review of wave 3: the rule is built (H5, owner decision 21): a confirmed relationship that binds
another member changes only by `SaveRelationship`'s plan, which that member approves; the migrated one waiting for its
confirmation stays any member's. A login's person's **birth date** is still any member's to set (`UpdatePerson`):
if a German unit reads it (age-related allowances), setting another adult member's birth date follows the same rule
first. The tax prompts' German wording goes into new `packs/de/data/prompts/tax_*.yaml` (K8's registry, the
`prompts_country_test` archtest then covers `texts_prompts.go` and `insurance_doc.go`), which T8 creates.

**K10 German-only modules as pack modules.** ADR 0004 §6.
Scope: `Pack() "de"` on pension, health, taxunterhalt, taxworkroom and taxextras; the donations RPCs move from
taxunterhalt to the core tax service first (aliases on the old paths for one release); forecast reads prepayments
through `TaxSystem.Prepayments`; calendar's workday classification for German tax becomes a German contribution;
the tax registers `taxpurchases`, `taxinsurance`, `taxtrips` and `taxbescheid` answer `tax.not_applicable`, and their
jobs skip, for a jurisdiction whose catalogue does not declare them (ADR 0004 §6); profiles `de` and `core` in
`TestProfiles` (the German modules absent in `core`).
Owns: `internal/{pension,health,taxunterhalt,taxworkroom,taxextras}/module.go`;
`internal/{taxpurchases,taxinsurance,taxtrips,taxbescheid}/{module.go,rpc*.go}` and their job entry points;
`proto/lifeholder/taxunterhalt/**`;
the donations handlers in `internal/tax/rpc_unterhalt.go` and `store_donations.go`; `internal/forecast/sources.go`;
the classification part of `internal/calendar/classify.go`; the profile cases of `TestProfiles`.
Verify: profile matrix; composition golden of `official` unchanged except the donations procedure aliases; a household
with a jurisdiction that declares no registers gets `tax.not_applicable` from each register and no register job.
Added by the final review of wave 2: a register disabled with `LIFEHOLDER_DISABLE` also loses its jobs (its agent
tools and their actions went with its unit in wave 2's finishing pass, ADR 0001 §6; T4's retirement of the tax REST
twin removes its REST paths); the calendar module takes the household's region (its R-3 step, ADR 0005 §3: today it
classifies workdays by the installation's default region).

**D1 Author documentation and generated reference.** ADR 0001 §12, ADR 0004 §10.
Scope: `docs/units/plugin-guide.md`, `docs/units/pack-guide.md`, `docs/packs/de.md` (coverage, maintainers, the
yearly calendar); `lhgen docs` generating the reference of manifest fields, capabilities, extension points, catalogue
schemas and vocabulary sets from the Go declarations; the verification policy; the `CODEOWNERS` entries per pack; a
CI check that the generated reference is current. NL-0 adds `docs/packs/nl.md`.
Owns: new `docs/units/**`, `docs/packs/de.md`, new `cmd/lhgen/docs*.go`, `CODEOWNERS`.
Verify: the example plugin of F7 can be rebuilt from the guide alone (a reviewer who did not write F7 follows it);
`lhgen docs` output is stable.

**I4 German UI locale.** ADR 0009 §6.
Scope: machine translation of the English reference plus review; German overlays for server texts and the German pack.
Owns: new files only: `web/src/**/i18n.de.ts`, `internal/**/locales/de.yaml`, `packs/de/locales/de.yaml`.
Verify: coverage ≥ 95 % for core and the German pack; review sample; screenshot review.
Added by the final review of wave 3: neither half is "new files only" as I1 and I3 built them.
- *Web.* The locale files are every `<file>.de.ts` beside a dictionary (`i18n.de.ts`, `i18n.nav.de.ts`, `shell.de.ts`,
  `errors.de.ts`) and `web/public/manifest.de.json`; `de` itself goes into `LOCALES` (`web/src/i18n/locales.ts`),
  `lang.de` (`shell.ts`), `INTL_LOCALE` (`format.ts`) and `pwa.ts`, and the four `Record<Locale, …>` maps
  (`ui/period.ts`, `ui/DateInputs.tsx`, `components/history/columns.ts`, `modules/inbox/mailDates.ts`) need a `de`
  entry or a fallback (ADR 0009 §4 as built). I4 owns those files and lines too.
- *Server.* No unit loads overlay files (`i18n.Catalogue.LoadOverlays` has no caller), and the server texts are 492
  `i18n.Text` literals without keys (`cmd/lhcodemod texts`); the only keyed interface catalogue is the locale names
  (`internal/platform/i18n/names.go`), which alone decides which locales the server offers. An
  `internal/**/locales/de.yaml` therefore reaches nothing. Before I4's server part: a codemod sweep (as S1) that
  moves each unit's literals into a keyed catalogue, and the root loading every unit's `locales/` (a root request
  to F7). Without them I4 ships the web and the German locale names (so `de` is offered), and the server's own
  texts (to-dos, letters to the member, the invite page) stay English for German members.

**H7 N-way settle (optional).** ADR 0008 §5.
Owns: `internal/settle/**`; `proto/lifeholder/settle/**`; `web/src/modules/settle/**`; migration in block 2.
Verify: property test (transfers settle all balances, at most N−1); N = 2 balances unchanged on the rehearsal.

---

## 7. Wave 5: first integrations as plugins

- **Start:** F7, F8 merged.
- **Root owner:** X2 (the carrier block of `app.go`). Named exceptions: X1 (`wire_notify.go`), X3 (`wire.go` and the
  LLM block of `app.go`, merged after X2), X4 (`wire_finance.go`), each a new `cmd/lifeholder/plugin_<id>.go` with
  one blank import.
- **Merge order:** X1, X2, X3, X4, T9, O2a, NL-0.
- **Core-ledger blocks:** T9 (1). Plugin ledgers are their own.
- **Rehearse:** T9; X1-X4 only when they add plugin migrations; O2a with a distribution's image.
- **Continuing from wave 4** (merged unfinished on `r2/wave4`):
  - **I4**, the German UI: the web dictionaries to ≥ 95 % (41.7 % today), the tax findings' keyed-catalogue sweep,
    `packs/de/locales/de.yaml` and the pack's data catalogues, utilities' and rent's locale mapping (they read `de`
    as `en`), the review sample and the screenshot review;
  - **D1**, the check that a reviewer who did not write F7 rebuilds `plugins/example` from the plugin guide alone,
    and the guide corrected to `sdk/` wherever they disagree.

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| X1 | Notification channels `ntfy`, `webhook` | 2-3 | F7 | env aliases |
| X2 | Carriers `dhl`, `track17`, `gls` | 4-6 | F7 | env aliases |
| X3 | `anthropic`, `openaicompat`, `tei`, `tavily` | 3-5 | F7 | env aliases |
| X4 | `enablebanking` | 3-5 | F7, K2 | env aliases |
| T9 | Unit facts and partner privacy | 3-5 | T6, T8 | expand · *rehearse* |
| O2a | Private hooks become plugins (still in `private/`) | 2-3 | F7 | a distribution's image · *rehearse* |
| NL-0 | Netherlands proof pack (R3 budget) | (11-17) | K4, K6, K7, K8, K10, I2, I3, X4 | none for DE |

**X1-X4 (pattern).** Each integration moves to `plugins/<id>/` with a manifest, its config keys (old names as aliases),
health sources, vocabulary keys, its own ledger if it has tables, its web settings card through the slot, and its tools
golden, its egress hosts and its `plugintest` run (ADR 0001 §7). The core keeps the port. Proof: composition golden
equal except the moved entries (now owned by the plugin), plugin golden, e2e of the integration's settings card.
- **X1** owns `plugins/{ntfy,webhook}/**`, `internal/notify/channel.go`,
  `cmd/lifeholder/wire_notify.go`. Web Push and SMTP channels do not exist today; they are later plugins of the same
  kind.
- **X2** owns `plugins/{dhl,track17,gls}/**`, `internal/shipments/{dhl*.go,track17*.go,gls*.go}`, the carrier block of
  `cmd/lifeholder/app.go`. The recipient postcode comes from the household address (K2), with
  `SHIPMENTS_RECIPIENT_PLZ` as the alias. Carriers a distribution adds stay out of the public repository (ADR 0010);
  the carrier hook keeps working (§0.1 rule 9).
- **X3** owns `plugins/{anthropic,openaicompat,tei,tavily}/**`, `internal/agent/websearch.go` (a neutral port),
  `internal/platform/embed/tei.go`, the provider registrations in `internal/platform/llm/**`,
  `cmd/lifeholder/wire.go` and the LLM block of `app.go`.
- **X4** owns `plugins/enablebanking/**`, `internal/finance/{enablebanking.go,bank.go,http.go,rpc_imports.go}` (the
  country comes from the household instead of `"DE"`; the redirect stays at `/api/bank/callback`, ADR 0001 §9),
  `cmd/lifeholder/wire_finance.go`.

**O2a Private hooks become plugins.** ADR 0010 §2 step 1.
Scope: in a distribution's copy, each R1 hook (a time-off session, a mail workday rule, extra carriers)
becomes a plugin under `private/plugins/*` that calls `plugin.Register` and contributes to the published extension
points (time-off source, mail signal, carrier); `private_on.go` becomes blank imports; the archtest rule that
`private/**` imports only `sdk/**`. The public side only removes hook functions that no plugin needs any more.
Owns: `private/**` (the distribution's copy); the hook functions in the public tree, deleted only after the private build is
green.
Verify: the distribution image's composition golden equals the pre-change image's; rehearsal with that image.

**T9 Unit facts and partner privacy.** ADR 0006 §5.
Scope: `tax_unit_facts`; each person's scoped job writes aggregates after opt-in (the networth opt-in pattern); an
opt-in RPC and a tax-page card; `core:PRIV01` when a requested unit fact is not shared.
Owns: new `internal/tax/unit_facts*.go`; the opt-in RPC in `proto/lifeholder/tax/**`; new
`web/src/modules/tax/UnitFactsCard.tsx`; migration in block 1.
Verify: RLS suite: a partner's accounts never readable, only the aggregate after opt-in; rehearsal.

**NL-0 Netherlands proof pack.** See §11.

---

## 8. Wave 6: remaining integrations, module moves

- **Start:** wave 5 merged.
- **Root owner:** X6 (`app.go`). Named exceptions: X5 (`wire_invest.go`), X6 also `wire_mail.go`, `wire_drive.go`,
  `wire_calendar.go`; X7 (the Klarna block of `wire_finance.go`); K12 (`wire_pension.go`, `wire_health.go`); X8 (the
  calendar-sources block of `wire_calendar.go`, merged after X6).
- **Merge order:** X7, X5, K12, X6, X8; NL-1b and NL-1 when ready.
- **Rehearse:** X6 (mail tables expand), K12 (no schema; image check).

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| X5 | Brokers `ibkr`, `traderepublic`, `equateplus` | 6-10 | F7 | env aliases |
| X6 | `google` + `gmail`, `gdrive`, `gcalendar`; mail signals | 10-15 | F7, K7 | expand · *rehearse* |
| X7 | `klarna`; statement formats `amex`, `paypal` | 3-5 | F7, K6 | none |
| X8 | Time-off and workday-evidence sources | 4-7 | F7, X6 | env aliases |
| K12 | Move pension and health into `packs/de` | 4-8 | K10 | none |
| NL-1b | NL payroll (R3) | (10-15) | T3, T5, NL-0 | — |
| NL-1 | NL tax MVP (R3, starts) | (38-60) | T4, T6, T8, T9, NL-0; T10 for movers | — |

- **X5** owns `plugins/{ibkr,traderepublic,equateplus}/**` (EquatePlus public or private per the owner's decision), a
  new `invest.BrokerSource` port, `internal/invest/{ibkr.go,eqp*.go}` and the import entry points in
  `internal/invest/service.go`, `cmd/lifeholder/wire_invest.go`. `ibkr_connections` stays a core table (ADR 0003).
- **X6** owns `plugins/{google,gmail,gdrive,gcalendar}/**`, `internal/mail/{google.go,gmail.go,port/**}`,
  `internal/drive/**`, `internal/calendar/google.go`, a `mail.Signal` port with the German readers (tax-office notice
  mails, payroll notices, dunning mails) as German signals in `packs/de/mail/**`, root files listed above.
  `google_accounts` stays core-owned; `emails` gains a provider column (expand).
- **X7** owns `plugins/{klarna,amex,paypal}/**`, `internal/mail/klarna.go`, `internal/finance/{klarna*.go,importpreview_paypal.go}`
  and the Amex reader.
- **X8** gives the time-off and workday-evidence integrations a home. Integrations C #11 and #14 had none in the plan.
  - A `calendar.TimeOffSource` port takes contributions.
  - A generic public `timeoff` plugin reads ICS feeds and export files. Its file upload moves from the multipart route
    `/api/calendar/sources/hibob-file` (`app.go:64-66`) to the generic upload endpoint, and the old path stays as an
    alias for one release.
  - The HiBob API reader (`internal/calendar/hibob_api.go`) becomes the public `hibob` plugin. Whether to publish it is
    an owner decision (§12).
  - The workday mail parsing (`internal/mail/workdays.go`, `workdays_desk.go`, task `mail_workday_trip.v2`) becomes
    `mail.Signal` contributions. Travel bookings are public; desk-booking providers come as data.
  - A distribution's own time-off session and mail workday rules (O2a) contribute to the same port. `workday_evidence.source` keys come
    from the vocabulary (F5).

  X8 owns `plugins/{timeoff,hibob}/**`, `internal/calendar/{hibob.go,hibob_api.go,http_sources.go}`,
  `internal/mail/{workdays.go,workdays_desk.go}`, the calendar-sources block of `cmd/lifeholder/wire_calendar.go`.
  Proof: the workday register of the demo seed is unchanged, and so is a distribution's image (§0.1 rule 9).
- **K12** moves `internal/pension` → `packs/de/pension` and `internal/health` → `packs/de/health` (`git mv`, import
  rewrite, no logic change), their web modules to `web/src/packs/de/`, and adds the archtest pack rules (no core
  package imports `packs/**`; packs do not import each other). Proof: build, tests, composition golden unchanged.

---

## 9. Wave 7: distributions, contract release, SDK module → R2

- **Start:** waves 5-6 merged; every expand of R2 deployed to the reference deployment for at least one release (T10).
- **Quiet window** for S7: F9 and F10 run as sweeps with no other WP open in `cmd/lifeholder`, `internal/platform`
  or `sdk`.
- **Order:** F9 (S7a) → O2b → T10 (own release) → F10 (S7b) → M2; optional K11, M3, T11 afterwards.
- **Rehearse:** O2b (image from the distribution), T10 (contract, rollback boundary), M3.
- **Continuing from wave 6** (release notes r2-wave6, open items): X5 (EquatePlus readers, Flex parser), X6 (signals
  checked at pack registration), X8 (workday mail readers as `mail.Signal`, the deprecated upload paths) and the
  plugins' web settings cards. They keep their ownership (§0) and merge before F9's quiet window opens, or rebase onto
  `server/` after F9; none of them may touch `cmd/lifeholder` while F9 runs. *Note of the final review of wave 6.*

| WP | Title | d | Depends | Deployment |
|---|---|---|---|---|
| F9 | `server.Main`, `lifeholder.units.yaml`, `lhbuild` | 4-7 | waves 5-6 | image build changes |
| O2b | Private overlay to its own module; deployment switch | 2-3 | F9, O2a | **image built from the distribution** · *rehearse* |
| T10 | Contract release | 3-5 | all expands deployed | **contract, rollback boundary** · *rehearse* |
| F10 | SDK flip and its own Go module | 6-10 | F7 | none |
| M2 | `lhgen migration new` and `rebase` | 2-3 | M1 | none |
| K11 | Per-household gating (C1) and household time zones (optional) | 12-18 | F9, K10 | none |
| M3 | German legacy tables into the DE ledger (optional) | 4-7 | K12, M1 | adopt · *rehearse* |
| T11 | Tax phase B: German content into `packs/de/tax` (optional) | 15-30 | T8, NL-1 | none |

**F9 `server.Main`, units profile, `lhbuild`.** ADR 0001 §8.
Scope: `git mv cmd/lifeholder/*.go server/` as package `server` with `Main(opts...)` and `WithWebFS`; a three-line
`main.go`; `lifeholder.units.yaml` and `lhbuild` writing `units.gen.go` and `build/units.json`; `make gen-check`; the
public `Dockerfile` copies `sdk/ server/ plugins/ packs/`.
Owns: everything under `cmd/lifeholder/` and new `server/`; new `cmd/lhbuild/**`; `Dockerfile`, `Makefile`.
Verify: composition golden identical; image builds; e2e.

**O2b Private overlay to its own module; deployment switch.** ADR 0010 §2 steps 2-4.
Scope: the private plugins of O2a move to the private distribution module; build tag and `private_on.go` deleted; the
distribution's Dockerfile and Makefile and its nightly build against public `main`; the deployment repository points
at the distribution's image.
Owns: `private/**` (removed); the distribution repository; the deployment repository.
Verify: the composition golden of the distribution image equals the pre-switch image's; rehearsal with the new image.

**T10 Contract release.** ADR 0011 §1; ADRs 0004, 0006, 0007, 0008.
Scope: rule-id and origin CHECKs require a namespace, after repeating T7's two idempotent rewrite UPDATEs (rows the
wave-1 image wrote after a rollback, and a bare row left beside its qualified twin, stay bare); the history revert's
comparison normalises `origin`; one convention for rule ids in the API and in decision cites; read-both code removed; `tax_years` drops
`UNIQUE (owner_id, year)` and the household index, `tax_unit_id` NOT NULL, `jurisdiction` default dropped;
`households.country` and `timezone` NOT NULL; the German payroll parser stops writing the old columns; `needs_second`
no longer written and dropped; deprecated API fields stop being filled only where a release note announced it.
Owns: migrations; the compatibility code paths in `internal/{tax,payroll,identity}` and `internal/platform/actions`.
Verify: rehearsal; release notes name this release as the rollback boundary; multi-unit and two-jurisdiction features
switch on. Before multi-unit switches on: T9b's policy trusts `tax_unit_members`, which any adult of the household
may write, and ignores the members' periods (ADR 0006 §5, final review of wave 6); T10 adds the membership guard and
the period overlap.

**F10 SDK flip and its own Go module.** ADR 0001 §8.
Scope: code moves into `sdk/` package by package (internal packages become aliases, then disappear); archtest: `sdk/**`
imports nothing internal; `sdk/go.mod`; stability lines; `apidiff` in CI; breaking ports as `/v2`.
Owns: `sdk/**`, `internal/platform/**` (sweep), `.github/**`.
Verify: build of the whole tree, the example plugin and a distribution against the new module.

**M2 Ledger tooling.** ADR 0003 §6. Owns new `cmd/lhgen/migration*.go`. Verify: tool tests on a scratch ledger.

**K11 Per-household gating and household time zones (optional).** ADR 0004 §4 (C1), ADR 0005 §3 R-4.
Scope: the six hooks; `module_disabled`; the leak test with a DE and an NL household; the 43 uses of the installation
location and the literal zones move to the household zone. Required before an installation enables two packs without
the experimental flag.
Owns: `server/**`; `internal/platform/{rpc,events,jobs,agenttools}/**` hook files; `internal/pipelines/seeds.go`;
`internal/agent/schedules.go`; `web/src/ui/kit/dates.ts`.

**M3 German legacy tables into the DE ledger (optional).** ADR 0003 §5. Owns migrations moves and splits,
`packs/de/migrations/**`. Verify: schema-equality test; rehearsal with zero DDL.

**T11 Tax phase B (optional).** ADR 0006 §9. Owns `internal/tax/**` German content → `packs/de/tax/**`. Verify: G2
identical; archtest: core imports no pack.

---

## 10. Release gates

| Release | Contains | The reference deployment |
|---|---|---|
| r2.0 (after wave 2) | ledgers, household settings, region port, tax seam expand + rule-id rewrite, payroll expand and readers, quorum, tasks by member, persons, FTS rewrite, vocabularies, optional modules | rehearsal of the release; FTS rewrite duration known; rollback = previous tag |
| r2.1 (after wave 4) | DE as a pack (catalogues, regimes, pack modules), tax API by catalogue, tax units, plugin contract and SDK facade, German UI | rehearsal; the startup report shows `de` and every unit |
| r2.2 = R2 (after wave 7) | integrations as plugins, distributions, contract release, SDK module | image from the distribution; T10 is the rollback boundary |

---

## 11. R3: the Netherlands

| WP | Title | d | Starts | Depends | Exit criteria |
|---|---|---|---|---|---|
| NL-R | Research verification | (in NL-1) | wave 0 | — | every open item closed with a source or marked `[V]` on purpose |
| NL-0 | Proof pack | 11-17 | wave 5 | K4, K6, K7, K8, K10, I2, I3, X4 | profile `core+nl` builds and boots; an NL demo household imports an ING CSV, sees Dutch deadline holidays in due dates, gets a Wet van Dam cancellation date, finds Dutch text; no German unit answers, including the tax registers (`tax.not_applicable`, K10); the pack's suites of ADR 0004 §9 pass |
| NL-1 | Tax MVP | 38-60 | wave 6 | T4, T6, T8, T9, NL-0; T10 for a household that moved in during the year | the worked example of ADR 0006 §8 runs as a test with 2026 parameters; every supported year has case files with an official or published source (ADR 0006 §10); variants explain the allocation range; the provisional-assessment check creates a task; every parameter shows source and state |
| NL-1b | Payroll | 10-15 | wave 6 | T3, T5, NL-0 | synthetic slips of each engine parse into figures; the two-payer credit warning fires; the ruling term watcher creates a task |
| NL-2 | Household administration | 25-40 | after wave 7 | K9, NL-1 | per-module tests from official examples; an allowance repayment-risk finding on the demo seed |

**NL-0 scope.** `packs/nl` manifest (languages `[nl]`, legal terms `nl`, default zone `Europe/Amsterdam`); region NL
(deadline holidays incl. gelijkstelling days 2026-2028, Atw roll, Awb six weeks; ADR 0005 §4); bank CSV profiles (ING,
ABN AMRO, Rabobank; bunq `[V]`) and the `/TRTP/` MT940 dialect; Enable Banking country from the household; Dutch FTS
stop words (the search configuration is already mapped); a partial `nl` locale; NL categories and tags, merchants,
fees, keyword rules; consumer-contract rules; a minimal retention table; task templates (insurance switch window,
filing by 1 May, property-value objection, allowance check); case steps; emergency first steps; prompt fragments and a
glossary; the BSN recogniser for the existing classes; carriers by mail only; an NL demo household; Atw deadline
vectors from official examples (two-working-day minimum, gelijkstelling days, terms over three months); the NL
disclaimer text; `docs/packs/nl.md` with coverage, maintainers and the yearly calendar (ADR 0004 §10).
Owns: new `packs/nl/**`, `web/src/packs/nl/**`, `docs/packs/nl.md`, the NL case in the demo seed.

**NL-1 scope.** `packs/nl/tax`: parameters 2025-2027 with sources and states; box 1 brackets with the
national-insurance premium components and the AOW-age variant; AHK, AK, IACK as full piecewise tables with the
tax/premium split; the deduction cap; box 3 (allowance, rates, debt threshold); box 2 parameters; per-person compute;
the allocation optimiser with breakpoints and the `Objective` hook; deductions (medical costs with threshold and
uplift, gifts incl. periodic, partner alimony, public-transport travel, own home); worksheet per screen and the
pre-fill checklist; the assessment and provisional-assessment parser; deadlines; about fifteen rules (`ALLOC01`,
`VA01`, `LHK01`, `R30-01` with the transitional partial non-resident option `[V]`, medical costs, gifts, public
transport, missing 1 January balances, first-year M-form awareness, foreign dividend tax as an info line, …); texts in
`en` and `nl`; the box 3 and allocation sections of the tax page.
Also in NL-1:
- the box 3 asset classification and legal ownership shares in the NL ledger (`nl_box3_assets`, ADR 0006 §5), with
  defaults from account and asset kinds and an editor on the tax page;
- the 1 January values per account from `BalanceAt`/`ValuationAt` with their origin, where an entered or
  annual-statement value wins over a computed one and an unknown value raises the missing-balances rule;
- the register declarations of the NL catalogue: purchases (medical costs, gifts) and donations; no insurances or
  trips;
- the case suite: the §8 example plus one Belastingdienst example per box, credit and allocable item.

**NL-1b scope.** Parser profiles for two or three payroll engines `[V]` and the annual statement; an NL LLM schema; the
two-payer credit warning; the 8 % holiday allowance check; tax-free travel and home-office allowances against the
workday register; the 30 %/27 % ruling allowance and its term.

**NL-2 scope.** `nltoeslagen` (estimate vs projection, 1 January asset test through `balances_at`, the 2027 limit
changes, the optimiser objective); `nlzorg` (switch window, deductible tracker); NL `rent.Law` (points-based segments,
yearly caps, service charges by 1 July, deposit 14/30 days, initial-rent window), NL `dunning.Law` (14-day letter,
statutory collection-cost scale, statutory interest, limitation), NL contract and energy law; an NL emergency binder.
The `rent.Law` and `dunning.Law` interfaces may change here, now that they have a second implementation.

**Later (not R3):** box 3 actual-return statements, the 2029 actual-return regime (cost bases are kept from now on),
state pension and pension overview parsers, IND permits, property-value and municipal taxes, NL carrier APIs, annuity
room, DEGIRO and Saxo importers, a `QuoteSource` plugin kind for security prices (today only IBKR marks or manual
values), the double-taxation reduction for foreign withholding tax, the MijnOverheid Berichtenbox notification watcher
(a `mail.Signal` of the NL pack after X6), Web Push and SMTP notification channels.

---

## 12. Open questions for the owner

1. **Tax REST retirement** before T4 (recommended; otherwise T4 grows by about 5 d and every enum change is made twice).
2. **Mixed-country installations:** needed? If not, K11 stays optional and a second enabled pack requires the
   experimental flag; if yes, K11 moves before NL-0's public announcement.
3. **Default packs of the official image:** compile `de` and `nl`, enable the countries of existing households
   (recommended), or `de` only until NL-1.
4. **NL parameters policy:** ship NL-1 with values marked "to verify" in the UI (as DE does today), or block until all
   are verified.
5. **Optional household features in R2:** hide from some members (H6) and N-way settle (H7) now, or when a three-adult
   household asks.
6. **Optional moves:** tax phase B (T11) and the German legacy-table split (M3): do, defer, or skip.
7. **Region of existing German households:** confirm `DE-BE` as the filled default (today's calendar); the other Länder
   ship `verified: false`.
8. **Never-optional modules:** confirm the list in ADR 0001 §6.
9. **SDK stability:** stay v0 until a second external plugin exists; timing of F10 (end of R2 or later).
10. **Marital status:** is a one-time confirmation of the migrated "married" relationship acceptable?
11. **EquatePlus:** public plugin or private (affects X5).
12. **Children:** persons without logins in R2 (no minor accounts).
13. **NL law items** for review: the own-home allocation condition for fiscal partners, and whether box 3 income and
    personal deductions enter the general tax credit's phase-out base.
14. **Language-specific features:** the Russian labels of the passport and tax-number recognisers and the
    mail forward headers become core language data (`data/lang/ru`, ADR 0004 §3) and stay. Still open: do the
    permits module's handling of non-German passports, the remittance list and the German Unterhalt case for parents
    abroad stay in the DE pack, move to an optional add-on, or go?
15. **HiBob:** publish the HiBob API reader as a public plugin (X8), or keep it in a distribution. The generic ICS/file time-off import is public either way.
16. **Leaving a household** (ADR 0008 §8): needed in R2 (login deactivation and ownership transfer of household rows),
    or later?
17. **Approval policy changes need the other members' approval** (ADR 0008 §2): confirm that the owner role does not
    bypass this rule.
18. **Moving from Germany to the Netherlands during a tax year:** if supported from the start, NL-1's first year for that household waits
    for the contract release T10 (two jurisdictions per owner and year, ADR 0006 §8.12). Otherwise T10 is not on NL-1's
    path.
19. **Translation workflow:** pull requests only, or a translation platform (Weblate or similar) reading the per-unit
    YAML and the web locale files. The platform needs the web dictionaries as data files rather than TS modules
    (ADR 0009 §4).
20. **Content languages default** (ADR 0009 §1): pack languages ∪ members' locales ∪ `en` for new households.
    Existing households are filled once with today's fixed `de, en, ru` (I1). Confirm both.

## 13. Owner decisions (2026-12-25)

| # | Question | Decision |
|---|---|---|
| 1 | Tax REST retirement before T4 | yes |
| 2 | Mixed-country installations | later: one country per installation; per-household selection stays additive (K11 optional) |
| 3 | Default packs of the official image | compile `de` and `nl`, enable the countries of existing households |
| 4 | NL parameters policy | ship with values marked "to verify" in the UI, as DE does |
| 5 | Hide from some members (H6) and N-way settle (H7) | **in R2** (no longer optional) |
| 6 | Optional moves T11, M3 | defer |
| 7 | Region of existing German households | `DE-BE` |
| 8 | Never-optional modules | as ADR 0001 §6 |
| 9 | SDK stability | v0 until a second external plugin exists |
| 10 | Marital status | one-time confirmation of the migrated relationship |
| 11 | EquatePlus | public plugin |
| 12 | Children | persons without logins in R2 |
| 14 | Language-specific features | an optional `ru` add-on |
| 15 | HiBob API reader | public plugin (X8) |
| 16 | Leaving a household | later |
| 17 | Approval policy changes | need the other members' approval; the owner role does not bypass it |
| 18 | Moving from Germany to the Netherlands mid-year | open: keep T10 off NL-1's critical path, but do not block it |
| 19 | Translation workflow | pull requests for now |
| 20 | Content languages default | as proposed in ADR 0009 §1 |
| 21 | Correcting a confirmed relationship (married / registered partnership / not married) | a plan the other adult of that relationship approves (as #17); T8 and H5 follow it (2026-12-26) |
| 22 | Inviting a member into a household that has other adults | a shared C3 plan the other adults approve; in a one-adult household the owner invites directly (2026-12-26) |
| 23 | Setting a login's birth date | only that person; another adult only through a plan that person approves (as #21); T8 builds it (2026-12-27) |
| 24 | Approval quorum in the database | yes: a guard (trigger) so the app role cannot mark a shared plan approved without the quorum; WP Q1 in wave 4 (2026-12-27) |
| 25 | I4 server half | the keyed-catalogue codemod sweep of the 492 server i18n.Text literals and the root loading every unit's locales/ are approved (2026-12-27) |
| 26 | German UI | offered in `LIFEHOLDER_LOCALES` once at 100 % (2026-12-27) |
| 27 | T9 partner aggregates | visible to the tax unit's members only, not the whole household; WP T9b in wave 6 (2026-12-27) |
| 28 | Overlay plugin ids in public docs | neutral ids; WP O2r in wave 6 (2026-12-27) |
