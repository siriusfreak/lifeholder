# ADR 0002: Registries instead of closed lists, CHECKs and enums

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0001 (units), 0003 (ledgers), 0011 (rollback)

## Context

Adding a module today means editing about two dozen lists in the composition root, in protos, in SQL and in the web.
Several database CHECK constraints and proto enums name providers, formats, countries or languages, so a plugin or a
pack could not even store its rows. The lists, with their anchors:

| # | Closed list | Anchor |
|---|---|---|
| 1 | Module construction and order | `cmd/lifeholder/wire_modules.go:64-110,168-403`; `cmd/lifeholder/app.go:282-315` |
| 2 | Event handlers | `wire_modules.go:423-441` (duplicate check `uniqueHandlers`, `wire_modules.go:412-421`) |
| 3 | Public routes and extra API routes | `app.go:427-435` |
| 4 | Multipart prefixes | `app.go:64-66` (checked by `multipart_test.go` against `api/*.yaml`) |
| 5 | History import kinds | `app.go:774-778` |
| 6 | MCP taint table, mail job and subject kinds | `cmd/lifeholder/wire_mcp.go:119-160` |
| 7 | Generated tool registry, agent scopes, autonomy defaults | `gen/go/lhtools/registry.lhtools.go`; `app.go:334,357-362` |
| 8 | Record kinds | `proto/lifeholder/common/v1/ref.proto:12-39`; `cmd/lifeholder/refkinds_test.go:13-35` |
| 9 | AppError catalogue | `proto/lifeholder/common/v1/errors.proto:44-554`; `internal/platform/apperr/testdata/app_errors.golden` |
| 10 | MCP golden | `internal/mcp/testdata/tools.golden.json` |
| 11 | System health sources | `internal/syshealth/model.go:12-54`; web `modules/syshealth/labels.ts` |
| 12 | Pipelines subject facts | `wire_modules.go:446-448` |
| 13 | Pipelines system rules | `internal/pipelines/seeds.go:30-35`, `seeds_feedguard.go:24` |
| 14 | Derived-record hook lists | `wire_modules.go:180-193,233-235`; interfaces in `internal/documents/service.go:48-51`, `internal/finance/service.go:101-104` |
| 15 | Fan-ins of notify, export, emergency, home | `wire_notify.go:23-31`; `wire_modules.go:346-350,385-390`; `app.go:371-373` |
| 16 | Archtest composition exceptions | `internal/archtest/archtest_test.go:151-153` |
| 17 | Migrations FS and the one ledger | `migrations/migrations.go:9`; `migrations/versions.txt` |
| 18 | Full-text search languages | `internal/platform/index/text.go:215-233`; SQL `CASE lang` in `migrations/20261120080000_search_chunks.sql`, `20261121020000_documents_search.sql:49-93` |
| 19 | Locales | `users.locale` CHECK (`migrations/20261120000100_platform_households_users.sql:18`); `internal/identity/service.go:33-41`; `web/src/i18n/messages.ts:6` |
| 20 | PII redaction recognisers | `internal/platform/llm/redact.go:20-38` |
| 21 | Bank statement formats | `internal/finance/importer.go:28-34`; `csvimport.go:78-152` |
| 22 | Tax rules and parameters | `internal/tax/rules.go:157-196`; `params.go:120` and twelve more `*ByYear` tables |
| 23 | Agent system prompt and task prompts | `internal/agent/prompt.go:70-117` and about fourteen task prompts |
| 24 | Settings → Connections cards (web) | `web/src/modules/settings/SettingsSections.tsx:18-24,169-186` |
| 25 | Polymorphic subject kinds closed in SQL, and privacy rules keyed by kind name | `case_items.subject_kind` (`migrations/20261228060000_documents_versions_cases.sql:78-79`, private-only rules `:89,91`); `comments.subject_kind` (`20270112030000_comments.sql:41`); `chunks_mail_private` (`20261120080000_search_chunks.sql:39`) |
| 26 | Google-shaped mail and calendar columns | `mail/port.Capability` (`internal/mail/port/port.go:16-25`); `emails.gmail_id` shape, `emails.account_id → google_accounts`, `google_accounts UNIQUE (owner_id)` (`20261120030000_mail_mail.sql:9-71`); `calendar_events.working_location` (Google's enum, `20261120110000_calendar_workdays.sql`) |

Job kinds have no namespace check, unlike event kinds (`internal/platform/module/module.go:135-158`).

## Decision

### 1. Every list becomes a collector over capabilities or contributions

Following `TriggerProvider` (`module.go:88-92`): an optional interface, found by type assertion in a `Set` collector,
so adding one changes no existing module. The rule from ADR 0001 decides the form: what the platform collects is a
**capability**; what another unit consumes is a **contribution** to that unit's extension point.

```go
// sdk/module (aliases of internal/platform/module while the facade lives)
type PublicRouter         interface{ PublicRoutes(mux *http.ServeMux) }                 // list 3
type APIRouter            interface{ APIRoutes(mux *http.ServeMux, chain httpx.Chain) } // list 3 (legacy REST)
type MultipartRoutes      interface{ MultipartPrefixes() []string }                     // list 4, legacy REST only
type EventHandlerProvider interface{ EventHandlers() []events.Handler }                 // list 2
type HistoryKindsProvider interface{ RPCHistoryKinds() map[string]history.Kind }        // list 5
type GeneratedToolsProvider interface {                                                 // lists 6, 7
	GeneratedTools(c *connect.Client) ([]agenttools.Tool, error)
	AgentScopes() map[string][]string
	ActionDefaults() map[string]agenttools.ActionDefault
	Taint() agenttools.SourceTable // from proto tool options (ADR 0001 §9)
}
type RecordKindsProvider    interface{ RecordKinds() []refs.KindSpec }                  // list 8
type ErrorReasonsProvider   interface{ ErrorReasons() []apperr.Reason }                 // list 9
type HealthSourcesProvider  interface{ HealthSources() []health.Source }                // list 11
type SubjectFactsProvider   interface{ SubjectFacts() []pipelines.SubjectFacts }        // list 12
type SystemRulesProvider    interface{ SystemRules() []pipelines.SystemRule }           // list 13
type MigrationsProvider     interface{ Migrations() migrate.Source }                   // list 17 (ADR 0003)
type VocabularyProvider     interface{ Vocabulary() []vocab.Entry }                     // §3
type MessageProvider        interface{ Messages() fs.FS }                               // ADR 0009
type PackModule             interface{ Pack() string }                                  // ADR 0004

// Contributions to extension points declared in sdk/ports/<unit> (lists 14, 15, 21, 23, 24):
//   documents.DerivedFollower, finance.DerivedFollower, mail.DerivedFollower,
//   notify.Subject, export.Part, emergency.Part, home.Card,
//   finance.StatementFormat, prompts.Fragment, web settings slots.
```

Lists 18 (FTS), 19 (locales), 20 (redaction), 22 (tax) and 23 (prompts) are covered by ADRs 0009, 0004 and 0006.
List 16 stays and gains pack and plugin rules.

- **List 25** opens to the shape check that `evidence_links` and `chunks` already use (`^[a-z][a-z0-9_]*$`). The
  record-kind registry validates writes, and §5a covers privacy.
- **List 26** stays in R2. The Google plugin keeps `google_accounts` core-owned (ADR 0003 §2), and X6 adds only an
  `emails.provider` column. A second mail provider (IMAP) or calendar provider opens these columns in its own
  expand/contract change; nothing in R2 or R3 needs one.
  *As built (X6, wave 6):* `emails.provider` (`20270204210000`, default `gmail`, shape-checked), written
  with the id of the mailbox plugin (`port.MailboxLink.Provider`). The capability → scope map stays the
  mail module's while `google_accounts.scopes` holds Google's spelling.

**Process.** One closed list per pull request: introduce the interface, make the owning modules implement it with
exactly today's values, replace the hard-coded list by the collector, and prove that the **composition golden** (a
sorted dump of modules, handlers, routes, prefixes, RPC procedures, tools with scopes, taint and defaults, job and
event kinds, triggers, record and chunker kinds, health sources and system rules) is byte-identical.

