# ADR 0001: Plugin SDK, the unit model and optional modules

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0002 (registries), 0003 (ledgers), 0004 (packs), 0010 (overlays), 0011 (rollback)

## Context

lifeholder is a Go modular monolith of about fifty modules composed by a hand-written root (`cmd/lifeholder`).

What already works in our favour:

- The module contract is plugin-shaped: `module.Module{Name, Routes, RPC, Jobs, EventKinds, Actions, Tools, Chunkers,
  Resolvers, Start}` with `Base` defaults and validated registries that reject duplicates
  (`internal/platform/module/module.go:30-86,121-277`). Module names follow `^[a-z][a-z0-9]*$` (`module.go:94`), and
  event kinds must sit in their module's namespace (`module.go:135-158`).
- One optional capability already exists, `TriggerProvider`, found by type assertion (`module.go:88-92`, collected at
  `:185-194`). That is the pattern to extend.
- Some consumers already tolerate a missing provider: tax sources left nil report "not connected"
  (`cmd/lifeholder/wire_tax.go:14-16`), pipelines skip system rules whose trigger is not wired
  (`internal/pipelines/seeds.go:30-33`).
- The RPC server has an unused authorisation hook: `rpc.Config.Authorize` "checks Public methods beyond
  authentication; nil allows every member" (`internal/platform/rpc/server.go:29-30,85`).

What blocks plugins:

- `module.NewSet` rejects nil (`module.go:105-107`) and the wiring test demands 35 module names
  (`cmd/lifeholder/wiring_test.go:42-60`), so nothing can be left out.
- The root builds the modules in a fixed order with 18 late bindings and forward-reference closures
  (`cmd/lifeholder/wire_modules.go:168-403`), plus fan-in hand-offs: `wireNotify(d, m)` (`wire_notify.go:23-31`),
  emergency with 11 services and export with 12 (`wire_modules.go:346-350,385-390`), and a home service hard-wired
  to three modules (`cmd/lifeholder/app.go:371-373`).
- About two dozen closed lists must be edited for every new module (ADR 0002).
- Everything a plugin would need lives under `internal/`, which another Go module cannot import. Even generated code
  imports `internal/platform/agenttools` (`cmd/protoc-gen-lh-tools/generate.go:20`).

Feature plugins need what the core modules use: transactions scoped by row-level security (RLS), the transactional
outbox in the caller's transaction, River jobs. Out-of-process plugins cannot offer that.

## Decision

### 1. Three kinds of unit, compiled in, enabled at runtime

A **unit** is a core **module**, a country **pack** (ADR 0004) or a **plugin** (an integration or an optional
feature). Units are Go packages compiled into the binary and run in process. Which units a binary contains is a build
decision (a build profile, §8); which of them run is a runtime decision (configuration, country, household).

A unit id follows the module name rule `^[a-z][a-z0-9]*$` (`module.go:94`) and is at once the module name, the
`/api/<id>` and `lifeholder.<id>.v1` namespace, the event and job kind namespace and the prefix of its tables. Pack ids
are lower-case ISO 3166-1 alpha-2 codes (`de`, `nl`). New pack-owned modules carry the country prefix (`nltoeslagen`);
existing German modules keep their names (`pension`, `health`, `taxunterhalt`, `taxworkroom`) so API paths, events and
MCP tool names stay stable.

### 2. A manifest in YAML, checked against the code

Every pack and plugin has `lifeholder.unit.yaml`. YAML is the source because the web build, the docs generator and the
build tool (§8) read it without compiling Go. `lhgen unit` generates `unit_gen.go` from it (`make gen-check` keeps it
in sync). At startup the host compares the declared capabilities with the interfaces the unit really implements and
refuses to start on a mismatch, so the manifest cannot drift from the code. Core modules are described by their
component entry in Go (§5) and get manifests only when they move out of the core.

```yaml
# plugins/enablebanking/lifeholder.unit.yaml
id: enablebanking
kind: plugin                    # module | pack | plugin
version: 0.4.0
sdk: ">=0.2 <0.3"               # the sdk/ range it was built against (v0: may break between minors)
title: {en: "Enable Banking (PSD2 account information)"}
licence: MIT
countries: []                   # ISO 3166-1 alpha-2 it applies to; empty = everywhere
requires: [{unit: finance}]     # hard: if absent or disabled, this unit is disabled with a reason
consumes: [finance.Accounts]    # ports it Require()s: decides build order
provides: [finance.BankProvider]
activation: when_configured     # always | when_configured
config:
  - {key: ENABLEBANKING_APP_ID, type: string, required: true, doc: "Application id from the control panel"}
  - {key: ENABLEBANKING_KEY_PATH, type: file, secret: true, required: true}
  - {key: ENABLEBANKING_BASE_URL, type: url, default: "https://api.enablebanking.com"}
capabilities: [rpc, jobs, event_kinds, health_sources, migrations, vocabulary, messages]
vocabulary:                     # keys this unit adds to open value sets (ADR 0002)
  bank_connections.provider: [enablebanking]
  accounts.source: [enablebanking]
system_fanout: "the periodic sync enumerates the members' bank connections"   # see §7
migrations: migrations/         # its own ledger (ADR 0003)
proto: proto/
web: web/index.ts
locales: [en, de, ru]
```

### 3. The contract

```go
package plugin // sdk/plugin

// Def is what a pack or plugin registers from init(). A duplicate id panics at init, naming both import paths.
type Def struct {
	Manifest Manifest // generated from lifeholder.unit.yaml
	Build    func(h host.Host) (module.Module, error)
}

func Register(d Def)

// ErrNotConfigured from Build disables the unit without failing startup (activation: when_configured without its
// required config). It shows as "not configured" in the startup report and in Settings, as integrations do today.
var ErrNotConfigured = errors.New("plugin: not configured")
```

`Host` is today's `wireDeps` (`cmd/lifeholder/wire.go:28-54`) made an interface, plus household settings, the region
and pack resolvers, catalogues, vocabularies and messages:

```go
package host // sdk/host

type Host interface {
	Manifest() plugin.Manifest
	Config() ConfigReader                   // only the declared keys, aliases resolved, secrets never logged
	DB() db.Module                          // scoped transactions; AsSystem only with system_fanout (§7)
	Blobs() blob.Store
	Sealer() crypto.Sealer
	Events() events.Publisher               // outbox in the caller's transaction
	Jobs() *jobs.Deferred
	LLM() llm.Extractor                     // never nil: a disabled extractor answers "not configured"
	Embedder() (embed.Embedder, bool)
	HTTPClient(timeout time.Duration) *http.Client       // traced
	PublicHTTPClient(timeout time.Duration) *http.Client // public addresses only
	Households() household.Settings         // country, region, time zone, currency, locale per household (ADR 0004)
	Regions() region.Resolver               // the household's legal calendar (ADR 0005)
	Packs() pack.Resolver                   // the household's pack (ADR 0004)
	Catalogues() catalog.Registry
	Vocab() vocab.Registry                  // ADR 0002
	Messages() i18n.Bundle                  // ADR 0009
	Planner() agenttools.Planner            // plan_* proposals
	ParseBox() parsebox.Runner              // untrusted file parsing in a subprocess under rlimits (§7)
	Clock() clock.Clock
	Logger() *slog.Logger
	Tracer() trace.TracerProvider
}
```

### 4. A small port vocabulary, and one rule for contributors

