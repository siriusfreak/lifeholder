# Development

How to build, test and change lifeholder. [CONTRIBUTING.md](../CONTRIBUTING.md) has the short version
(what a pull request needs); this file is the reference. The design and the reasons behind it are in
[ARCHITECTURE.md](ARCHITECTURE.md); `§` numbers below point there.

## Tools

- Go 1.27 (`go.mod` says `go 1.27.0`, `toolchain go1.27.4`), Node ≥ 26.13 (Active LTS; the image uses 26),
  Docker or a compatible container runtime (for the test database, MinIO and the image build).
- Code generators are pinned in `go.mod` / `web/package.json`, nothing global:
  `go tool oapi-codegen`, `npx openapi-typescript`, `npx biome`, `npx playwright`,
  `go tool protoc-gen-go`, `go tool protoc-gen-connect-go`, `protoc-gen-es`. buf has its own module
  `tools/buf/go.mod`: `go tool -modfile=tools/buf/go.mod buf` (the Makefile's `$(BUF)`).

## Layout

```
server/                   the only composition root (app.go wires, main.go runs: server.Main; e2e_test.go)
cmd/lifeholder/           the official binary: main.go calls server.Main, units.gen.go links the
                          packs and plugins of lifeholder.units.yaml (lhbuild, `make gen`)
sdk/                      the SDK, a Go module of its own (sdk/go.mod, ADR 0001 §8): the platform's
                          packages (db, dbtest, scope, jobs, jobstest, events, actions, agenttools, index,
                          refs, blob, crypto, clock, llm, embed, httpx, observability, apicommon generated
                          from api/common.yaml, ...), the published ports (sdk/ports/<m>) and the test
                          kits; `go test ./... github.com/siriusfreak/lifeholder/sdk/...` covers both modules
internal/platform/*       what the SDK does not publish: config, prompts, regimes, verify, ... (and the
                          deprecated aliases of moved packages, for code outside this module)
internal/<module>/        one folder per module (about fifty: identity, documents, mail, drive, finance,
                          invest, shipments, payroll, calendar, tax and its registers, search, agent,
                          pipelines, tasks, ...); server/app.go lists them all
internal/<module>/api/    gen.go generated from api/<module>.yaml (committed)
sdk/module                Module interface (§9.7) + Set: collects routes, jobs, events, actions, tools,
                          chunkers, resolvers from every module
internal/web/             go:embed of the SPA (dist/ holds a placeholder until the UI is built)
internal/archtest/        import-boundary test (go list), the schema RLS check over all migrations
                          and the migration version rule (migrations/versions.txt)
internal/deps/            build-tag `deps` file that pins all third-party libraries
api/                      OpenAPI 3.0.3: common.yaml + one spec per module; codegen configs in api/codegen
proto/                    protobuf API (buf module): lifeholder/<m>/v1/*.proto; buf.gen.yaml at the root
gen/go/                   Go generated from proto/ (messages, <m>v1connect handlers/clients, agent tools
                          *.lhtools.go and the lhtools registry; committed)
sdk/gen/go/               the SDK's proto packages common, agent, actions (buf.gen.sdk.yaml; committed)
cmd/protoc-gen-lh-tools/  buf plugin of the agent tools (registry, JSON Schemas, tool rules)
web/src/gen/              TS generated from proto/ (protobuf-es messages + service descriptors; committed)
tools/buf/                separate Go module that pins the buf CLI (kept out of the app's go.mod)
migrations/               goose SQL, see migrations/README.md (a new version goes above the
                          last line of migrations/versions.txt, not at today's timestamp)
deploy/db-init.sql        roles, extensions, default privileges (run once by the superuser)
configs/env/*.example     commented environment for local runs (reference: docs/configuration.md)
web/                      React 19 + Vite 8 + TS strict; modules under web/src/modules/<m>/
```

## Ground rules

- **Dependencies.** Every third-party library is pinned with an exact version: Go in `go.mod`
  (and imported once by the build-tag `deps` file `internal/deps/deps.go`), web in
  `web/package.json` / `web/package-lock.json`. A new dependency is a change of its own: one
  commit that adds it at an exact version and says why it is needed and why an existing one does
  not do. Its licence must be compatible with MIT (Apache-2.0, MIT, BSD, ISC; MPL-2.0 for
  unmodified libraries). No GPL, AGPL or source-available licences. `web/package.json` scripts change
  with the build they run.
- **One module per change where possible.** A module's code sits in `internal/<m>/`, `api/<m>.yaml`
  or `proto/lifeholder/<m>/`, `web/src/modules/<m>/` and `migrations/*_<m>_*.sql`. `internal/platform/`
  is shared foundation: changes there affect every module and need a reason in the commit.
- **Cross-module access only through ports.** A module reads another only through
  `internal/<other>/port` interfaces, wired in `server` (`internal/archtest` fails the build
  otherwise).
- **No personal data, ever.** Fixtures, tests, comments, screenshots and commit messages use invented
  data only: Muster/Example names, official example IBANs (`DE89370400440532013000`),
  `example.com` addresses, fictitious streets and postcodes (`Musterstraße 1, 12345 Musterstadt`).
  Never paste a real mail, statement, payslip or letter, not even with the names changed: amounts,
  reference numbers and dates identify people too. Write the fixture from scratch with the same
  structure instead.

## Adding to a module (copy the documents slice)

The vertical slice is `internal/documents` + `api/documents.yaml` + `web/src/modules/documents`:

1. Spec in `api/<m>.yaml` (paths relative to `/api`, errors as `default` problem responses),
   `make gen`.
2. Service with consumer-side ports (`DB`, `Blobs`, `Inserter`, `events.Publisher`), SQL in a
   store file running only inside `InScope`.
3. HTTP adapter implementing the generated `StrictServerInterface`; mount it with
   `api.HandlerWithOptions(..., Middlewares: []api.MiddlewareFunc{mw.Generated()})` so auth and
   CSRF run in the chain's order.
4. Jobs embed `jobs.ScopedArgs`, workers call `jobs.InJobScope`; publish events with ids only and
   declare their kinds in `EventKinds()`.
5. Tests: service against `dbtest.New` with `AssertIsolation`, HTTP with a fake service,
   workers through `jobstest.Run`.
6. Web: use the generated `paths`/`components` (add the module to `src/api/paths.ts`), map event
   kinds to query keys in the module's `eventKinds`.

## API code generation

```
make gen         # api/common.yaml -> sdk/apicommon/gen.go
                 # api/<m>.yaml     -> internal/<m>/api/gen.go   (types + std-http strict server + spec)
                 #                  -> web/src/api/gen/<m>.ts    (openapi-typescript)
make gen-check   # what CI runs: gen, then git diff --exit-code
```

Reference shared schemas as `$ref: 'common.yaml#/components/schemas/Money'` (also `Problem`,
`Visibility`, `Uuid`, `Locale`, `CursorPage`, `EvidenceRef`; parameters `Cursor`, `Limit`; response
`Problem`). In Go they resolve to `github.com/siriusfreak/lifeholder/sdk/apicommon` via import mapping.

## Protobuf API (buf)

Modules move from `api/<m>.yaml` to protobuf + Connect one at a time; until a module has moved, both
generators run side by side in `make gen`.

```
make gen             # also: buf generate (buf.gen.yaml, then buf.gen.sdk.yaml for common/agent/actions
                     # into sdk/gen/go) and lhgen sdk (the generated aliases)
                     #   proto/lifeholder/<m>/v1/*.proto -> gen/go/lifeholder/<m>/v1/*.pb.go
                     #                                   -> gen/go/lifeholder/<m>/v1/<m>v1connect/*.connect.go
                     #                                   -> web/src/gen/lifeholder/<m>/v1/*_pb.ts
                     #   *AgentService tools             -> gen/go/lifeholder/<m>/v1/*.lhtools.go
                     #                                   -> gen/go/lhtools/registry.lhtools.go
make gen-check       # covers gen/go and web/src/gen as well
make lint            # also: buf lint + buf format -d --exit-code over proto/ (make proto-lint)
make proto-breaking  # buf breaking against BUF_AGAINST (default .git#branch=main,subdir=proto);
                     # CI passes the PR's base, e.g. BUF_AGAINST='.git#branch=origin/main,subdir=proto'
make proto-deps      # buf dep update: rewrites proto/buf.lock (the only step that needs buf.build)
```

- Layout and rules: one Go module `internal/<m>` = one package `lifeholder.<m>.v1`, files
  `snake_case.proto`, services named after the resource (`TaskService`), a `XRequest`/`XResponse`
  pair per RPC (no `Empty`). Lint is buf STANDARD with `_UNSPECIFIED` enum zero values; breaking is
  FILE + WIRE_JSON, so renaming a field breaks the check even though its number stays the same (the
  web app and MCP speak JSON).
- Go import paths come from managed mode: `github.com/siriusfreak/lifeholder/gen/go/lifeholder/<m>/v1` (do not write
  `option go_package`). protoc-gen-go uses the Open API (plain structs).
- TS: generated with `target=ts`, `json_types=true`. Well-known types are imported from
  `@bufbuild/protobuf/wkt`, `buf/validate` from `@bufbuild/protovalidate/gen` (`map_imports`), so
  neither is copied into `web/src/gen`.
- Shared types are `lifeholder.common.v1` (`proto/lifeholder/common/v1`); modules use them instead
  of their own:
  - `Money{amount, currency}`: the amount is a decimal string (`-?\d{1,15}(\.\d{1,4})?`), never a
    float; Go converts with `platform/money` (`FromProto`/`ToProto`, the only string ↔ decimal step).
  - days and months are strings with the predefined rules `(lifeholder.common.v1.iso_date)` /
    `(iso_month)` (`rules.proto`), `DateRange`; Go reads them with `clock.ParseDate`/`ParseMonth`
    (which also reject 2026-02-30) and writes them with `clock.FormatDate`/`FormatMonth`.
  - lists take flat `int32 page_size` + `string page_token` with the rules `(page_size)` /
    `(page_token)` and answer `PageInfo page`; Go: `platform/page` (`Size`, `Info`).
  - `ListScope` (mine, household, all) and `Visibility`: `scope.ListScopeFromProto`,
    `scope.VisibilityToProto`, …; `Ref{kind, kind_name, id, label, url}` with `RecordKind`:
    `refs.ToProto`, `refs.KeyFromProto`. Every resolver's subject kind is a `RecordKind` or declared
    by its unit (`refs.RecordKindsProvider`), which travels as `RECORD_KIND_EXTENSION` with
    `kind_name`; the start refuses any other (`refs.NewKindSet`, `CheckResolved`), and a
    server test checks it too. External text is `UntrustedText{text, source, owner_ref}`.
  - Errors: the catalogue `AppError` (`errors.proto`) holds every code the API returns, each with
    its frozen `reason` (the problem+json `code`, the key `error.<reason>` the web app translates),
    Connect code and `retryable`; RPC errors carry `ErrorDetail`. `sdk/apperr` reads it.
    A new error code is added to `errors.proto` and to `sdk/apperr/testdata/app_errors.golden`
    (`go test github.com/siriusfreak/lifeholder/sdk/apperr -update`: the SDK is a module of its own, so not
    `./sdk/...`); the apperr test scans the handlers' source and fails on a code the
    catalogue lacks. Hand-written field checks return `apperr.FieldError`
    (path + protovalidate-style rule id). A pack's or plugin's own error is
    `apperr.Extension(apperr.Reason{Unit, Code, RPC, Retryable}, msg)`: `APP_ERROR_EXTENSION` with the
    reason `<unit>.<code>`, which decides the Connect code; the unit declares its reasons
    (`apperr.ErrorReasonsProvider`, checked at start) and pins them in a golden of its own
    (`apperr/apperrtest`).
  - Enum values reach JSON-facing code by their short name (`protoconv.Short`: `LIST_SCOPE_MINE` →
    `mine`), the names REST and MCP use today.
- Serving (`sdk/rpc`): a module registers its services in `RPC(s *rpc.Servers)`:
  UI services on `s.Public` (mounted at `/lifeholder.<m>.v1.<X>Service/<Method>` behind the same
  chain as `/api`: auth, history, CSRF, idempotency), `*AgentService` tools on `s.Agent`, which is
  reached only in process (`s.AgentClient()`, for MCP, the assistant and schedules) and never on
  HTTP; `Mount` refuses an agent service on Public. Handlers return `apperr.New(code, msg)` (or the
  sentinels `apperr.NotFound`, `Invalid`, `Forbidden`, `Conflict`), `apperr.FieldError`s or plain
  errors; the `rpc.Errors` interceptor turns them into Connect codes with `ErrorDetail` /
  `buf.validate.Violations`, hides plain errors as `internal`, and logs a client that hung up at
  INFO. Try a procedure with curl (JSON):
  `curl -X POST localhost:8080/lifeholder.<m>.v1.<X>Service/<Method> -H 'Content-Type: application/json'
  -H 'Connect-Protocol-Version: 1' -H 'X-Lifeholder-CSRF: 1' -H 'Origin: <PUBLIC_ORIGIN>' -H 'Authorization: Bearer …' -d '{}'`;
  the server also speaks h2c (`curl --http2-prior-knowledge`, native gRPC).
- Agent tools (`cmd/protoc-gen-lh-tools`): every method of an `*AgentService` is a
  tool and carries `option (lifeholder.agent.v1.tool) = {name, kind, risk, read_only, destructive,
  idempotent, open_world, surfaces, scopes, action_kind, default_mode, frozen, ...}`
  (`proto/lifeholder/agent/v1/options.proto`). The method's leading comment is the description
  (lines joined; `buf:lint:ignore` lines dropped, so put notes for proto readers in a detached
  comment); field comments describe the arguments. The plugin writes `<Service>ToolSpecs` and
  `<Service>Tools(client)` next to the `.pb.go`, and `gen/go/lhtools` (all specs sorted by name,
  `Tools(agentClient)`, `ScopesFor` = `rpc.Config.AgentScopes`, `ActionDefaults`, `Editable`). The
  input schema uses proto field names, short enum values, `buf.validate` rules (`required`,
  lengths, pattern, `uuid`, `iso_date`, ranges, item counts) and leaves out `(lifeholder.agent.v1.field).hidden`;
  lists, maps and messages also accept `null`. Generation fails on a broken tool rule (name
  `^[a-z][a-z0-9_]{0,63}$` and unique, a read tool is read-only with `NO_SIDE_EFFECTS`, a plan tool
  returns `lifeholder.agent.v1.Plan` and names its action kind, anything reaching mail is
  `HUMAN_IN_APP`, no apply/ops tool on schedules, a description of at most 600 characters unless
  `frozen`, a module importing another module's package). `agenttools.NewProto` makes the tool: it
  decodes the arguments strictly (protojson, unknown fields refused), calls the Agent server in
  process with the scope and an `rpc.Caller` (MCP token flags as scopes, or the assistant), and
  returns errors as `{code, message, retryable, hint}`. After changing `options.proto`, run
  `make gen` twice: the plugin reads the options through the previous `options.pb.go`.
- The MCP golden (`internal/mcp/testdata/tools.golden.json`) pins every tool MCP serves (the 51
  frozen ones, and the new ones added since on purpose, such as `finance_plan_links`): name,
  description, input schema, annotations, which token gets each, and the server instructions,
  taken from the composed server (`server` `TestMCPToolsGolden`, a DB test). A tool moved
  to proto keeps its name with `frozen: true`, and `internal/mcp` `TestGeneratedToolsMatchTheGolden`
  serves the generated tools and compares them with the golden entries (a new tool too, once it is
  in the golden; `mcpGoldenCount` says how many there are). Change the golden only on
  purpose: `LIFEHOLDER_TEST_DATABASE_URL=… go test ./server -run TestMCPToolsGolden -update-mcp-golden`.
- proto2 only for `rules.proto`: protovalidate's predefined rules extend `buf.validate.*Rules`, and
  proto3 may extend only the descriptor options.
- Only local plugins (no BSR remote plugins); versions are pinned by `go.mod` (protoc-gen-go,
  protoc-gen-connect-go), `web/package.json` (`@bufbuild/protoc-gen-es`, same version as
  `@bufbuild/protobuf`) and `tools/buf/go.mod` (buf). Update buf with
  `cd tools/buf && go get -tool github.com/bufbuild/buf/cmd/buf@vX.Y.Z && go mod tidy`.
- buf refuses a module with no `.proto` files, so while `proto/` has none the buf steps print a note
  and skip (gen removes stale output).
- Web side: `web/src/api/transport.ts` is the Connect transport (`@connectrpc/connect-web`,
  JSON, the CSRF header on every call, a reload on `Unauthenticated` or an opaque redirect, 30 s
  deadline, unknown response fields ignored). It sends `NO_SIDE_EFFECTS` methods as GET with the
  message in the query (a reverse proxy's access log would record the query, so searches and
  personal filters are `IDEMPOTENT`, i.e. POST); everything else is POST. `App` puts it in a `TransportProvider` next to the
  REST `ApiProvider`, so pages call `useQuery(XService.method.y, input)` / `useMutation(...)` from
  `@connectrpc/connect-query`. Live updates: a manifest routes event kinds to `svcKey(XService)` or
  `rpcKey(XService.method.y, partialInput)` (`api/rpcKeys.ts`) beside its REST key prefixes. Errors:
  `api/rpcErrors.ts` (`errorReason`, `isErrorReason`, `isFinalError`, ...) reads the `ErrorDetail`
  reason, and `describeError` translates RPC errors by it (never the server's English);
  `api/violations.ts` (`fieldViolations`, `applyViolations`) maps `buf.validate.Violations` onto form
  fields and is imported only by forms. Tests: `renderApp({transport})` with
  `createTestTransport(router => router.service(XService, {...}))` and `rpcError(...)` from
  `web/src/test/transport.ts`; MSW stays for REST, uploads, files and SSE.
- Moving a module (the first ones were `tasks` and `forecast`): `proto/lifeholder/<m>/v1/<m>.proto`
  has every operation of `api/<m>.yaml` with the REST JSON names as field names and the REST strings
  as enum short names; `internal/<m>/rpc.go` implements the generated handler over the same
  `UseCases` as `http.go`, mapping the module's errors to the REST codes (`rpcError`); `Module.RPC`
  registers it on `s.Public`. REST stays until the web app has run on RPC for two weeks.
  `internal/<m>/contract_test.go` sends the same fixtures through both (`sdk/rpc/rpctest`:
  `Do`, `Call`, `RESTShape` = the RPC answer in REST terms: short enums, Money as its amount,
  instants compared as instants) and compares answers, use-case inputs and error codes. A tool of
  the module moves into its `*AgentService` (`frozen: true`, the old name, description and
  arguments); the composition root serves the generated tools (`lhtools.Tools`) in place of the
  hand-written ones, and a plan method answers through `agenttools.RecordPlan` + `PlanProto`
  (plans come back as `{"result": plan}`, as the hand-written plan tools' did). On the web, the
  module's `queries.ts` replaces `api.ts` (descriptors, inputs, keys, short-name tables for message
  keys), pages use the protobuf-es types (camelCase fields, enum values), and test fixtures stay in
  the REST shape through `fromRest(Schema, json)` / `toRest(Schema, msg)` (`web/src/test/rest.ts`);
  `web/src/test/rpcDefaults.ts` answers what the shell asks on every render (like the MSW defaults).
- Modules whose REST handlers hold all of an operation's logic (the system modules:
  agent's ChatService, comments, export, history, identity, llmlog, mcp's TokenService, notify,
  pipelines, retention, search, syshealth) serve their RPCs through `internal/platform/restbridge`
  instead of a second hand-written copy: `rpc.go` fills the operation's strict request object from
  the request message (`restbridge.Request`: a set field that lands nowhere, or an enum set to
  UNSPECIFIED, is `bad_request`), runs the strict handler and turns the response object into the
  response message (`restbridge.Answer`: the object writes itself as REST sends it; a problem
  becomes the catalogue error of its code, its field errors `buf.validate.Violations` beside it).
  Both APIs therefore answer the same data with the same scoping by construction; the contract
  tests still check it per operation, and `rpctest.Hidden` checks that the spouse's answers hold
  none of the other's private rows.

## Styles

The look comes from one design system whose tokens live in `web/src/styles/tokens.css`: colours for both themes, the type, spacing,
radius, shadow, z-index and motion scales, density, and the fixed sizes of the kit components.
`base.css` (element defaults, the shell) and `components.css` (the v1 classes `card`, `chip`, `btn`,
`seg`, `table`, … that pages still use) are global, and so are the module stylesheets
(`modules/<m>/<m>.css`) until a module is converted.

The kit and the tokens are global CSS; a module's own styles are CSS Modules:

- Kit: `ui/X.tsx` and `ui/kit/X.tsx` import `./X.css` beside them (`import './Field.css'`).
  Every class is prefixed by its file, `kit-<file>-<part>` in `ui/kit/` (`.kit-field-box`,
  `.kit-dialog-foot`) and `ui-<file>-<part>` in `ui/` (`.ui-drawer-body`, `.ui-tab-bar-tabs`);
  a part named like the file is the bare prefix (`.kit-button`). The prefix keeps the kit apart
  from the v1 classes (`.btn`, `.chip`) while both are in use, and its `@keyframes` carry it too.
- A page may lay a kit part out through these classes, scoped under its own root
  (`.money-page .ui-filter-bar-search { … }`, `.money-page .ui-tab-bar-tabs`), never restyle what
  the kit draws (colours, borders, type).
- Modules: `Component.module.css` sits next to `Component.tsx`, which imports it as
  `import s from './Component.module.css'` and writes `className={s.panel}`. Classes are camelCase.
  vite-css-modules writes `Component.module.css.d.ts` beside each (git-ignored) during
  `npm run dev` and `npm run build`, and `npm run css-types` writes them all; `npm run typecheck`
  and `npm run build` run it before `tsc`, so `s.typo` is a type error.
- State goes in attributes, not in modifier classes: `[aria-pressed="true"]`, `[aria-current]`,
  `[data-mode="sheet"]`, `[data-active]`.
- Tokens only. `web/src/styles/stylesheets.test.ts` fails on a raw value in a declaration of a kit
  stylesheet or a `*.module.css`: a length other than 0 and ±1px (a hairline) in px, rem, em, ch or
  a viewport unit (the whole viewport, `100vw`/`100dvh`, excepted), a hex, named or `rgb()` colour,
  a duration, a numeric `z-index`, a numeric or keyword `font-weight`, negative values and the
  declarations around a nested rule included. Media and container queries keep their px (a custom
  property cannot be used there). There is no allow-list: a fixed size a component needs gets a
  name in tokens.css.
- The same test wants a kit stylesheet next to the component that imports it, every class
  prefixed and used by a `ui/` source, and no page rule left on a kit class that no longer
  exists; a CSS Module next to its importer, every class it defines used there and every class
  used there defined. `styles/classnames.test.ts` wants every class named in a `className` string
  defined by some stylesheet.
- Tests find elements by role, label or test id, never by class.

The v2 kit lives in `web/src/ui/kit/`, on React Aria Components (`react-aria-components`,
`@internationalized/date`): Button/ButtonLink/IconButton, Dialog/ConfirmDialog/useConfirm,
MenuButton, Popover, Tooltip, SegmentedControl, Switch, Checkbox, TextField, NumberField,
MoneyInput, Select, ComboBox, DateField/DatePicker/MonthPicker, Tabs/SectionTabs,
toast/useUndo, Chip/StatusChip/RiskChip/ActorChip, Card, KpiStrip, QueryState, DiffView, Amount.

- Styles key off React Aria's state attributes (`data-hovered`, `data-pressed`,
  `data-focus-visible`, `data-selected`, `data-disabled`, `data-invalid`) and the kit's own
  `data-variant`/`data-size`/`data-tone`.
- Locale: the app's `I18nProvider` passes `ru-RU`/`en-GB` to React Aria; the build keeps React Aria's
  strings for those and `de-DE` only (`@react-aria/optimize-locales-plugin` in vite.config.ts).
  `KitRoot` (in AppShell) routes kit links through react-router and renders the toast region.
- Dates go in and out as `YYYY-MM-DD` strings; "today" is `todayISO()` in `HOUSEHOLD_TZ`.
- Amount fields: `parseMoneyInput` / `normalizeMoneyInput` (`ui/kit/money.ts`) read `12,50`,
  `1 234,56`, `1.234,56` and `1,234.56`; no module has its own `.replace(',', '.')` any more.
- Kit tests (`ui/kit/*.test.tsx`, `renderKit` from `ui/kit/testing.tsx`) find everything by role
  and name and check the keyboard and focus paths.
- Destructive actions: a delete, revoke or disconnect asks first through `useConfirm`
  (`confirm({ title, message, onConfirm: () => remove.mutateAsync() })` keeps the dialog open
  while it runs and shows a failure in it; `question(text)` splits an old one-line "…? …" text
  into title and message). An action the API can take back (a hidden suggestion that a PATCH
  restores) asks nothing and offers "Undo" in a toast (`useUndo`). Removing a link or marking
  a guess wrong (unassign a booking, "not a trip") needs neither. `window.confirm`, `alert` and
  `prompt` are not used (`src/test/noNativeDialogs.test.ts`); module tests answer the dialog with
  `confirmIn`/`cancelIn` from `src/test/confirm.ts`.

### Storybook

Every kit component has stories beside it (`ui/kit/<Component>.stories.tsx`, CSF 3), shown by
Storybook 10 (`@storybook/react-vite` on the app's own `vite.config.ts`, so CSS Modules and the
React Aria locales work as in the app).

```
cd web
npm run storybook          # http://localhost:6006, reloads on save
npm run build-storybook    # static site in web/storybook-static/ (git-ignored)
npm run test:stories       # every story as a Vitest test in headless Chromium
```

- `.storybook/preview.tsx` mounts each story as the app mounts the kit: `I18nProvider`, a router
  and `KitRoot`. The toolbar switches theme (light/dark), density (comfortable/compact), language
  (ru/en) and privacy mode; theme and density go on `<html>`, so popovers and dialogs, which React
  Aria portals to `<body>`, follow them.
- Each component has a story of its variants and states, and the same story in dark and compact:
  `export const VariantsDark = inDark(Variants)`, `inCompact(Variants)` (`ui/kit/showcase/modes.ts`
  fixes the globals). Overlays have an `Open` story whose play function opens them, so the open
  state is tested and checked in every mode too. `ui/kit/showcase/Showcase.tsx` lays out the
  variants; it is for stories only.
- Play functions find things by role and name (`canvas.getByRole`; portalled content through
  `within(canvasElement.ownerDocument.body)`) and use `userEvent` from the play context.
- The a11y addon runs axe on every story; in `npm run test:stories` a violation fails the story
  (`parameters.a11y.test: 'error'`). A rule is switched off only per story, with the reason:
  `parameters: { a11y: { config: { rules: [{ id: '…', enabled: false }] } } }`.
- Storybook is a development tool: the app imports nothing from `.storybook/`, `*.stories.tsx` or
  `ui/kit/showcase/`, the Storybook Vitest plugin lives in `vitest.config.ts` (not
  `vite.config.ts`), `npm run build` type-checks `tsconfig.build.json` (no stories, no
  `.storybook/`, no `vitest.config.ts`; `src/test/buildIsolation.test.ts`) and produces the same
  `dist/` with or without it, and `.dockerignore` leaves `web/storybook-static/` out of the image
  context. The image still installs the Storybook packages (`npm ci` installs all dev
  dependencies).

### Bundle budget

`npm run build` ends with `scripts/bundle-budget.mjs`: it fails when the main chunk (what every
first load parses before a page renders) or its CSS grows past a gzip budget, or a lazy chunk
passes 160 KB gz. Kit overlays, toasts and forms belong in page chunks: an eager file (a module's
`index.ts`, `navCount.ts`, the shell) imports only APIs, hooks and messages, never a page
component or `ui/kit/Dialog.tsx`. Raise a budget only in the commit that needs it, saying why.

## Tests

```
make test          # go test -race ./... github.com/siriusfreak/lifeholder/sdk/... (the SDK module); DB/S3 tests skip unless their env vars are set
make test-db-up    # (re)uses pgvector/pgvector:0.8.7-pg18 on :55432 + MinIO on :59000
make test-db       # test-db-up, then the same with DB and S3 tests enabled
make test-db-down  # remove both containers
make web-test      # vitest: unit tests (jsdom, Testing Library, MSW) and the kit's stories (Chromium)
make lint          # go vet + biome ci + tsc
make e2e           # Playwright against BASE_URL (default http://localhost:5173)
```

The usual loop is `make test-db-up` once, then the packages you touched with the test database
enabled (the same URLs `make test-db` sets):

```
export LIFEHOLDER_TEST_DATABASE_URL='postgres://postgres:postgres@localhost:55432/lifeholder?sslmode=disable'
export LIFEHOLDER_TEST_S3_ENDPOINT=localhost:59000 LIFEHOLDER_TEST_S3_BUCKET=lifeholder-test \
       LIFEHOLDER_TEST_S3_ACCESS_KEY=lifeholder LIFEHOLDER_TEST_S3_SECRET_KEY=lifeholder-test
go test -race ./internal/<module>/...
go test -race ./server/...     # when the wiring changed: the end-to-end tests of the composed app
cd web && npx vitest run src/modules/<module>   # web tests of one module
```

Before opening a pull request, run `make test-db`, `make web-test`, `make lint` and `make gen-check`;
CI runs the same targets.

- DB tests skip when `LIFEHOLDER_TEST_DATABASE_URL` is unset. That URL is the **superuser** of the
  test container; it is used only to create databases. Tests themselves connect as
  `lifeholder_app` (password `app` in the test container) so RLS is really enforced.
- Per-test databases: migrate a template once, then
  `CREATE DATABASE t_x TEMPLATE <template> OWNER lifeholder_owner`. The `OWNER` matters: the owner
  role owns the `public` schema through `pg_database_owner`; without it migrations get
  "permission denied for schema public". Default privileges (`pg_default_acl`) and extensions are
  per database and are copied from the template, so clone from a database initialised by
  `db-init.sql` (the `lifeholder` database).
- Several checkouts (worktrees) share the one test server, each with its own migrations, so
  `dbtest` coordinates processes through advisory locks on one connection per test process
  (`sdk/dbtest/coord.go`): a template in use is leased and never dropped as stale
  (unleased templates go after 6 h unused; templates of older dbtest code, which carry no last-use
  comment, are never dropped by it), a clone whose template vanished anyway rebuilds it, and at
  most `(max_connections - 13) / 10` processes hold test databases at once
  (`LIFEHOLDER_TEST_DB_SLOTS` overrides; waiters queue on a slot, so packages take turns test by
  test). New containers get `max_connections=400`; an older one
  keeps 100 until recreated (`make test-db-down test-db-up`, when nobody is testing).
- Web tests are two Vitest projects (`web/vitest.config.ts`): `unit`, the `*.test.ts(x)` files in
  jsdom (`npm run test:unit`), and `storybook`, every story rendered in headless Chromium with its
  play function and the axe check (`npm run test:stories`, see "Storybook"). `npm test` runs both;
  the second needs Playwright's Chromium (`npx playwright install chromium`, once).
- Web tests: route pages are `lazy` chunks, preloaded by `src/test/renderApp.tsx` before a file's
  tests. RouterProvider commits navigations in a transition, so `router.state` runs ahead of the
  DOM: after waiting for the router, wait for the page (a `waitFor` on the DOM or on the request
  the new state sends) before asserting on it or clicking again; wrap a direct `router.navigate`
  in `act`.
- Test container roles/passwords: `lifeholder_owner/owner`, `lifeholder_app/app`,
  `lifeholder_system/system`, `lifeholder_backup/backup`, superuser `postgres/postgres`.
- Languages: English is the app's default and fallback, Russian is maintained next to it. The tests
  are pinned to Russian so their assertions stay as they are: `dbtest.SeedHousehold` and the
  end-to-end harness in `server` store `ru` for the seeded members, the Vitest setup makes
  the browser report `ru-RU`, and the Playwright configs store `ru` for the signed-in member in a
  global setup (`web/e2e/global-setup.ts`). A test of the defaults sets the locale it checks.
- Build tags: `-tags dev` adds the dev-only settings (`DEV_AUTH_USER`, `BLOB_BACKEND=memory`,
  `LLM_FAKE`); it is the only build tag. Adapters a deployment keeps to itself are plugins of a
  distribution ([ADR 0010](adr/0010-private-overlay.md)).
- House style: stdlib `testing`, table tests, `httptest` fakes for every external API, no testify.

## Running locally

```
cp configs/env/platform.env.example configs/env/platform.env   # fill CHANGE_ME (compose passwords:
                                                               # owner/app/system on :5432)
make run-dev    # compose db + minio, Go server on :8080 (-tags dev), Vite on :5173 (proxies /api)
docker compose --profile embed up -d tei   # optional CPU embeddings on :8081
```

For a local run, `platform.env` needs at least: `DEV_AUTH_USER` set to one of the `HOUSEHOLD_MEMBERS`
and `OIDC_ISSUER` empty (the two are mutually exclusive), with `HTTP_ADDR=127.0.0.1:8080` as in the
example (`DEV_AUTH_USER` refuses a listen address other than loopback);
`SEAL_KEYS`/`SEAL_ACTIVE_KEY` (any `openssl rand -base64 32`); and either `BLOB_BACKEND=memory` or the compose MinIO
(`S3_ENDPOINT=localhost:9000`, `S3_ACCESS_KEY=lifeholder`, `S3_SECRET_KEY=lifeholder-dev`,
`S3_USE_SSL=false`, and a bucket created in its console on :9001: the app does not create buckets).
Every variable: [configuration.md](configuration.md).

`make web-embed` builds the SPA and copies it into `internal/web/dist` for a single-binary run;
restore the placeholder with `git checkout internal/web/dist` before committing.

Without MinIO or an Anthropic key, a dev binary runs with `BLOB_BACKEND=memory` and `LLM_FAKE=true`
(both refused by binaries built without `-tags dev`). `DEV_AUTH_USER` signs every request in as one
member; run a second process with the other email on another port to look at the household from
both sides. `go test ./server` (with `LIFEHOLDER_TEST_DATABASE_URL`) runs the same flow
automatically: real migrations, RLS, River, LISTEN/NOTIFY and SSE, JWT auth against a local JWKS,
in-memory blobs and a scripted LLM.

Data to look at: `go run -tags dev ./cmd/lifeholder seed-tax-demo` adds the tax-year evidence of
spec §13.1 (2025) to the dev household, next to whatever is there. The fuller synthetic household
of the demo (`lifeholder seed-demo`, [self-hosting.md](self-hosting.md#the-demo)) needs a demo
installation of its own (`AUTH_MODE=demo`, `LIFEHOLDER_DEMO=1`) and refuses a database with a real
member in it; `docker compose --profile demo up --build` is the quickest way to it. Both seeds share
`server/demo_seeder.go`; `TestSeedDemo` seeds one, two and three members and serves them.

## Visual check

A local safety net for layout work (not run in CI): screenshots of the key pages and a horizontal
overflow check on every page, taken before and after a change and compared by eye.

```
make visual                               # scratch instance, pictures, teardown (about 4 minutes)
make visual VISUAL_ARGS=--no-shots        # overflow check only
make visual VISUAL_KEEP=1                 # leave the instance on http://localhost:18640 afterwards
make visual-shoot VISUAL_BASE=http://localhost:5173   # against an app you already run
```

`make visual` (`web/e2e/visual/run.sh`) starts its own pgvector and MinIO (`make test-db-up` with
the names `lifeholder-visual-{db,s3}` on :55640 and :59640; `VISUAL_DB_PORT`, `VISUAL_S3_PORT`,
`VISUAL_HTTP_PORT` (18640) and `VISUAL_METRICS_PORT` (19640) move them, `VISUAL_DB_NAME` and
`VISUAL_S3_NAME` rename them). It stops when containers of those names already exist (another run,
or one left behind) rather than reuse or remove them. It builds the SPA into a `-tags dev` binary
through a `go build -overlay`, so `internal/web/dist` on disk (the placeholder, or your
`make web-embed` bundle) stays as it is, seeds it with `seed-tax-demo` plus the last three months
of made-up bookings (`web/e2e/visual/seed.ts`, so the money pages that open on the current
household month have rows), runs `web/e2e/visual/shoot.ts`, and removes the server and the
containers it created. The server gets only the settings `run.sh` writes (plus `PATH`, `HOME`,
`TMPDIR`), not your shell's API keys or OTLP and OIDC settings.
Blobs go to the scratch MinIO, not `BLOB_BACKEND=memory`: the seed runs as its own process, and
in-memory files would be gone when the server starts.

`shoot.ts` writes into `web/test-results/visual/<time>/` (or `VISUAL_OUT`, relative to the
repository root for both targets):

- `{desktop,mobile}-{light,dark}/<route>.png`: full-page shots of the routes marked `key` in
  `web/e2e/visual/routes.ts`, at 1440x900 and 390x844 (DPR 2), in the `ru-RU` locale;
- `overflow/<width>-<route>.png` and the console summary: every route of `routes.ts` at 360 and 390
  whose page is wider than the phone, with the outermost elements that stick out (elements inside a
  scroll or clip container, or in a fixed layer, do not count);
- `report.json`: per pass and route, the probe, API answers >= 400 and console errors.

The run exits 0 whatever it finds (compare by eye); `--strict` (in `VISUAL_ARGS`) makes overflow
and failed routes fail it; `--only a,b` limits it to some routes.
A new page goes into `routes.ts`. Open the app as `http://localhost:…`, never `127.0.0.1`: the CSRF
check compares the Origin with `PUBLIC_ORIGIN` and answers 403. The pictures follow today's date
(the money pages open on the current month), so compare two runs of the same day, not across days.

## Migrations

Schema changes are goose SQL files in `migrations/`, applied at startup by the `lifeholder_owner`
role after River's own migrations. The full rules are in [migrations/README.md](../migrations/README.md);
in short:

- File name `YYYYMMDDHHMMSS_<module>_<what>.sql`, with `-- +goose Up` and `-- +goose Down`. A module
  touches only its own tables; cross-module foreign keys point only at foundation tables.
- The version is **not** today's timestamp: take the last line of `migrations/versions.txt` and add
  one hour, then append `<version> after <previous version>` to `versions.txt`. Versions run ahead
  of the calendar, and a version below one an installation already has would run there out of
  order. `internal/archtest` (`TestMigrationVersions`) checks the chain.
- Two pull requests that both add a migration conflict on the last line of `versions.txt`: whoever
  merges second renumbers above the other.
- Never edit, renumber or delete a merged migration: installations have applied it. Fix forward
  with a new one. Comment-only edits are fine.
- A user-data table has `owner_id`, `household_id` and `visibility` and gets the standard
  row-level security policies through `lh_enable_rls('<table>')` (§9.1). `TestSchemaRLS` in
  `internal/archtest` migrates a database with every file and fails on a table with `owner_id`
  that lacks forced RLS or a policy for a granted command; a table without `owner_id` needs an
  entry with its reason in the test's allow-list.

## Commit messages

`<area>: <lower-case summary>`, where the area is the module or part of the repository the change
is about (`finance`, `tax`, `web`, `docs`, `migrations`, ...). The summary says what changes for the
user or the code, in plain words, without a trailing period:

```
finance: uncategorised filter and paging for the MCP tools
docs: configuration reference for the shipments variables
```

The body, wrapped at about 72 columns, says why: what was wrong or missing, and what the change
does about it. One logical change per commit; generated code goes into the same commit as its
source.

## Images

The `Dockerfile` builds one image: the web app (Node), then the Go binary with the app embedded,
then a small Alpine runtime with `ca-certificates` and `tzdata`.

```
docker build -t lifeholder:dev .
docker build --build-arg VERSION=1.2.3 -t lifeholder:1.2.3 .   # VERSION is shown in the system status
```

```
make image-load                                  # build for this machine, load as lifeholder:local
make images REGISTRY=ghcr.io/<you>               # linux/amd64 (or PLATFORMS), push latest and TAG
make images-multiarch REGISTRY=ghcr.io/<you>     # linux/amd64 and linux/arm64
```

The image targets pass `VERSION` and `REVISION` as build arguments and carry OCI labels
(source, licence, version, revision). `make images` and `images-multiarch` stop without `REGISTRY`.
Settings for a checkout of your own (`REGISTRY`) can live in `local.mk`, which the Makefile includes
when it exists and git ignores; see
[configuration.md](configuration.md#build-settings-make).

`docker-compose.yml` also runs the app itself: `docker compose --profile app up -d --build` serves a
build of the checkout on `http://localhost:8080` with blobs in a volume (`BLOB_BACKEND=fs`) and
`AUTH_MODE=login`, reading the rest from `configs/env/compose.env`; `--profile s3` adds MinIO and
`--profile embed` TEI.

## Known caveats

- Vitest 5 bridges jsdom request bodies into Node's `Request` itself, but sends each file part of
  a jsdom `FormData` as an empty Blob named "blob". `src/test/setup.ts` therefore keeps Node's
  `FormData`/`File`/`Blob` as the test globals and defines them with `Object.defineProperty`: a
  plain assignment writes through to the jsdom window, and Vitest's bridge then fails with
  "cannot read the bytes of a jsdom Blob".
- `npm install` on npm ≥ 11.20 reports that the `fsevents` install script is not approved; it is
  not required (Rolldown and Lightning CSS ship their platform binaries as optional dependencies,
  and Vite 8 no longer pulls in esbuild).
- `web/vite.config.ts` pins `build.target` to Vite 7's baseline (Chrome 107, Safari/iOS 16).
  Vite 8's own default (Safari/iOS 16.4) makes Lightning CSS write media queries as
  `(width<=640px)`, which Safari/iOS 16.0-16.3 ignore, so phones there got the desktop layout.
- `chainguard/minio:latest` is used in compose because upstream MinIO images are no longer
  published on Docker Hub.