**As built in wave 0 (F1).** Lists 2-7 and 11-14 are collected in `internal/platform/module`
(`capabilities.go`, `capabilities_tools.go`, `capabilities_derived.go`); the shapes differ from the sketch above
where the code asked for it:

- `module.Capabilities[T](set)` is the generic collector, in module order, and the platform-typed lists have their
  own (`Set.EventHandlers`, `MountPublic`, `MountAPI`, `MultipartPrefixes`, `HistoryKinds`, `Generated`,
  `ToolTaint`, `MailScope`, `HealthSources`, `Derived`). Each refuses a duplicate naming both modules (§6) and checks
  the namespace where the values carry one: multipart prefixes under `/api/<module>`, history kinds and a module's
  generated procedures in `lifeholder.<module>.`.
- **Legacy entries** (`module.Legacy`, `legacy_lists.go`): the composition root supplies a capability on behalf of a
  module whose package does not implement it yet (the packages other wave-0 work packages owned, and those F1 did not
  touch). An entry counts as the module's own; a module that has both is refused, so moving a capability into its
  package (one method) cannot leave the root's entry behind. An entry that no collector reads (a value of none of the
  capability types) stops startup too (`Set.CheckSupplied`). What is left to move are the `hostImpl.supply` calls of
  the components in `cmd/lifeholder/components.go` (until F2: `legacyLists` in `wire_modules.go`).