```go
func Provide[T any](h Host, v T)           // publish a port during Build; refuses a typed nil (wire_finance.go:51-60)
func Require[T any](h Host) T              // T listed in consumes; its provider is built first
func Use[T any](h Host) (T, bool)          // soft dependency: (zero, false) when no enabled unit provides T
func Lazy[T any](h Host) func() (T, bool)  // breaks a construction cycle (today's late bindings)
func Contribute[T any](h Host, v T)        // one of many providers of an extension point
func All[T any](b Binder) []T              // read the contributions in Bind, after every Build
```

**Rule:** if the *platform* needs something from a unit (routes, jobs, migrations, prompts, health sources), the unit
implements a capability interface (ADR 0002). If *another unit* needs it (derived-record hooks, export parts,
notification subjects, bank formats, carriers), the unit contributes to the extension point that unit declares in its
published port package (`sdk/ports/<unit>`).

**As built in wave 5 (X3): provider plugins.** The platform's own providers (the LLM backends, the
embedding server, the agent's web search) are plugins (`plugins/{anthropic,openaicompat,tei,tavily}`)
that register a capability with the platform from their `register` package, next to `plugin.Register`:
`llm.RegisterBackend(BackendSpec)`, `embed.RegisterProvider(ProviderSpec)` and, on the agent's published
port `sdk/ports/agent`, `agent.RegisterWebSearch(WebSearchProvider)`. They are not ports of the graph:
the extractor, the embedder and the web search are built before any unit (every unit's host hands out
the extractor; search and finance take the embedder at their build), so the root asks the unit plan,
not the graph, whether a provider's unit runs. A provider runs only while its unit is compiled in,
composed and not disabled (`LIFEHOLDER_DISABLE=anthropic`); its spec reads the unit's declared keys
through `plugin.NewConfig` (an undeclared key panics); its HTTP client is narrowed to the unit's egress
when the manifest declares any (`api.anthropic.com`, `api.tavily.com`; the OpenAI-compatible and TEI
servers are whatever their URL names and declare none). Each spec carries its unit and a rank (lower
first): with `LLM_PRIMARY_PROVIDER` unset the first configured provider by rank is the primary, so
Anthropic (10) stays ahead of the OpenAI-compatible provider (20). The units themselves are modules
without routes, jobs or tables: enabled or `not_configured` in the startup report like any plugin. The
`llm` and `embeddings` health sources stay syshealth's (they are about the platform's dependency, not
the vendor).

**As built in wave 6 (X5): broker plugins.** `ibkr`, `traderepublic` and `equateplus` contribute
`invest.BrokerSource` (`sdk/ports/invest`, a facade of named parts of `internal/invest`): the broker key, an API
feed of statements (`Feed`, IBKR's Flex client) and a file reader (`Statement`, Trade Republic's export). invest's
Bind hands them to `invest.Module.UseBrokerSources`; a broker without an enabled source answers `not_configured`
(`invest.ErrBrokerOff`) to links, syncs and imports, and its jobs end without doing anything. The broker and source
keys of invest's four vocabulary sets moved to the plugins' manifests. What stays invest's: the Flex connections
(ADR 0003 §2), the sync plan, the Flex XML parser and the reconciliation, the EquatePlus readers and vest matching.
The reason is a rule of the archtest: only the composition root imports a plugin, so invest's tests, which read
Flex statements and plan files through those parsers, could not use them from a plugin. The Trade Republic reader
moved, and invest's tests read its batch as JSON through a stand-in.

**As built in wave 7 (X5b): the brokers' readers.** What wave 6 left in invest moved: the ibkr plugin reads
the Activity Flex XML (`BrokerSource.ReadFeed`, `invest.FeedReader`) into statements (`invest.FlexStatement`),
which invest merges (`invest.MergeFlexStatements`) and reconciles; the equateplus plugin reads every plan file and
the LLM task `equateplus_pdf.v1` (`BrokerSource.Plan`, `invest.PlanReader`) and matches allocations vests with the
payslip vests (`BrokerSource.MatchVest`, `invest.VestMatcher`, on neutral `invest.PayslipVest` values, so the
German-shaped `VestTranche` stays unpublished). invest keeps the records the readers produce (published in
`sdk/ports/invest`) and everything that books them. The core's tests read parsed records instead of files: JSON
stand-ins in `internal/invest/testdata/{flex,eqp}` that a test of each plugin keeps equal to what it reads (and,
for the matcher, answers), with `-update` to rewrite them; the archtest rule stays as it is.
Two §7 rules are not met by the move yet (final review of wave 7a): the plan's LLM task runs through invest's
extractor, as invest's PDF job asks it (no fallback provider), so its log lines carry no `unit`, not through the
plugin's `Host.LLM()`; and the Completed-transactions workbook is read in process (excelize with unzip limits), since
the parse box has no XLSX yet (§ "Not yet" in the host's trust rules). Both close with the parse box's XLSX and a
task-per-unit extractor; neither widens what the code did in invest.

**As built in wave 6 (X6): the Google plugins and mail signals.** The integrations that need a linked
account split along the same rule: the core keeps the state, a plugin brings the vendor's protocol.
`plugins/google` contributes `mail.AccountLink` (consent URL, code exchange with the id_token check,
refresh, revocation; egress `oauth2.googleapis.com`), `plugins/gmail` `mail.MailboxLink`, `plugins/gdrive`
`drive.FolderLink` and `plugins/gcalendar` `calendar.EventsLink`; mail, drive and calendar read one of
each in Bind. Mail keeps `google_accounts`, the sealed refresh tokens, the signed state with its PKCE
verifier and `/api/google/callback` as a core route (the §9 alias is not needed while mail serves it).
gmail, gdrive and gcalendar require google, so without `GOOGLE_CLIENT_ID` the report gives google
`not_configured` and the three `dependency`. A *pack* contributes to the deterministic mail readers
through `pack.Provide[mail.Signals]` (packs/de/mail: the ELSTER notice and dunning patterns), read per
household; a household whose pack has none reads none.

**As built in wave 7 (X8b): workday mail as signals.** The workday evidence scan preselects through mail signals
too, of three purposes (`workday_office`, `workday_trip`, `workday_time_off`). Its sources are the scan's built-in
public signals (travel providers, booking, office and time-off words: what the pre-filter held), the `Signals` of
each `mail.WorkdayRule` (a plugin's preselection; `Senders`/`Subjects` stay as shorthand for office signals, so the
overlay's rule is unchanged) and the household pack's. The readers stay the scan's: the desk-booking reader, the
rules' `Match`/`Read`, and the travel extraction, which a trip signal's sender also feeds. A workday signal may name
only its sender; on an inner message (an attached booking) or in a forward's text a verified-sender signal never
matches (the query, since the final review of wave 7a). The readers' `Match` still sees only the sender's address,
so a verified-sender signal narrows the preselection, not what a rule claims among the candidates.

### 5. Lifecycle and the component graph

`Build` (topological by `requires` and `consumes`; ties keep today's order in `wire_modules.go`, so the composition
golden stays byte-identical) → `Bind` (contributions complete; the former late bindings and closures at
`wire_modules.go:206-224` become `Lazy` or `All`) → `Start` (in build order, as `Set.Start` does today,
`module.go:271-278`) → serve → `Stop` (reverse).

The core modules are entries of a component graph in the root, each calling its existing `wire_<m>.go` function:

```go
type component struct {
	name     string
	requires []string // hard
	uses     []string // soft, resolved in Bind
	optional bool     // may be disabled; core components may not
	pack     string   // "" for core; "de": built only when the pack is enabled (ADR 0004)
	build    func(h *hostImpl) (module.Module, error)
	bind     func(h *hostImpl) error
}
```

A pack-owned module declares its pack itself (`interface{ Pack() string }` on its module type), so tagging a module as
German never needs an edit in the root.

**As built in wave 1 (F2).** `internal/platform/host` holds the kernel; `cmd/lifeholder/components.go` the core's
graph.

- `host.Host` is today's `wireDeps` as an interface (configuration, the module and scoped database paths, blobs,
  sealer, outbox, jobs, extractor, embedder, HTTP clients, `Regions()`, planner, clock, zone, logger, tracer) plus
  `Ports()`. The manifest, declared configuration, household settings, packs, catalogues, vocabularies, messages and
  the parse box join it with the work packages that bring them (F7, F4/K4, F5, I1). `Households()` exists on the
  root's host only: the platform cannot name identity's settings type yet.
- **No system role through the host (final review of wave 1, §7).** `Host.DB()`, the path with `AsSystem`
  (BYPASSRLS), is refused to every unit: the root's host panics with a `*host.Error` (op `DB`), so Build or Bind fails
  naming the unit (`TestHostRefusesTheSystemRole`). The core's components keep the database path their
  `wire<Module>` function always took from `wireDeps` (`ForModule` or `ScopedOnly`): the grants are module by module
  the same as before the graph. `Scoped()` is open to every unit. F7 grants `DB()` to the units whose manifest
  declares `system_fanout` and lists them in the startup report; until then a unit that needs a fan-out gets it
  from the root, in review.
- The vocabulary of §4 is `host.Provide/Publish/Require/Use/Lazy/Contribute/All` (plus `Contributions`, which keeps
  the contributing unit). A misuse is a wiring bug: the call panics with a `*host.Error`, which `Graph.Build` and
  `Graph.Bind` return naming the unit and step. The rules: `Provide` and `Contribute` only during Build, a typed nil
  refused, one provider per port; `Require`/`Use` read the unit's own ports, the platform's and the required units'
  in Build, also the used units' in Bind, and refuse an undeclared provider (a `Use` in Build that found nothing a
  unit built later provides is refused at the end of Build, so its answer never depends on the build order); `Lazy`
  is checked against the declared edges at the end of Bind; `All` only once every unit is built, in the declared
  order of the contributing units.
  The module a unit's Build returns is a port of its own under its concrete type (`Require[*finance.Module]`): the
  core's components read each other's modules that way until published port interfaces exist (F7).