- List 6 is two capabilities next to the generated registries: `ToolTaintProvider` (what each tool's result can
  carry, hand-written and generated tools alike, until tool specs declare it, ADR 0001 §9) and `MailScopeProvider`
  (mail-gated tools, mail job kinds or kind namespaces, mail record kinds). `GeneratedToolsProvider` has no
  `Taint()`; until the generator writes a registry per unit, the core's one registry is the root's extra provider.
- Lists 12 and 13 are declared in `internal/pipelines` (`SubjectFactsProvider`, `SystemRulesProvider`): their types
  are that module's, which the platform cannot import. The root collects them with `module.Capabilities`.
- List 14 is one platform capability, `DerivedProvider` with followers per source (documents, transactions, emails,
  mail extractions), whose method sets repeat the sources' own interfaces. It becomes contributions to the sources'
  published ports with the component graph (F2).
- Consumers built before the module set exists get the collected values late (`UseDerived`, `UseFacts`,
  `UseSystemRules`, `mcp.Module.UsePolicy`, a late-bound mail classifier). Two cannot yet: search takes its mail
  record kinds at construction and syshealth classifies jobs by its own source table; for both, startup refuses a
  difference from the collected values until their packages read them (F2, F5).

**As built in wave 1 (F2).** List 1 is the component graph (ADR 0001 §5): `cmd/lifeholder/components.go` lists
every module with its `requires` and `uses`, and the 18 late bindings and forward closures of the old
`wireModules` are binds and `Lazy` ports. The fan-ins of list 15 are contributions to extension points the owning
packages declare:

- `notify.SubjectSource` (one reader per subject kind; `Module.UseSubjects`), contributed by tasks, subscriptions,
  tax, finance and, for the decision engine's proposals, notify itself;
- `export.Part` (a table source, summaries, or both, with a rank; `Module.UseParts`) and `emergency.Part` (a register
  with a rank; `Module.UseParts`). The ranks reproduce the order of R1 (the archive's tables, and the binder's
  registers, where the first source of a key wins); a unit's rank puts its part among them. The tax sheets and the
  emergency binder are two summary parts now, so one failing no longer drops the other from the archive;
- `home.Card` (the brief's money, forecast and sources ports, one contributor each; `Deps.UseCards`), contributed by
  finance, forecast and syshealth.

The composition root's legacy entries (`module.Legacy`) are contributions of each module's component too. Lists 14
and 15 are outside the composition golden; `TestFanInContributions` pins their set and order against wave 0.
List 14 is still the platform capability `DerivedProvider`; moving it onto contributions to the sources' published
ports waits for those ports (documents, finance and mail are owned elsewhere in wave 1).

**As built in wave 6 (X7): list 21.** The bank statement formats are three sources now, tried in this order: CAMT.053
and MT940 (finance's readers), the installed pack's statement profiles (data, ADR 0004 §3), and the plugins'
statement formats, contributions `finance.StatementFormat` (published as `sdk/ports/finance/statements`) that
finance's Bind installs (`finance.UseStatementFormats`, the installation's, as `UseCatalogs` is). A format is layouts
in the schema of the packs' profiles (catalogue kind `finance.bank_csv`, read by the same CSV and spreadsheet readers)
and an optional finish step in Go, the plugin's own; its keys may not repeat a pack's. American Express and PayPal
moved from the German pack into `plugins/amex` and `plugins/paypal`, and PayPal's finish step from finance into its
plugin, so finance has no named finish step left (a pack's `finish` field is still read, and refused until finance
has one). The same wave adds finance's extension point `finance.LumpDebitSplitter` (`sdk/ports/finance/lumpdebits`,
contributed by `plugins/klarna`): what an intermediary's bookings and mails look like, which finance's Klarna split
code had hard-wired.

### 2. Job kinds get the namespace check that event kinds have

A module's job kinds must start with its name (`<module>.`), as event kinds do (`module.go:135-158`). Existing kinds
that break the rule are listed in a grandfather table in the test; new ones cannot.

As built (F1): `module.OwnsJobKind` is the rule. River keeps a worker bundle's kinds to itself, so the check is a test:
`moduletest.CheckJobKinds` (`internal/platform/module/moduletest`, for `sdk/plugintest` later) registers each module's
jobs on a collector of its own and reads the kinds by reflection; `cmd/lifeholder/jobkinds_test.go` runs it over the
composed app with the grandfather table, which starts empty (every module kind complied).

### 3. Database value sets: closed for state machines, open for vocabularies

**Rule.** A CHECK stays closed when its values are the core's own state machine (visibility, task status,
`tax_years.status`, roles, reaction kinds, `tax_notices.kind`). It opens to a **shape check** when its values name a
provider, a file format, a country concept or a language.

- The write path validates against a Go registry, `vocab`, that units fill through their manifests and
  `VocabularyProvider`.
- Reading an unknown value (for example after a plugin was removed) never fails; the UI shows "unavailable".
- A syshealth check, **vocabulary orphans**, reports stored keys that no enabled unit registers.
- **Namespaces.** Pack-owned values are written `<pack>:<key>` (`nl:zorgkosten`). A value without a namespace is a
  core value or a legacy German value stored before packs existed; it is never rewritten. This keeps large tables
  (`transactions`, with history and `updated_at` triggers) untouched.

```go
package vocab // sdk/vocab

type Entry struct {
	Set   string   // "shipments.carrier"
	Key   string   // "postnl", "nl:zorgkosten"
	Unit  string   // filled by the host from the registering unit
	Label i18n.Key
}

type Registry interface {
	Check(set, key string) error // AppError invalid_argument, reason "vocabulary.unknown"
	Keys(set string) []Entry
}
```

| Column | Today | New CHECK |
|---|---|---|
| `bank_connections.provider`, `bank_link_attempts.provider` | `IN ('enablebanking')` (`20261120050000_finance_core.sql:15,34`) | `~ '^[a-z][a-z0-9_]{0,39}$'` |
| `accounts.source`, `transactions.source` | `20261229040000_finance_cash.sql:25,33` | same |
| `documents.source` | `IN ('upload','gmail','drive','broker')` (`20261120010000_documents_documents.sql:16`) | same |
| `broker_accounts.broker`, `broker_imports.source`, `broker_events.source`, `instrument_prices.source` | `20270123030000_invest_equateplus.sql:8-16`; `20261120060000_invest_broker.sql:59` | same |
| `shipments.carrier` | `20261120020000_shipments_tracking.sql:30-31` | same |
| `notify_channels.kind` | `IN ('ntfy','webhook')` (`20261201020000_notify.sql:16`) | same |
| `workday_evidence.source`, `.origin`; `workday_log.source` | `20270120010000_workday_evidence.sql:73,75,99` | same |
| `payslips.parser`, `wage_certificates.parser` | `IN ('datev','llm')` (`20261120100000_payroll_payslips.sql:35,70`) | `~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$'`; the stored value `datev` is kept (ADR 0007) |
| `transactions.tax_tag`, `finance_rules.tax_tag`, `finance_tx_split_parts.tax_tag` | German list (`20261120050000_finance_core.sql:109,167`; `20261229030000_finance_tx_splits.sql:47`) | `~ '^([a-z]{2}:)?[a-z0-9_]{1,40}$'`; unprefixed = legacy German tag |
| `subscriptions.category`, `subscriptions.tax_kind` | `20261121030000_subscriptions.sql:36-37,74` | shape; pack categories namespaced |
| `rent_leases.city IN ('berlin','other')` | `20261228030000_rent_rent.sql:29` | replaced by the household region (ADR 0004, rent regime) |
| `tax_*` categories, forms, tax classes, states, church | `20261120070000_tax_core.sql:36-38,54-55,86` and the rebuild blocks in `20261220020000_tax_unterhalt.sql`, `20261220030000_tax_medical.sql` | shapes; the tax system validates (ADR 0006) |
| `tax_purchases.category`, `.depreciation` (`gwg` is German); `tax_insurances.ins_type` (German insurance types) | `20261125010000_tax_purchases.sql:80-82,96`; `20261125020000_tax_insurances.sql:29-34` | shapes; the tax system validates. NL-1 needs `nl:` purchase lines for medical costs and gifts |
| `permit_documents.kind` (`fiktion`, `eat_pin_letter`, `health_card` are German documents) | `20261228020000_permits_permits.sql:52-54` | shape; the existing values stay as legacy German keys, new pack kinds are namespaced (`permits.ResidenceLaw`, ADR 0004 §5) |
| `cases.kind` | `20261228060000_documents_versions_cases.sql:51-52` | shape; pack case kinds namespaced |
| `rent_leases.rent_kind`, `rent_steps.kind`, `rent_requests.kind` (BGB section numbers `558`, `557a`, …) | `20261228030000_rent_rent.sql:33,81,108` | shapes; the existing values are German legacy keys of `rent.Law` (ADR 0004 §5) |
| `utility_contracts.supply_type` (German basic and substitute supply) | `20270118010000_utilities_switch.sql:83-84` | shape; `utilities.Law` validates |
| `case_items.subject_kind`, `comments.subject_kind` | list 25 above | `~ '^[a-z][a-z0-9_]*$'`; the record-kind registry validates |
| `users.locale`, `chunks.lang`, `share_bundles.lang` | ADR 0009 | shapes |