- `Publish` is the platform's side: what newApp builds from the module set (refs registry, chunkers, both tool
  registries, the decision engine, run_job triggers, the mail scope, the taint table) is published into the graph,
  and the units read it through `Lazy`. `Ports.Unresolved` lists getters nobody answers.
- **Two orders.** The declared order of the components is the module order of `module.Set` (start, routes, the
  collectors' module order, the dispatcher's handler order), which the composition golden pins as `start_order`; it
  is not a topological order (mail is declared before shipments, which it requires). The build order is Kahn's over
  `requires`, ties in the declared order, pinned by `TestComponentBuildOrder`. Start therefore keeps the declared
  order, not the build order, until a release may reorder the start.
- `optional` of the sketch arrived with F4 (§6, with the `wants` edge); `pack` is not in the component yet (K4, K10).

### 6. Optional modules

- Every `uses` edge becomes nil-tolerant on the consumer side (`Use` returns `(zero, false)`; the consumer behaves as
  "not connected"). This removes the typed-nil guards (`wire_finance.go:51-60`).
- `LIFEHOLDER_DISABLE=rent,pension` disables optional components. An unknown or non-optional name stops startup with a
  message; a component whose hard dependency is disabled is disabled too, with the reason logged.
- **Absent means absent everywhere.** A disabled unit's RPC services answer `rpc.UnknownService`
  (`cmd/lifeholder/app.go:468`), its REST routes 404, its tools, jobs, event handlers and system rules are not
  registered, and its web module is not shown.
- A **gating test** builds and starts the app without each optional component and checks exactly that, plus "the
  composition golden equals the full golden minus that component's entries". A **profile matrix** test builds and
  boots `official`, `core` (no packs, no plugins), `de`, `nl` and `de+nl`.