As built for the tax rows (T2): one migration, `20270204020000_tax_vocabulary_expand.sql`; the purchase register's
columns are `tax_purchase_lines.category` and `.depreciation`; the write paths check the values with the tax system's
`Validate` (ADR 0006 §6), which a pack's system provides, rather than with `vocab` (F5).

**As built in wave 2 (F5).** Nine migrations, one per owning module (`20270204080000`-`20270204080800`,
`<module>_vocabulary_shapes.sql`), widen the CHECKs of the table above that are not the tax tables (T2), payroll
(T3) or the rows of later work packages (rent, permits, utilities):

- `internal/platform/vocab` is the registry. A set is named after its column (`shipments.carrier`, the key a
  manifest's `vocabulary` uses, ADR 0001 §2) and lists every column that stores it (`transactions.tax_tag` covers
  `finance_rules` and `finance_tx_split_parts` too; `documents.source` also the text[] of a scan profile). The
  owning module declares it (`vocab.SetsProvider`: shape, namespacing, columns) with exactly the values its CHECK
  had (`vocab.Provider`); other units add keys through `vocab.Provider`. `vocab.New` refuses a set or column
  declared twice, a key declared twice (both units named), a key of the wrong shape, a namespaced key outside a
  namespaced set or in another unit's namespace (the prefix is the pack's unit id), and an unprefixed key that a
  unit other than the owner adds to a namespaced set.
- `Check` answers `*vocab.UnknownError` (`errors.Is(err, vocab.ErrUnknown)`); the modules wrap it in their own
  invalid-input error, so the answer is `invalid_argument` as before, and `vocab.RuleUnknown`
  (`vocabulary.unknown`) is the rule id for a field violation. Labels stay in the web (`Entry.Label` is empty).
- The sets of record kinds (`case_items.subject_kind`, `comment_threads.subject_kind`) are `RecordKinds` sets: their
  keys are the composition's `refs.KindSet` plus the set's own entries (a case item's `note`). The writers keep
  their closed lists for the core kinds: a case item takes the six core kinds of before (the agent's timeline knows
  where their text comes from, which decides what a token without mail access sees) and any kind a pack or plugin
  declares; a comment thread only the three that `lh_comment_subject_vis()` knows, until that function learns more.
- Each module holds a `vocab.Holder`: its own sets and keys until the composition's registry arrives through
  `vocab.Consumer.UseVocabulary`, so a module built alone, in a test or by a root that does not wire the registry
  behaves exactly as before. Finance's holder is the package's (its tax-tag validators run without the service).
- Write paths: shipments (`Add`, `Update`, the mail recorder), notify (`CreateChannel`; a registered kind still
  needs a target check and sender in notify), calendar (imported evidence, the logged days), subscriptions (create,
  patch, list filters), documents (upload, scan profile, list filter), invest (`CreateAccount`; the importers write
  their own registered keys), finance (every tax-tag validator and filter; `insertAccount`, `insertTransaction`; the
  bank provider is a literal until the bank plugin, X1), cases (kind; item kinds), comments (thread subjects).
- Proto: answers carry a string key next to each enum (`carrier_key`, `source_key`, `tax_tag_key`, `broker_key`,
  `category_key`, `tax_kind_key`, `kind_key`, `origin_key`, `price_source_key`, `match_source_key`, and the
  repeated `carrier_keys`, `source_keys`), filled for every value; the enum is `*_UNSPECIFIED` for a key it has no
  value for. Requests keep their enums this release, so the API stores only core values; the web reads the enums.
  Notify's messages mirror its REST twin through the REST bridge and get their key when the twin goes; cases and
  comments have no proto of F5's.
- The orphan report: `vocab.Registry.Orphans` counts every set's stored values in the caller's scope (RLS), and
  syshealth lists those no unit registers in `system_status` (`vocabulary_orphans`, only for the whole status).
  With the module's own values only (before the root wires the registry) it reports nothing.

These stay closed on purpose:

- `instruments.fund_category`: InvStG fund categories, an attribute of the German capital-tax ledger that other packs
  ignore (`20261120060000_invest_broker.sql:40-42`).
- The networth asset and liability kinds: core vocabulary; `bauspar` is meaningless outside Germany but harmless
  (`20261215030000_networth.sql:57,91`).

Each group is one additive migration (the constraint names are Postgres defaults, `<table>_<column>_check`; an earlier
migration already drops and re-adds them by name, `20270123030000_invest_equateplus.sql:8-16`):

```sql
-- +goose Up
-- Provider names are unit ids now (validated by the vocab registry); the database keeps only their shape.
ALTER TABLE bank_connections DROP CONSTRAINT bank_connections_provider_check,
    ADD CONSTRAINT bank_connections_provider_check CHECK (provider ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE bank_link_attempts DROP CONSTRAINT bank_link_attempts_provider_check,
    ADD CONSTRAINT bank_link_attempts_provider_check CHECK (provider ~ '^[a-z][a-z0-9_]{0,39}$');
-- +goose Down
-- restores the closed lists; fails if a plugin value was stored, which is the point
```

Widening a CHECK is safe for the previous release: it accepts everything the old code wrote.

**As built in K9 (wave 3).** The regime rows of the table: `rent_leases.rent_kind`, `rent_steps.kind` and
`rent_requests.kind` take `^([a-z]{2}:)?[a-z0-9][a-z0-9_]{0,39}$` (the German keys start with digits: `558`,
`557a`), `permit_documents.kind` and `utility_contracts.supply_type` the namespaced name shape, and
`utility_meters.malo_id`, the German 11-digit MaLo until then, `^[0-9a-z]{1,40}$` (an NL EAN has 18 digits)
(`migrations/20270204130000`-`20270204130200`). The stored values stay as the German law's legacy keys. The writers
keep their closed lists in Go (supply types: `normal` and those the household's `utilitylaw.Law` names); the regimes
declare no namespaced key yet, so none passes until NL-2 adds one. `rent_leases.city` keeps its CHECK for a contract
step: the city is now the rent law's attribute of the household's region, mirrored into `rent_leases.attrs`
(ADR 0004 §5).

### 4. Proto enums keep their values and gain a string key

The web and MCP clients speak JSON (`web/src/api/transport.ts:75`, `useBinaryFormat: false`) and `buf breaking` checks
`WIRE_JSON`, so enum values are never renamed or removed. A message with a closed enum gets a string sibling:

- `Carrier carrier = n; string carrier_key = m;` — the server fills both for built-in values and only the key (with
  `*_UNSPECIFIED`) for plugin values; the web reads the key.
- **Record kinds:** `Ref` gains `string kind_name = 8` and `RECORD_KIND_EXTENSION = 100`; `refkinds_test.go` checks
  core kinds against the enum and plugin kinds against their providers.
- **Errors:** the AppError catalogue only ever grows ("values are only added", `errors.proto:46-48`). Units use a new
  `APP_ERROR_EXTENSION` with `ErrorDetail.reason = "<unit>.<code>"` (the field exists, `errors.proto:562-573`); each
  unit has its own error golden.

**As built in wave 1 (F3).** Field 3 of `Ref` was already `label`, so `kind_name` is field 8.

- **Record kinds.** `RECORD_KIND_EXTENSION = 100` names no kind by itself.
  - *Ref.* `refs.ToProto` fills `kind_name` for every kind (a core kind's short name, or the unit's kind). The one
    `Ref` the API answers with today, the actions' `DiffRow.ref`, is built by hand in
    `internal/platform/actions/rpc.go`, which fills `kind_name` too since H2 (its rows name core kinds only); a server
    of an earlier release never fills it: a client reads `kind_name` when set, else the short name of `kind`. A
    request may leave it empty for a core kind; if set, it must match. With
    `RECORD_KIND_EXTENSION` it must name a unit's kind: never a core one, which keeps its value. A message rule
    (`lifeholder.ref.kind_name`) and `refs.KeyFromProto` check this.
  - *Converters.* `refs.ToProto` writes any well-shaped kind (`^[a-z][a-z0-9_]{0,62}$`, not `unspecified` or
    `extension`) without a value of its own as the extension. `refs.KindToProto` stays core-only, so callers that
    attach a `Ref` only to core kinds (the actions' `DiffRow`) are unchanged.
  - *Declarations.* `refs.KindSpec{Name, Unit, PrivateOnly}` and `refs.RecordKindsProvider` live in `refs`, not in
    `module`, which imports `refs`. The root collects them with `module.Capabilities`.
  - *Checks.* `refs.NewKindSet` refuses a malformed kind, a spec naming another unit and a kind two units declare
    (both named). `KindSet.CheckResolved` refuses a resolved kind that is neither core nor declared by the
    resolving unit, and a declared kind that its unit does not resolve. A core kind without a resolver is
    allowed there: its module may be left out. The composed app's test also demands one resolver per
    `RecordKind` value.
  - *Later uses.* `KindSet.Check` (writes) and `KindSet.PrivateOnly` are for F5's shared writers (§5a). The web
    keeps opening only core kinds (`app/links.ts` excludes `extension`).
- **Errors.** `APP_ERROR_EXTENSION = 125`.
  - *Reasons.* A unit declares `apperr.Reason{Unit, Code, RPC, Retryable}` and returns
    `apperr.Extension(reason, message)`. `apperr.ErrorReasonsProvider` lives in `apperr`; `apperr.CheckReasons`
    allows only the unit's own namespace, each reason once.
  - *Answers.* `Error.Detail()` writes the unit's reason and retryable. `Error.Spec()` gives the Connect code to
    answer with; the catalogue entry's own code (`unknown`) is only a fallback for a server that cannot read the
    reason. `errors.Is` matches extension errors by their reason. The interceptor checks only the reason's shape
    (an ill-formed one answers `internal`), not that the answering unit declared it: the declarations are checked
    at startup, and that a unit returns only its own declared reasons is for `sdk/plugintest` (F7), which compares
    the reasons a unit's errors carry with its golden (review note, wave 1).
  - *Goldens.* `apperrtest.Golden` freezes a unit's reasons in its own file, one line per reason (`<unit>.<code>
    <connect code> retryable=<bool>`). Lines are only added, never changed or removed.
  - *Web.* The error mapper translates `error.<unit>.<code>` from texts a unit registers
    (`registerErrorMessages`, keys checked to be its own). A page's own dictionary still comes first, and RPC
    params fill both.

### 5. Redaction classes are not a registry

Redaction classes are stored values ("never rename one", `internal/platform/llm/redact.go:15-16`) and a `ClassSet` is
a `uint16` (`redact.go:40-41`). Packs therefore add **recognisers** to the existing classes (a Dutch BSN with the
eleven-test is both `tax_id` and `social_security`), never new class names. A new class needs a core change and a
review of the stored sets.

**As built in wave 3 (K8).** `internal/platform/llm` keeps the six classes and their placeholders; a class's
recognisers come from three places, composed per household:

- the core's (`coreRecognizers`): IBAN, payment cards, machine-readable zones and international phone numbers, and
  the English labels of the label-driven classes (`coreLexicon`);
- a pack's, registered from its `init` with `llm.RegisterPack(id, Lexicon, recognisers...)`: the German pack's
  Steuer-ID (MOD 11,10) and Versicherungsnummer (§2 VKVV) recognisers and its German labels and national phone shape
  (`packs/de/redact.go`);
- a language's, core data `data/lang/<tag>/redact.yaml` (catalogue kind `redaction`, read by the llm package at its
  start, a broken file stops the binary; since F10b the core hands the files in, `llm.RegisterLanguages` from
  `github.com/siriusfreak/lifeholder/data/lang`'s init): the Russian labels of passports, residence permits and tax numbers, the
  Russian passport series-and-number shapes and the trunk 8 (owner decision 14).

A request is masked with the core, its household's pack and its content languages (`llm.RecognizersFor`, through
`Provider.UseLocality`, which the root feeds from `prompts.Locality`). Without a household, without the hook, or when
the household's settings cannot be read, every recogniser of every compiled pack and every language masks
(`llm.DefaultRecognizers`): the layer fails closed, as it does for the members' switches. The registration is by pack
id from the pack's `init`, not a `Registrar.Recognizer` contribution, because the layer must mask before the packs are
enabled and in processes that never enable one; a household gets only its own pack's. *Review note (final review of
wave 3):* "its own pack" is its enabled pack, else the pack of its country when the binary has one: a German household
with `LIFEHOLDER_PACKS=none` got the core's recognisers only, so a Steuer-ID in its mail reached the model unmasked,
fewer than R1 masked. `prompts.Locality` now names the country's pack id when none is enabled, and `RecognizersFor`
leaves out a pack that registered none. The German household's set (the
pack, content languages de, en, ru) masks span for span as R1 did: `packs/de/redact_test.go` keeps R1's detectors
verbatim and compares them over R1's cases and 30 000 generated texts, next to the pack's corpus (positives,
near-misses, check-digit failures). `llm.Find` exposes what the layer would mask for such corpora.

### 5a. Private-only record kinds

Some content must never become household-visible, wherever it is linked or indexed: mail and dunning letters. Today
the database enforces this by kind name:

- `chunks_mail_private` (`subject_kind !~ '^(email|mail)' OR visibility = 'private'`,
  `20261120080000_search_chunks.sql:39`);
- the `email` and `dunning_letter` checks on `case_items` (`20261228060000_documents_versions_cases.sql:89,91`).

A plugin's kind would escape these checks. Therefore:

- `refs.KindSpec` gains `PrivateOnly bool`.
- The shared writers of chunks, case items, comments and evidence links refuse a household-visible row for such a
  kind, so the rule is enforced in Go for every unit.
- The database checks stay as the backstop for the core kinds.
- A unit's mail-derived kind must also start with `mail` (checked at startup), so `chunks_mail_private` covers it in
  the database too.

**As built in wave 2 (F5).** `vocab.Registry.CheckVisibility` (and `PrivateOnly`) is the rule; the case items'
writer (`internal/cases`), the comment threads' (`internal/comments`) and the chunk writer (`index.CheckPrivacy`,
called by `internal/search` when it writes and when it re-shares chunks) apply it once the composition's kinds
arrive (`UseVocabulary`). A case item of a private-only kind is stored private even when its record is shared, as
email and dunning letters were. `vocab.CheckMailKinds` is the startup check of the mail kinds' prefix. Evidence
links have no shared writer yet (seventeen files write them, each with core kinds): the SDK's evidence port (F7)
applies the rule for units. The core kinds `email` and `dunning_letter` are not declared `PrivateOnly` by their
modules (mail and dunning are not F5's): the writers name them, and the database checks stay the backstop. The final
review of wave 2 gives both, and the evidence port's rule, to F7 (roadmap).

### 6. Duplicates are startup errors

Two providers of the same route, procedure, tool, action kind, job kind, record kind, health source, subject-facts
kind or vocabulary key stop startup with both unit ids in the message.

## Consequences

- A plugin or pack registers its values without a core migration; removing it leaves its rows readable and visible in
  the orphan report.
- Large tables are never rewritten for namespacing; the price is that "unprefixed" means "core or legacy German" for
  ever, which the vocab registry documents per set.
- The composition golden becomes the main regression net for the framework work; its diff is reviewed like code.
- Validation moves from the database to Go for opened sets. A bug in a write path can store a wrong value of the right
  shape; the orphan report and the per-set write-path tests catch it.

## Alternatives considered

- **Lookup tables with foreign keys, filled at startup.** Removing a plugin would block on its rows, startup gains
  writes, and plugin order would matter at insert time.
- **CHECKs built from the union of enabled packs.** Every pack would need a core migration, and the regex rebuild loops
  that the tax tables already suffer (`20261220020000_tax_unterhalt.sql:150-195`) would multiply.
- **Rewriting stored values into namespaces.** Rewrites `transactions` with its triggers for no user gain; the payslip
  parser rewrite would also break the previous release, which switches on the literal `datev`
  (`internal/payroll/wages.go:271`, `reparse.go:150,207`).
- **New redaction class names per country.** Churns stored values that the code promises never to rename.