- Core components that may never be disabled at the end of R2: identity, documents, finance, tasks, search, agent,
  pipelines, notify, mcp, history, fx, syshealth, comments, export, llmlog, share, cash, budget, networth, reports,
  forecast, mail (until its scanners' consumers are nil-tolerant).

**As built in wave 2 (F4).** `cmd/lifeholder/units.go` plans the units; `gating_test.go` and `profiles_test.go` are the
two tests.

- A component carries `optional` and three kinds of edge: `requires` (hard: a disabled one disables the component),
  `uses` (soft, read in Bind) and `wants`, a soft edge read in Build. A wanted unit that the process builds becomes a
  `requires` edge of the graph, so it is built first and the build reads it with `host.Use`; one it does not build is
  dropped, and the build goes on without it (share without emergency or tax offers no binder or no filling sheet,
  export without tax offers no tax years, retention without pension and fees without dunning leave those inputs out).
  With every unit built, the graph's edges and its build order are those of wave 1. Every bind reads its used units
  with `host.Use` and leaves the hook unset when one is absent. The typed-nil guards of `wire_finance.go` stay: they
  are about the platform's own dependencies (sealer, embedder, extractor), not about units.
- `planUnits` decides the units before the configuration is read, so a wrong `LIFEHOLDER_DISABLE` stops the start
  before any migration. Names are separated by commas or spaces and read in lower case. An unknown unit, a unit that
  may not be disabled, or a never-optional unit whose hard dependency is disabled stops the start naming it. Each
  disabled unit is logged once (`unit disabled`, `reason` `configuration` or `dependency` with `requires`). With
  nothing disabled the process logs nothing new.
- The plan is identity's `Units` port, so `Me.enabled_modules` is the enabled set. `Me.packs` stays identity's
  default until the pack registry (K4).
- Absent everywhere: the graph holds only the enabled units, so their routes, procedures, tools, jobs, event kinds
  and handlers, actions, triggers, record kinds, chunkers and contributions are not registered. The core's generated
  tool registry (`coreTools`) leaves out the tools, scopes and action defaults of an absent unit (a tool's unit is
  its procedure's proto package, an action kind's the part before its first dot). A built-in rule whose trigger kind
  nobody declares is skipped by pipelines, as before. REST paths of an absent unit answer the module set's `/api/`
  404 for every method; RPC paths answer `rpc.UnknownService`.
- The gating test disables each optional component alone, starts the app, and compares its composition with the
  golden minus the entries of the absent units. Entries without a module are attributed from the full composition:
  handlers, mail record kinds and taint entries by the module that declares them, subject facts by their provider,
  system rules by their trigger's event kind, body limits and history kinds by their proto package. It also checks
  the 404s and `GetMe`. The full golden is byte-identical with nothing disabled.
- Profiles are a composition filter (`buildProfile`), a test seam until `lhbuild` (F9). `TestProfiles` has
  `official` and `core`. No unit is a pack or a plugin yet, so `core` holds the whole core; K4 and K10 narrow it and
  add `de` and `nl`.
- Optional now: tax with taxworkroom, taxpurchases, taxinsurance, taxextras, taxunterhalt, taxbescheid and taxtrips;
  health, inventory, cases, prices, dunning, rent, pension, permits, emergency, fees, retention, utilities and settle.
  Disabling tax also disables its registers and inventory, rent and pension, which require it.
  A register disabled on its own loses what its unit registers: its RPC service, and for taxtrips, taxpurchases,
  taxinsurance and taxworkroom their agent tools with the actions their plans record (`list_trips`, `plan_trip`,
  `tax.trip_plan`; `list_tax_purchases`, `plan_tax_purchases`, `tax.purchase_decide`; `list_insurances`,
  `plan_insurance_update`, `tax.insurance_set`; `arbeitszimmer_status`, `plan_arbeitszimmer`,
  `tax.arbeitszimmer_set`). The tax core builds those tools (`tax.Module`'s register agents, as it builds the
  registers' RPC handlers) and the register's unit registers them; this was added by wave 2's finishing pass, F4 had
  left them with tax. It has no REST paths since T4 retired the tax REST twin (wave 3); its jobs and the derived rows
  the tax core writes into its tables stay with tax until the registers become pack modules (K10).
- Not optional yet, although not on the list above:
  - invest is required by finance.
  - shipments is required by mail and syshealth.
  - payroll is required by budget, forecast and reports.
  - subscriptions is required by forecast and reports.
  - receivables is required by forecast and net worth.
  - drive and calendar: syshealth's health-source check requires their sources to be declared.
  Each becomes optional once those consumers tolerate its absence.
- `lifeholder verify` composes every unit of the build, whatever `LIFEHOLDER_DISABLE` says, so two builds compared on
  one copy compose the same units.

### 7. Trust model

A unit runs in process with the application's database roles. RLS still binds it: every scoped transaction carries the
member's scope. The BYPASSRLS system pool (`AsSystem`) is handed to a unit only when its manifest declares
`system_fanout` with a reason, and every such unit is listed in the startup report. Jobs carry `ScopedArgs`
(`internal/platform/jobs/jobs.go:53-67`); unscoped fan-out goes only through the platform helpers that select
`(id, owner_id, household_id)` (`internal/platform/jobs/fanout.go:32-44`). The trust boundary of this model is the
compile-time choice of units: code of unknown origin is out of scope until an out-of-process adapter protocol exists.

Within that boundary the host enforces rules that catch mistakes in first-party and vetted units. `sdk/plugintest`
checks each of them, and the startup report shows them:

- **Agent tools.** A plugin's tool names start with its unit id (`<unit>_`). The 51 frozen core names keep their
  names. Scopes come only from the core vocabulary (`records:read`, `records:plan`, `records:apply`, `jobs:run`,
  `mail:read:self`, `proto/lifeholder/agent/v1/options.proto:87-89`), and an unknown scope fails generation. Because
  scopes are coarse, enabling a unit extends what existing tokens with those scopes can reach. Settings → Agents
  lists the tools each unit adds. `mail:read:self` and `reads_mail` are allowed only for units whose manifest
  declares the `mail` capability.
- **Autonomy.** A unit's `default_mode` for actions of class C2 or higher must be `MODE_HUMAN_IN_APP`. The class
  ceiling and the members' policies apply as they do to core tools (`options.proto:60-70`).
- **LLM.** Calls through `Host.LLM()` carry the unit id. The household's budget, the redaction classes and the LLM
  log apply to them. A unit never receives a provider key.
- **Outbound network.** The manifest declares `egress: [<hosts>]`, and the host's HTTP clients refuse any other
  host when they dial. This is a declaration with a check, not a sandbox: in-process code can open its own sockets.
  - *As built (X1, wave 5):* hosts an operator lists at runtime are not a plugin's egress. The push channels
    (`plugins/ntfy`, `plugins/webhook`) declare only their fixed hosts (`ntfy.sh`; none for the webhook) and reach
    the hosts of `NOTIFY_ALLOWED_HOSTS` through the client the extension point hands them (`notify.Hosts.Client()`),
    which the core unit owning that list builds and which dials those hosts only. A plugin with configurable
    endpoints of its own would need the same from its core unit, or a declared config key the host widens the
    egress by (not built).
- **Secrets.** Per-member secrets (tokens, cookies) are sealed with `Host.Sealer()` and never returned by an API.
  Installation secrets arrive only through config keys declared `secret: true`.
- **Data duties.**
  - Every owned table with `owner_id` is covered by an `export.Part` contribution or listed as derived
    (`plugintest.CheckExportCoverage`).
  - A unit that stores content derived from another unit's record contributes a `DerivedFollower`, so visibility
    changes and deletions of the source reach it.
  - Record kinds that must stay private are declared `private_only` (ADR 0002 §5a).
- **Untrusted files.** PDF, XLSX and ZIP parsing goes through `Host.ParseBox()`: today's `internal/documents/parsebox`,
  which re-executes the binary as a worker under rlimits (`parsebox.go:1-14`).
- **Provenance.** The startup report lists each unit's module path and version from the build info. `lhbuild`
  refuses a unit without a `go.sum` entry.

### 8. Packaging, SDK and build profiles

- **The SDK starts as a facade of type aliases.** `sdk/<pkg>` re-exports `internal/platform/<pkg>` and the published
  `internal/<m>/port` packages through Go type aliases (generic aliases are on by default since Go 1.24). An outside
  package that imports `sdk/...` gets the core's own types, so the composition root accepts its values as they are.
  Generic functions get small generic wrappers.
- **In-repo plugins import only `sdk/**`** (archtest), so each one can leave the repository unchanged. Packs may still
  import `internal/platform/**` and `internal/<m>/port` during R2.
- **Published ports first:** identity, fx, finance, tasks, documents (a new port for derived records), mail (readers),
  shipments, calendar. German-shaped ports stay unpublished until they are generic: `payroll/port` (its `WageSummary`
  is a German wage-tax certificate, `internal/payroll/port/port.go:57-99`) and the capital-tax types of `invest/port`
  (`internal/invest/port/port.go:61-344`).
- **End of R2: the flip.** The code moves into `sdk/` package by package (the internal package becomes the alias), an
  archtest rule makes `sdk/**` import nothing under `internal/`, and `sdk/` becomes its own Go module with `apidiff`
  in CI. Each package carries a `// Stability: experimental|stable` line; a published port changes only additively
  within a major version, and a breaking change ships as `sdk/ports/<m>/v2`.
- **Build profiles, not build tags.** `lifeholder.units.yaml` lists the core, packs and plugins of an image;
  `lhbuild` writes `cmd/lifeholder/units.gen.go` (blank imports) and `build/units.json` (id, kind, version, web entry,
  locales) for the web build. The official image contains every first-party pack and plugin. The only build tag left
  is `dev`.

**As built in wave 7 (F9): `server.Main` and the profile.** The composition root is package `server` (the files of
`cmd/lifeholder`, moved): `server.Main(opts...)` runs the binary (parse worker, subcommands, the server), with
`server.WithVersion` (the main package's `-X main.version`) and `server.WithWebFS` (a distribution's own web build;
without it the bundle embedded in `internal/web`). `cmd/lifeholder` is the official binary: `main.go` calls
`server.Main`, `units.gen.go` links the units. `lifeholder.units.yaml` names its packs and plugins by id (or, for a
distribution, by the import path of the unit's folder); `lhbuild` (`cmd/lhbuild`, `make gen`, checked by
`make gen-check`) resolves each to its manifest (id, kind, a plugin's `register` package) and writes
`cmd/lifeholder/units.gen.go`, `server/units_gen_test.go` (the same imports for the server's tests, so the
composition golden composes what the image composes) and `build/units.json`. The core is not listed: it is always
in. Until O2b the private overlay stayed a build tag (`server/private_on.go` linked its plugins); since wave 7c it is
a distribution whose profile includes this one (`include:`, ADR 0010 §2 "As built (steps 2-4)").
*Final review of wave 7b:* package `server` itself links no plugin and no pack's registering package (archtest
`TestServerLinksNoUnitOfTheProfile`), or a profile could not leave that unit out; `lhbuild` refuses a profile entry
that is not a clean import path and a manifest `web` entry outside the unit's folder, since the web build is to read
`build/units.json`. Still open after O2b (which added the `include:` key): the `go.sum` provenance check of §7 and the profile's
name in the startup report (the `units` line says `profile=official` from `server`'s own constant, whatever the
binary's `lifeholder.units.yaml` calls itself).

**As built in wave 7 (F10, first part): the flip and the module.** The platform's packages the SDK published moved
into `sdk/` with their tests, test data and kits (37 packages of `internal/platform`: plugin, host, module, pack, region, vocab,
refs, apperr, i18n, catalog, taxsys and taxtest, db, dbtest, scope, events, jobs, jobstest, jobctl, blob, crypto, llm,
embed, clock, money, netguard, agenttools, actions, index, rpc and rpctest, httpx, migtest, and what they stand on:
apicommon, history, observability, page, protoconv). Every importer of the core was rewritten to the new path, so no
code of this repository goes through an alias; `internal/platform/{scope,plugin,events,dbtest,clock}` are generated
deprecated aliases (`lhgen sdk`, `compat` in `cmd/lhgen/facades.go`) for the distribution's overlay tests, which
import them, and go when those move. What is left in `internal/platform` the SDK does not publish (config, prompts,
regimes, verify, investtax, payrollsys, restbridge, region/de). `sdk/` is the Go module `github.com/siriusfreak/lifeholder/sdk`
(`sdk/go.mod`); the core requires it and replaces it with the folder, an outside plugin or a distribution replaces both
(`plugins/example/ci/outside.sh`). `./...` stops at a module boundary, so the Makefile and CI name
`github.com/siriusfreak/lifeholder/sdk/...` next to it.
The module is not free of the core yet, and says so: `sdk/go.mod` still requires `lifeholder` (a module cycle, which
Go allows), because some SDK packages import the core's generated protos (`common/v1`, `agent/v1`, `actions/v1`), its
migrations (dbtest, and the platform's database tests), its language data (llm's redaction words), and because the
published ports and `plugintest` are still facades over modules' packages. The archtest rule `TestSDKModuleImports`
(`internal/archtest/sdk_module_test.go`) pins exactly those imports per package and fails on a new one and on a stale
entry, so the list only shrinks; when it is empty the requirement goes. The same file keeps moved packages from coming
back (`TestNoMovedPlatformImports`: no package of this module imports a deprecated alias) and checks that every
package says `Stability: experimental|stable` (`TestSDKStability`); all are experimental while the SDK is v0 (owner
decision 9). CI's `sdk-apidiff` job (`.github/scripts/sdk-apidiff.sh`, `make sdk-apidiff`) lists every API change of
the module against the base and fails only on an incompatible change of a stable package; no port needed a `/v2`.
Open (F10, second part): the three proto packages generated into `sdk/` (their go_package; a buf template of their
own, since `paths=source_relative` writes by proto path), the core's schema reaching dbtest as a registered source,
the redaction words as data the core hands in, the ports' declarations moving into `sdk/ports/<m>` with the modules
aliasing them, and `plugintest`'s export check through the export port.
*Final review of wave 7e:* until then neither module can be fetched by version from a public repository: the core's
`require github.com/siriusfreak/lifeholder/sdk v0.0.0` and the SDK's `require lifeholder v0.0.0` name versions that exist only through the
`replace` lines, which Go ignores in a dependency's `go.mod`, and `go install <module>/cmd/lifeholder@<version>`
(which worked before the flip) refuses a module with a `replace`. A clone builds as it is; an outside plugin or a
distribution replaces both modules. Requiring the SDK by version needs part 2 (no `require lifeholder` in
`sdk/go.mod`) and a tag `sdk/v0.<n>.<m>` the core then requires.

**As built in wave 7 (F10, second part = F10b): the SDK requires nothing of the core.** `sdk/go.mod` has no
`require lifeholder` and no `replace`, and the archtest rule `TestSDKModuleImports` is the plain rule now: no package
under `sdk/`, tests included, imports anything of module `lifeholder` outside `github.com/siriusfreak/lifeholder/sdk`. What tied it, and where
each piece went:
- *The protos* `lifeholder.common.v1`, `lifeholder.agent.v1` and `lifeholder.actions.v1` (+connect) are Go packages of
  the SDK, `github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/<pkg>/v1`: `buf.gen.sdk.yaml` writes them into `sdk/gen/go` (`make gen`
  runs it after `buf.gen.yaml`, which leaves those paths out and maps their `go_package` there; the wire and JSON are
  unchanged, `buf breaking` passes). The importers were rewritten by `lhcodemod imports` (the sweep tool is committed).
  A plugin's `buf.gen.yaml` template maps them the same way. `sdk/gen` has no Stability line: `buf breaking` speaks for it.
- *The core's schema* reaches `sdk/dbtest` as a registered source: `github.com/siriusfreak/lifeholder/migrations` registers its files with
  `db.RegisterCore` when it loads, and dbtest takes, in this order, the compiled-in core ledger, the folder
  `LIFEHOLDER_TEST_CORE_LEDGER` names (an outside plugin points it at a checkout's `migrations/`), or the
  `migrations/` of the checkout the test runs in (an in-repo plugin's tests, which may not import the core). Without
  one a database test fails saying how to provide it. The SDK's own tests read the core ledger through
  `dbtest.CoreFS`/`CoreSource`.
- *The redaction words* are handed in: `llm.RegisterLanguages(fsys, dir)`, which `github.com/siriusfreak/lifeholder/data/lang` calls when it
  loads; every core package that calls `sdk/llm` links it (archtest `TestRedactionWordsLinked`); `sdk/llm`'s tests read
  a copy of the Russian words from `testdata/`.
- *The ports.* The declarations of `internal/<m>/port` (identity, fx, finance, tasks, mail, drive, shipments,
  calendar) moved into `sdk/ports/<m>`, and `internal/<m>/port` is the generated alias (`lhgen sdk`, `modulePort`). The
  kits the published ports named moved too, with what they stand on (`lhcodemod movedecls`, also committed): the
  carrier kit, the time-off kit and events link, the workday rule kit, notify's channel point, invest's broker point,
  export's part, the agent's web search, finance's statement formats with their readers (CAMT.053, MT940, the CSV and
  spreadsheet layouts) and lump debits; the module aliases the moved names (`internal/<m>/facade_gen.go`, `moduleKit`).
  Where the moved code read a module's run-time state, the module hands it in when it loads: shipments' number formats
  and tracking pages (`UseNumberDetector`, `UseTrackingLinks`), mail's month names of every language (`UseMonthNames`;
  English until then), finance's installed MT940 dialect (`UseInstalledMT940`); notify composes a message's mute label
  (`Message.InLocale`) and keeps the contributed channels itself.
- *`plugintest`'s export check* goes through the export port (`sdk/ports/export.Part`).
The example plugin builds and passes its tests from a module that requires only `github.com/siriusfreak/lifeholder/sdk`
(`plugins/example/ci/outside.sh`, its database tests with `LIFEHOLDER_TEST_CORE_LEDGER`, `lhgen` built from the
checkout). The deprecated aliases `internal/platform/{scope,plugin,events,dbtest,clock}` stay while the distribution's
overlay tests import them. Requiring the SDK by version now needs only a tag `sdk/v0.<n>.<m>` that the core requires
instead of its `replace`.
*Final review of wave 7f:* the hand-in points are exported SDK functions, so any linked unit can call them. The
registrations refuse a second call (`db.RegisterCore`, `llm.RegisterLanguage` panic), so no unit replaces the core's
schema or a language's redaction words; the setters `UseNumberDetector`, `UseTrackingLinks`, `UseMonthNames` and
`UseInstalledMT940` take the last call. Under §7 (units are trusted, in process, chosen at compile time) that adds no
new risk, but a unit could swap the tracking links people open. Before a port goes `stable`, these points get a
host-held installer or refuse a second call.

### 9. Proto, RPC and agent tools per plugin

- A plugin keeps its protos in `plugins/<id>/proto/lifeholder/<id>/v1/` with its own `buf.gen.yaml`; the core keeps
  `inputs: - directory: proto` (`buf.gen.yaml:41-42`), so the core registry never imports a plugin. The proto import rule (a
  module's package imports only `common`, `agent`, `events`: `cmd/protoc-gen-lh-tools/rules.go:120-144`) applies
  unchanged.
- `protoc-gen-lh-tools` gains `agenttools_import=` and `registry_package=` options. Each plugin exposes its generated
  tools, agent scopes and autonomy defaults through a capability; the host merges them into `rpc.Config.AgentScopes`
  (`app.go:334`). With fail-closed agent authorisation (from the first public release), a plugin that forgets a scope
  is unreachable, never unscoped. A duplicate tool name, procedure or action kind is a startup error.
- **Taint is declared in proto tool options** (`untrusted_sources: [SOURCE_SCAN, SOURCE_STATEMENT, SOURCE_USER,
  SOURCE_WEB]`, `[SOURCE_NONE]` for a result without untrusted text, `reads_mail: true`), replacing the hand table in
  `cmd/lifeholder/wire_mcp.go:139-160`. Generation fails for a tool without a declaration; hand-written tools declare
  the same fields in their spec.
  - *As built (F8, wave 4):* mail is not a `Source` value: `reads_mail` declares it, because it also taints the
    session with the owner's mail (`agenttools.Sources.Mail`). The registry carries `Sources` (an
    `agenttools.SourceTable` by tool name) and `coreTools.ToolTaint` serves it for the units the process builds.
    With `manifest=<lifeholder.unit.yaml>` the generator also holds a unit's registry to §7: tool names `<id>_*`,
    procedures in `lifeholder.<id>.*`, action kinds `<id>.*`, no `frozen` tools, `mail:read:self` and `reads_mail`
    only with the `mail` capability. `default_mode` from class C2 up is never `MODE_AGENT_APPLY`, for core tools
    too (`MODE_FORBIDDEN` is allowed, being stricter). Templates of a plugin's `buf.yaml` and `buf.gen.yaml`:
    `cmd/protoc-gen-lh-tools/testdata/plugin.buf*.yaml` (the core's `proto/` is a symlink or a `buf export` copy
    in the plugin's workspace, since buf allows no module outside it). Hand-written tools keep their module's
    `ToolTaint` entries until their specs gain the fields.
- **Plugins are RPC-only.** Files arrive through a generic core upload endpoint (`POST /api/uploads` returns a blob
  token that the plugin's RPC accepts), so no plugin needs a multipart route (today's list: `app.go:64-66`).
  - **One exception: provider redirects.** An OAuth or consent redirect cannot be an RPC. A unit may declare
    `CallbackRoutes`: authenticated `GET` routes under `/api/<unit>/callback/…`, with a `state` checked by the host.
  - **Legacy paths stay.** The host keeps today's paths as aliases, because every deployer registered them with the
    provider: `/api/bank/callback` (`internal/finance/bank.go:33`, Enable Banking) and `/api/google/callback`
    (`internal/mail/config.go:49`).
  - **No webhooks in R2.** Unauthenticated inbound webhooks for plugins (carrier pushes) are out of R2. They would need
    a signed-request capability of their own.
- Goldens: the MCP golden (`internal/mcp/testdata/tools.golden.json`) is built from a core-only profile; every plugin
  pins its own tools with `sdk/plugintest.ToolsGolden`.

### 10. Web modules

The web registry is already compile-time and automatic (`web/src/modules/registry.ts:35-37`). Additions to the module
manifest: `requires` (server units the web module needs), `settings` slots (replacing the static imports of
`web/src/modules/settings/SettingsSections.tsx:18-24,169-186`) and `health` labels for the module's health sources.
Discovery uses three static globs (`./modules/*`, `../plugins/*`, `../packs/*`); the build copies plugin and pack web
folders listed in `build/units.json`. The browser router is built synchronously before the first API call
(`web/src/app/main.tsx:22-31`), so gating happens at render time: the shell filters navigation and each module's
routes render through a `<ModuleGate>` that shows "not found" when `GetMe.enabled_modules` lacks the module. A lint
forbids imports between web modules except through an exemptions file that only shrinks.

**As built in wave 3 (F6).** `web/src/app/units.tsx` holds the gate; `web/src/app/module.ts` the manifest fields.

- **`requires`** lists unit ids. A module is enabled when each of them is in `Me.enabled_modules` or `Me.packs`.
  Until that is known, everything shows: before GetMe answers, when it failed, and when it lists no module at all
  (the server always lists identity; a server older than F4 and the unit tests' profile list none). Every core
  module names its server unit except `decisions` (the platform's actions); `tax`, whose manifest was T4's this
  wave, got `requires: ['tax']` in the final review (the server's tax unit is optional, and §6 says a disabled unit's
  web module is not shown). The registry refuses a plugin's or pack's module (`web/src/plugins/*`,
  `web/src/packs/*`) without one.
- **Gating** happens in two places. Render time: the shell (`AppShell`) passes only the enabled modules to the
  navigation (sidebar, hub tabs, crumbs, ⌘K, counters), the sheets and the Settings slots. Every route of a module
  renders through `ModuleGate`, one wrapper per module and component, so two routes of one page keep it mounted.
  Route time: `main.tsx` gives `buildRoutes` a `UnitGate` over the shell's own GetMe query. Before a module route's
  `lazy` imports its chunk, it waits for that answer (`ensureQueryData`: the cached one, or the request the shell
  makes anyway), and a disabled module resolves to "not found" without fetching anything. The initial render waits
  for the page's chunk in any case (the root's hydrate fallback), so the shell's first paint already knows the units.
  A first page load therefore waits for GetMe before it fetches its chunk; GetMe is one round trip. Module routes use
  the function form of `lazy` (the registry refuses the object form). The server's 404s stay the enforcement.
- **Settings slots**: `settings: [{id, section, order, load}]`, sections `household` (after the household's panel)
  and `connections` (before the DATEV and parcels rows). Each card is its own lazy chunk. The six connection cards
  keep their order through `order` 10-60: inbox's Google, documents' Drive, PDF passwords and Calendar, money's
  banks, invest's brokers. The page's DOM is pinned by `SettingsDom.test.tsx`, recorded before the move.
- **`health`** is a dictionary of `area.<unit>` and `job.<kind>` names (ru and en). `syshealth/labels.ts` keeps only
  the platform's (actions, events), search's (no manifest), tax's (until its manifest names them) and the error
  texts. A key may belong to only one manifest, and none may repeat a syshealth key. The source names
  (`source.gmail` …) are still syshealth's own messages.
- **Globs**: `./*/index.ts`, `../plugins/*/index.ts` and `../packs/*/index.ts`, relative to
  `web/src/modules/registry.ts`: `web/src/plugins/<id>`, where the build copies a plugin's web folder (ADR 0010 §1,
  F9), and `web/src/packs/<id>`, a pack's web code (ADR 0004 §10). Neither holds a manifest yet. The boundary lint
  treats both as units: a pack's cards that import a core module's files (T4's `web/src/packs/de/tax/`) are crossings.
- **Boundary lint**: `web/src/app/moduleBoundaries.test.ts` (run by `npm test`, alone by `npm run lint:modules`).
  It checks every import of a unit's file, tests included, into another unit's folder against
  `moduleBoundaries.exemptions.json`, file by file. A crossing that is not listed fails, and so does a listed one
  that no longer exists. A ceiling caps the count: 74 at the start, the six Settings imports already gone.
  *Review note (final review of wave 3):* the integration raised the ceiling to 83 for T4's German tax slot, against
  "only shrinks"; four of those nine were a pack's imports of the tax module's `packApi.ts`, the port ADR 0006 §6
  names. A pack's import of a module's `packApi.ts` is now a rule of the lint (`isPackPort`), not an exemption, and
  the ceiling is 79. The other five are test fixtures of the tax module and the pack that read each other's files;
  they go when the tax module's tests stop preloading the pack's sections.
- **Household time zone**: `ui/kit/dates.ts` counts the household's days in `householdZone()`, which `App` sets from
  every GetMe answer in the query cache. Until then, and for a zone the browser does not know, it is `Europe/Berlin`.
  The kit's dates load with the pages, not in the main bundle.

**As built in wave 7 (W1, the plugins' Settings cards).** The copy step exists before `lhbuild`: `make web-plugins`
(part of `make gen`) copies every `plugins/<id>/web` to `web/src/plugins/<id>`, and the Dockerfile's `plugin-web`
stage does the same for the image. Until F9 writes `build/units.json` the copy takes every plugin with a web folder
and gating stays at render time; a plugin the profile leaves out has a card that never shows.

- **The copy is committed** in this repository, because CI's web job and a bare `npx vitest` run `npm` without
  `make`. `make gen-check` and `web/src/app/pluginCopies.test.ts` fail while a copy differs from its source.
- **A settings-only manifest** (`PluginManifest`, `definePlugin` in `web/src/app/module.ts`): `{id, requires,
  settings}`, for a plugin without pages. The registry splits `../plugins/*/index.ts` into those and module manifests
  (a plugin with pages) and refuses a plugin whose `requires` leaves out its own id, an id a module already has, and
  bad cards. Settings' slots take the enabled modules' and then the enabled plugins' cards, by `order`.
- **Cards moved:** the banks card (`order` 50) to `plugins/enablebanking/web`, the brokers card (60) to
  `plugins/ibkr/web`. Settings' DOM (`SettingsDom.test.tsx`) is unchanged. An installation without Enable Banking no
  longer shows a bank card that says "not configured"; the accounts page still says it.
- **Not moved:** the notifications section is notify's own (channels, feeds, mutes); the per-kind forms of ntfy and
  webhook hang on notify's API, which still names both kinds statically. The parcels row lists every carrier of
  shipments' `ListCarriers`, private ones included, so it is shipments', not one carrier plugin's. The Google card is
  X6's. X3 and X7 have no Settings card, and X8's HiBob export upload is a part of the documents' work page.
- **Ports:** a plugin's web folder reaches a core module only through the module's `pluginApi.ts` (re-exports), a rule
  of the boundary lint (`isPluginPort`) as `packApi.ts` is for packs. The cards' crossings into syshealth left the
  exemptions with them: the ceiling is 75.

### 11. Startup report

One structured log line plus a "Units" card in Settings → System lists every compiled unit as enabled, disabled by
configuration, not configured, disabled by dependency or not applicable to the household's country, together with
the units holding `system_fanout`, their declared egress hosts, the agent tools they add and their module versions
(§7).

**As built in wave 4 (F7).** `internal/platform/plugin` holds the contract (`sdk/plugin`), the root's side is
`cmd/lifeholder/{plugins,report,locales}.go`, the SDK is `sdk/**` and `cmd/lhgen` generates both.

- **Manifest.** `plugin.Manifest` is the file's schema for packs and plugins, read strictly (`plugin.Parse`, an unknown
  field is an error) and checked (`Check`): ids, kind (`module` is refused: core modules keep their component), semantic
  version, an `en` title, config keys (upper case, each once with its aliases; a secret has no default; `type` one of
  `string int bool duration url file list`), capabilities from the known list, `migrations` with the capability
  `migrations`, `owns` with the `<id>_` prefix for plugins, `export.tables`/`export.derived` among `owns`,
  `system_fanout` a reason of three words or more, `egress` host names or `*.domain`. Beyond the sketch: `owns`,
  `export {tables, derived}` and `config[].aliases`. The pack fields (`country`, `regions`, `defaults`, `languages`,
  `legal_terms`, `disclaimer`, `catalogs`) are for `kind: pack` only; `PackManifest` turns them into `pack.Manifest`.
- **`lhgen unit [-check] DIR...`** writes `DIR/unit_gen.go` (`var Manifest = plugin.Manifest{...}` through
  `github.com/siriusfreak/lifeholder/sdk/plugin`); `-check` fails on a stale file. `make gen-check` does not cover `plugins/` (the Makefile had
  no owner this wave): CI's gen-check job runs `lhgen sdk -check` and `lhgen unit -check plugins/*`, and each plugin's
  own test (`plugintest.CheckUnitFile`). `packs/de` keeps its Go manifest; `lhgen unit packs/de` generates the same
  values (a test reads the file into a valid pack manifest), adopting it is the pack's step.
- **Contract.** `plugin.Def{Manifest, Build, Bind, Migrations, RequiresCore, Locales}`; `Build` and `Bind` take
  `plugin.Host`, which is `host.Host` plus `Manifest()`, `Config()`, `ParseBox()`, `Uploads()` and
  `CallbackState()` (the cycle host → plugin forbade the sketch's `Build(h host.Host)`). `plugin.Register` from the
  plugin's `init` records the registering package (provenance) and panics on a bad definition or a second id, naming both
  packages. `plugin.ErrNotConfigured`.
- **Plugins in the graph.** Every registered plugin is an optional component after the core's, sorted by id, with its
  manifest's `requires` as hard edges, so the core's declared and build order are unchanged and `LIFEHOLDER_DISABLE`
  names a plugin like any optional unit. `host.ErrAbsent` (new in the kernel) lets a Build leave its unit out: what it
  provided or contributed is dropped, its Bind does not run, the units requiring it are left out unbuilt
  (`Graph.Absent`). A plugin is left out as `not_applicable` when no enabled pack is for one of its `countries`, as
  `not_configured` (activation `when_configured`) when a required key is missing or Build answers `ErrNotConfigured`;
  with activation `always` either stops the start. `Me.enabled_modules` leaves absent units out.
- **Capability check.** After Build, `plugin.Inspect` registers the module into empty registries (Connect servers, a
  counting job registry, the lists) and type-asserts the optional capabilities; the root adds `migrations`
  (`Def.Migrations`), `messages` (`Def.Locales`) and `export` (an `export.Part` the unit contributed).
  `CheckCapabilities` refuses a declared capability the unit does not implement, an implemented one it does not
  declare, and for plugins public, hand-written `/api` and multipart routes. A mismatch stops the start naming the unit.
- **Trust rules in the host (§7).** `Getenv`/`Config` answer only declared keys (an undeclared one is a wiring
  panic), aliases resolved, defaults applied. `DB()` is the module path only with `system_fanout`, else the wave-1
  refusal. `HTTPClient`/`PublicHTTPClient` refuse every host the manifest's `egress` does not list, and IP literals,
  before they dial (`plugin.ErrEgress`; redirects pass the check per hop). `LLM()` is an extractor of its own whose log
  lines carry `unit` (same provider, budget and redaction). `ParseBox()` is the documents' parse workers
  (`PageTexts`, `ImageToPDF`, `Merge`). Not yet: the LLM log's own column for the unit, XLSX and ZIP in the parse box.
- **Ledgers.** The root runs the core's ledger and the enabled plugins' (`plugin.<id>`, after the ledgers of the
  plugins it requires, `Owns` from the manifest) before anything is built; the enabled packs' (`plugin.MigrationsProvider`
  on a `pack.Pack`) in a second run once `pack.Startup` chose them. `lifeholder migrate status` lists every compiled
  unit's ledger. `units purge` is not built yet.
- **Uploads and callbacks (§9).** `POST /api/uploads` (one multipart field `file`, at most 32 MiB, behind the session
  chain and CSRF) stores the file in the blob store and answers a token: the description sealed and bound to the
  member, valid an hour; `Host.Uploads().Take` hands it over once, to that member only. An untaken upload is deleted at
  expiry by the process that stored it. `CallbackRoutesProvider` routes are `GET /api/<unit>/callback/<path>` behind the
  session chain; the host checks a `state` it issued (`CallbackState`, sealed, bound to member, unit and route, 30
  minutes) before the handler runs. A route may claim `/api/bank/callback` or `/api/google/callback`; the alias is
  mounted while the core unit serving it today (finance, mail) is not built.
- **Startup report (§11).** One `units` log line (counts, the ids per non-enabled status, the units with the system
  role, each plugin with version, status and egress) and `GET /api/units`: every compiled module, pack and plugin with
  its status (`enabled`, `disabled`, `dependency`, `not_configured`, `not_applicable`), version, Go module and package
  (build info), title, `system_fanout`, egress, agent tools (those named `<id>_`) and countries. The card is
  `web/src/modules/syshealth/UnitsCard.tsx`. The report and the upload route are the platform's, outside the registries
  the composition golden dumps.
- **Locales.** A module implementing `Locales() fs.FS`, a plugin's `Def.Locales` and an enabled pack implementing it
  overlay `<locale>.yaml` files onto the catalogue registered under the unit's id (`Catalogue.LoadOverlays`); a unit
  with locales but no catalogue, or an unknown key, stops the start.
- **SDK (§8).** `lhgen sdk` writes `sdk/<pkg>/facade_gen.go` for the facade table (`cmd/lhgen/facades.go`): every
  exported type as an alias (generic ones with their parameters), constants, error variables and function values,
  generic functions as wrappers; other variables only by name (a copy would not follow an assignment). Platform:
  plugin, host, module, pack, region, vocab, refs, apperr, i18n, catalog, taxsys, db, scope, events, jobs, jobctl,
  blob, crypto, llm, embed, clock, money, netguard, agenttools, actions, index, rpc, httpx, migtest, dbtest and
  taxsys/taxtest (the case runner of ADR 0006 §10, as G2 planned). Published ports:
  `sdk/ports/{identity,fx,finance,tasks}` (the port packages), `documents` (the derived-record followers and the
  evidence port), `mail` (its port) and `mail/workday` (the provider rules of workday mails), `shipments` (its port and
  the carrier adapter kit), `calendar` (its port and the time-off session kit), `export` (the export part and its
  sink). Each package says `Stability: experimental`; `TestSDKFacadeIsCurrent` keeps them current.
- **Evidence port.** `sdk/ports/documents.Evidence` (`NewEvidence(h)`, `Link`, `Unlink`, `Check`) writes evidence
  links in the caller's transaction and refuses an unknown kind and a household-visible link with a private-only end.
  `mail` and `dunning` declare `email` and `dunning_letter` `PrivateOnly` (`RecordKinds`); the database checks stay.
- **Import rules.** `internal/archtest/sdk_imports_test.go`: a plugin imports of this module only `sdk/**` and its own
  packages, tests included; only the composition root imports a plugin. Until O2b the overlay's code (`private/**`)
  was held to `sdk/**` and its own packages there too; since wave 7c a plugin from outside the core's module (a
  distribution's) is checked by `lhbuild` instead, which refuses the profile when such a plugin or its tests import
  anything of the core but `sdk/**` (Go itself refuses only `internal/**` across modules, not `server`, a pack,
  another plugin or `gen/**`; *final review of wave 7c*). The overlay's adapters moved to
  `sdk/ports/{shipments,calendar,mail,mail/workday}`, `sdk/jobs`, `sdk/netguard` (the same types). The image copies
  `sdk/` and `plugins/`.
- **`sdk/plugintest`.** `CheckUnitFile`, `Build`/`BuildErr` (the plugin alone on a test `Host`, its required units as
  stubs that publish what the test hands in, then the startup's capability check), `CheckEgress`/`EgressProblem` (the
  refused dials), `CheckLedger` (migtest), `Database` and `CheckSchema`/`SchemaProblems` (the RLS check, owns exactly
  created, export coverage), `ToolsProblems`/`CheckTools` (the `<id>_` prefix, the scope vocabulary, the mail scope only
  with `mail`, a golden of the tools). Not yet: the error reasons against their golden (`apperrtest.Golden` does it).
- **Example.** `plugins/example` (notes from a feed: its ledger, a scoped job dialling its one egress host, an event
  kind, an export part, a callback route) and `plugins/example/register`, which a build profile links; the official
  build links none. `plugins/example/ci/outside.sh` builds and tests it from a module of its own (CI job
  `plugin-outside`).
- The agent counts the household's persons through `identport.Persons` (ADR 0008 §1), logins without a person still
  as adults.

### 12. Author kit

A unit author gets the following, and the example plugin's CI job keeps them working:

- **Guides.** `docs/units/plugin-guide.md` covers the manifest, `Build`, ports and contributions, ledgers, tools and
  taint, the trust rules of §7 and the release checklist. The pack guide is ADR 0004 §10.
- **Generated reference.** `lhgen docs` turns the Go declarations into a reference of manifest fields, capabilities,
  extension points, catalogue schemas and vocabulary sets, so the reference cannot drift from the code.
- **`sdk/plugintest`.** Manifest vs code, the tools golden, `CheckLedger`, `CheckReferences`, `SchemaRLSCheck` over the
  unit's tables, export coverage, egress declaration, and the scope and autonomy rules.
- **`plugins/example`.** Built from outside the module in CI (wave 4).

## Consequences

- A new integration or optional feature is a directory with a manifest, a `Build` function and its own ledger; no core
  file changes except one line in a build profile.
- The composition root shrinks to a component list and, after the move to `server.Main`, to a three-line `main`.
- Two import paths exist while the facade lives; documentation shows only `sdk/`. The facade ties SDK versions to the
  app until the flip; v0 makes no compatibility promise.
- The gating test and profile matrix make "can be left out" a tested property instead of a hope.
- Plugins run with full process privileges. That is acceptable for first-party and vetted code and is documented.

## Alternatives considered

- **Out-of-process plugins (go-plugin, sidecars over Connect).** Cannot join the caller's RLS-scoped transaction or
  the outbox. Kept as a later option for narrow, value-typed adapter ports (bank, carrier, statement format).
- **WebAssembly for pure functions.** The pure parts (importers, wordlists) are better served by pack data catalogues.
- **Go `plugin` (`.so`).** Needs CGO and identical toolchains; the image is built with `CGO_ENABLED=0`.
- **One build tag per plugin.** Multiplies the test matrix and hides what a binary contains.
- **New methods on `Module` for each capability.** Every capability would touch all fifty modules.
- **A declared capability list without a check.** Drifts from the code; the manifest check prevents that.
- **Moving `internal/platform` into `sdk/` in one series up front.** A change to most of the 1,700 Go files while
  several people and agents work daily; the alias facade gives outside code the contract on day one and moves the code
  later without breaking callers.
- **Fetching `GetMe` before building the browser router.** Slower first paint and PWA edge cases for a courtesy that
  the server enforces anyway.
