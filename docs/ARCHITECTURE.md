# lifeholder — architecture

Self-hosted household data platform for the members of one household. It pulls mail, bank and broker
data and scanned paper into one Postgres, makes it searchable (RAG), lets an agent answer and act on it,
and prepares the German income tax return. Some features are built for a household of exactly two members
today (joint assessment of a married couple, settle-up, the approval of shared changes).
It is meant to run privately for one household (for example reachable on a LAN or VPN only), signing people in
with an OpenID Connect provider itself (`AUTH_MODE=login`) or behind an authenticating reverse proxy that does
(`AUTH_MODE=proxy`; §7, §9.4, docs/configuration.md).

## 1. Principles

- **Modular monolith.** One Go binary, one image, one Deployment (`replicas: 1`, River leader inside).
  Bounded contexts live in `internal/<module>` and only talk through interfaces they own (ports).
  A module = domain types + service (use cases) + ports + adapters + its HTTP API + its jobs.
- **SOLID in practice.** Consumer-side small interfaces; constructors take interfaces, not concrete
  types; `server` is the only composition root. New data source = new adapter behind an
  existing port (`BankProvider`, `FileImporter`, the broker importers, `Embedder`, `LLM`, `BlobStore`).
- **Privacy by construction.** Every user-data row has `owner_id` and `visibility`
  (`private` | `household`). Postgres **row-level security** enforces it (`FORCE ROW LEVEL SECURITY`,
  `SET LOCAL app.user_id/app.household_id` per transaction), so a missing `WHERE` in code cannot leak
  another member's private mail. Background jobs run in the scope of the row owner. Shared data (Household «Общие» in the
  UI) is `visibility = household`: joint bank accounts, household tax year, documents explicitly shared.
- **Deterministic money, LLM for language.** Amounts are `numeric` / `decimal.Decimal`, tax maths is
  table-driven Go code with per-year parameters in the DB. LLMs classify, extract and explain; they
  never produce a final form value or move money. Every LLM-derived value carries `confidence`,
  `source` and evidence links, and needs user confirmation where it matters (tax).
- **Reactive.** Backend emits domain events (transactional outbox) → rules engine → actions, and
  pushes change notifications to the UI over SSE (`/api/events/stream`); the UI (TanStack Query)
  invalidates affected queries. Chat streams over SSE.
- **Observability first-class.** `slog` JSON to stdout with `trace_id`/`user` (never PII in
  messages), Prometheus `/metrics` on a separate port (`:9090`), OpenTelemetry traces (OTLP exporter
  off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set), River job metrics, LLM token/cost counters,
  ingest lag gauges, `/healthz` + `/readyz`. Nothing here depends on a particular monitoring stack.
- **Tested.** Go: stdlib `testing`, table tests, `httptest` fakes for every external API (Claude,
  the OpenAI-compatible backend, Tavily, Gmail, Drive, Enable Banking, IBKR, TEI); DB tests against a real Postgres
  (`LIFEHOLDER_TEST_DATABASE_URL`, skipped when unset; `make test-db` starts one in Docker). Web:
  Vitest + Testing Library + MSW, Playwright e2e with `data-testid`.

## 2. Stack

| Area | Choice |
|---|---|
| Go | 1.27, module `lifeholder`, stdlib `net/http` ServeMux patterns, `log/slog` |
| API contract | OpenAPI **3.0.3** per module (`api/<module>.yaml`) sharing `api/common.yaml` → `oapi-codegen` std-http strict server per module (import-mapping to `sdk/apicommon`); SSE endpoints hand-written; TS via `openapi-typescript` + `openapi-fetch`; generated code committed, CI checks `make gen` diff |
| DB | Own Postgres 18 + pgvector 0.8 (`pgvector/pgvector:*-pg18`), `pgx/v5`, `pgvector-go`, `goose` migrations with **timestamp versions, out-of-order allowed** (only so an older database catches up: a new version goes above the newest merged one, `migrations/versions.txt` checked by `internal/archtest`), River migrations first, run by the owner role before serving, hand-written SQL in `store` packages |
| Jobs / pipelines | River (`riverqueue/river` + `riverpgxv5`), queues `default`, `llm`, `embed`, `google`, `bank`; rules engine on `expr-lang/expr` |
| Blobs | S3-compatible object store (one bucket; MinIO in the reference setup), `minio-go/v7`, or a local directory (`BLOB_BACKEND=fs`) on one host; raw `.eml`, scans, broker PDFs, uploads |
| LLM | ADK `model.LLM` interface; a provider registry (`llm.Registry`) with the Claude adapter (`anthropic`) and an OpenAI-compatible adapter (`openai_compat`, any chat-completions endpoint); either is the primary (`LLM_PRIMARY_PROVIDER`), the other the fallback; no provider = LLM features off. Models: `claude-sonnet-5-5` (agent, extraction), `claude-haiku-5-5` (bulk triage), effort `low` default |
| Search tool | Tavily (`/search`, `/extract`) |
| Embeddings | Hugging Face text-embeddings-inference (TEI) **on CPU**, `BAAI/bge-m3` by default (`EMBED_MODEL`; 1024-d, de/ru/en, no query prefix; `EMBED_DIM` must stay 1024), `halfvec(1024)` + HNSW built after backfill; hybrid with Postgres FTS (RRF); `embed` queue low priority, 1–2 workers. A GPU or a larger embedding model only after measured headroom |
| Auth | An authenticating reverse proxy does the OIDC login (the OIDC provider is Keycloak in the reference setup, the proxy Envoy Gateway's `SecurityPolicy`) and forwards the access token; the app verifies it again (JWKS, iss, aud, exp, role) — defence in depth, so a proxy that passes spoofed headers through cannot impersonate anyone. `DEV_AUTH_USER` for local dev only |
| Frontend | React 19, Vite 8, TS strict, react-router 8, TanStack Query 5 + Table 8, CSS tokens with dark mode, CSS Modules for component styles (vite-css-modules, typed class names), ru/en i18n, Vitest + RTL + MSW, Playwright, Biome |
| Image | one image: `node:26.13.1-alpine3.24` (UI) → `golang:1.27.4-alpine3.24` → `alpine:3.24.4` (needs `tzdata`, `ca-certificates`); UI embedded via `go:embed` |

## 3. Modules

```
server/                    composition root: config → platform → modules → http + river (server.Main)
cmd/lifeholder/            the official binary: main.go + units.gen.go (lhbuild, lifeholder.units.yaml)
internal/platform/
  config/                  env → Config (getenv-injected loader, validated)
  observability/           slog setup, Prometheus registry, OTel tracer, HTTP middleware
  db/                      pgxpool, goose migrations, Tx helper with scope (SET LOCAL ...)
  jobs/                    River client, queue config, Module registration, OTel middleware
  events/                  outbox: Publish(tx, Event); SSE hub fan-out to connected users
  blob/                    BlobStore port + S3 adapter + in-memory fake
  crypto/                  AES-GCM sealing for refresh tokens / bank session ids
  llm/                     claude/, openaicompat/, fallback, Extractor (structured JSON from text/PDF)
  embed/                   Embedder port + TEI adapter + fake
  tavily/                  client
  httpx/                   JSON helpers, problem errors, SPA handler, request logging
internal/identity/         users, household, membership, Scope{UserID, HouseholdID}; JWT verify middleware; /api/me
internal/documents/        documents (blob + metadata + extraction JSON + visibility), upload API, extract job
internal/mail/             Google account linking (OAuth, encrypted refresh token), Gmail backfill + history sync,
                           MIME parse, classification (receipt|order|offer|discount|invoice|newsletter|personal|...),
                           extraction of receipts/orders/offers, lh/* labels, mail-sorting actions; inbox lists
                           by day with a month jumper (`before`, `/mail/{emails,extractions}/months`, §9.11)
internal/drive/            watcher of a scanner's Drive upload folder (default `From_BrotherDevice`, Brother Web Connect's) → documents
internal/finance/          accounts, transactions, categories, merchants, rules; BankProvider (Enable Banking),
                           FileImporter (CAMT.053, MT940, CSV profiles); categorisation pipeline
                           (hard rules → merchant normalisation → user rules → kNN → LLM batch → review queue;
                           each run re-applies the deterministic steps to the queue, so a merchant learned
                           later categorises bookings queued earlier; a payment intermediary — PayPal, Klarna,
                           SumUp … — is never learned as a merchant, a card descriptor «PAYPAL *SHOP*REF» names
                           the shop; kNN/LLM/learned transfers are `is_transfer`, but `transfers.people`,
                           which stays spending until a story nets it)
internal/invest/           broker accounts, broker_events, positions; broker importers: IBKR Flex Web Service,
                           Trade Republic CSV Transaktionsexport, broker PDFs via Extractor
internal/tax/              tax years, params, persons, tax_items + evidence, rules catalogue (R0xx),
                           §32a tariff, joint vs separate, filling sheet per Anlage, deadlines
internal/search/           chunks, chunking, embedding job, hybrid retrieval (scope-aware)
internal/agent/            chat sessions/messages, ADK agent with tools (search, transactions, documents,
                           tax findings, tavily, propose rule), SSE streaming
internal/pipelines/        events → rules (expr) → actions (gmail.label, doc.tag, tax.attach, notify, llm.run,
                           task.create); dry-run; rule CRUD; runs log
internal/tasks/            to-dos / deadlines produced by rules and tax module
internal/subscriptions/    recurring payments from bookings and mail receipts, Kündigung deadlines, price/missing/double-charge
                           alerts, mail signals, tax marks (§9.13)
internal/shipments/        orders + parcels: tracking numbers extracted from shop/carrier mail (Amazon, Zalando, Otto,
                           eBay, DHL, Deutsche Post, Hermes, DPD, GLS, UPS), Carrier port with DHL Shipment Tracking
                           API adapter + mail-status adapter; statuses, ETA, pickup point; events shipment.*
web/                       SPA (see §6)
api/                       openapi specs per module
migrations/                goose SQL, numbered ranges per module (0001-0099 platform/identity, 0100 documents,
                           0200 mail, 0300 drive, 0400 finance, 0500 invest, 0600 tax, 0700 search, 0800 agent,
                           0900 pipelines, 1000 tasks)
```

Every module exposes one type implementing (superseded by §9.7)

```go
type Module interface {
    Name() string
    Routes(r Router)                 // mounts its generated strict handlers under /api/<module>
    Workers(w *river.Workers)        // registers its River workers
    PeriodicJobs() []*river.PeriodicJob
    Actions() []pipelines.Action     // actions it offers to the rules engine (optional, may be nil)
}
```

so `main.go` lists modules and nothing else knows about all of them.

## 4. Data model (core)

- `households(id, name)`, `users(id, oidc_sub, email, display_name, household_id, role)` (`oidc_sub` is the
  OIDC subject of whatever provider is configured; `keycloak_sub` until migration 20270203210000).
  `auth_sessions` holds the server-side sessions of `AUTH_MODE=login` (system role only).
  Seeded from config `HOUSEHOLD_MEMBERS=<email>,<email>,…` (one address per member, the first gets role `owner`); a
  user the OIDC provider lets in with the role but who is not in that list is rejected.
- Common columns on user data: `owner_id uuid not null`, `household_id uuid not null`,
  `visibility text check in ('private','household')`, `created_at`, `updated_at`.
- RLS policy on every such table:
  `USING (household_id = current_setting('app.household_id')::uuid AND (visibility = 'household' OR owner_id = current_setting('app.user_id')::uuid))`.
- `events(id, kind, subject_kind, subject_id, owner_id, household_id, visibility, payload, created_at)` — outbox + audit.
- Money: `numeric(14,2)` + `currency char(3)`; broker quantities `numeric(20,8)`.
- Raw payloads are kept (`raw jsonb` / blob key) so parsers and classifiers can be re-run.
- Idempotency: unique `(source, source_id)` per ingest table + `dedupe_hash` for transactions.

## 5. Flows

1. **Mail.** Settings → "Connect Google" (per person; scopes `gmail.modify`, `drive.readonly`,
   `openid email`; the deployment's own Google Cloud project, §9.6) → refresh token sealed in DB →
   backfill job (pages of 100 ids, newest first, from the household's "load data since" date, §9.12) +
   periodic history sync (90 s).
   Each message: raw .eml → S3, parse (enmime), quote-strip, store `emails`; cheap pre-filter
   (Gmail categories, List-Unsubscribe, sender rules) → Haiku classification → typed extraction
   (`receipts`, `orders`, `offers` with discount/expiry) → events → rules (labels `lh/*`, archive
   suggestions). Every Gmail mutation goes through an action that is logged and reversible.
2. **Scans.** Drive watcher (2–5 min) on the scanner's upload folder → `documents` → Claude PDF extraction
   (doc type, issuer, date, amounts, tax relevance, deadline, verbatim text) → chunks → events.
3. **Banks.** Settings → Enable Banking (per person, app in restricted mode, RS256 JWT) → consent
   (≤180 days, re-link reminder 14 days ahead) → daily + manual sync → `transactions` (dedupe) →
   categorisation. CAMT/MT940/CSV upload covers banks without PSD2. Joint accounts → `household`.
4. **Brokers.** IBKR Flex Web Service (token + query id per person, periodic) and Trade Republic CSV
   upload (+ broker PDFs/Jahressteuerbescheinigung via extraction) → `broker_events`, positions; the
   Invest page shows any year (KPIs, events, income) and a year table (§9.94). EquatePlus share plan
   files (allocations, completed transactions, confirmation of transfer, the unvested schedule) are
   matched to the payslips (§9.75).
5. **Tax.** Per year: params (seeded 2025, 2026, each value with source URL + verified flag) →
   rules produce `tax_items` (suggested) with evidence (documents, transactions, broker events) →
   user confirms → aggregation → filling sheet per Anlage/person; findings (savings, deadlines,
   Freistellungsauftrag split, Verlustbescheinigung by 15.12, joint vs separate). Disclaimer: self-help
   for own household (§6 Nr. 2 StBerG), not advice.
   - **Purchase register** (`tax_purchases`, `_members`, `_lines`, `_prefs`, `tax_assets`). Events of
     mail extractions, bookings, receipt matches, documents and subscriptions queue the **owner's**
     debounced `tax.purchases_refresh` (never another member's; a nightly run at 03:30 is the safety net).
     The refresh reads only the owner's own sources through provider ports (mail payables with
     delivery dates, documents' extracted fields, finance outflows + `finance_receipt_matches`,
     subscription tax marks) and groups them into one purchase per payment via `evidence_links`
     payment/refund links and order refs: the Klarna/PayPal/card settlement debit, insurer mail and
     telecom of a Werbungskosten subscription are excluded, refunds and cancellations net out (also a
     refund or reimbursement a finance story (§9.17) nets against the purchase's payment, whatever
     its category; it joins the purchase once as its refund, so a receipt's refund link to the same
     booking does not count it twice; money handed back out of a reimbursement lowers that refund; a
     story's loan is never a purchase; copies of one purchase — the same total linked to the same payment
     bookings that add up to it, e.g. a scan of a mailed receipt or the matcher's `duplicate` — count once,
     the copy stays a member), a foreign currency without an EUR booking waits for a manual EUR amount (`needs_fx`). Lines are
     classified by merchant memory → union fee (finance `work.union` or a known union as creditor →
     `wk.gewerkschaft`) → finance tax tag → merchant table → LLM (`tax_purchase_class.v1`,
     ≤ 40 lines per owner and visibility, budgeted, only after the owner confirmed a backfill
     estimate; `TAX_CLASSIFY_ENABLED`). Depreciation (GWG, 1-year rule, linear AfA) counts in the
     delivery year, running costs in the payment year. Accepting a line creates or updates its
     `tax_items` row (and asset) in one transaction; one payment backs at most one item per family
     (409 `already_in_return`), and an older bank-rule item (`origin_key` `transaction:<uuid>`, no
     `dedupe_key`) holds its booking in every family. Rules R013, R015, R016, R018, R019, R032, R040 read the register.
     An e-invoice's (ZUGFeRD/XRechnung) line labour flag crosses `documents.PurchaseDocuments` →
     `tax.PurchaseItem.Labour`: a work-time line's amount becomes its §35a labour part, a material line's
     is 0 (the LLM only fills a labour part still unknown; the owner's figure is kept). Line amounts of
     an e-invoice are net (`LineItem.Net`, with the line's `vat_rate`): the register grosses each one up
     at its own rate (or the document's only rate) before use, so lines, the Werbungskosten base and the
     §35a labour part are gross as §35a counts them; a net line without any known rate stays net and the
     difference line keeps its VAT.
   - **Insurance register** (`tax_insurances`, `_years`, `_bookings`, `_docs`). `tax.insurances_refresh`
     (queued with every purchase refresh) detects policies from vorsorge/insurance subscriptions,
     bank debits, insurer mail and documents (no twins across members: the second copy is evidence
     only), reads Beitragsbescheinigungen through the LLM (cached per document; a certificate
     overrides the bookings), and types them via the insurer directory. Compute pools the sonstige
     Vorsorge Höchstbetrag for joint assessment and shows the honest marginal effect (0 € when basic
     KV/PV already uses it up). Rules R033, R036–R039, R014 (Werbungskosten subscriptions only).
   - Both registers stay private while their sources are; a hidden evidence chip carries no id.
     Dev data: `go run -tags dev ./cmd/lifeholder seed-tax-demo --reset [--backfill]`; the demo household
     (`lifeholder seed-demo`) carries the same evidence for the last finished supported year.
6. **Agent / chat.** ADK agent with scope-bound tools; answers cite sources (document/email/tx ids
   rendered as links); tools that change things (labels, rules, tax item status) ask for confirmation
   in the UI. Tavily for the web. Conversations are private per user.
7. **Pipelines.** `events` → dispatcher → enabled rules for `event_kind` → `expr` condition → one
   River job per action (unique per rule/event/action). Built-in rules seeded as `system`; user rules
   created in UI or proposed by the agent (disabled until approved); dry-run over last N events.

## 6. Web UI

App shell with sidebar: **Inbox** (classified mail: receipts, orders, offers, to sort), **Money**
(transactions table, categories, review queue, accounts & connections), **Investments**
(events, positions, imports), **Documents** (scans & uploads, extraction review), **Tax** (year
overview, findings, items with evidence, filling sheet per Anlage), **Chat**, **Pipelines** (rules,
runs, dry-run), **Settings** (connections: Google, banks, IBKR; household; sharing defaults).
Scope switcher everywhere: *Mine / Household / All visible*. Live updates via SSE.

Navigation is seven hubs and System «Система» (redesign stage 2; `web/src/app/hubs.ts`). The English labels
come first, the Russian UI's in «»: Home «Главная» `/` (To do «Нужно сделать» = Today «Сегодня», State
«Состояние» = the overview at `/status`, Discussions «Обсуждения»), Inbox «Входящие» `/inbox` (Mail «Почта»,
Capture «Захват»), Money «Деньги» `/money` (Transactions «Транзакции», Receipts «Чеки», To review «На проверке» =
queue · categories · stories, Accounts «Счета» = accounts · cash, Analysis «Анализ» `/money/analysis` = month
overview · fees · prices; rules and saved views are the hub's Configure «Настроить»), Plan & capital «План и
капитал» `/plan` (Budget «Бюджет», Forecast «Прогноз», Net worth «Капитал», Investments «Инвестиции», Pension
«Пенсия», Who owes whom «Кто кому должен»), Obligations «Обязательства» `/obligations` (Subscriptions «Подписки»,
Contracts «Договоры», Rent «Аренда», Meters «Счётчики», Assets «Имущество», Warranties «Гарантии», Owed to us «Нам
должны», Mahnungen), Papers & cases «Бумаги и дела» `/papers` (Documents «Документы» · Share «Поделиться», IDs &
permits «Документы и ВНЖ», Tasks & deadlines «Дела и сроки» = tasks · deadlines · cases, Taxes «Налоги», Emergency
binder «Папка ЧП», Health «Здоровье»), Assistant «Помощник» `/assistant` (chat), System «Система» `/system`
(Settings «Настройки», Sources «Источники», Automation «Автоматизация» = pipelines, What the models saw «Что видели
модели», Export & retention «Экспорт и хранение»). Each module manifest (`app/module.ts`) names its `hub`, its
`order` and its `tabs` (a tab may join a `group`, sit in another hub, or be a `settings` page of the hub's
Configure menu), and its `scope` mode: `scoped` (the header's Mine / Household / All «Мои / Общие / Все»,
`?scope=`), `private` (a fixed Only mine «Только мои»), `household` (nothing); a page whose sections differ
(Inbox) overrides it while mounted (`usePageScopeMode`). The registry rejects an unknown hub or group and
duplicate tab paths. The shell (`app/AppShell.tsx`): the sidebar of hubs with the summed counters of their tabs,
the header (crumbs, ⌘K, scope, privacy mask, Assistant ⌘J, «＋ Add», profile menu with theme, language and
density), the current hub's tabs (`HubTabs`, a second row for a group) above the unchanged module page; on
phones (≤ 760px) a one-row 56px header and the bottom bar Home · Inbox · ＋ · Money · More, «＋» a quick-add
sheet and More a sheet with the other hubs and the profile (scope, mask, theme). The ⌘K palette
(`modules/search`, kit `CommandPalette`) lists places, quick actions and record hits, and Ask the agent
«Спросить агента» (or a query starting with «?», ⌘↵) opens the assistant with the question and the page context
(removable chips) as a draft that the person sends; nothing is sent from the URL. React Aria parts of the shell (menus, popovers, the radio
group, sheets, the palette) load in their own chunks to keep the main bundle in its budget.

Addresses are a contract (`app/links.ts`): `links.hub(id, {tab})`, `links.record(kind, id)` →
`<page>?open=<kind>:<id>` with the RecordKind names of `lifeholder.common.v1`; until a page reads `?open=`
itself the shell turns it into the page's own parameter (`?tx=`, `?task=`). `app/useUrlState.ts` gives a
page typed search parameters. Every address of the old one-item-per-module sidebar redirects with its query
and hash (`app/legacy.ts`, `legacy.test.tsx` checks the full list and the record URLs the server builds),
`/today` and `/status` included; Favorites «Избранное» are module ids and follow their module (⌘K shows them first). Hidden
modules leave the hubs, the bar and the counters and still open by link and ⌘K; the landing preference is
gone («/» is the home page for everyone). Privacy mode hides amounts per device.

## 7. Deployment

One installation serves one household. What it needs (step by step in `docs/self-hosting.md`, every variable in
`configs/env/platform.env.example`):

- **The app:** one container (the image of §2), one replica, behind TLS at `PUBLIC_ORIGIN`. Metrics on a separate
  port that is not exposed publicly. On Kubernetes: a Deployment with a restricted Pod Security Standard,
  `startupProbe` for the migrations and NetworkPolicies that allow only its own dependencies and the external APIs
  it calls.
- **Postgres 18 with pgvector** (the `pgvector/pgvector:*-pg18` image), bootstrapped once with `deploy/db-init.sql`
  (extensions and the four roles of §9.1, passwords from the environment).
- **An S3-compatible object store** with one bucket (MinIO, or any S3 API) and versioning on, or on one host a
  blob directory (`BLOB_BACKEND=fs`, `BLOB_FS_DIR`).
- **An embedding server:** text-embeddings-inference with `BAAI/bge-m3` at `EMBED_URL` (CPU is enough).
- **An OIDC provider** (Keycloak in the reference setup) with a client and the role of §9.4, and either an
  authenticating reverse proxy in front of the app that forwards the access token (Envoy Gateway's
  `SecurityPolicy` in the reference setup) or the app's own sign-in (`AUTH_MODE=login`) behind a TLS proxy. `HOUSEHOLD_MEMBERS` lists the members' addresses.
- **Secrets** from the deployment's secret store, never in the repository: database passwords, `SEAL_KEYS`, LLM
  and integration API keys, the Google OAuth client, the Enable Banking key file.
- **Backups:** a scheduled `pg_dump` as `lifeholder_backup`, encrypted before it leaves the database host, plus the
  bucket's versioning (§9.5).

## 8. Wave 1 scope / not in wave 1

In: everything above with Enable Banking + CAMT/CSV, IBKR Flex, TR CSV, Gmail, Drive scans, tax
filling sheet + rules for 2025/2026, chat agent, rules engine, UI for all of it.
Later: FinTS sidecar (needs DK product id), pytr sidecar, comdirect API, ERiC validation, Pub/Sub
push, Telegram/HA notifications beyond a webhook action, mobile upload via public route.

## 9. Binding decisions from the architecture review (supersede anything above)

### 9.1 Database roles and RLS
- Roles: bootstrap superuser (entrypoint only; creates extensions `vector`, `pg_trgm`, roles), `lifeholder_owner`
  (NOSUPERUSER NOBYPASSRLS, owns schema, runs River + goose migrations via `MIGRATE_DATABASE_URL`),
  `lifeholder_app` (NOSUPERUSER NOBYPASSRLS, DML grants only, `DATABASE_URL`), `lifeholder_system`
  (BYPASSRLS, tiny pool, `SYSTEM_DATABASE_URL`), `lifeholder_backup` (BYPASSRLS, read-only, pg_dump).
  Startup fails if the app role has `rolsuper` or `rolbypassrls`.
- Policies use `NULLIF(current_setting('app.user_id', true), '')::uuid` (unset scope ⇒ zero rows) and are split:
  SELECT = household match AND (visibility='household' OR owner=me); INSERT `WITH CHECK (owner=me AND household=mine)`;
  UPDATE/DELETE `USING (owner=me)` plus explicit co-owned exceptions per table; a trigger forbids changing
  `owner_id` and lets only the owner change `visibility`.
- `platform/db`: `InScope(ctx, scope, fn(pgx.Tx))` sets scope with `SELECT set_config(...,true)` inside the tx;
  `AsSystem(ctx, reason, fn)` on the system pool may only enumerate `(id, owner_id, household_id)` for fan-out
  and logs `reason`. Modules never get a raw pool. Pool `AfterRelease` runs `RESET ALL`.
- Schema test: every table with `owner_id` has RLS enabled + forced + policies; tables without it are on an
  explicit allowlist. `dbtest.AssertIsolation` used by every module. Tests connect as `lifeholder_app` to a
  per-test database cloned from a migrated template.
- `chunks`, extractions and derived rows carry owner/household/visibility under the same RLS; a visibility change
  goes through a module `SetVisibility` use case that updates derived rows in the same tx.

### 9.2 Jobs, events, reactivity
- River migrations run before goose; per-owner jobs embed `jobs.ScopedArgs{UserID, HouseholdID}` and job
  middleware runs the worker `InScope`; periodic jobs fan out via `AsSystem`. Job args carry ids/enums only
  (no content); errors are redacted by middleware; `CompletedJobRetentionPeriod` 24h; every worker has a
  `Timeout`; `RescueStuckJobsAfter` ≈ 15m; graceful stop on SIGTERM (`/readyz` 503, SSE close, `Stop`, then
  `StopAndCancel`), `terminationGracePeriodSeconds: 120`, `startupProbe` for migrations.
- Queues: `default`, `live_google`, `bulk_google`, `llm_live`, `llm_bulk`, `embed`, `bank`, `actions`. Backfill
  uses bulk queues at low priority; `historyId` is recorded before backfill; a pre-flight cost estimate needs
  confirmation; a daily LLM budget (from token counters) snoozes LLM jobs when exceeded.
- `events` rows carry ids/enums only plus `causation_id`, `correlation_id`, `depth`, `origin`
  (`ingest|user|action:<run>`). `Publish(tx, e)` = insert row + `river.InsertTx(dispatch)` + `pg_notify` (delivered on
  commit). The SSE hub LISTENs and forwards `{kind, subject_kind, subject_id}` only to users passing the same
  visibility predicate (unit-tested), with `Last-Event-ID` / `reset`. Dispatcher drops `depth >= 3` (`loop_cut`).
  Mail sync ignores label echoes of mutations lifeholder applied.
- Rules: evaluated only on events the rule owner can see, inside the owner's scope; external mutations (Gmail)
  only when the rule owner owns the resource; household rules touch internal objects only.

### 9.3 Actions and the agent
- Foundation table `proposed_actions(id, owner, household, visibility, action_kind, params, origin chat|rule|agent,
  status proposed|approved|rejected|executed|reverted|failed, result, created_at)`. Mutating agent tools only create
  proposals; `POST /api/actions/{id}/approve` enqueues the same `actions` job rules use; every `Action` has
  `Execute` + `Revert`, idempotent by action id. This table is the mutation log.
- Origin `mcp` (§9.67): a plan an MCP client made with a write-enabled token (`origin_ref` `mcp_token:<id>`,
  CHECK). Over MCP a token applies **only its own** plans, within 30 minutes, of `MCPApplicable` kinds
  (`Proposals.ApplyNow`, synchronous, the same execution core `actions.execute` runs); chat, rule and agent
  proposals and other tokens' plans are approved in the app as before, and an MCP plan stays approvable there.
- Gmail adapter exposes only label add/remove (incl. INBOX/archive) and `labels.create`; no send/draft/trash/filter
  code path (tested). Previous `labelIds` stored per mutation. Per-run caps; new rules default to dry-run.
- Prompt-injection stance: retrieved content is fenced as untrusted data; Tavily calls from a turn that touched
  private retrieval need a confirmation showing the exact query; `llm.run` actions have no tools; webhook
  targets come from a config allowlist; LLM batches never mix owners/visibilities; the OpenAI-compatible
  fallback is off for private mail/doc/tax extraction unless the user enables it; provider+model recorded on derived values;
  no prompt/response bodies in logs or spans.
- LLM routing (`llm.Policy`, decided in one place, `llm.RouteFor` / `Provider.Model`). The text below names the
  default layout, Claude primary and the OpenAI-compatible backend secondary; with `LLM_PRIMARY_PROVIDER=openai_compat`
  the roles swap, and a model id the serving provider does not own runs as that provider's default model.
  `AllowFallback` off ⇒ Claude only; on ⇒ Claude first, the OpenAI-compatible backend (`OPENAI_COMPAT_*`) as
  stand-in; `AllowFallback` + `PreferFallback` ⇒ the OpenAI-compatible backend first (model `Policy.FallbackModel` or
  `OPENAI_COMPAT_MODEL`), Claude as its stand-in, each call there bounded to 90 s, and an extraction that never fits
  the schema there is retried on Claude. Without a configured second backend every policy is the primary only; with no
  provider at all every call answers `llm.ErrNotConfigured`, the modules take their no-LLM paths and jobs that need a
  model are cancelled with that reason. Mail triage prefers that backend (`MAIL_SECONDARY_MODEL`) for a mailbox only when `MAIL_LLM_FALLBACK` is on AND that mailbox's owner opted in
  (`users.llm_fallback_private`); another member's opt-in never routes this mailbox. Documents, tax, finance and the
  agent keep the primary first. Spend counts against `LLM_DAILY_BUDGET_USD`, per household and day, at each provider's
  prices (built-in list, `LLM_PRICES`, `<PREFIX>_PRICE_{IN,OUT}_USD_PER_MTOK`).

### 9.4 Auth and HTTP
- `AUTH_MODE=proxy` (default): the authenticating proxy (OIDC; Envoy `SecurityPolicy` with Keycloak in the reference
  setup) forwards the access token. `AUTH_MODE=login`: the app runs the authorization code flow with PKCE, state and
  nonce itself (`/auth/login`, `/auth/callback`, `/auth/logout` with RP-initiated logout), checks the ID token fully,
  and keeps a server-side session (`auth_sessions`, hashed id, absolute `OIDC_SESSION_TTL`) behind a sealed
  `__Host-` cookie; a Bearer token is still accepted first. In both modes the app verifies JWKS signature (keys from
  `OIDC_JWKS_URL`, else the issuer's discovery document), `iss` (`OIDC_ISSUER`), `aud` (`OIDC_AUDIENCE`, default
  `lifeholder`), the client (`azp` or `client_id` when the token names one must be `OIDC_CLIENT_ID`), `exp` and the
  role `OIDC_REQUIRED_ROLE` (default `lifeholder`, `none` = no role check) in the claim `OIDC_ROLES_CLAIM` (default
  `realm_access.roles`, Keycloak's layout); never reads `X-Auth-Request-*`. The SPA learns the mode from
  `GET /api/auth/config`. Users bind by `sub` on first login only if `email_verified` and email matches
  `HOUSEHOLD_MEMBERS`; afterwards by `sub` only. `DEV_AUTH_USER` exists only under build tag `dev` and refuses to start
  when `KUBERNETES_SERVICE_HOST` is set.
- `AUTH_MODE=demo` (a sandbox, every build): `/auth/demo` lists the configured members and starts the login mode's
  session (same cookie name, store and lifetime, but sealed for the demo only, so it never opens the app in
  another mode on the same database and keys) for the one picked, with no provider and no password; the form must come
  from an allowed origin. Every Bearer token is refused (`httpx.Demo` verifies none), so no provider's or proxy's token
  stands in for that sign-in. Config refuses it without `LIFEHOLDER_DEMO=1`, next to `OIDC_ISSUER`, or with a member
  address outside the reserved domains (`config.DemoDomain`: `example.com`, `.test`, ...), and the composition root
  checks the first two again and refuses a database with any `users` row outside those domains before identity seeds
  the demo's people (into the database's first household, which would be a real one). `LLM_PRIMARY_PROVIDER=fake` (the scripted `demoModel`) and `lifeholder seed-demo` exist
  only there. The SPA shows a banner on every page.
- CSRF: unsafe methods need `Origin`/`Sec-Fetch-Site: same-origin` matching `PUBLIC_ORIGIN` (or one of
  `ALLOWED_ORIGINS`) and header `X-Lifeholder-CSRF: 1`; JSON or expected multipart only; this covers session-cookie
  requests as well as Bearer ones. An `https` `PUBLIC_ORIGIN` on a real host name adds HSTS (one year, this host).
- Client address: `httpx.ClientAddr` resolves it once per request; `X-Forwarded-For` counts only from
  `TRUSTED_PROXIES` (default loopback and private ranges), read right to left up to the first untrusted hop.
- On 401 / opaque redirect the SPA reloads `/`; the proxy should answer `/api/*` with 401 instead of a login
  redirect (Envoy Gateway: `denyRedirect`). `/oauth2/*` is reserved for the proxy; app callbacks are
  `/api/google/callback` and `/api/bank/callback`.

### 9.5 Secrets, blobs, backups
- `crypto.Sealer` format `v1:<key_id>:<nonce>:<ct>` with associated data `table|row_id|owner_id|purpose`, keyring
  env (`SEAL_KEYS=id:base64,...`, `SEAL_ACTIVE_KEY=id`). Sealed: Google refresh tokens, Enable Banking session ids,
  IBKR Flex tokens. Enable Banking app id + RSA key come from the Secret as files (0400), never the DB. Sealed
  values never appear in API responses (tested).
- Blobs: random UUID keys, served only through an app handler that reads the owning row under RLS; no
  presigned URLs; app-side envelope encryption (AES-GCM, sealed DEK per object). Backends: S3-compatible
  (`BLOB_BACKEND=s3`), a local directory (`fs`, `BLOB_FS_DIR`, one file per object written by rename) or memory
  (dev builds). Removing a Google account
  purges its mail, chunks and blobs.
- Backups: `pg_dump` as `lifeholder_backup`, encrypted (for example piped through `age`) onto storage apart from
  the database volume, with a dump-age metric; versioning on the bucket; a restore drill now and then (`docs/self-hosting.md`).

### 9.6 Integrations
- Google: each deployment brings its own GCP project with a Web OAuth client (user type External; in production
  status, because refresh tokens of an app in testing status expire after 7 days; an unverified app shows a warning
  screen and has a user cap), redirect `<PUBLIC_ORIGIN>/api/google/callback`; scopes `gmail.modify openid email`,
  `drive.readonly` requested incrementally only by the member who owns the scanner folder; OAuth `state`
  HMAC-bound to user + expiry; reject an account already linked to another member; `invalid_grant` ⇒ `needs_reauth` + banner + task; history 404 ⇒
  resync from `internalDate > last_seen`.
- Enable Banking (each deployment registers its own application): callback `/api/bank/callback`; the UI tells to
  finish linking on a device that reaches `PUBLIC_ORIGIN` (on a private deployment: one on the LAN or VPN); attempts kept in
  `bank_link_attempts` with retry; control-panel linking per account documented; manual sync forwards
  `Psu-Ip-Address`/`Psu-User-Agent`; scheduled sync ≤ 2/day/account, 429 ⇒ snooze; consent expiry reminder 14 days.

### 9.7 Foundation contract (merged before feature work)

```go
// platform/scope
type Scope struct{ UserID, HouseholdID uuid.UUID }
// platform/db
type DB interface {
    InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
    AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}
// platform/events
type Publisher interface{ Publish(ctx context.Context, tx pgx.Tx, e Event) error }
type Hub interface{ Subscribe(s scope.Scope) (<-chan Notice, func()) }
// platform/jobs: ScopedArgs, Registry{AddWorker, AddPeriodic}, scope/otel/redaction middleware
// platform/actions: Action{Kind, ParamsSchema, Execute, Revert}, Proposals{Propose, Approve, Reject}
// platform/agenttools: Tool{Name, Build(scope.Scope) tool.Tool, Mutating}
// platform/index: Chunker{SubjectKind, Chunks}
// platform/refs: Resolver{SubjectKind, Resolve}  (citations + tax evidence; table evidence_links)
// platform/{blob,llm,embed,crypto,clock,tavily,httpx,apicommon,dbtest,jobstest}

type Module interface {
    Name() string
    Routes(mux *http.ServeMux, mw httpx.Chain)
    Jobs(r jobs.Registry)
    EventKinds() []events.KindSpec
    Actions() []actions.Action
    Tools() []agenttools.Tool
    Chunkers() []index.Chunker
    Resolvers() []refs.Resolver
    Start(ctx context.Context) error
}
```

Cross-module reads go through consumer-owned ports wired in `main.go`; `internal/<a>` may import
`internal/<b>/port` only (checked by a test). Cross-module FKs only to foundation tables (`users`, `households`,
`documents`, `events`, `evidence_links`, `proposed_actions`). During the first build-out, feature work did not
touch `go.mod`, lockfiles or `platform/` — the foundation pinned every dependency up front and stubbed all modules (Go and web
`web/src/modules/<m>/{routes,nav,i18n,events}.ts` collected by `import.meta.glob`), plus one vertical slice
(upload document → event → SSE → UI invalidation) that feature work copied.

### 9.8 Languages
UI is bilingual **en / ru**: language switcher in the header and Settings, default from `navigator.language`
(English when it is neither), stored per user (`users.locale`). English is the default and the fallback for
anything without a locale; Russian is maintained alongside. No hard-coded UI strings: each web module ships `i18n.ts` with `ru` and `en`
dictionaries (type-checked to have identical keys). Backend user-facing texts (findings, task titles, agent
replies, LLM explanations) are produced in the user's locale; German tax/legal terms (Anlage N, §35a,
Freistellungsauftrag…) stay German in both languages. Dates/numbers via `Intl` with the chosen locale, money
always EUR-formatted for that locale.

### 9.9 Shipment tracking
Module `shipments`: `orders(owner, shop, order_ref, items, total, source_email_id)` and `shipments(owner, carrier,
tracking_number, order_id, status pending|in_transit|out_for_delivery|ready_for_pickup|delivered|exception|returned|expired,
closed_reason stale|unknown_number|pickup_expired, eta, pickup_point, last_event_at, mail_at, unknown_since)` +
`shipment_events` (source api|mail|manual|system). Sources: mail extraction (shop order/shipping mails and
carrier notifications; carrier detected from tracking number patterns + sender) and carrier APIs behind
`Carrier{ID, Detect(number) bool, Track(ctx, number) (Status, []Event, error)}`: DHL Shipment Tracking – Unified API
(free developer key; covers DHL Paket and Deutsche Post), GLS Track & Trace with credentials, the 17TRACK aggregator,
mail-only adapters for the rest unless configured otherwise (see «Other carriers» below).
Emits `shipment.status_changed`, `shipment.delivered`; agent tool `list_shipments`; UI tab in Inbox + overview widget.
- **Real age.** `Shipment.LastNews` = the newest of `last_event_at` and `mail_at` (date of the newest mail about the
  parcel; migration `20270122010000` backfills it from the source mail's `internal_at`), else `created_at`. The
  polling horizon (30 days without news), the expire rules and «нет новостей N дней» (no news for N days;
  `days_since_news` in the API
  and in `list_shipments`) count from it, never from when a mail backfill created the row. `RecordFromMail` uses
  the mail's date; a mail older than 30 days about a parcel not yet known creates it already `expired`
  (`closed_reason` stale) unless it says delivered or returned, so a mail backfill does not reopen history. A mail
  never sets `last_checked_at` (that is «the carrier was asked»).
- **Polling.** Every 15 min `shipments.poll` fans out `shipments.poll_user`, which first re-arms the member's
  unscheduled parcels of API carriers (not terminal, news within the horizon, not given up as unknown numbers,
  not closed by the expire run: a key added later, a parcel created while its carrier was mail-only), then queues `shipments.track` for due
  ones. Cadence per status (`SHIPMENTS_POLL_CADENCE` overrides): out_for_delivery 1 h, in_transit 3 h,
  ready_for_pickup / pending / exception 6 h, else `SHIPMENTS_POLL_INTERVAL` (2 h); an adapter may ask for a
  longer minimum (aggregators: 4 h). With this mix the DHL key's 250 calls/day cover about 30 active
  parcels. «Number unknown» answers set `unknown_since`; after 3 days in a row polling stops (any answer with the
  parcel clears it). Any other carrier error (a rejected number, an unexpected 4xx, an undecodable answer) moves
  the parcel to its next regular poll (never sooner than the adapter's minimum) and is not retried by River.
- **Carrier APIs** share one gate per adapter (`gate.go`, per process, one replica): minimum interval, daily quota
  per household day (refusal = rate limit, the job snoozes to midnight), backoff after 429/5xx (15 min doubling to
  6 h, ±20 % jitter, a longer Retry-After wins), switch-off after a rejected key (until restart, ERROR log) or a
  challenge page. The off window is checked again after the interval wait, so calls queued behind the one that
  switched it off are not sent; the quota counts only calls that go out. While an adapter is off its parcels are
  rescheduled to the end of the pause, at most 6 h ahead, without a recorded call (a switch-off until restart is
  never written into the row: after a restart with a corrected key the parcels are due again within 6 h). `system_status` lists every adapter of the build under `integrations`, configured or not, in a fixed order
  (`shipments.dhl_api`, `shipments.gls_api`, `shipments.17track_api`, …) — enabled | backoff | disabled | not_configured |
  unused (17TRACK with a key whose carriers all have a direct adapter; also a WARN at start), reason (fixed words, never answer content), until, today's quota used/remaining; a missing DHL key logs WARN at start.
  - DHL / Deutsche Post: `SHIPMENTS_DHL_API_KEY`, `SHIPMENTS_DHL_DAILY_LIMIT` (250), 1 call per 5 s; optional
    `SHIPMENTS_RECIPIENT_PLZ` (household PLZ; the old name `SHIPMENTS_DHL_RECIPIENT_PLZ` still works, both set must
    agree), sent as `recipientPostalCode` on the adapter's single-number calls; without it DHL cuts parcel-de
    answers down for data protection. The PLZ goes only to a carrier that asks for it on a call about its own
    parcel (DHL); never to 17TRACK.
  - GLS official: Track & Trace V1 (`api.gls-group.eu/public/v1/tracking/references/<nr>`, Basic auth) when
    `SHIPMENTS_GLS_USER` + `SHIPMENTS_GLS_PASSWORD` are set (500/day, 1/s); unit status codes (PREADVICE … DELIVEREDPS)
    then the wording. Whether GLS grants production access to private persons is unconfirmed.
  - **Other carriers.** Hermes and DPD (and GLS without credentials) offer a private recipient no tracking API to
    sign up for, as far as we know; the only keyless ways are the unofficial, undocumented endpoints behind their
    public tracking pages, which no terms of use cover. The public build does not ship adapters for them: their
    parcels are tracked from mail, or through 17TRACK. A build may add such adapters through the same `Carrier` port and gate (each off unless switched on,
    only the household's own active parcels, a small quota, the first captcha or block switches it off for 24 h);
    their ids then appear in `system_status` like any other.
  - Aggregator: `Aggregator{Register, Fetch}` with 17TRACK (`track17.go`, API v2.2) when `SHIPMENTS_17TRACK_API_KEY`
    is set, for `SHIPMENTS_17TRACK_CARRIERS` (default dpd,ups; never dhl/deutsche_post); a carrier another adapter
    of the build covers (GLS with credentials, for instance) is not sent to 17TRACK; when that leaves none, `shipments.17track_api`
    shows unused (key set, nothing goes through it). Polling only (no public
    ingress, no webhooks), every 4 h, only parcels with news in the last 7 days (registration spends prepaid
    quota); a number is registered once per process («already registered» after a restart costs nothing). The
    request body is `[{number, carrier}]` and nothing else. Carrier codes and error codes are from the public docs
    and not all checked against live answers. Amazon Logistics stays mail-only.
- **Stale parcels.** Daily `shipments.expire` (06:20 household time and once on start; run_job
  `shipments.expire`) fans out `shipments.expire_user`, which closes the member's own open parcels by age since
  last news: mail-only out_for_delivery > 3 d and in_transit/pending > 14 d → `expired` (stale; UI «вероятно, уже
  доставлена», probably delivered already); API carriers: unknown number > 7 d since `unknown_since` and no news since → `expired` (unknown_number; a mail
  newer than `unknown_since` puts the parcel under the mail-only thresholds instead), no event
  > 30 d → `expired`; any carrier ready_for_pickup > 10 d → `exception` (pickup_expired; never `returned` by itself
  — only a carrier event or a return/refund mail says that), > 24 d → `expired` (pickup_expired); exception > 14 d →
  `expired`. Closing stops polling (re-arming skips closed parcels, and a carrier answer not newer than the last event does
  not move them: the carrier keeps repeating the old ready_for_pickup), writes a history entry with source `system` (not news: `last_event_at` stays)
  and publishes `shipment.status_changed` (origin system). The purchases sync closes the «Забрать посылку» (Pick up the parcel) to-do of
  pickup_expired parcels. Fresh news (an API event or a mail younger than 30 days) reopens an expired parcel and
  clears the reason. `expired` is terminal, leaves the «on the way» lists (`active`), and `list_shipments` leaves
  it out unless `include_stale`.
- **Setting it up.** The first start of a database that already holds parcels runs the expire pass, which may
  close most old open parcels at once (that is expected: they are history). Then the DHL key: register an app with
  «Shipment Tracking – Unified» at developer.dhl.com, put the key into `SHIPMENTS_DHL_API_KEY` from the deployment's
  secret store, restart, and check that the WARN «SHIPMENTS_DHL_API_KEY not set» is gone and `system_status` shows
  `shipments.dhl_api` enabled. The optional values the same way: `SHIPMENTS_RECIPIENT_PLZ` (the old name
  `SHIPMENTS_DHL_RECIPIENT_PLZ` keeps working), `SHIPMENTS_GLS_USER`/`SHIPMENTS_GLS_PASSWORD`,
  `SHIPMENTS_17TRACK_API_KEY`; then `system_status` shows each enabled, and a switch-off names its reason.

### 9.10 Payroll (DATEV) and calendar
- Module `payroll`: payslips (Brutto/Netto-Abrechnung) and Lohnsteuerbescheinigung per person from DATEV
  (source adapter decided after research: upload / Drive folder / mail notification; an API adapter only if DATEV
  offers one usable by an employee). Parse deterministically by DATEV layout first, Extractor fallback; table
  `payslips(owner, employer, period, gross, tax_gross, lohnsteuer, soli, kirchensteuer, kv, pv, rv, av, net, payout,
  tax_class, faktor, bav, benefits jsonb, document_id)`; match payout to the salary bank credit; feeds tax
  (Anlage N, Vorsorgeaufwand, R002, R072) and the overview.
- Payslip ↔ salary (migration `20261122030000_payroll_salary_matches.sql`): job `payroll.match_salary` per member in
  their scope (after a payslip import, on `finance.transaction_imported`/account changes through the event handler
  — every member for a shared booking — daily at 07:40 and on start as the backfill, «check now») reads
  `finance/port.Bookings` and matches each own payslip's Auszahlungsbetrag to one EUR credit (not a transfer) booked
  within ±15 days of the employer's pay day (the month's end, or a day learnt from at least two months of credits
  naming the employer: mid-month payers, Bezüge in advance): exact or within 1 € with the employer's name (its
  first two distinctive words; generic words like «Deutsche» do not count) or a learnt employer IBAN, an exact
  amount with salary wording, or a lone exact amount; credits on the owner's own accounts win ties, and credits
  another member's payslip claims are never taken. An employer credit with another amount is `differs`; nothing after the
  window (+3 days) while the bank data of the account the salary arrives on covers it is `missing` (else
  `no_data`/`pending` — another account still syncing does not count); a newer payslip of the same month
  supersedes the older one. `differs`/`missing` open the private to-do «Зарплата не совпадает» (Salary does not match) per episode
  (`task_seq` in the dedupe key: closed when it resolves or the owner marks it fine, a new one when trouble comes
  back or changes); further employer credits on the owner's salary account in a settled month are `extra` (bonus,
  Nachzahlung), and a month with Einmalbezüge or a payout > 1.25 × the median (a shared payslip: of shared
  payslips only) is a bonus month. Links are `evidence_links` payslip → transaction (role `salary`); a match is
  household only when the payslip and the booking are both shared, otherwise (and every `extra` or booking-less
  verdict) private. A payslip whose Auszahlungsbetrag is **negative** (an RSU vest taxed «deduct from payroll»
  whose wage tax exceeds the month's cash pay: the employee owes the employer the difference) stays `no_payout`
  and gets the owner's own EUR debit (not a transfer) that pays it back — the amount within 1 € of the payout,
  booked from 10 days before to 45 days after the pay day, to the employer (a learnt IBAN, the IBAN of a matched
  credit, or its name) or worded as the vest's tax (RSU/vesting/stock/Aktie/shares/ESPP and tax/Steuer/reimburs…/
  Erstattung/Rückzahlung); the closest amount, then the surer sign, then the closest day wins — as
  `evidence_links` payslip → transaction role `repays_payout` (`finport.RoleRepaysPayout`; household only when
  payslip and debit are both shared; deleted with the payslip's document, private with it). A run whose payback
  link appeared, went or changed publishes that payslip's `payroll.salary_checked` even when its row did not
  change, and finance's `StoryHandler` runs the owner's stories on every `payroll.salary_checked`, which
  categorise the debit (§9.17). The debit is never a salary credit (the matcher only takes credits). The owner
  may link a credit by hand, mark it fine or hand it back (`manual`); every run
  re-checks a manual row's credit (private now → the row turns private; gone → a link lapses, a dismissal drops
  the credit). Unsharing the payslip document unshares its matches at once; sharing it queues a run
  (`document.updated`) that shares those whose credit is shared. Other modules read it through `payroll/port.Salary`;
  the transaction drawer asks `GET /payroll/salary/transactions/{id}`. The LStB parser reads lines 13/14, 17, 18,
  22a/b, 23a/b, 24a–c (also as «b) …» sub-lines) and 28; tax subtracts lines 17 **and** 18 from the
  Entfernungspauschale (R017; a 25 % Jobticket is not on the LStB and reduces nothing).
- Wage basis (migration `20261122050000_payroll_wage_basis.sql`): **every month counts once.** Payroll resolves
  duplicates and corrections when it reads, from the rows the caller sees (so another member's view uses shared rows only
  and learns nothing of a private correction). The employer is an identity, not a string (`identifyEmployers`):
  names with one `employerKey` (legal forms dropped) or one key the other's first word («Muster» / «Muster AI»),
  certificates with one Steuernummer, and payslips of one person and month with equal gross and net (copies, whatever
  employer each reading found) are one employer; a source without an employer joins the person's only employer of the
  year, with several it stays apart (an unnamed LStB then waits for review, `employer_unknown`). Payslips of one person,
  employer and month with equal gross and net are copies (re-upload, DATEV's English «Pay Advice» twin, mail import,
  the other parser's reading, also when one reading says `supplement`) — the plausible, manual, fuller, layout-parsed,
  shared, latest copy represents them; different payslips of a month are a correction (manual fix > plausible >
  Korrektur/Rückrechnung mark > later print date > later upload; a correction below half the month's payslip is a
  difference, `correction_delta`, and waits for the owner instead of replacing it); a `supplement`
  (Sonderabrechnung) adds to the month. Lohnsteuerbescheinigungen per person, year and employer: distinct periods by
  day (line 1, `period_from/to`; employer change, second employment, also 01.01.–15.06. + 16.06.–31.12.) add up,
  equal values are copies, an overlapping one with other values is replaced by the corrected one (marked, later
  `issued_on`, later upload); one without a period read never replaces or hides a dated one (`period_missing`). `AnnualWageSummary` per person and employer takes counting certificates for the months they cover and the
  canonical plausible payslips only for months no certificate covers (`Basis`, `PayslipMonths`), checks fully backed
  certificate periods against the payslips' Steuer-Brutto (`Mismatch`), and leaves implausible rows out
  (`NeedsReview`). The DATEV parser reads the month's column (Steuer-Brutto and Lohnsteuer = L + S rows; the
  Verdienstbescheinigung/Jahreswerte block only fills `ytd_*`), the employer from the `Name*Straße*PLZ Ort` return
  address or the LStB address block (never the title or boilerplate), `equity` (RSU/ESPP geldwerter Vorteil) with
  `equity_kind` (`rsu` full value / `purchase` discount only / unknown: invest's lot cost basis), `kind`,
  `issued_on`, and refuses transcriptions without a line layout (LLM). Plausibility checks (Steuer-Brutto ≤ gross +
  benefits, Lohnsteuer ≤ 45 %, month ≤ YTD, YTD monotonic, net ≤ gross) set `review`; an implausible layout reading
  falls back to the LLM, else it waits for the owner (`PUT /payroll/payslips/{id}`, parser `manual`, never
  overwritten). The DEÜV Meldebescheinigung is no payroll document. Job `payroll.reparse` (fan-out on start and daily)
  re-reads rows of an older `parser_version` with the layout parsers — the retro-clean (a plausible LLM reading is
  never replaced by an implausible layout one; an implausible layout reading is stored for review and the LLM tried;
  an old layout row the current parser cannot read gets `reparse_pending` and feeds nothing until the full parse or
  the owner's fix — which may also set the employer and month); YTD breaks flag the months off the longest rising
  run, never a manual row; tax R002 reports `payslips` / `partial` / `mismatch` / `review` per employer, each
  variant under its own finding key. The year-to-date chain (canonical, plausible DATEV-parsed regular payslips'
  `ytd_tax_gross`, never LLM or manual rows) is the payroll office's running total: wage it shows that no counting
  source holds (latest YTD − certificates up to that month − payslip months, above max(1 €, 10 % of the median
  month), less the same person's other employers' sources that end before this employer's first month and the
  gap's month — a previous employer whose wages the new one's total took over) is `Uncovered` with the month before
  which it shows — R002 `gap` (warn: a previous employer's LStB or a missing payslip); when the months' columns differ from line 3 but the chain over each certificate's span matches
  it within 1 €, later payslips restated earlier months (Nachberechnung): no `mismatch`, R002 `nb_corrections`
  (info); a canonical month without Steuer-Brutto between two chain months takes YTD(next) − YTD(prev) −
  Steuer-Brutto(next) (`DerivedMonths`). The parser reads «Sell to Cover» / «Verkauf zur Steuerdeckung» (a row of the
  Netto-Bezüge, also when a print drops that heading and the coded row follows the YTD block) into `equity_sold`
  next to a share line (ParserVersion 4); `EquityVest.SoldToCover` carries it, and invest's lot suggestion (36
  months back) offers the delivered value (vest − sell-to-cover, an estimate) priced per delivered share
  (delivered ÷ shares the vest delivered, which the owner confirms; with one vest and no price of the month the
  transferred quantity is suggested), never as a fixed total, so a transfer with part of the delivery costs its
  part. A vest another transfer's lots took from is offered with `taken_elsewhere` (those shares) but not added
  by itself.
- Module `calendar`: Google Calendar via the existing Google connection (incremental scope), incremental sync with
  syncToken; classifies days as office / home office / business trip / vacation / sick using rules + user
  overrides (`workday_log`), which tax rules R010/R011 consume; writes deadlines and tasks into a dedicated
  "Lifeholder" calendar only through proposed actions.

### 9.11 Mail is strictly private
Emails, their attachments' raw blobs, `.eml` objects, mail chunks and mail-derived classification rows are
**always private to the mailbox owner**: `CHECK (visibility = 'private')` on those tables, no `SetVisibility` use
case, Google accounts are per user and never shared, other members never see them in UI, search, agent, SSE or
rules. Only entities extracted from mail (receipt, order, shipment, document created from an attachment, offer) can
be shared, by an explicit owner action, and sharing them never exposes the source email (the link resolves to
"from mail of <owner>" without content). Isolation tests cover every mail table.

**Days and months in the inbox lists.** Every row of To sort «Разобрать», All «Все» and the extraction tabs
(Receipts «Чеки», Orders «Заказы», Offers «Скидки», Invoices «Счета») says when it came at the end of its first line
(«14:32» today, «yesterday», «12 Oct» this year, «12.10.2025» before; the Russian UI formats them its own way) and
the rows sit under sticky day headings («Today», «Yesterday», «Friday, 20 November» within the week, «3 November»,
«3 November 2025»), the same per-day rule for every age. An email is listed by
`internal_at`; an extraction by its document date, else when its mail came (only its owner's view has the mail;
RLS leaves `e` NULL for other members), else when it was found — the same order the server pages by
(`extractionListedAt`, so an undated backfilled receipt sits in its month, not under today). A month jumper
(‹ select ›, «October 2026 · 812», Newest first «Сначала новые») over each list reads `GET /mail/emails/months?view=` or
`GET /mail/extractions/months?kind=&scope=` (YYYY-MM with counts, newest first, ≤ 600, in the household zone
`HOUSEHOLD_TZ`) and reloads the list with `before=<first day of the next month>` on `GET /mail/emails` and
`GET /mail/extractions`; the bound combines with the cursor, so Show more «Показать ещё» goes on into older months. The
month lives in the URL (`?month=2026-10`, a history entry per jump; Back/reload keep the place; switching tabs drops
it). The month counts run under the same predicates as the lists — `owner_id = lh_user_id()` for emails, RLS plus
the scope for extractions — so a member never sees another's months or counts, not even of private
extractions (`TestEmailMonthsAndBefore`, `TestExtractionMonthsAndBefore`). `emails_owner_internal_idx` /
`emails_owner_kind_idx` serve the bound and the counts; no migration.

### 9.12 "Load data since" (household setting)
`households.history_start` (date, default 2025-01-01, ≥ 2000-01-01, ≤ today), changed by any member in
Settings → Household (`PATCH /api/identity/household`). Mail and finance read it through
`internal/identity/port.HistoryStart` in the caller's (job's) scope and import nothing older: the Gmail
backfill and 404 resync query `after:<date>`, history sync drops older messages by `internalDate`; Enable
Banking `date_from` is never before it (first sync and re-sync start at it; on HTTP 400/422 the bank is
asked again from 90 days back, never before the date); statement files skip older rows and report
`skipped_old` (re-uploading the file after moving the date earlier imports them). A change publishes
`identity.household_updated` (household visibility, payload `{history_start: earlier|later}`). Moving it
**earlier** triggers a catch-up through event handlers: mail fans out (system path, ids only, with a
reason) one `mail.extend_history` job per Gmail account of the household in its owner's scope, which
backfills the gap below what that account already covered; finance fans out `finance.resync_user` per
member, which re-syncs each linked account from the date. A bank re-sync is unattended and takes one of
the account's two scheduled syncs of the day (snoozed to the next day when none is left); catch-up jobs
collapse only with unfinished ones, so a second move earlier is never swallowed. The mail cut-off is
midnight of the date in the household's time zone (`HOUSEHOLD_TZ`). A backfill whose date moves later
mid-run restarts from the new date, and each backfill page advances the cursor only if the bound and
cursor it read are unchanged (one chain per account). Moving it **later** affects future imports only;
nothing already stored is deleted. `MAIL_BACKFILL_DAYS` is deprecated and ignored.

### 9.13 Subscriptions
Module `subscriptions` (migration `20261121030000_subscriptions.sql`). Detection runs per member in their scope
(job `subscriptions.detect`: event handler on finance/mail events, daily + on start as the backfill, «check now»)
over `finance/port.Bookings` (own bookings + the matcher's receipt links) and `mail/port.Payables`: series keyed by
SEPA creditor id + mandate, IBAN, merchant key or normalised name (PayPal/Klarna by the linked receipt's merchant,
the card descriptor — «PAYPAL *SHOP*REF» names SHOP — or the purpose; the invoice and payment receipt mails of one
charge, or two mails with one order reference, within 10 days at the same amount are one point), split into amount bands and joined again across price steps, cadence
weekly…yearly with tolerance and skipped periods. A subscription has its account's visibility (a shared booking is
named only from shared receipts); charges keep each booking's visibility; every member edits a shared one (co-owned
UPDATE, detector columns owner-only); a shared manual subscription never takes on private payments. New finds are
suggestions: they count for the badge, not in the totals, the upcoming strip or tax, and a suggestion whose payments
stopped ends by itself (status `cancelled` on its last charge, suggested anew if they resume). Mail news
(`mail/port.SubscriptionMail`, deterministic scan of the caller's own mailbox; trial adverts and newsletters do not
count as trials) is stored as private signals (§9.11), linked by the sender's specific name words (not «Deutsche»,
«Berliner», «PayPal»). Kündigung deadlines follow §§186 ff., §309 Nr. 9 BGB (contracts from
1 March 2022: ≤ 1 month notice, any time after the minimum term); terms are entered or read by the LLM (strict schema,
reviewed before saving). Reminders: a to-do and `subscription.cancellation_due` inside the reminder window (default
14 days), a `calendar.create_event` proposal as soon as the deadline is known; when the deadline moves or the terms go,
the old event resolves, its to-do closes and a still pending proposal is rejected. Alerts (`price_changed`,
`charge_missing`, `charged_twice`) are events plus to-dos for confirmed subscriptions. A `price_changed` is a step
above the last held price that the next charge repeats (a charge in a foreign currency moving by cents is no rise),
never for rent or loans (the rent module owns a Mieterhöhung, §9.41); the upkeep withdraws bank price alarms its
charges no longer show (a person's dismissal stays). A `charge_missing` is no alarm while a sibling series of the
merchant (the detect key without its amount band and source prefix, or the merchant's name) still charges. Tax reads marked
subscriptions through `subscriptions/port.TaxReader` (rule R014: Vorsorgeaufwand / Werbungskosten × work share).

Shared subscriptions («в складчину», split with others; migration `20270203010000_subscriptions_pools.sql`,
`pool*.go`): the owner (or, on a shared subscription, another member: co-owned rows that stay the subscription owner's) names the participants
outside the app — name, IBANs, extra name words, a share (`equal`: a part of what is left after `percent` and `fixed`
shares, the owner always takes one and the rounding rest; percentage parts are cut to the cent with the leftover
cents to the largest remainders, so the participants never owe more than a charge), joined/left days (joined defaults
to the last charge). A changed share applies from the next charge (`share_history` keeps the earlier terms per day)
unless the person marks it as a correction of every charge (`share_since`). The pool counts in its charges' currency
(a manual USD subscription the detection attached euro debits to is shared in euros).
What everyone owes is computed on read, never stored: every charge the caller sees from the first join on (plus a
charge a participant paid the provider themselves) is split among the owner and the participants active that day, so
a price step or a join mid-way changes only later charges. Payments are `subscription_pool_payments`: credits the run
matched, credits a person assigned or rejected (kept by the run), cash in/out. The run (`subscriptions.pool`, per
member, queued after every detection run — so daily and after bank imports — and, debounced, on a person's
`subscription.updated`; the API's own changes match at once) matches the visible incoming credits that are not
transfers between own accounts, not settled by a receivable and not given to a pool by a person or another member:
the participant's IBAN with exactly one share or the subscription's name / «Abo»/«подписка» (subscription) in the purpose (several
shares from an IBAN without such a word may be a dinner: a candidate),
or a distinctive word of their name (two words outrank one) with such a purpose word; a tie between participants
(the same friend in two pools) is left as a candidate. A matched credit gets an `evidence_links` row
(`subscription_pool` → transaction, `settles`), which receivables treat as taken. Every member's run and a person's
assignment write under a per-household advisory lock, and a unique index allows one non-rejected row per credit and
pool; the latest decision of any member replaces the others'. A bank payment is household only when the
subscription and the booking both are; a member's private ones reach other members only as a per-participant sum
(`subscription_pool_private_totals`, no booking or day), so all see the same balance. The summary per
participant: share per period, due, paid, balance, last payment, «paid until» (payments cover the dues in order, the
rest whole periods ahead); the owner's run opens a to-do for a participant two or more charges behind (dedupe key
per participant, first unpaid charge and episode `behind_seq`, which goes up whenever the to-do closes: the tasks
module keeps a closed task under its key, so behind again for the same charge — a credit rejected, a share raised for
the past — opens a new one; closed when paid up, removed or the subscription deleted; `behind_for`/`behind_seq` move
only once the tasks port took the change, so a failure is retried). A shared payment's settles link is its
recorder's; another member who deletes or reassigns the payment removes it in the same transaction (a narrow
household DELETE policy on `evidence_links` for `subscription_pool` links of a household payment of a household
subscription, while the payment exists), so receivables never see an orphan link as a taken credit. `GET /subscriptions/pools` feeds the page's «Вам
должны по складчинам» (Owed to you from shared subscriptions) card (the caller's own subscriptions: money is owed to who pays the provider); the participants
follow the subscription's visibility in the detection run itself (and on a person's share/unshare). When it changes,
every member's pool run is queued (debounced, per member), so all sides settle at once: once the subscription is
private, other members' private bank payments no longer count (their private totals go with their run, which
keeps but no longer computes the pool), while their household-visible rows still do; shared again, they count again.
`subscription.pool_updated` refreshes the UI.

### 9.14 Own accounts: kinds and pairing (PayPal, credit cards, Klarna, neobanks)
Migration `20261121070000_finance_account_kinds_pairs.sql`. `accounts.kind` (checking, savings, card, wallet,
bnpl, other) is guessed from the Enable Banking `cash_account_type` (kept in `provider_type`), the bank and the
product name, or set by the owner (`kind_manual`, never overwritten). Enable Banking ASPSPs that ask for
credentials before the redirect (for example a login name, `userId`) get them from the link form; they go to `POST /auth` only
(with the personal auth method's name) and are never stored or logged. The bank picker offers every Enable
Banking country (American Express is under FR only). In restricted mode a bank whose accounts are not linked
in the Enable Banking Control Panel is refused (403 / `ACCESS_DENIED`, `NO_ACCOUNTS_ADDED`, or a session
without accounts): the UI says to link it there first (`bank_not_whitelisted`, attempt error
`not_linked_in_panel`).

`finance_tx_pairs` (job `finance.pair_transfers`, per member in their scope: on imports and account changes
through an event handler, daily in the upkeep, which is also the backfill, and at once on an override) links
the two bookings of one movement between own accounts: `transfer` (checking at one bank ↔ an account at another, ±4 days),
`card_settlement` (checking debit ↔ the card account's payment, ±6 days), `wallet_funding` (bank debit ↔ the
PayPal/Klarna credit) and `wallet_purchase` (bank debit «PayPal … Einkauf bei X» ↔ the wallet's booking of the
purchase; Klarna repayments up to 40 days later, Klarna instalments — k equal debits summing to one purchase —
and a monthly invoice — one debit equal to exactly one set of earlier purchases, linked to the largest).
Equal amounts, opposite or same sign as the kind needs, and evidence: one side names the other account's IBAN
or institution; the side on a card or wallet must name the other account or read as a payment/top-up (a
merchant refund, a purchase or a friend's PayPal payment never stands in), and a side naming a third party's
IBAN never pairs. A pair is taken only when it is the single best choice for both bookings (same-amount
ambiguity stays unpaired; among equal transfers the credit on or after the debit's day wins; funding credits
that only tied are taken once the PayPal purchase names its bank debit, since they are interchangeable).
The categoriser writes only rows still pending (`category_source IS NULL`, no `pre_pair`), and a run re-flags
a paired booking anything else made spending. Only the owner makes a paired shared booking spending (another
member may only pick another `transfers.*`). A household pair one member's run makes or drops queues the
other members' runs; subscriptions re-detect on a `pair`-sourced `finance.transaction_categorized`. Both sides become `transfers.internal`
(`category_source = pair`, `is_transfer`), except the wallet side of a purchase, which stays the spending with
the real merchant; what a booking was before is kept in `transactions.pre_pair` and restored when the pair
goes. The owner's override (`pair_override` internal/spending, `PUT /finance/transactions/{id}/transfer`, or a
non-transfer category by hand) always wins. Summary, tax, agent tool, receipt matcher and subscriptions skip
`is_transfer`, so a PayPal purchase counts once and its receipt and subscription attach to the PayPal-side
merchant. A settlement of a card that is neither connected nor imported stays spending as
`other.credit_card`. Privacy: one member's run pairs only their own bookings, or two shared ones; a pair
with a private booking is private (another member sees the shared side as a transfer, never the pair or the
private account); the co-owner guard keeps `pair_override`/`pre_pair` owner-only. The American Express
«Aktivität» download (CSV or XLSX, columns by name, purchases positive → inverted) creates or updates a card
account keyed `amex:<last digits>`; re-imports dedupe by Amex's reference.

### 9.15 Links in evidence_links, bank ↔ broker, the review queue of links
Migrations `20261122010000_platform_evidence_links_manual.sql`, `20261122010100_finance_pair_review.sql`.
`evidence_links` is the one place cross-entity links live; `manual` marks a link a person made or
confirmed (automatic recomputation keeps it). Every pair of `finance_tx_pairs` is mirrored there as
`transaction → transaction` (a → b) with role `transfer_pair` (transfer), `settles` (card settlement,
wallet funding, wallet purchase) or `duplicate_of`; `finance_tx_pairs` stays the operative table of the
pairing (its unique indexes guarantee one pair per booking). The pairing run owns the mirror: it
rewrites the caller's rows of these roles in the same transaction, so pair and link never disagree, and
the next run repairs rows a cascade or another member's change left behind. A link has its pair's
visibility (household only when both ends are shared): a link with a private end is private and only its
owner sees it, or anything inferred from it.

Bank ↔ broker: finance reads broker deposits and withdrawals through
`invest/port.CashMovementReader` (`CashMovements`, in the caller's scope; invest is wired before finance).
A bank booking on a checking/savings account and a broker movement of the same amount the other way,
the broker booking −1…+5 days after the bank (deposit; the reverse for a withdrawal), with evidence (the
bank text names the broker or its account number, or both carry a reference) and the single best choice
for both, are linked as `transaction → broker_event` (role `transfer_pair`; no FK across modules), only in
`evidence_links`. The bank side becomes `transfers.internal` like a pair (`pre_pair` keeps what it was);
the broker side never was income. Same ownership rule as pairs: own booking + own broker account, or both
shared. PairHandler also follows `invest.events_imported` / `invest.account_updated`.

Strong signals: a reference both bookings carry and no other booking does (the whole SEPA end-to-end id
or mandate reference, or a long alphanumeric word of the purpose or the provider's transaction id: a
PayPal transaction id) outranks every other evidence and settles same-amount ties; a reference on more
than two bookings (a mandate, a customer number) is ignored. The SEPA creditor id
`LU96ZZZ0000000000000000058` names PayPal.

Review queue (Money → Review, `GET /finance/links/suggestions`, computed on request in the caller's
scope, nothing stored until a person decides): «possible transfer» (equal amounts on two accounts the
caller may pair that lack evidence or tie; bank bookings matching a broker movement) and «possible
duplicate» (the caller's own booking stored twice on one account: statement file + bank sync ≤ 3 days
apart, a pending row of an earlier file and its booked row of a later one, or the same end-to-end id).
`POST /finance/links/confirm` makes a manual pair (`finance_tx_pairs.manual`), a manual broker link, or
— owner only — a `duplicate` pair whose a side becomes `transfers.duplicate` (`is_transfer`: counts in no
total, `pre_pair` keeps it); the kept copy pairs like any booking. `POST /finance/links/reject` drops
the caller's pair or link between the two (one another member made only when the caller owns one of
its bookings, else 403) and records `finance_link_rejections`: private, unless both ends are shared and
the caller owns one of them — then household-visible, so it binds every member (another member's run
drops their pair or link and never makes it again; their confirm gets 409 `rejected_by_other`). The run
keeps the caller's rejections' visibility in line when an end is shared or unshared. Whoever sees a
rejection, their run never makes that pair again and the queue no longer offers it; on a duplicate it
brings the hidden copy back. A pair or link (manual too) goes when one of its bookings is no longer
visible to its owner or is marked «never pair»; another member's stale one no longer counts in the
caller's run, which queues the owner's run to drop it. A booking of another member that their run
flagged as linked where the caller cannot see it (a private pair or broker link) is neither paired nor
offered; confirming it is 409 `already_linked`. The drawer offers «not linked» on a
pair, duplicate or broker link. Summary `internal` is the money that left for another own account or a
broker in the period (excluded from income and spending; duplicates do not count); the overview shows it
under income.

### 9.16 Deadlines («Сроки»)
Migration `20261122020000_tasks_deadlines.sql`. Tasks can be snoozed (`snoozed_until`: hidden from the open
list until that day), escalated (`priority = high`, `escalated_at`) and recur (`monthly|quarterly|yearly`: when
one is done the next occurrence is created, idempotent per series and due day, counted in whole periods from
the series' nominal `recur_anchor` so a weekend/holiday shift or a short month does not drift it; a module's
occurrences are moved off weekends/holidays). A person's change of title, due day, visibility or priority stamps
`edited_at`; module syncs then leave those fields alone. Deleting a
task with a dedupe key leaves a private tombstone (`task_tombstones`), so no module or rule creates it again.
Deadline arithmetic is the region port's (`sdk/region`, ADR 0005): the calendar and deadline rules of
the household's region (`region.Resolver` in each module's `Deps.Regions`, the household's `region` setting; DE-BE
for existing households): §108 Abs. 3 AO / §193 BGB shift, §§187 f. BGB months, §122 Abs. 2 Nr. 1 AO Bekanntgabe =
posted + 4 days from 2025, + 3 before, moved off weekends/holidays; tax's `DeadlinesWith()` uses it too. The German
implementation is the German pack's (`packs/de/region`, enabled at the start by `pack.Startup`); `tasks/port/frist`
and calendar's own Berlin holidays are deleted (R2 wave 2, K5).
- Documents → tasks: job `tasks.sync_documents` per member in their scope (event handler on
  `document.extracted`/`document.updated`, daily fan-out + on start as the backfill) reads the caller's **own**
  extracted documents (`documents.Service.DeadlineDocuments`, copies once) and plans to-dos (`docplan.go`): a
  Bescheid's Einspruch (AO) / Widerspruch (VwGO, SGG) deadline = Bekanntgabe + 1 month while it runs (escalated
  in its last week); the extracted deadline (≤ 30 days overdue) titled with `action_required` and the recurrence
  it states; an undated requested action of a document from the last 45 days; a private Vorauszahlungsbescheid's
  next quarterly prepayment (recurring). Invoices that came by mail are left to finance's «pay by» to-do. A
  document a module **claimed** (`DeadlineDocument.Claimed`: the adapter joins `utility_letters` on
  `utilities.ClaimedLetterSQL`, §9.71: only a letter the person applied to a contract, of a kind a utilities to-do
  covers) gets no `doc.deadline:`/`doc.action:` to-do, and an open one is dismissed unless the owner edited it (the
  appeal to-do is unaffected); `utilities.letter_claimed` (ids only: the document; sent whenever the claim may change:
  read, apply, ignore, switch confirmed or removed) queues the document owner's sync. The
  to-do has the document's visibility (private document ⇒ private to-do, owner only); `tasks.DocumentDerived`
  makes it private in the documents transaction when the document goes private and dismisses it when the
  document is deleted. Dedupe keys `doc.<kind>:<document id>`; open sync-made to-dos follow a moved deadline
  and are escalated in an appeal's last week unless a person edited them (then only a document gone private
  still takes the to-do private). Every to-do of a document stays its owner's: when another member ticks
  off a recurring one, `task.completed` queues the owner's sync, which creates the next occurrence
  (`carrySeries`), so visibility and deletion keep following the document.
- Tax: `announceDeadlines` also publishes the voluntary return (Antragsveranlagung) of earlier years not marked
  filed (VZ N-4 by 31.12., e.g. VZ 2022 → 31.12.2026; key `voluntary:<year>` in the household's announced list,
  once across open years), the §39a Lohnsteuer-Ermäßigung date 30.11. of the running year, and the
  Vorauszahlungen 10.3./10.6./10.9./10.12. while a **household-visible** Vorauszahlungsbescheid names the year
  (`tax.PrepaymentSource`, optional on the documents source; a private notice is left to the documents sync).
  The seeded rule titles the to-dos per kind.
- `GET /api/tasks/deadlines?horizon_days=` merges open tasks that are deadlines (due date, escalation or a
  source module), snoozed ones marked, with upcoming deadlines that are not tasks yet (`tasks.UpcomingSource`:
  subscriptions' Kündigung dates, tax years' deadlines), dropping those a task already covers (open, done or
  dismissed); tax deadlines carry no owner (`is_mine` = the household's, not another member's); all in the
  caller's scope. Web module `deadlines` (Deadlines «Сроки», `/deadlines`) groups them (overdue, 7 days, 30 days, later,
  undated, snoozed) with done / snooze / escalate / repeat / dismiss.


### 9.17 Stories («Истории»: chains of bookings)
Migration `20261123090000_finance_stories.sql`. A story is a connected component of evidence_links
`transaction → transaction` with the roles `refund_of` (a merchant's credit → the purchase: same merchant
key or a shared name word that is not generic — payment providers, «Deutsche», cities never tie two
merchants; a word in the purpose alone is only offered — amount ≤ what is left, ≤ 180 days; partial
refunds add up to at most the purchase), `reimbursed_by` (purchase → a private person's credit: the whole or a 1/n share, n ≤ 6, −3…+60
days, scored by days, the purpose naming the merchant — «Muster» ↔ «MUSTERHALLE» — or the kind of
purchase, «Weihnachtsmarkt»/«Tickets» → leisure, «Essen» → dining), `returned_to` (a P2P booking → the
earlier one with the same IBAN and amount the other way, ≤ 90 days: a resale undone, a loan repaid;
automatic only within 7 days or when the purpose says so («zurück», «storno», «abgesagt»), later only
offered; never within a recurring arrangement, ≥ 3 equal bookings with that IBAN in a year) and `same_story`
(by hand). A person = an IBAN that is no household account, no creditor id, no card code/MCC, no legal
form or organisation word, no salary (payroll `salary` link or `income.*` salary/capital/benefits).
Links are made at confidence ≥ 0.75 when the best candidate is unique (a second within 0.1 is a tie);
0.5–0.75 or ties go to the review queue (`kind story`, reasons `refund_like`, `reimbursement_like`,
`reversal_like`); confirm makes a manual link, reject records `finance_link_rejections(kind story)`.

Employer reimbursements (the employer paying back what the owner paid for work): a credit is the
employer's (`storyTx.Employer`, from the caller's own bookings only) when it is no payslip-linked credit
itself and comes from the IBAN of one of the owner's payslip-linked credits, or, for an owner without any
payslip link, from the IBAN of another credit categorised `income.salary` that the stories run never
recategorises (set by hand, or by the pipeline and worded as pay: `finport.PayWorded`), so the signal does
not hang on the run's own output and repeated runs agree; a shared credit only by a signal other members
already see (a household-visible payslip-linked credit whose link is household-visible or that is visibly
categorised `income.salary`, or a household-visible fallback salary credit). Such a credit is never a
person's. `reimbursed_by` purchase → employer credit: the same amount as the purchase or what is left of
it, −3…+90 days; 0.6, +0.2 expense wording (`finport.EmployerExpenseWorded`: «Expenses …», Auslagen,
Erstattung, Reisekosten, Spesen, reimburs…, unless it names pay: RSU/ESPP/vesting/tax/Steuer/Lohn/Gehalt/
salary/bonus), +0.1 ≤ 45 days, +0.15 a purpose word meets the merchant, +0.1 the single purchase of that
amount (≥ 20 €); automatic only with the wording or that single purchase, never for a recurring amount
(≥ 3 a year) or a credit worded as pay. One worded credit for several purchases: the unique set of ≤ 4
purchases within 60 days that adds up to it is offered (`reimbursement_like`), never made. The run
categorises an employer's credit `income.reimbursement` when it is linked so, or worded as expenses even
without a purchase (the income line Reimbursed expenses «Возмещения расходов», not salary); payroll (`expenseCredit`) never
takes such a credit (categorised so, or worded) as the salary that «differs» or as a bonus extra, while a
credit equal to the payout stays the salary, and re-runs on `transaction_categorized` with source `story`.
Existing data needs no migration: the next `finance.stories` run (daily upkeep, every pairing) applies it.

The payback of a payslip's negative payout (an RSU vest taxed «deduct from payroll»: the payslip taxes the
vest's whole value as wage, the shares go to the plan's depot, and when the Lohnsteuer on it exceeds the
month's cash pay the Auszahlungsbetrag is negative and the owner transfers it to the employer, «RSU vesting
<month> tax reimbursement»): payroll links that debit to the payslip (`repays_payout`, §9.10 payslip ↔ salary) and
the run categorises it `taxes.equity_wage_tax` (Tax on vested shares «Налог с вестинга акций», a story category the LLM never
guesses: `llmHidden`) with `category_source = story`, overriding any other story category, under the same rules
(a person's, their rule's or the pairing's category stays; once the evidence goes the categoriser decides
again). The evidence is that link — for a shared debit only a household-visible one — or, without a link the
caller may use (no payslip in view, or a shared debit of a private payslip), the debit itself: to the
employer's IBAN (the same signal as for the employer's credits, shared for a shared debit) and worded as the
vest's tax (`finport.EquityTaxWorded`, whole words: RSU/vest(ing)/stock/Aktie(n)/shares/ESPP and tax/Steuer/reimburs…/
Erstattung/Rückzahlung; an employer's «… Aktiengesellschaft» or «Investing» is no such word), so a private payslip never shapes what other members see. Such a debit is never a person's
transfer or a purchase a refund nets against. The right picture: the debit is part of the wage tax on the shares that the cash salary
did not cover, i.e. the month's net pay was negative — not salary, not spending of unknown kind. Bank views
(Money, a month review, budgets) show it as tax paid (spending under Taxes & duties «Налоги и сборы»); the year review with
the payslips counts it as negative salary instead, because its gross → taxes already holds that tax (§9.31).
It runs again whenever payroll publishes `payroll.salary_checked` (finance `StoryHandler`), on every pairing
and on the daily upkeep (the backfill after a deploy).

Job `finance.stories` per member in their scope, queued after every pairing run (so imports, account
changes and the daily upkeep on start — the backfill — reach it), a full idempotent recompute: it links
only the caller's **own** bookings (`NOT is_transfer`: pairs between own accounts never take part), keeps
manual links, rewrites the caller's story links and `finance_story_members` (one row per booking: its
story and `net` — `own` counts as it is, `purchase` counts against `anchor_tx_id`, `none` counts nowhere),
and categorises `income.reimbursement` (the credit of a person's or the employer's reimbursement), `transfers.people` (the legs of a
reversal or loan) and `taxes.equity_wage_tax` (the payback of a negative payout) with `category_source = story` unless a person, their rule or the pairing decided;
a booking no longer linked goes back to the categoriser; a shared booking takes a story category only from
a shared link (else the category would reveal a private end). Links and members are household-visible
only when every booking of the story is shared and the story has more than one booking (a story of one
exists only by the owner's private mark); otherwise private, and other members infer nothing.
The tax purchase register reads `net` and `anchor_tx_id` through `finance/port.TaxPurchases.Outflows`
(`StoryNet`, `StoryAnchor`; the owner's row under RLS): a `purchase` credit is the anchor purchase's
refund (counted once), a `purchase` debit (money handed back out of a reimbursement) lowers that
refund (floored at 0), a `none` booking is never a purchase. When the anchor is no register purchase
the booking takes the ordinary path (a receipt's refund link still attaches it).

State (derived on read, `deriveStory`): net = sum; open while money is expected: a refund after a
reimbursement was sent back by a confident return (manual or ≥ 0.8; the event was cancelled: «ждём
возврат 42,50 € от …», waiting for a refund of 42.50 € from …) or after the owner's
«мероприятие отменено» (event cancelled) mark, a person's debt (`owed` mark), the missing shares of a 1/n split (n ≥ 3);
else closed (net ≈ 0 or the own share), or closed by hand. Marks (`finance_story_marks`: expect_refund,
owed, closed, task) and person names (`finance_people`, IBAN → «colleague Erika») are always private. A
refund or debt open ≥ 14 days gets one private to-do through the tasks port (dedupe
`finance.story:<story>:<kind>:<since>`, one open per story; a later expectation gets a new one); it is
closed when nothing is expected any more (the refund arrived and was linked).

Summary: a refund, a reimbursement and the return of a reimbursement (`net = purchase`) are no income and
no spending of their own; they count, with their sign and on their own day, as spending of the purchase
they pay back (filters use its category); a loan and its repayment (`net = none`) count nowhere; every
other member — the purchase, bookings grouped by hand, a marked booking alone — counts as it is. Only `finance_story_members` the caller sees net.
API: `GET /finance/stories`, `GET /finance/transactions/{id}/story` (story + candidates), `POST
/finance/stories/link|remove`, `PUT|DELETE …/story/expectation`, `PUT …/story/closed`, `PUT
/finance/people`; changes are owner-only (403). Web: Money → Stories «Истории» (open first) and the drawer's
story «История» timeline with its actions.

### 9.18 Receipt matching, second pass, and documents as a source
Migration `20261123010000_finance_receipt_sources.sql`. The matcher (`internal/finance/receiptmatch.go`, pure)
runs, per member in their scope, over their own mail receipts/invoices/orders **and** their own receipt and
invoice documents (`docmatch.go`: Drive scans, uploads, mail attachments whose email gave no receipt with a
total — an attachment of such an email is that receipt's PDF and is not matched twice; copies by `dup_key`
once). Documents come through the consumer-owned port `finance.DocumentPayables`, wired in main over
`documents.Service.PaymentDocuments` (issuer, total, date, line items, the extracted deadline as due date,
and what the transcription states: invoice/order/customer numbers, IBANs to pay to, the card's last digits,
the payment method, «already paid»). A document's verdict is a `finance_receipt_matches` row with
`source = 'document'` (extraction_id = the document id) and its links are `evidence_links` document →
transaction (role `payment`/`refund`), both in the document owner's scope with the document's visibility;
`finance.DocumentDerived` (in `documents.Deps.Derived`) moves or drops them in the documents transaction when
the document is shared, unshared or deleted, and `document.extracted|updated|deleted` queue the owner's run.
Any receipt link (mail or document) is household only when the receipt **and** the booking are shared: a link
with a private end is private (the run, the share hooks and finance's Derived of transactions on an account
share/unshare keep it so).

Signals beyond amount, window and merchant words: the booking or valuta date; the alias table
(`receiptalias.go`: built-in groups such as AWS ↔ «Amazon Web Services», Apple ↔ iTunes; «Apple Pay»/«Google Pay» in a text name no merchant) plus `finance_merchant_aliases`, which a
manual match teaches (the picked booking's distinctive name words for the receipt's merchant; always private);
the leading distinctive word of the merchant (≥ 5 letters, not generic); delivery platforms (Wolt, Lieferando,
Uber Eats, Too Good To Go) treated like payment intermediaries; a reference both sides carry (an order or
invoice number in the remittance text, end-to-end id or mandate reference, or the IBAN an invoice asks to pay
to) and the card's last digits (masked in the booking text or a card account's last digits; mail reads them
with `mail/port.Payable.CardLast4`), which settle ties. Passes: single payments (surest first, one booking per
doc kind); **duplicates** — the same purchase in a second mail or a copy (same kind and total, a shared
purchase reference — equal, or one holding the other from 8 characters — within 14 days, or without one the
same merchant within 3 days; different references of the same shape (digits → 9, letters → A) from one
source are different purchases, references of different shapes or across mail and document say nothing;
both reaching the twin's booking with its merchant or a reference stands in for the merchant names) shares its
twin's booking and is marked `reason = duplicate` — a shared doc never shows a private twin: it takes the match
and the private twin is the duplicate, and «never matched» reasons of a shared doc count shared docs only;
customer and contract numbers (`AccountRefs`) identify the merchant, never a purchase (not duplicates, not
references); orders split into 2–3 charges; **instalments** — exactly k (2–6) equal debits (or two amounts a
cent apart that sum exactly) of the merchant ≥ 10 days apart within six months summing to the total, the first
in the window, and either the bookings say «Rate/Ratenkauf/…» or the bank data goes on 45 days past the last
one (a subscription of that price never fits); **late charges** — the one
exact charge of the merchant 5 days before to 40 days after the window (orders and invoices; a shop receipt
only with its reference); refunds (the total, one or two items, or any part when the credit names the order).

Copies of one purchase none of which matched are one receipt: the earliest (the earliest shared one when
any is shared) keeps its reason, the others are `unmatched` with `reason = duplicate` and no links, left out of
the list and its counts unless asked for by id or search. A zero total or a negative one (a refund mail read
as a purchase) is not matched (its credit is the matched purchase's refund).
Reasons of an unmatched receipt: `ambiguous` (candidates that could be the merchant's: its name, a reference,
or a nameless or intermediary booking; an unrelated booking of the same amount stays a suggestion), `awaiting` (an invoice not due yet — not when the
text says it is paid or names a card/wallet/cash), `period_not_loaded`, `foreign_currency`, `amount_differs`
(the merchant charged a near amount: ≤ 10 %, at least 2 €; those bookings are the candidates),
`unpaid_invoice` only for an invoice to pay by transfer/debit or with a stated due date (or without any
signal), `card_not_loaded` (paid by card, wallet or pay-later, or saying nothing, outside the span of the card
purchases any connected account shows — card accounts, card transaction codes, a masked card in the
purpose — while the bank data as a whole covers it: import that card's statement), `paypal_balance`, `cash`, `not_connected` (card or wallet hint, or a merchant with at least three
receipts none of which ever matched: paid through an account that is not connected), `other_method`.
The payment method a mail names counts after a payment word («Zahlungsart», «bezahlt mit», «paid with»);
otherwise the first one named outside an advert or a footer listing payment options.
Undoing a manual match (Unlink) forgets the aliases it taught; aliases leave out intermediaries' legal forms.
«Pay by» to-dos stay mail-only (documents' deadlines are the tasks module's, §9.16). The UI (Receipts & invoices «Чеки и счета»)
filters by source, shows a document's origin and opens it in the viewer; the transaction drawer opens a
linked document in the viewer for whoever sees it. Tax evidence from these links is a follow-up of the tax
track (finance exposes them; tax is untouched here).
### 9.19 Category check and visible rules
Migration `20261123030000_finance_rules_conditions.sql`. A rule (`finance_rules`) matches one text field
(merchant key, counterparty, purpose, IBAN, SEPA creditor id) by `equals`, `contains` or a
case-insensitive RE2 `regex` (≤ 120 chars, validated), or no text (`any`), narrowed by the absolute amount
(`amount_min`..`amount_max`), the direction and one account; it sets a category and optionally a tax tag.
The categoriser runs: own IBAN (transfer) → the person's rules → codes and keywords → union fees →
card settlement → merchant knowledge → kNN → LLM. Rules are ordered by owner (the caller's first), then
`priority` (lower first; `PUT /finance/rules/order`), then rules with a text condition before text-free ones,
then specificity; the first match wins. A private rule categorises only its owner's bookings; a household
rule also other members' shared ones (never as a transfer, and never over another member's transfer or
a category one of their rules set — their rules run first on their bookings), and names only a shared
account. Rule identity (owner, field, op, value ignoring case, amounts, direction, account) is unique:
creating a rule with an existing rule's conditions updates that rule with the new category and settings. Creating, enabling or editing a rule applies it to the review
queue; «apply to existing» (`POST /finance/rules/{id}/apply`, `apply_to_existing` on create) re-categorises
bookings already categorised, never one set by hand (`user`), by the pairing (`pair`, `pre_pair`), by the
stories run (`story`, §9.17: the review queue leaves those out too, and a refund credit a story nets against its
purchase as well; «why this category» offers no rule for them), an own-IBAN
transfer or a confirmed duplicate, and only where the rule is the first that matches. `POST
/finance/rules/preview` shows what a draft would match and change, stores nothing.

Money → Category check «Проверка категорий» (`GET /finance/category-review`): bookings in review, never reached by the
pipeline for an hour, or categorised by the LLM/kNN below 0.85, without transfers and pairs, grouped by
merchant key (else counterparty) over what the caller sees (scope switch); a payment intermediary's group
(PayPal, Klarna, …) proposes no rule. `POST
/finance/category-review/apply` sets one category on up to 500 bookings as corrections by hand (the same
co-owner rules as a single correction) and optionally creates the rule in the same transaction.
`GET /finance/transactions/{id}/category-explanation` (Why this category «Почему эта категория» in the drawer) names the step
and its evidence: the rule (or that it was deleted / is not visible), the hard rule's code or keyword, the
merchant knowledge (the caller's corrections, an earlier LLM answer, or the directory; another member's
private knowledge is not revealed), the model, the pair, who set it by hand, the caller's last correction,
and a rule that would match now. A rule's tax tag lands in `transactions.tax_tag`; the tax
adapter maps only `spende` and the two §35a tags today (Anlage N/KAP tags: tax-track follow-up).
### 9.20 Contracts register («Договоры»)
Migration `20261123020000_subscriptions_contracts.sql`. A contract is a subscription with Kündigung terms, a
contract document, a contract-like category (rent, insurance, telecom, utilities/energy, fitness, loan,
membership) or the `contract` mark a person set (`GET /subscriptions/contracts`, web `/subscriptions/contracts`:
filter by type, next cancellation date first, monthly cost). New columns: `contract_number`, `customer_number`,
`provider_address` (what a Kündigung letter needs) and the Kündigung itself (`cancel_sent_on/_via/_effective`,
`cancel_confirmed_on`); every member edits them on a shared subscription.
- Document links live in `evidence_links` (`document → subscription`, roles `contract|invoice|other|cancellation`,
  `manual` = a person linked it); the old `subscription_documents` rows are moved there by their owner's
  detection run (RLS hides them from the migration). A link is household only while both ends are; the run
  re-syncs the caller's links and drops those with an end the caller no longer sees; `DocumentDerived` follows a
  document's visibility change at once. The detection run links the caller's **own** extracted `contract` and
  `insurance` documents: a number both carry (SEPA creditor id, mandate, contract or customer number of ≥ 6
  characters, as a whole token of the text: never inside a longer number, a phone number or a post code) wins;
  else the issuer's brand or its distinctive words (≥ 4 letters, no generic insurer/utility words, never a
  platform brand; a person's name — a private landlord — only as a whole) name the company; by name an insurance
  document goes only to an insurance (or uncategorised) subscription **of the same line** (Haftpflicht, Hausrat,
  …: one insurer sells many, and tax treats them differently), a contract document only to a contract-like one;
  a tie links nothing. A person's unlink is remembered
  (`subscription_link_rejections`, private) and never redone; `document.extracted/updated` queue the run.
- A new contract link on a subscription without terms queues `subscriptions.contract_terms` (ids only, `llm_bulk`
  queue under the daily budget, once per link): the strict terms schema (`subscription_terms.v2`, now with contract
  and customer numbers, the company's name and postal address) fills `subscription_terms_suggestions` with the
  link's visibility (a private contract's text never reaches another member through a shared subscription). Only its
  owner accepts (terms with the document as source; numbers and address fill empty fields; one transaction) or
  dismisses it. Accepting a private suggestion onto a shared subscription shows its content to the other members, so it
  needs the person's explicit consent (`?share=true`, UI warns first; else 409 `share_confirm`). Its counts
  (`pending_terms`) are the caller's own. A budget-exceeded job snoozes instead of failing.
- Telecom: after the initial term a consumer telecom contract runs on indefinitely with at most one month's notice
  (§56 Abs. 3 TKG), whenever concluded — never ending before the initial (stated) term does. A price increase's
  to-do names the Sonderkündigung by kind: energy §41 Abs. 5 EnWG / §5 Abs. 4 StromGVV/GasGVV (not water),
  telecom §57 Abs. 1 TKG, insurance §40 VVG, rent §561 BGB (paper, every tenant's signature, §568 BGB).
- Kündigung: `POST /subscriptions/{id}/cancellation/letter` builds a German letter (sender, recipient = the
  company's address, numbers, «fristgerecht zum <end>, hilfsweise zum nächstmöglichen Zeitpunkt», Sonderkündigung
  or move (§60 Abs. 2 TKG: a month after the notice at the earliest; otherwise the next possible end — the
  moving day is never the end), SEPA mandate revoked, written confirmation requested); nothing is stored or sent, the
  UI prints it (PDF) and links the §312k BGB Kündigungsbutton. `POST …/cancellation` records the sending (the end
  is computed from the terms as of that day unless given): the deadline reminders stop (events resolved, to-do
  closed, calendar proposal withdrawn, no longer in summary/Deadlines «Сроки»). Without a confirmation 14 days later
  the owner gets the to-do «Нет подтверждения Kündigung» (No Kündigung confirmation) (`subscriptions.cancel_chased_for` remembers it, so the
  owner's run closes it once that Kündigung no longer waits: confirmed, re-dated, undone, cancelled by hand, also
  by another member; the confirmation letter is linked beside any contract link, role `cancellation`); a confirmed one
  becomes `cancelled` on its end; a **bank** charge more than 5 days (telecom and utilities: 75 days, the final
  bill in arrears / Schlussrechnung) after the end raises `charged_after_cancel` (event + to-do, never
  auto-resolved). Not for a subscription a utility contract with a supply end is linked to (§9.71): utilities
  reports it through `utilities/port.SupplyEnds` (late-bound, `Service.WithSupplyEnds`) and raises its own
  `utilities.debit_after_end` from the last supply day, so one alert, not two. Nor `price_changed` (bank or mail) for
  any subscription a utility contract is linked to (`utilities/port.SupplyEnds.LinkedSubscriptions`): utilities' price
  steps and `price_change` alert own a real increase, and an Abschlag also moves after every bill and at a switch; its
  earlier bank price alarms are withdrawn. `DELETE …/cancellation`
  undoes the record.
- Insurance: no second register here. `subscriptions/port.InsuranceReader.InsuranceContracts` lists the visible
  insurance contracts (premium, yearly cost, number, dates, linked Versicherungsschein ids) for tax's insurance
  register to consume: the insurance refresh fills an own policy's empty `policy_ref_tail` (last four letters or
  digits of the number) and `contract_start` from the contract of the subscription that made it (owner only).
### 9.21 Order → delivery → return/refund → warranty
Migration `20261123040000_shipments_purchases.sql`, module `shipments`. Job `shipments.sync_purchases` per member
in their scope (event handler on `mail.email_classified`, `mail.order_extracted`, `shipment.status_changed`,
`finance.transaction_imported`/`transaction_categorized`/`account_deleted` — every member for a shared booking —
debounced 2 min; daily at 07:50 and on start as the backfill; «check now»):
- Orders: `mail/port.PurchaseMail.Orders` reads the caller's **own** order extractions with an order number
  (3 years); mails of one order (confirmation, shipping, delivery) merge by order number (a short one, under 8
  characters, only within one merchant) into one `orders` row
  (`extraction_id`, `merchant`, items, total, `ordered_at`, the first PDF attachment as `document_id`), completing
  an order created with its parcel; parcels announced in those mails get the order. A manufacturer's Garantie the
  order mail states («2 Jahre Herstellergarantie», not an offer to buy more cover) is stored as `garantie_source =
  mail`; the owner's own entry (`manual`) is never overwritten. New orders are private (§9.11); an order the owner
  already shared takes only the owner-only references (extraction, mail, invoice), never mail content.
- Warranty dates from the delivery day — the earliest delivery of the order's parcels, else the day the owner set,
  else the order day (`estimated`, so no date shown is later than the real one): Widerruf 14 days (§§355, 356
  Abs. 2 Nr. 1 BGB, §193 BGB shift; not shown for an estimated delivery), Beweislastumkehr 1 year (§477 BGB),
  Gewährleistung 2 years (§438 Abs. 1 Nr. 3 BGB, §193 shift), Garantie N months. Orders of travel, food and
  services merchants (and those the owner hides) are not warranty items unless a parcel came for them.
- Returns (`purchase_returns`, `CHECK visibility = 'private'`: inferred from mail and bookings): a deterministic
  scan of the caller's own mailbox (`PurchaseMail.ReturnSignals`, subject + shop returns mailboxes, no LLM:
  return started / received / refund issued, order number, article, refund amount; tax and insurer refunds do
  not count; a carrier's mail counts for the shop its subject names), parcels with status `returned`, or the owner
  («Оформить возврат», Start a return). One return per order (by order number, else merchant + article within 120 days), else per
  return mail — mails naming neither order nor article join the merchant's open return of ±30 days; a refund
  mail matching no order and no return is not tracked. Expected refund: the amount a mail states,
  else the article's price on the order, else the total of a single-article order. The refund is the credit
  (bank, PayPal, card; not a transfer between own accounts) from the return's start −3 days to 30 days after it
  or after the refund mail: one naming the order number wins, else the merchant with the expected amount, else
  the merchant's single credit up to the order total; finance's own refund link of the order mail is taken
  first; earlier returns choose first; a credit serves one return. Link `evidence_links purchase_return →
  transaction` (role `refund`, always private, `manual` when the owner picked it). Status `awaiting` →
  `announced` (refund mail) → `refunded`; an announced refund whose credit window passed with no credit counts
  as refunded on the shop's word (no link). A refund whose credit is older than the bookings a run reads
  (400 days) is frozen with its link; a manual link is always kept. The run locks the returns it rewrites, so
  a decision made meanwhile is not overwritten. The owner may dismiss, mark refunded (on a credit they can
  see, or outside the connected accounts) or hand it back to automatic (`manual`).
- Alert: a return still `awaiting` (no refund mail, no credit) `SHIPMENTS_REFUND_ALERT_DAYS` (default 21) after it
  started — and started within the last 120 days — opens the private to-do «Возврат денег не пришёл» (Refund has not arrived; dedupe
  `shipments.refund_missing:<return>:<episode>`) and publishes `shipment.refund_overdue`; it closes only when the
  refund mail or credit arrives or the owner decides (the 120 days never close it). An open return older than
  120 days without a to-do (the first backfill) stays in the full list but not in the current one or the
  overview; the overview's expected sum counts EUR only. «Check now» is its own job (`now`), not swallowed by
  a debounced run. Events `shipment.return_updated`, `shipment.refund_received`
  (private), `shipment.purchase_updated`.
- API under `/api/shipments/purchases` (list `active|all|hidden`, PATCH delivery day / Garantie / hidden — owner
  only, `summary`, `check`) and `/api/shipments/returns` (list, start, `{id}/decide`, `{id}/candidates`). Other
  members see a shared order as the owner shared it, without its mail, invoice or return. Web module `warranty`
  (Warranties & returns «Гарантии и возвраты», `/warranty`; sidebar counter = overdue returns) and the overview card
  Returns & warranties «Возвраты и гарантии».
- `shipments/port.Refunds` lists the caller's refunded returns (order mail extraction, refund credit — none
  when the shop's mail or the owner settled it —, amount, day); tax's purchase register reads it (`tax.OrderRefundSource`) as a refund link order extraction → refund credit when both
  are known; a booking that already has a link (a receipt's refund link) or that a finance story nets against a purchase keeps
  it, so a refund counts once and the story wins. Tax follows `shipment.purchase_updated` (a delivery day set by hand — also read
  by `port.Deliveries`), `shipment.return_updated`, `shipment.refund_received` and `finance.document_matched`.
### 9.22 Cashflow forecast («Прогноз»)
Module `forecast` (migration `20261123050000_forecast_accounts.sql`). Nothing is stored but each member's own
`forecast_accounts` rows (always private: a low-balance threshold per account and the state of the
«мало денег на счёте» (low balance) to-do episode; `account_id` without FK). The forecast is computed on request in the caller's
scope from read ports (§9.7): `finance/port.ForecastReader` (balances, the caller's own invoices awaiting payment),
`finance/port.Bookings`, `payroll/port.Salary`, `subscriptions/port.Planner` (active subscriptions with their next
charge), `invest/port.ValuationReader` (broker accounts replayed and valued on given days), `identity/port.HistoryStart`
and a documents adapter in `server` (Vorauszahlungsbescheide, recognised like the documents → tasks sync).
`GET /api/forecast?scope=&days=` projects every visible account from its last bank balance (bookings after the
balance date carried over) over 7–180 days (default 90) with: salary per person and employer from the payroll
matches (the latest regular credit's amount on the learnt pay day, days from the payslip month's last working day,
moved off weekends/holidays; a month whose credit already arrived, matched or not, is left out; one up to 7 days
late shows today as overdue; the series stops at a pay day further back without a fitting credit, at a later
payslip with status `missing`/`no_payout`, or when the last match is > 3 months back; a bonus or RSU vest month —
payslip `Bonus`, paid or not — is stepped over, never read as the salary having stopped); the next charges of active subscriptions (a charge due in the last five days and not booked yet shows
today as overdue; one more than a cycle behind has stopped and is left out; a cancelled contract stops at its term
end); the caller's own awaiting invoices (due day, else invoice date +
30 like the receipt matcher; overdue ones today; one the mail or the document says is collected by direct debit is left out once due
or when a subscription of that merchant falls within three weeks; a document invoice that copies an open mail invoice — same
merchant and amount, dated within a week — counts once, as the mail; always private, §9.11); Einkommensteuer-Vorauszahlungen on 10.3./10.6./10.9./10.12. (moved
to the next working day) for the years a visible notice sets, or the running and next year after two prepayments to
a Finanzamt in 13 months, at the last prepayment's amount (else date only; a back-payment — «Nachzahlung», or a
purpose naming an earlier year — is no prepayment); running Klarna instalment plans (≥ 2
equal debits naming Klarna 20–40 days apart, the last within 40 days, paired as internal transfers or not; k − paid
more when a Klarna purchase of k × the instalment precedes them, else a plan of three is assumed, estimated; each
instalment also pays the visible Klarna account down, so the total does not count it as spending). Items without an account go
to the owner's main checking account; an item booked on an account hidden from the viewer (another member's
private one) is listed but moves no balance and no sum; an item of another kind within a week and 1 € of an earlier one on the same
account is a repeat and dropped (salary > subscription > invoice > prepayment > Klarna). Warnings: the first day an
account falls below the viewer's threshold (default 0 € for checking/savings, none for card/wallet/BNPL) — by
default only for the account's owner, or for a member who set their own threshold, and never in the `household`
scope: a view without the owner's private income on a shared account would show a shortfall that is not there. Yearly and
half-yearly subscriptions give the monthly set-aside (per year / 12) and what the next charge needs per remaining
month. `GET /api/forecast/networth` sums bank balances walked back through the bookings (duplicates excluded) and
broker valuations (securities at the last mark on or before the day, else the last trade price, else cost; cash
from the events, an estimate) at every month's end since the history start. Privacy: the scope `household` keeps
shared accounts and shared items only (an item is shared only when its source and its account are), so owner-private
items — a private payslip's salary on the joint account, mail invoices, a private notice — never reach other members,
who compute their own view from what RLS shows them anyway. Job `forecast.check` per member (daily 07:55 fan-out
over `users` + on start) opens the member's private to-do «Мало денег на счёте X к DATE» (Low balance on X by DATE) once per shortfall within 21 days
(`forecast.low:<account>:<seq>`) and closes it when the shortfall is gone or the account left the view. Web: Money → Forecast «Прогноз» (`/money/forecast`:
chart, KPIs, warnings, accounts with thresholds, expected items, yearly set-aside, net-worth chart + table) and the
Overview card «Прогноз на 30 дней» (30-day forecast). Feed guard (§9.24): an account whose
`finance/port.FeedHealth` is not `Reliable` (stale or drifting) is listed with `feed_health` but not projected (no
points, no total, no warning), and `forecast.check` leaves its low-balance to-do as it is (neither opens nor closes)
until the feed is healthy; a gap does not stop the projection. Since the total then leaves that account out, the KPIs
and the Overview card name the excluded accounts (`unreliableNames`) so a smaller total is never unexplained. Follow-ups: the tax module's insurances register (yearly policies not paid as a
detected subscription) can feed the set-aside through a new tax port once that work lands.

### 9.23 Recurring tasks, chore rotation, yearly admin checks
Migration `20261201030000_tasks_recurring.sql`. Builds on §9.16; `tasks/port.Creator` and the
`POST /api/tasks` body stay backward-compatible (new fields optional, presets unchanged).
- Interval: `recur_every` + `recur_unit` (day/week/month/year, 1..999) set any interval; one month is
  stored as `monthly`, three as `quarterly`, twelve or one year as `yearly`, anything else as
  `custom`. `recur_from`: `due` (whole periods from the anchor, §9.16) or `completion` (one period
  after the day it was done, household zone; the next key names the occurrence it follows, so
  done → reopen → done makes one). A successor already made by another member (dedupe keys are per
  owner) is found by series + key suffix.
- Chores: a household task may have `assignee_id` (a household member; API speaks `me`/`partner`)
  and `rotation = alternate` (the next occurrence goes to the other member). `swap` hands one
  occurrence to the other member and the rotation goes on from there. Built for two members today: in a
  larger household `partner`, the rotation and `swap` pick the earliest-added other member; `skip` dismisses an occurrence
  and makes the next one with the same assignee (the turn is not used up). Going private drops
  assignee and rotation (CHECK). `completed_by` records who ticked it off; `GET
  /api/tasks/activity?month=` («who did what») counts **household** tasks only.
- Template pack (`task_templates`, opt-in, `GET/PUT /api/tasks/templates[/{key}]`): household
  (one row per household, any member switches it, co-owned UPDATE policy) — smoke alarms yearly,
  descaling every 3 months from completion, bike service yearly in March, Rundfunkbeitrag check
  yearly; private per member — ELSTER certificate (`cert_expires_on`, a one-off to-do due and
  snoozed until 80 days before; a new date replaces it), SCHUFA Art. 15 copy yearly from completion,
  dental Bonusheft yearly (1 October). To-dos carry `source_kind = task_template`, titles in the
  enabling member's locale; switching off dismisses the open ones.
- Rundfunkbeitrag double payment: `finance/port.Bookings` in the caller's scope, **Shared bookings
  only** (never a member's private account); flags ≥ 2 Beitragsnummern or two debits from different
  shared accounts within 31 days. Weekly fan-out `tasks.rundfunk_check_all` over enabled household
  templates → `tasks.rundfunk_check` in the enabler's scope → one high-priority household to-do per
  year (`tpl.rundfunk_double:<year>`). finance is late-bound (`tasks.Module.UseBookings`).
- Web: module `tasks` (Tasks «Дела», `/tasks`): new task form with the recurrence picker and assignee /
  rotation, recurring list (done / skip / swap / assign / change repeat), «who did what» per month,
  template cards. Deadlines «Сроки» shows custom intervals.
### 9.24 Bank feed guard: sync health and debit watchdog
Migration `20261201010000_finance_feed_guard.sql`. `finance_account_health` (one row per account, the account's
visibility, carried along when it is shared or unshared) is written by the account owner's checks: in the bank
sync's transaction after the balance is stored, and by job `finance.feed_health` (per member, queued by the daily
upkeep, which runs on start: the backfill). **Drift**: the anchor is the first balance a sync reports after the
guard started (`anchor_balance` at `anchor_at`, so a history that starts mid-month never drifts), taken as the
close of `anchor_at`: an anchor dated on or after its sync's day (`anchor_mark`, household zone: an interim balance
holds only the day's bookings so far) becomes the close of the day before, minus the bookings dated after that day
up to `anchor_at` which its sync had stored (a later-dated one is not in the balance yet) (once; also for an accepted balance and old rows on their next check); computed =
anchor + every booking dated after `anchor_at` up to the reported balance's date (both are balances by date — CLBD is
usually yesterday's close — so a booking stored late or dated after the reported balance never counts twice or too
early), confirmed duplicates excluded; drift = reported − computed. A drift ≥ 0.01 on two syncs in a row (a daily re-check does not count)
raises `finance.balance_drift` once per episode; the owner may «accept balance» (`POST
/finance/accounts/{id}/health/accept`: re-anchor). **Stale**: a linked account with an active, unexpired consent and
no successful sync for 72 h raises `finance.sync_stale` once per `last_synced_at`. **Gap**: on a linked account with an
active, unexpired consent and ≥ 10 booking days in the last year, no booking for more than max(7, 3 × the median gap) days raises
`finance.sync_gap` once per last booking day (not while stale). **Duplicates**: the review queue's «possible
duplicate» bookings per account (§9.15, the copy that would be hidden counts); a growing count raises
`finance.duplicate_suspected` and nothing else (the queue is unchanged). Status, worst first: stale, drift, gap, ok.

**Debit watchdog** (`finance_debit_alerts`, on ingest in the owner's transaction): a debit carrying a SEPA creditor
id or mandate reference, booked from a week before the account's `watch_since` on (a first import or re-sync of
history is never judged), is flagged as `new_creditor` (no earlier booking on the account names the creditor),
`new_mandate` (creditor known, mandate not) or `amount_jump` (> 1.5 × the median of the last ≤ 6 debits of the
same creditor + mandate, at least 3; PayPal `LU96ZZZ…`/Klarna are exempt from the jump, not from a new mandate).
`return_by` = booking + 8 weeks with a mandate (§675x BGB), + 13 months without (§675u, §676b BGB). Event
`finance.debit_alert` (subject the transaction); only the account owner dismisses (`POST
/finance/debit-alerts/{id}/dismiss`). `GET /finance/health` lists the health and the findings the caller sees.

Every alert has the account's visibility and is published by its owner. The seeded private rules (pipelines,
`seeds_feedguard.go`, subject facts `account.name` / `transaction.name` read in the rule owner's scope) turn
drift, stale, gap and debit events into to-dos with the event's visibility: a private account's alert is a private
to-do of its owner only, a joint account's one household to-do. Other modules read the state through
`finance/port.FeedHealth` (`Reliable` is false while stale or drifting: the forecast does not project from it, §9.22).
Web: Money → Accounts shows a health badge per account and the «Списания на проверку» (Debits to check) card.
### 9.25 Notifications («Напоминания»: push, digest, calendar feeds)
Module `notify`, migration `20261201020000_notify.sql`, API `/api/notify/*`, Settings card Notifications
«Уведомления». All rows are the member's own and private (`CHECK visibility = 'private'`); nothing is shared
between members.
- Channels: ntfy (server, default `https://ntfy.sh`, topic, optional access token; JSON publish) and a generic
  webhook (POST JSON `{reason, event_kind, title, message, due, link, sent_at}`, optional HMAC-SHA256 over
  `<ts>.<body>` in `X-Lifeholder-Signature` with `X-Lifeholder-Timestamp`). The target is sealed with
  `crypto.Sealer` (AD `notify_channels|id|owner|target`), write-only in the API (a hint shows host and the
  topic's last characters). Webhook hosts and other ntfy servers must be on `NOTIFY_ALLOWED_HOSTS` (§9.3),
  checked when added and again on every send; no redirects are followed. Per channel: on/off, quiet hours
  (local minutes, `[start, end)`, may wrap midnight: a push waits until they end; checked when planned and
  again when sending, so a retry or late job inside them is snoozed to their end) and detail `full` / `minimal`
  (minimal: «a reminder in Lifeholder» + link; the digest then carries counts only).
- What is pushed (per member `notify_prefs`: events, due reminders with 1–30 lead days (default 3), digest):
  the allowlisted event kinds (`notify.Allowlist`: `task.created`, `tax.deadline_upcoming`,
  `finance.consent_expiring`, `subscription.cancellation_due|price_changed|charge_missing|charged_twice`;
  later modules join by publishing an event with a due day and adding the kind); hourly, deadlines of the
  member's deadlines list (§9.16, read through a consumer port) due within the lead days («in N days», once)
  and on the day («Today», once), not before 08:00; Monday 07:00 the digest (this week + overdue, once per
  ISO week). A member's own hand-typed to-do does not push to them; a new task already within the lead days
  pushes as its due reminder (same key as the scan: exactly once); a task made from an event with the same
  source and due day dedupes into the event's push (`dl:<source>:<id>:<day>`).
  A household chore assigned to one member (§9.23 assignee/rotation) reminds only that member: the
  due scan, the digest, the «mine» feed and its `task.created` push skip the other members (the household
  feed keeps it); a push planned before a reassignment is skipped at send (`reassigned`).
  Feed-guard alerts (§9.24) and health checks (§9.27) are not on the allowlist: the to-do their
  rules / tasks port make pushes instead (once). The same holds for the contracts register (§9.20:
  Kündigung, missing confirmation, charged after cancel), an overdue refund (§9.21) and the forecast's
  low balance (§9.22): they are to-dos with a due day already. A warranty's end is not (page only).
- Privacy: the dispatcher handler only fans out ids (`notify.route` per member who may see the event: the
  owner of a private event, every member of a shared one); the route job reads the event under RLS and its
  subject through the module's service in the recipient's scope; `notify_deliveries` stores ids, keys and
  enums, and `notify.send` composes the text only when sending, after reading the subject again (gone,
  done, snoozed, moved or no longer visible ⇒ `skipped`). A push holds a title, the due day and a deep link —
  never a body, mail text or an amount. Retries: 6 attempts (5xx/429/timeouts), then `failed`; the channel
  keeps the last error code.
- Calendar feeds: `GET /ics/{token}.ics` outside `/api` and without a session (RFC 5545, all-day events,
  UIDs are hashes of the deadline key, refresh 1 h). The token is 32 random bytes (base64url), shown once;
  only its SHA-256 is stored and looked up on the system path (column grant on `token_hash`, `revoked_at`),
  everything else is read in the owner's scope. «mine» = every dated deadline the owner sees, «household» =
  only `visibility = household` ones (`tasks.HouseholdDeadlines`: only a household task covers a shared
  deadline, so a member's private to-do for a joint tax deadline does not hide it). Unknown,
  malformed and revoked tokens are 404; `notify.RedactFeedPath` wraps the HTTP stack outside
  observability and rewrites the path to `/ics/{token}.ics` (token in the context), so neither the access log,
  metrics nor the server span's `url.path` carry it. The
  authenticating proxy must pass `/ics/*` through without the OIDC login, so calendar apps on phones can fetch it
  (on Envoy Gateway: a separate HTTPRoute without the SecurityPolicy).
### 9.26 MCP server per member (`internal/mcp`)
`POST /mcp` (Streamable HTTP, official Go SDK, **stateless**, JSON responses) serves the chat agent's
`agenttools.Registry` to external MCP clients (Claude Code / Desktop). Auth is a personal bearer token
(`lhmcp_` + 256 random bits; table `mcp_tokens` keeps only its SHA-256, a 4-char hint, `allow_mail`
default false, `revoked_at`; private, `lh_enable_rls`, max 10 active per person). `AsSystem` finds the
row by hash (system role: `(id, owner_id, household_id, token_hash, revoked_at)` only); `allow_mail` is
read again in the owner's scope, so a revoke applies to the next request. The registry is built per
request for that `scope.Scope` — RLS decides what the token sees, one member's token never sees another's
private rows; mutating tools are the registry's `NewProposing` ones (proposals approved in
the app). Mail (§9.11) only with `allow_mail`: the mail module's tools are left out and
`search_records` is narrowed to non-mail kinds (`email`, `mail_extraction` removed) and
`propose_rule` refuses `mail.*` triggers and `gmail.*` steps in `server/wire_mcp.go`
(entities extracted from mail — receipts, orders, parcels — stay visible, as in the app). Each tool call is audited **before it runs** as `mcp.tool_called`
(private, payload `{tool}` only); per-token rate limit `MCP_RATE_PER_MINUTE` (60) /
`MCP_RATE_BURST` (20) → 429; failed authentications are limited per client address (`TRUSTED_PROXIES`; an IPv6
client by its /64; 1/s, burst 30, at most 4096 addresses tracked) → 429
before the token lookup. `/mcp` is mounted outside `/api` (no OIDC session, no CSRF); the
authenticating proxy needs an exception without the OIDC login for exactly `/mcp` (in the reference setup it is
reachable on the private network only).
**Amended by §9.70:** besides a personal token `/mcp` accepts an access token of the OIDC provider issued to the
MCP OAuth client (default client id `lifeholder-mcp`); its permissions are an `mcp_tokens` row of kind `oauth` per
member and client, and the proxy exception also covers `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/mcp`.
Tokens API: `GET|POST /api/mcp/tokens`, `PATCH|DELETE /api/mcp/tokens/{id}`; Settings card shows the secret
once with a `claude mcp add` command and a `.mcp.json` snippet.
**Served tools depend on `allow_write`** (§9.67, default false): without it a token gets the reads, the
diagnostics and the legacy proposers (approved in the app); with it also the `plan_*` corrections and the
operator registry (`apply_changes`, `revert_change`, `list_changes`, `discard_plans`, `retry_jobs`, `run_job`). Write tools are
neither listed nor callable without it (checked again at call time; `allow_write` is read per request with
`allow_mail`). Every call carries `agenttools.Caller{mcp, token}` in its context; the audit payload of an
operator call adds the proposal, job and trigger ids it acts on (never other arguments).
### 9.27 Health («Здоровье»: Krankenkasse)
Module `health`, migration `20261201060000_health_health.sql`. Every table is `CHECK (visibility = 'private')`:
health data belongs to one member, never to household views, digests, events other members see or the
household feed; there is no `SetVisibility`. Job `health.check` per member in their scope (event handler on
`payroll.payslip_imported`, `calendar.synced`, `finance.transaction_imported` — the owner's run, debounced a minute;
daily at 07:50 and on start as the backfill; «check now»):
- **Zusatzbeitrag.** `payroll/port.KVContributions` (new; `payroll/kvrate.go`) gives the caller's **own** canonical
  regular/corrected payslips with KV, RV, AV, gross, Steuer-Brutto, bAV and Einmalbezüge. The KV-Brutto is not
  printed and guessing it from gross figures is unreliable below the BBG (a wrong base lands on some grid rate about
  one time in four), so the SV-Brutto is read from the RV contribution (9.3 %; else AV 1.3 % from 2023), capped at the
  month's KV Beitragsbemessungsgrenze; without RV/AV only a month whose every gross figure exceeds the BBG counts
  (base = BBG). The rate must lie on the insurers' grid (Zusatzbeitrag in hundredths: employee rate = 7.3 % + Z/2)
  and reproduce the contribution to the cent; private insurance and prorated one-offs give no rate (skipped). The
  per-year parameter table (`health/params.go`: average Zusatzbeitrag 2024 1.7 %, 2025 2.5 %, 2026 2.9 %, 2027 2.9 %
  per the BMG; KV/RV BBG per month) gets a row each November. A **rise** against the previous rate, or a rate
  **above the year's average**, opens one private to-do per person, year and rate (dedupe
  `health.zusatz:<year>:<rate>`, whichever reason came first; nothing for payslips older than 100 days, nothing for
  a decrease; a rise whose first month is more than 100 days back is no news and counts only through the average): «X % → Y %», the employee's € per year (difference / 2 × base × 12), the average, and after a rise the
  Sonderkündigungsrecht (§175 Abs. 4 SGB V: until the end of the month the new rate first applies — the to-do's due
  day while it runs —, membership ends at the end of the second following month; since 30.07.2026 insurers need not
  notify) or else the regular switch (12 months, two months' notice). Neutral: no insurer is ever named or
  recommended.
- **Bonus programme.** `health_bonus_entries` per person: manual, or proposed from the caller's own past calendar
  events of this and last year whose title names a dentist, check-up, vaccination or screening (cmd adapter over
  `calendar.Service.Events`; key = sha256 of event id + day; a proposal whose event is gone is dropped; dismissed
  ones stay as tombstones). With the programme on: from 1 February until the hand-in deadline (profile, default 31
  March) a to-do `health.bonus_submit:<year>` when last year has activities and is neither handed in nor paid
  (closed by either). The payout is matched from the caller's bookings (`finance/port.Bookings`) in the following
  calendar year — on their own accounts, or on a joint account when the purpose carries their
  Krankenversichertennummer (profile `member_no`) or given name (the account owner is not the insured) —: EUR credits
  ≤ 1 000 € from the insurer (profile IBAN, or a distinctive word of its name as a whole word of the counterparty;
  «Krankenkasse», «BKK», «Die» never count) that name a bonus (several add up; a credit naming none — PZR or
  Osteopathie refunds — never counts, enter it by hand); a found payout is never cleared by a later run and a manual
  one never overwritten. The first payout of a year publishes `health.bonus_paid` (private, subject `health_bonus_year`, payload `{year}`); tax may read it through
  `health/port.BonusPayouts` — whether it is a Leistung or a Beitragserstattung must be checked against the current
  BMF letter before tax uses it.
- **Bonusheft.** From 1 October a to-do `health.bonusheft:<year>` (due 31.12.) when no dentist visit of the year is
  recorded (a proposal counts); closed once one is.
API `/api/health/*` (overview, profile, entries, bonus-years, check); web module `health` (Health «Здоровье», `/health`).
### 9.28 Receivables («Нам должны»)
Module `receivables`, migration `20261215010000_receivables.sql`, API `/api/receivables/*`, web module `receivables`
(`/receivables`). `receivables/port` (published first) offers `Reader.OpenReceivables` (open and claimed ones the caller
sees: amount, received, outstanding, expected day, claim deadline, shared) for the forecast and net worth, and
`Proposer.ProposeReceivable` (status `proposed`, deduped per owner by `source_key`, e.g. a Neukundenbonus from the promo
watch). Kinds `deposit` (Kaution), `loan_to_person`, `rail_comp`, `flight_comp`, `reimbursement`, `insurance_payout`,
`bonus`, `refund` (Guthaben/Erstattung, e.g. an energy final bill's, §9.71; migration `20270118010000`), `other`;
`port.StatusReader.ReceivableStatuses` returns the status of proposals by their source keys (utilities reads its refund
and bonus steps, and a subscription promo's bonus, through it); returns of purchases stay with warranty/returns (§9.21). Statuses proposed → open → claimed → paid /
written_off; a dismissed proposal stays as a tombstone. Private by default; household when the owner shares it or its
source is household (a Kaution paid from a joint account); only the owner changes a row (other members get 403).
- Sources: by hand (optionally from an outgoing booking: counterparty, IBAN, amount and day are taken from it); the
  owner's run proposes a **Kaution** from their own bookings — a debit naming a Kaution (≥ 200 €) or the first transfer of
  1.5–3.5 rents to an IBAN that received `housing.rent` at least twice, from four months before to two months after the
  first rent — and a **trip** from the owner's calendar (a train number/«Zug»/«поезд» (Russian: train), a flight word/✈/flight number with
  an airport route) on the day after it (trips of the last week only). Mail is not read (§9.11; booking mails would
  need a mail port signal, left to the mail owner).
- Dates (`legal.go`, `frist` §193 BGB shift): Kaution expected 6 months after the move-out (the landlord's damage claims
  expire then, §548 BGB), claim time-barred at the end of the third year after that (§§195, 199 BGB); the move-out is the
  rent contract's end from the contracts register (read only, cmd adapter over `subscriptions.Contracts`, category rent:
  `cancel_effective`, else `cancelled_on`; the contract set on the row, else one whose name the landlord's shares, else
  the only one) or, estimated, the end of the month of the last rent when rent to that IBAN stopped 62 days ago; a
  person's dates win (`dates_manual`). Fahrgastrechte: 3 months from the trip (Regulation (EU) 2021/782 as DB applies
  it since 7 June 2023 — not the former year); EU 261: end of the third year after the flight; others: three years
  from the end of the expected day's year.
- Matching (job `receivables.check` per member in their scope: event handler on `finance.transaction_imported|
  transaction_categorized`, `calendar.synced`, `subscription.updated` debounced 2 min; daily 08:05 and on start; «check
  now»): visible EUR credits that are no own-account transfer, after the money went out (else two months before the row
  was recorded); evidence 3 = the counterparty's IBAN, the row's reference in the purpose, or the credit already in the
  finance story of the outgoing booking; 2 = a distinctive word of the counterparty's name (umlauts folded); +1 the
  kind's wording (for rail/flight «Fahrgastrechte»/«EU 261» count as 2). A credit goes to the receivable with the best
  evidence (a tie leaves it to the owner); amounts within min(1 €, 2 %) pay in full; loans, Kautionen and reimbursements
  add parts up with evidence 3; a Kaution may come back with up to 10 % interest; an unknown amount is paid only by a
  credit in the story, naming the reference, carrying «Fahrgastrechte»/«EU 261», or evidence 3 plus the kind's wording
  (never the employer's salary by name alone). A credit that is a member of another finance story, or a ticket's
  «Storno» refund for rail/flight, never settles. Bookings are read back 5 years or to the oldest decided row's
  outgoing booking, so an old settlement stays paid; proposals look at the 5 years only. A rent contract that ended
  before the Kaution was paid never dates it. Links `evidence_links` receivable → transaction (role `settles`, `origin` for the outgoing booking),
  household only when both ends are; the run rewrites only its own automatic links and never a credit another link
  holds; a manual settlement (`settle_manual`, `PUT …/settle` from `GET …/candidates`) is kept; a vanished credit
  reopens an automatically paid row. Events `receivable.updated` / `receivable.settled` (row visibility, ids only).
- Stories (§9.17): no parallel chain. The credits in the story of the outgoing booking settle first; when the run or the
  owner settles a loan or Kaution (`returned_to`) or a reimbursement (`reimbursed_by`), the cmd adapter links the credit
  to the outgoing booking with `finance.Service.LinkStoryTxs` (a manual story link, once: `story_attached`) and clears the
  story's «owes me» mark, so the story nets and closes and its own to-do stops.
- To-dos through the tasks port (so notify pushes them and the ICS feeds carry them): «Не пришли деньги / Kaution не
  вернули» (Money has not arrived / Kaution not returned) the day after the expected day (`receivables.overdue:<id>:<episode>`, a moved expected day starts a new
  episode); «Заявить компенсацию до …» (Claim compensation by …) for an open rail/flight claim due on the claim deadline
  (`receivables.claim:<id>`); the trip proposal's «Поезд опоздал? … компенсация до …» (Train late? … compensation by …) due on the deadline
  (`receivables.trip:<id>`); closed when claimed, paid, written off, dismissed or deleted. Texts in the owner's locale.
- Forecast (§9.22): `forecast.Sources.Receivables` (receivables/port.Reader) adds item kind `receivable`: the
  outstanding EUR amount on its expected day within the horizon, always estimated, on the owner's main account;
  overdue and undated ones are left out (nobody knows when they come). The household view keeps shared ones only.
### 9.29 Promo and intro-price expiry
Migration `20261215020000_subscriptions_promos.sql`. Mail gets the signal kind `promo_end` (`mail/port.SignalPromoEnd`,
`SubscriptionSignal.Promo`): `mail.ReadSignals` adds it beside the kind `ReadSignal` finds (never in a cancellation) when
the text is the reader's own contract («Ihr Tarif», «Auftragsbestätigung», «Kundennummer», «your plan») and no advert
(«jetzt sichern», «nur für kurze Zeit», «Angebot gültig»; newsletters skipped). The facts come from the deterministic
`mail/port.ReadPromo`, shared with the subscriptions module's scan of contract documents: the length («die ersten 6 Monate»,
«ab dem 13. Monat» = 12, «6 Monate für 9,99 €», «im ersten Jahr»), a dated end after a promo word («Aktionspreis bis
31.03.2027», «regulärer Preis ab 01.04.2027» = the day before), the promo and regular price («danach», «statt», «ab dem
13. Monat»), the start («Vertragsbeginn») and a Neukundenbonus / Wechselbonus / Sofortbonus with its delay («nach 12
Monaten Belieferung», «innerhalb von 60 Tagen»). A bare «in den ersten 24 Monaten 39,99 €» (a minimum term's price) is no promo.
«Regulärer Preis ab DATE» counts only for price nouns (not «verlängert sich regulär», not «Grundpreis») in a text with promo
wording and no price-adjustment wording (`port.HasPromoWording`); a `price_change` mail gets `promo_end` beside it only with
promo wording. Amounts read German thousands («1.199,00 €»).
- `subscription_promos`: one row per member, subscription and source (`email` — always private, CHECK; `document` — the
  caller's own `contract` link, with the link's visibility; `manual` — shared with a shared subscription unless the
  person keeps it private, private again when the subscription stops being shared). A length counts from the stated start,
  else the terms' start, else the mail's day (a document: the first charge). Several mails or documents of one
  subscription merge, the newest fact winning, except that an end only counted from a mail's own day loses to a stated
  one and, among such guesses, the earliest wins (later mails must not push it on); the merged promo has the narrowest
  visibility of its reads (a private document never leaks through a shared one); a signal unlinked or dismissed, or a document unlinked, takes its promo with
  it; a dismissed one stays dismissed while its source is the same (a new end starts it again).
- The detection run (`promos`, before `upkeep`) works on the caller's **own** promos: the to-do «Акционная цена X
  заканчивается DD.MM: дальше Y» (Promo price of X ends DD.MM: then Y) is due six weeks before the end, or on the `ComputeDeadline` Kündigung day when that
  is earlier, opened four weeks before it is due (so terms entered meanwhile are named), with the yearly increase and the
  deadline text (any time / last day / minimum term runs on: ask for a Bestandskundenangebot); event
  `subscription.promo_ending`. After the end the first two charges decide: a step above the promo price (else at the
  regular price) ends it with `jump_on`/`jump_amount`, `subscription.promo_ended`, and a to-do «Акция X закончилась: A → B» (Promo of X ended: A → B)
  with the Kündigung deadline. Only when the charge is the promo's stated regular price (± 1 %) the to-do says the agreed
  promo end gives no Sonderkündigungsrecht and, when the promo has the subscription's visibility and the caller owns it, the
  generic `price_changed` alarm of that charge is recorded as known (resolved, source `promo`: the fee audit never counts
  it as a rise); a charge above it, or no stated regular
  price, keeps the alarm and the to-do points at the Sonderkündigungsrecht of a Preiserhöhung. A subscription cancelled or
  ignored closes the expiry to-do and bumps `task_gen`, so reactivated it gets a new one. Two charges at the old
  price, or none for a cycle + grace, end it quietly. A bonus gets `subscription.promo_bonus_expected` and a to-do due
  two weeks after it is expected; a credit of the amount (± 1 €) from the company (shared bookings only for a shared
  promo) sets `bonus_paid_on` and closes it. The owner's run also hands an unpaid bonus (expected within the last
  year or later) to receivables as a proposal (`subscriptions.BonusReceivables`, cmd adapter over
  `receivables/port.Proposer`: kind `bonus`, the promo's visibility, source key `subscriptions.promo_bonus:<promo id>`,
  so it is proposed once, also after a dismissal); the check to-do here stays the reminder. All to-dos go through `tasks/port` (notify/ICS pick them up) with the promo's visibility.
- Privacy: a promo read from one member's mail is never visible to the others, not even on a shared subscription;
  they keep the neutral bank facts (charges, and the generic price alert of a shared subscription whose promo is private).
- API: `GET /subscriptions/{id}/promos`, `PUT /subscriptions/{id}/promo` (manual), `DELETE /subscriptions/{id}/promos/{promoId}`
  (owner only; manual deleted, others dismissed). Web: section «Акционная цена и бонус» (Promo price and bonus) in the subscription drawer.

### 9.30 Net worth («Капитал»)
Module `networth`, migration `20261215030000_networth.sql`, API `/api/networth/*`, web module `networth`
(`/networth`). Balances, broker values and claims stay in their modules and are read through ports in the
caller's scope (`finance/port.ForecastReader` + `Bookings` + `FeedHealth`, `invest/port.ValuationReader`,
`identity/port.HistoryStart`, and `networth.ClaimSource` for open receivables such as the Kaution — the cmd adapter
`networthClaims` over `receivables/port.Reader`: open and claimed EUR rows with a known outstanding amount, counted
from their `OriginOn` (undated: every month); a paid one leaves the rebuilt months, its money being in the bank by then).
- **Views.** «Мой» (Mine) = the caller's private items at 100 % + their share of household items. «Семья» (Family) = household
  items at 100 % + each member's private items that member opted in. Ownership shares
  (`networth_shares`, household rows, co-owned UPDATE/DELETE: any member edits) default to an equal split
  among the members (50/50 for two); each member's part is cut to the cent (largest share takes the remaining cents) so the parts add up
  exactly. Classes: cash, savings (account kind `savings`), broker, assets, receivables, liabilities (manual
  debts and the negative balance of a card/BNPL account).
- **Privacy.** A member's private bank/broker account never counts in the household view unless its owner
  opts in per account (`networth_prefs`, private); private assets/liabilities carry `include_household`.
  Another member's private rows are never read (RLS); their opt-in reaches the others only as the total in
  that member's own household snapshot row — no names, no accounts.
- **Snapshots.** Job `networth.snapshot` per member in their scope (daily 08:10 fan-out over `users` + on
  start as the backfill; full rebuild after a networth change — every member for a household change — and
  after `finance.account_created|updated|deleted` / `identity.household_updated` and
  `invest.events_imported|transfer_updated|account_updated` (broker history of past months), debounced 2 min,
  except an `account_updated` from a bank sync (origin `ingest`): the daily run covers new balances; «Пересчитать», Recalculate).
  Migration `20270202010000_networth_snapshots_recompute.sql` emptied the rows once after the broker valuation
  below changed; the run on start refilled them.
  A row is only written when its values change, so a private change never touches the household rows (whose
  timestamps other members can read), and the `networth.updated` event is household only when they changed.
  It stores, per month since the history start (month end; today for the running month), a `personal` row
  (private) and a `household` row (household: the household items at 100 %, plus `optin_*` = the member's own
  opted-in items). Bank balances are walked back from the last reported balance through the bookings
  (duplicates excluded), broker accounts are valued on the day, assets by their rule, debts by their
  schedule — so the whole history is reconstructed. A normal run recomputes missing months and the last two.
  A broker account's value (`invest.Valuations`) is its securities plus the cash its events add up to, but a
  share plan (EquatePlus) holds no cash (a sell-to-cover's proceeds pay the wage tax: no cash effect), and an
  account whose events carry no deposit or withdrawal (a TR export of trades only, an IBKR account filled by
  transfer) counts no cash at all — `Valuation.CashUnknown`, chip «без наличных на счёте» (no cash on the account) — so a negative cash
  derived from an incomplete history never lowers it; neither does a negative sum at a broker without margin
  (all but IBKR), which also proves missing cash flows (left out, same chip). Invest's own Value «Стоимость» counts securities only.
  The household chart = the freshest row's shared part + every member's opt-in, so a private account
  another member adds (not opted in) never changes it (tested). Everything in the household row depends only on
  household data and the member's own opt-ins — every member computes the same shared part, and its
  «estimated» mark comes from household and opted-in items only. «Today» is computed live; the chart reads the rows.
- **Manual assets** (`networth_assets`: car, Kaution, Bauspar, property, valuables): a value, or a linear
  depreciation from the purchase price on `acquired_on` to a residual over N years.
- **Liabilities** (`networth_liabilities`: instalment plan, loan, card, other): principal, nominal rate or the
  agreed instalment (the rate is then implied), n monthly instalments from `first_due`; the amortisation table
  is computed to the cent (interest per month on the balance, the last instalment takes the rest), with the
  effective rate ((1+r)^12 − 1) and the debt-free day. Payments are the debits naming `match_text` (Klarna,
  a creditor id or mandate) with the instalment's amount (±1 %), each booking paying one liability; without a
  match text the schedule counts as paid on time. Instalments due before the history start count as paid (a
  loan older than the bookings). Household debts are matched first and only against bookings on household
  accounts (every member sees the same payments); a household debt with no payment on a household account
  (paid from a private one) counts by its schedule. A plan carried by an account (`account_id`: the Klarna
  or card account) is shown but not counted where that account counts, so a Klarna debt is never counted
  twice: a household debt only on a household account (enforced; an older link to a private account is
  ignored), a private one on the owner's own or a household account (in the household view only if that
  account is household or opted in). «Похоже на рассрочку» (Looks like an instalment plan):
  ≥ 2 equal debits to one creditor that say Ratenkauf/Finanzierung/Ratenkredit/Rate k/n, 20–40 days apart, the
  last within 45 days, not yet named by a liability, are offered as a liability (Klarna prefilled with the
  user's BNPL account as the carrying account).
- **Savings terms** (`networth_savings_terms`, set by the account's owner, the account's visibility): rate,
  Aktionszins end with the rate after it, Festgeld maturity. A to-do through `tasks/port` (so notify and the
  ICS feeds pick it up) is due 21 days before each date (`networth.promo|matures:<account>:<date>[:household]`,
  the term's visibility); a moved or removed date closes the old one. A term always follows its account's
  current visibility: the page hides it at once when the account turns private, and the owner's next run
  updates the row and closes the to-do of the old visibility (re-created with the new one). The page shows the yearly interest and what the
  promo end costs a year.
- **Port.** `networth/port.Plans` (`Instalments`, `SavingsDates`) for the forecast, which should read the
  entered plans from it rather than detect them again (not wired into `forecast` yet).
### 9.31 Month and year in review («Обзор»)
Module `reports` (read-only), migration `20261215040000_reports_prefs.sql`, API `/api/reports/*`, web module `review`
(`/review?period=YYYY-MM|YYYY&scope=`). Nothing of the review is stored: `GET /api/reports/review` computes it on
request in the caller's scope from read ports (§9.7): `finance/port.TaxPurchases.Outflows` (every visible booking
of the window with its story netting: the period plus the twelve months before a month, or the previous year for a
year; story purchases older than the window are read by id), `payroll/port.Wages` (year only), the year's share
benefits (`payroll/port.EquityCompensation`, and `invest/port.EquityBasisReader` for the plan's vest records; year
only, with wages) and the new
`subscriptions/port.Reviewer` (`ReviewSubscriptions`: visible subscriptions, ignored ones and merged duplicates aside,
with their `price_changed` findings in the period).
- **Counting** follows the Money summary (finance `stories_summary.go`), so the totals agree with Money: EUR only;
  `is_transfer` (pairs between own accounts, card settlements, wallet funding, duplicates) counts nowhere; a story's
  `none` booking (a loan and its repayment) counts nowhere; a `purchase` booking (refund, reimbursement, its return)
  counts as spending — negative for money back — of its anchor's category on its own day; everything else as it is
  (credits are income by their `income.*` category, else `income.other`). A debit (or a split part) under an
  `income.*` category (a salary paid back, a reversed credit) takes back income of that kind, the way a refund lowers
  its purchase's category: it is never spending, and when more of a kind went back than came in the income line is
  negative (Money's summary nets it the same way: `incomeBack` in `stories_summary.go`; budgets leave `income.*`
  out anyway). **Spending** leaves out `savings.*`, which
  is **Invested**; **Saved** = income − spending, the savings rate = saved / income (none when income ≤ 0);
  **Kept** = saved − invested.
- **Sankey** (hand-rolled SVG, no chart library): income sources (+ «money back» when a category got more back than
  it spent, + «from reserves» when kept < 0) → all money → the nine largest categories («everything else» folds the
  rest), income given back (node `income_back`, key the income category, «Отдано обратно: Зарплата» (Given back: Salary), for a negative
  income line — never a spending node named after income), invested, kept. Every inner node passes on exactly what it
  gets, and categories + invested + kept − reserves − money back = income (net of what was given back) to the cent
  (tested on fixtures and over finance's real reader). A year review with visible wage
  summaries adds gross pay per person → Lohnsteuer/Soli/KiSt, Sozialversicherung (employee shares), bAV and the net
  salary (line 3 and the Steuer-Brutto already leave the tax-free bAV out, so gross = that base + bAV − `BAVInGross`,
  the bAV of payslip months summed with their Gesamt-Brutto; net = gross − taxes − social − bAV); the booked `income.salary` is what flows on — net pay not credited to an account in view, or salary credits
  no payslip explains, are their own nodes. Net pay delivered as shares (RSU vests: the geldwerter Vorteil is in the
  gross and the net, but the shares go to the plan's depot) is node `shares` (column 2, key the plan's broker, e.g.
  `equateplus`, when its records confirm the vests; «Акциями · EquatePlus» / «Акциями в плане участия», In shares · EquatePlus / In shares in the share plan), so only the
  rest stays «not on these accounts»: per vest, the plan's confirmation (vested − sold-to-cover − withheld shares ×
  value per share at vest; its value − the payslip's sell-to-cover when the export lacks those rows), else the
  payslip's value − sell to cover (an ESPP purchase: its benefit); a vest payroll only inferred counts only when the
  plan confirms it; per person never above the net. Scoped like the wages: the household view takes shared payslips
  only, and the plan's records and name only when shared too. A later sale of the shares is not salary and counts
  nowhere here; income and the KPIs are bank bookings and never include vests. A plan read that fails is logged and
  leaves the payslips' figures. The payback of a negative payout (`taxes.equity_wage_tax`, §9.17) of a person whose
  payroll line the year review draws counts as negative `income.salary` (in the totals and the year's months too), not
  as spending: the payslip's Lohnsteuer — gross → taxes — already holds the tax on the shares, and the payback is how
  the owner paid the part the cash pay did not cover, so net − shares = credits − payback and neither a «salary
  without a payslip» nor a second tax node appears. A month review, or a year view without that person's payslips
  (the household view of private ones), shows it as tax paid. A table under the chart carries the same flows.
- **Comparisons**: per top-level category against the previous period and (months) the same month last year, the five
  largest moves of each (≥ 20 € a month, ≥ 100 € a year); a comparison period the bank data does not reach
  (`covered = false`) has none. **Unusual** (month): a category above 1.5 × its median month over the covered twelve
  months before (≥ 3 months, ≥ 50 € above), and a payment ≥ 200 € at least 3 × the category's median payment (≥ 5
  earlier payments); (year) the largest one-off payments ≥ 300 € (a merchant paid in four or more months is
  recurring, not listed). Plus the top merchants, the twelve months of a year, and subscriptions: new (first charge in
  the period, and the bank data in view reaches one charge further back — in the first imported months every running
  subscription has its first detected charge), price changes, cancellations, and what the active ones cost per month.
- **Privacy**: scope `household` keeps shared bookings only and nets only by a household-visible story
  (`finport.Outflow.StoryShared`: a loan or refund story with a private end is the owner's alone) and a refund only
  against a shared purchase;
  wages only when household-visible (a member's gross → net reaches the household review only when they shared the
  payslips); shared subscriptions only. `mine` keeps the caller's own bookings, wages and subscriptions; `all` is what
  RLS shows (other members' private data never). Every member computes the same household review (tested over
  finance with RLS).
- **Monthly to-do**: `report_prefs` (per member, `CHECK (visibility = 'private')`, `monthly_task` default on). Job
  `reports.review_task_periodic` (the 1st at 08:15 household time and on start) fans out over `users` →
  `reports.review_task` in the member's scope: in the first seven days of a month, when last month has income or
  spending in the member's view, a private to-do «Обзор месяца: октябрь 2026» / «Month in review: October 2026» through
  the tasks port (dedupe `reports.review:2026-10`, due the 7th; no amounts in the text, a link to `/review`), and in
  January also «Обзор 2025 года» (Review of 2025; `reports.review:2025`, due 31 January, the pre-read for the tax return). notify
  pushes it as a `task.created` and the ICS feed lists it (§9.25) with no notify change.

### 9.32 Budgets («Бюджет»: payday periods, envelopes, saving pots, private allowance)
Module `budget`, migration `20261215050000_budget_budget.sql`, API `/api/budget/*`, web module `budget` (`/budget`).
Spending is never stored: it is computed on read in the caller's scope from `finance/port.TaxPurchases.Outflows`
(with inflows): transfers (pairs, pot moves, duplicates), `income.*`/`transfers.*`, non-EUR and money lent to a
person (stories `none`) count nowhere; a refund or reimbursement a story nets against its purchase counts, negative,
in the purchase's category and account (the purchase is read by id when it lies before the range) — in the
viewer's own envelopes and allowance only: household envelopes count shared-account bookings as booked (a story may
be private to one member), so a private refund never changes a household figure. Every booking counts in one
envelope at most: household envelopes take shared bookings first, then the viewer's private ones what is left; the
most specific category key wins (`shopping.clothes` before `shopping`), then the narrower source (shared, mine,
all); the allowance counts only what no envelope took. Totals and the forecast therefore never count a booking twice.
- **Period.** One co-owned `budget_settings` row per household (`visibility = household`, any member updates):
  `month` (calendar), `day` (from a day of the month, clamped to the month's length) or `payday` (anchor learnt from
  the payday person's salary matches, `payroll/port.Salary`: 31 when every recent regular credit came on its month's
  last working day, else the median day of the last three; the start moves back off weekends and Berlin holidays).
  Only the payday person's own run learns it (their matches may be private) and stores the day in the row, so every
  member sees the same period; choosing another person queues that member's check.
- **Envelopes** (`budget_envelopes`): a cap per category key (a top-level key covers its children), optional rollover
  (carry = Σ(cap − spent) over up to 12 earlier periods since the envelope's first period; negative after overspending).
  A household envelope counts bookings on shared accounts only (`source = shared`, CHECK) — every member computes the
  same figure — and is co-owned (UPDATE/DELETE policies); a private one counts the owner's own private accounts
  (`mine`), everything they see (`all`) or shared accounts.
- **Pots** (`budget_pots`, `budget_pot_moves`): target, optional target date (monthly need = rest / whole months left)
  or a fixed monthly amount; linked to an account the caller sees (a household pot only to a shared account; one
  pot per owner and account) — progress follows its bank balance (`finance/port.ForecastReader`) — or virtual, where
  moves (earmarking, never spending) add up. Household pots are co-owned; each member deletes only their own moves.
- **Allowance** (`budget_allowances`, CHECK private): a member's own amount per period over their own private
  accounts (chosen ones or all; `savings.*` excluded), computed in the owner's scope only. With the owner's opt-in
  (`share_total`) the owner's runs (check, save) write `budget_allowance_shares` (CHECK household: amount, spent,
  period — never a booking); without it that row does not exist and other members see nothing at all (not even the
  limit). Turning the opt-in off or removing the allowance deletes the row in the same transaction.
- **Alerts.** Job `budget.check` per member (daily 07:45 fan-out + on start, after `finance.transaction_imported` /
  `transaction_categorized` / `account_updated` and `payroll.salary_checked` — a household event queues every member —
  debounced a minute, «check now»): learns the pay day, opens through `tasks/port` one to-do per envelope (by its owner:
  one household to-do for a household envelope) or allowance, period and level at 80 % and at 100 %
  (`budget.alert:<source>:<id>:<period start>:<level>`, due the period's last day) and records each key in
  `budget_alert_keys` (private); every run closes the recorded to-dos that are not current — the other level, below
  80 %, a period that is over or was cut differently since (rule or learnt pay day changed), an envelope that is gone
  — and refreshes the shared allowance total. Changing an envelope queues its owner's check. Notify and the ICS feeds
  pick the to-dos up (`task.created`); events `budget.updated` / `budget.alert` (the row's visibility) only invalidate
  the UI.
- **Forecast.** `budget/port.Planner.PlannedSpend` (bound late: `forecast.Module.UseBudget`) gives, in the caller's
  scope, what each visible envelope and the caller's allowance still allow this period (from today) and their full
  caps in later periods, spread weekly on the account that category's spending came from in the last 90 days (item
  kind `budget`, estimated), and each active linked pot's contributions at the later period starts as a move from the
  owner's main account to the pot's account (kind `pot`): a dated pot's missing amount spread over the period starts
  up to its date (today when none is left), a monthly pot's amount until the target is reached — never more in all
  than the target minus the balance. Planned items are never dropped as repeats. Budget owns
  envelopes and pots; the forecast only reads them.
### 9.33 Home inventory and the Hausrat sum check («Имущество»)
Module `inventory`, migration `20261215060000_inventory.sql`, API `/api/inventory/*`, web module `inventory`
(`/inventory`). Sources are consumer ports adapted in `server/wire_inventory.go`, all read in the caller's
scope: the tax purchase register (`tax.Service.InventoryPurchases`, lines with members), shipments orders
(`ListPurchases(all)`: warranty dates, order mail, invoice), the caller's own receipt/invoice documents
(`PurchaseDocuments`), Hausrat policies (contracts register insurance contracts naming Hausrat or tied to a
`tax_insurances` row of type `hausrat`; `tax.Service.HausratInsurances`), rent contracts (`Contracts(rent)`, terms
document), document text (`InsuranceText`, owner only) and files (`documents.Open`, RLS).
- **Items** (`inventory_items`): name, room, category, Wertsache flag, quantity, brand/model/serial, purchase price
  and Neuwert per piece (replacement value, no depreciation; empty = price), Gewährleistung/Garantie dates
  (`warranty_source` order|manual: order dates are refreshed by the daily check and on `shipment.purchase_updated`, a
  date the person changed or cleared is manual and never overwritten), gone date (left out of sums). Candidates: register lines
  ≥ 50 € per piece (services, donations, insurance, §35a and medical classes excluded; quantity splits the price), the
  shop order the purchase's order mail belongs to merged into it (its warranty and invoice), then orders and receipt
  documents outside the register. One item per `source_key` per household (`UNIQUE (household_id, source_key)`, the
  import skips repeats, whoever took it over); the purchase's receipts are linked as attachments (`auto`). A source
  already in under another key is not offered again: an item's order (`order_id`) and auto-linked receipts hide that
  order/receipt, and a register purchase is hidden when its order or receipt was imported whole before the payment
  built it (the order's owner records the order mail on the item, `order_mail_id`, so other members are covered too).
  Orders that went back are not offered (a partly returned one at what is left); an imported item whose order went
  back later is flagged `order_returned` by the order owner's check (`shipment.return_updated` queues it). Another
  member's shared purchase keeps its visibility on import (a requested visibility applies to own purchases only).
- **Visibility**: an item has its purchase's visibility; the owner may import their own purchase as household (the UI
  proposes it when the payment booking is on a shared account), a manual item defaults to household. Household items
  are co-edited (extra UPDATE policy); only the owner shares, unshares or deletes. Attachments
  (`inventory_attachments`, documents linked to an item, uploaded through the documents API) are household only while
  item and document are (`inventory.DocumentDerived` follows a document's visibility; FK cascade on delete).
- **Hausrat check** (`inventory_hausrat`, one household row, any member edits, the first saver owns it):
  Versicherungssumme, living area, € per m² (650), Unterversicherungsverzicht, valuables cap (20 %), policy ids
  (no FK). Total = household items + the private amounts members opted in (`inventory_private_totals`: count and sums
  only, never an item; a member's own private sum is shown to them alone). Findings: `below_items` (sum < items'
  Neuwert, ratio = §75 VVG share; `below_items_waived`, a warning without ratio, when a valid Verzicht holds: only a
  total loss above the sum is unpaid), `below_rule` / `verzicht_void` (sum < area × 650 without / with the Verzicht),
  `valuables_cap`, plus info `ask_verzicht`, `no_sum`, `no_area`. Suggestions for the sum and the area are parsed from
  the policy documents and the rent contract (owner's own extracted text only). Any actionable finding opens one
  household to-do of the row owner through the tasks port (due +30 days, so notify and ICS see it; dedupe
  `inventory.hausrat:<codes>:<sum>:<needed>`, the previous one closed when the situation changes or is fixed); a change
  by another member queues `inventory.check` in the owner's scope. Job `inventory.check` per member (daily 08:05
  fan-out + on start; events): order warranty refresh, own opt-in sums, the to-do.
- **Claim pack**: `GET /inventory/claim-pack.html` (printable German Schadenaufstellung / Stehlgutliste with blank
  Schadennummer, Schadentag and Aktenzeichen fields) and `.zip` (the list as index.html + inventar.csv, every linked
  receipt under `belege/` and photo under `fotos/` the caller can open; 400 MB bound, files left out are named), for
  the selected `ids` or all items (of a `room`). Only what the caller sees is ever included.

### 9.34 §35a from the Nebenkostenabrechnung and §556 BGB deadlines
Migration `20261220010000_tax_nebenkosten.sql`. Legal basis (checked 2026-11-21 for VZ 2025 and 2026): §35a EStG
(20 %, 4 000 € haushaltsnah / 1 200 € Handwerker, labour only, invoice + payment to the provider's account; a cut to
15 % / 900 € is planned only from 2027), BMF 09.11.2016 (BStBl I S. 1213) Rn. 27 (tenants), 40 (labour share from the
statement or a Bescheinigung, never estimated), 47/48 (allocation), 50 (cash never counts), Anlage 1 (eligible
Betriebskosten) and Anlage 2 (Bescheinigung model), BFH 20.04.2023 VI R 24/20 (tenants may claim; the statement is
proof), §556 Abs. 3 BGB (statement within 12 months after the period, else no Nachforderung; objections within 12
months of receipt). Per-year values live in `internal/tax/params_nebenkosten.go`.
- **Source.** `tax.NebenkostenSource` (documents port, adapter `server/adapters_tax_nebenkosten.go` over
  `documents.Service.StatementDocuments` and `PaymentDocuments`): the caller's **own** extracted Neben-, Betriebs- or
  Heizkostenabrechnungen (title or the head of the transcription; leases, payslips and receipts left out) with the
  transcription and line items (an e-invoice's work-time flags), and the payment method a visible document states.
- **Parse** (`internal/tax/nebenkosten.go`, pure). The §35a section / Bescheinigung wins: per named service the last
  amount is the tenant's labour share (Anlage 2 columns), else the class sums. Without it, an e-invoice's labour
  lines; else the cost table's eligible lines (Hausmeister, Reinigung, Garten, Winterdienst → haushaltsnah;
  Schornsteinfeger, Wartung/Prüfung, Rauchwarnmelder-Prüfung, Reparatur → Handwerker; public fees, consumption,
  meter reading, device rent, insurance, administration never) with the labour **unknown**. Also the period, the
  Nachzahlung/Guthaben and the advances.
- **Refresh.** Per owner in their scope, hooked into the purchase register refresh (events, nightly, manual) and
  `POST /tax/nebenkosten/refresh`; rows keep the person's allocation and entered Zugang; a document no longer a
  statement drops its row; changed years are re-evaluated. `tax.NebenkostenDerived` (documents.Derived) follows a
  share/unshare: sharing drops the owner's private suggestions (re-suggested to the household), unsharing drops the
  unconfirmed household ones; deleting the document removes row and suggestions.
- **Allocation** (Rn. 47/48, the tenant's choice, `PATCH /tax/nebenkosten/{id}`): `abrechnung` (default) = everything
  in the year of the statement; `vorauszahlung` = recurring services in the period's years by month (cents, remainder
  to the last year), one-off work in the statement's year.
- **Rules** (R080–R084, `rules_nebenkosten.go`), per owner over the owner's own statements (another member's evaluation
  drafts nothing from them); a private statement gives private findings, items and to-dos. R080: stated labour →
  suggested `35a.haushaltsnah` / `35a.handwerker` items (labour = amount, evidence the document, synced while
  suggested; R040 does not ask a bank payment for them); only the owner moves them into the joint return (confirm,
  make household). R081: eligible lines without labour → warn with the upper bound, letter to the landlord (`GET
  /tax/nebenkosten/{id}/letter`: German letter + ru/en explanation). R082: arrived after the §556 deadline with a
  Nachzahlung → not owed (`late` when issued or the entered Zugang is after the end-of-month reading of the deadline;
  `late_check` when only lifeholder received it later). R083: objection window open (Zugang + 12 months to the day,
  the earlier reading; Zugang = entered day, else the issue date). R084: a §35a item (manual, not register or
  statement) whose document says cash, or an unlinked craftsman's invoice paid in cash → not accepted. R042 stays
  for statements that are not parsed.
- **To-dos** (tasks port, dedupe per document, the statement's visibility, statements of the last two years):
  `tax.nk.objection` (30 days before the objection deadline), `tax.nk.late` / `late_check`, `tax.nk.certificate`.
- **UI**: Tax → Nebenkosten (`TaxNebenkostenView`): statements with lines, shares per year, deadlines, allocation and
  Zugang (owner only), the letter.
- **Review hardening.**
  - *Parser:* only a heading line without amounts opens the §35a section. The cost table's header is never a
    heading, even with a §35a column, and neither is a cost row that names its class. Their rows stay «labour
    unknown» (Rn. 40).
  - *Classes and totals:* a known service keeps its Anlage 1 class whatever heading it is printed under. Other
    certified rows count under their heading's class, including Straßenreinigung/Winterdienst on the Gehweg (BMF
    01.09.2021 after BFH VI R 4/18). A class total that names its class is reconciled with the rows: the rest is
    added, or the total stands when the rows exceed it. A grand total is ignored.
  - *Balance:* in a combined «Nachzahlung (+) / Guthaben (-)» line, the sign decides.
  - *R080 and R081* add nothing when a non-R080 §35a item already stands on the statement (a manual item, or a
    register line of its purchase). R040's register part skips purchases backed by a parsed statement. The other way
    round, accepting a §35a line of such a purchase answers 409 while the statement's R080 item is confirmed
    (`confirmedNKItemOn`), and `duplicateItems` treats an R080 item and a §35a register item of a purchase backed by
    the same statement document as one payment, so the labour never counts twice. The title's credit is the capped
    saving.
  - *R082* carries no Effect (rent is not tax). `late_check` is a warning, raised only when the statement was issued
    less than 14 days before the deadline, or, with no issue date, uploaded within about 3 months after it.
  - *R084* leaves out Minijobs (Abs. 5 Satz 3 names only Abs. 2 and 3).
  - *Year changes:* once any of the statement's R080 items is confirmed, a change that moves its years is refused
    (409 `nk_items_confirmed`).
  - *To-dos:* the dedupe keys start with `tasks/port.FollowDocumentPrefix`, so `tasks.DocumentDerived` makes them
    private with the document and dismisses them when it is deleted.
  - *Findings:* unsharing moves the statement's household findings to the owner at once (or resolves them, emptied).
    Deleting the statement resolves and empties them all.

### 9.35 Unterhalt §33a Abs. 1 and donations from statements
Tax module, migration `20261220020000_tax_unterhalt.sql`, API `/api/tax/years/{year}/unterhalt*` and
`/api/tax/years/{year}/donations/{id}`, web view Taxes → Unterhalt «Налоги → Unterhalt» (`TaxUnterhaltView`), rules R085–R089. Legal
basis checked on 2026-11-21: §33a EStG (Abs. 1 S. 12 from VZ 2025: money only by transfer to the recipient's account),
BMF 15.10.2025 IV C 3 - S 2285/00031/001/024 (Ausland) and /025 (Allgemeine Hinweise, Opfergrenze), BMF 02.12.2025
(Ländergruppen from VZ 2025: the amounts × 1, ¾, ½ or ¼ by the recipient's country, the whole table), R 33a.1 Abs. 2 EStR (Vermögen ≤ 15,500 €), §50 Abs. 4 EStDV (≤ 300 €);
the parameters live in `internal/tax/params_unterhalt.go`, the BMF worked examples are the table tests.
- **Strictly private.** `tax_unterhalt_recipients`, `_years`, `_payments`, `_settings` carry `CHECK (visibility =
  'private')`: other members never see, count or infer a supported person, a transfer or a finding about them (R085–R087
  are always private; another member's snapshot has no Unterhalt facts under RLS). Only the owner moves the result into the
  joint return (`POST …/recipients/{id}/accept`): one household `tax_items` row, category `ag.unterhalt` (Anlage
  Unterhalt, form `Unterhalt`), origin `rule:R086`, a random origin key, the owner as the person who bore it, the amount only — no
  name, no transfers, no evidence links. The household is tied to its item through `tax_unterhalt_years.accepted_item_id`
  of its members (not through a member's id), so a person joining later updates the same item. Accepting again updates
  it; `DELETE …/accept` withdraws it; dismissing, deleting or moving a person to another household withdraws it in the
  same step, and R086.orphan flags an accepted item no household stands behind. R086.spouse reminds the owner, when both
  spouses moved an amount, that the Höchstbetrag applies once per supported person (§33a Abs. 1 S. 1; enter the
  spouse's payments as co-payments) — amounts only, never the spouse's recipients. The compute hook deducts it from the Gesamtbetrag der Einkünfte (joint: summed; separate: the payer,
  §26a Abs. 2; without a person half each).
- **Detection** (`tax.unterhalt_refresh`, queued with every purchase/insurance register refresh, i.e. finance events and
  the nightly run, plus «check now»): the owner's OWN bookings (`Outflows` with `OwnOnly`) — a non-German IBAN in a
  person's name (legal-form/business words exclude companies; the members' own names exclude own accounts abroad), or a
  payment service (Wise, Western Union, MoneyGram, Remitly, …; BMF Rn. 18), with the recipient read from the purpose;
  at least two transfers in the year or one ≥ 500 € (every transfer to a recipient the owner confirmed counts);
  payment-service top-ups, balance and card bookings and transfers naming a member are skipped. The IBAN is stored only as a hash plus country and last four
  characters. A detected recipient is a candidate until the owner confirms or dismisses it; their decisions survive
  every refresh; payments no longer seen are pruned.
- **Calculation** (`unterhalt_calc.go`, pure): per household of supported persons (`household_group`): transfers counted
  only by bank or a service into the account (cash and e-wallets kept but never counted from VZ 2025), basic KV/PV paid
  earmarked per person (shared out so the parts never exceed what was paid), the rest per head over everyone living there (Rn. 20–21); months from the first transfer (a
  person below the Regelaltersgrenze, §235 SGB VI, without a reason not to work — Erwerbsobliegenheit, Rn. 10–12 —
  counts only from the month it is reached; an earlier transfer covers it pro rata until the next one, Rn. 26/28); Höchstbetrag = Grundfreibetrag (12,096 € / 12,348 €) × Ländergruppe ×
  months/12 rounded up (§33a Abs. 3) + KV/PV; own income (pension − 102 − 180, wages − ANP, business as is, Bezüge − 180)
  of the months above 624 € × Ländergruppe × months/12, pooled only for a couple (same relation, example 12); other supporters' share (§33a Abs. 1 S. 7);
  then the Opfergrenze on the owner's verfügbares Nettoeinkommen (from the owner's own wage data or the owner's
  figure: 1 % per full 500 €, ≤ 50 %, −5 points for the spouse and per child, ≤ −25) caps the sum; an unknown net income holds the amount (`pending`, BMF Allgemein Rn. 16/23). Only relatives in the
  direct line of the owner or the spouse qualify (siblings never); Kindergeld, assets > 15,500 € and missing answers
  block or hold the amount (`pending`: the hint shows the potential amount, accept answers 422 `unterhalt_not_ready`).
- **Checklist** (R087 + private to-dos through `tasks/port`, dedupe `tax.unterhalt:<year>:<recipient>:<item>`):
  bilingual Unterhaltserklärung confirmed by the Heimatbehörde, bank proof, Bedürftigkeit documents, the
  Erwerbsobliegenheit proof when a reason was given; ticking an item closes its to-do. Due = the year's filing deadline
  while it lies ahead.
- **Donations** (`tax_donations`, the booking's visibility): known charity names (only organisations that sell
  no services; welfare organisations with care, Kita or Hausnotruf need «Spende» in the purpose), «Spende»/donation in
  the purpose or finance's `donations`/`spende` tag, and other bookings to an IBAN that received one — never a booking
  whose purpose or category shows a bill, a fee, a membership or energy (no Zuwendung, §10b EStG). Only the booking's
  owner can dismiss it. R088 suggests a
  `sa.spende` item (dedupe `transaction:<id>`, synced and pruned like the register's) for bookings not already in the
  purchase register or the return; above 300 € (§50 Abs. 4 S. 1 Nr. 2 EStDV) R089 asks for the Zuwendungsbestätigung
  — satisfied by a documents-module `spende` document of the amount (a household document for a shared account's
  donation, so every member's evaluation sees the same and infers nothing), skipped where R032 handles the purchase — and a to-do is opened (closed when the receipt
  arrives or the owner dismisses the candidate). An account made private or deleted takes its donations and their
  still-suggested R088 items private (or away) in finance's transaction (`tax.DonationDerived`), and the R089 to-do
  with them (`tasks.TransactionDerived`, key `tax.unterhalt:<y>:<transaction>:zuwendungsbestaetigung`); any rule's
  private draft also narrows the caller's still-suggested household item on the next evaluation.
- **Shared-list constraints.** The migration adds `ag.unterhalt` / `Unterhalt` to whatever lists
  `tax_items_category_check` / `tax_findings_form_check` hold at that moment (read with `pg_get_constraintdef`), so it
  commutes with other migrations that extend the lists the same way; a later migration that re-lists the values must
  keep them.

### 9.36 Medical costs: Krankheitskosten, zumutbare Belastung, Pflege-Pauschbetrag
Migration `20261220030000_tax_medical.sql`; code `internal/tax/medical*.go`, `rules_medical.go`, `params_medical.go`,
`texts_medical.go`; rules R090–R094; Anlage `AgB` (Außergewöhnliche Belastungen); item categories `agb.krankheit`
(Krankheitskosten; negative adjustments are reimbursements) and `agb.pflege`. **Medical data is private per person**:
every detection runs in its owner's scope over the owner's **own** data (register lines of their mail, documents and
bookings — another member's line, even on a joint account, never counts; insurer credits on their own accounts; their care
entries and Krankenkasse bonus), every R09x finding and suggestion is private, and other members never see, count or infer
it. Only the owner moves an amount into the joint return.
- **Chain.** The purchase register already joins doctor/pharmacy/dentist/optician invoices from mail, documents and
  bank (finance tag `krankheitskosten`, merchant rules) to their payments; a line classified `agb.krankheit` now maps to
  the item category `agb.krankheit` (`lineItemCategory`), and R090 suggests a pending line as a **private** item (Sync,
  pruned when the line goes); an accepted line's item is private too (`lineItem`). Merchant refunds net through the
  register (`RefundedEUR`, finance stories `refund_of`); a refund a year later is R018's adjustment. The item's person is
  the **payer** (the purchase's owner), not the patient chosen on the line: §26a Abs. 2 S. 1 EStG gives an
  außergewöhnliche Belastung to the spouse who bore it. Only the line's owner decides a medical line (or classifies a
  line as one): another member's accept on a household purchase is `ErrForbidden` (server and UI), else a second private
  item the owner cannot see would reach the joint return through both totals.
- **Reimbursements (R091).** Insurer credits are excluded from the register (`isInsurer`), so `Service.medicalFacts`
  reads the caller's own credits of the year (`Outflows` with inflows, `OwnOnly`) and `isMedicalReimbursement` keeps
  those a health insurer or Beihilfe office paid with a reimbursement word (Erstattung, Leistungsabrechnung, Rezept …) —
  never Krankengeld, Mutterschaftsgeld, Beitragsrückerstattung, Bonus or Wahltarif. A multi-line insurer (HUK-Coburg,
  Debeka, Signal Iduna, DKV, Allianz …) or a short token (TK) needs a health context; other lines of cover (Kfz,
  Hausrat, Haftpflicht, Rechtsschutz, Unfall, Tier), claims (Schaden), retail returns and the insurance register's
  negatives (TK Maxx, DKV Mobility) never count. A credit netted elsewhere is skipped: a member of a register purchase
  (its refund already lowers the line), a finance story's refund (`StoryOf`), a booking on an insurance policy. The
  insurance register in turn leaves medical reimbursements out (`insuranceOutflow`): a PKV Leistungsabrechnung is no
  Beitragsrückerstattung. The adjustment is the payer's (the owner's); a reimbursement on one person and the costs on
  the other still net — under separate assessment the excess passes to the other spouse (`separateCosts`) and the
  owner's per-person private sums carry it likewise. Each becomes a suggested private negative
  `agb.krankheit` adjustment (origin key `refund:<tx>`); confirming nets it, rejecting says it was none. H 33.1–33.4 EStH
  puts a later reimbursement into the costs' year; the app keeps the booking year so a credit never counts twice.
- **Threshold.** `ZumutbareBelastung` is §33 Abs. 3 stepwise (BFH VI R 75/14): bands up to 15,340 / 51,130 € /
  above, without children 4/5/6 % under the Splitting (joint) and 5/6/7 % under the Grundtarif (separate, a single
  person), on the Gesamtbetrag der Einkünfte of the calculation (capital income under the Abgeltungsteuer excluded,
  §2 Abs. 5b; included with the Günstigerprüfung). `Compute` deducts `max(0, costs − zumutbare) + Pflege-Pauschbetrag`
  from the income in both variants (`Variant.AGB`); separately each spouse's own costs (person-less ones half, §26a
  Abs. 2) meet their own threshold — with equal incomes and one spouse's costs the separate assessment can win, and R070
  says so. R090 reports `below` (gap «не хватает X € до порога», X € short of the threshold), `above` (deductible, effect = tax saved),
  `above_if_accepted` (pending lines would cross), and in a year still open for planning `bunch`: last year's costs with
  this year's would have crossed the threshold — pay expensive treatment in one calendar year. Only last year's
  accepted lines count, and only the part lost under its threshold (estimated by this year's: `min(prev, Z)`), so the
  effect is what bunching really gains, not last year's deducted excess again.
- **Joint return (R092, `PUT /tax/years/{y}/medical/share`).** The owner moves their confirmed private Krankheitskosten
  for a person into the joint return as **one household item** (`origin rule:R092`, key
  `medical_total:<owner>:<person>`, description «Krankheitskosten <year> (<name>)», no evidence links); in the owner's
  calculation the private items behind it are left out (`Snapshot.medicalSuperseded`, also in `Shared()` and the sheet),
  the spouse counts the total. Once any total is shared, all of the owner's private Krankheitskosten items give way and
  the persons without a total count by their netted sum (`medicalUnshared`): a reimbursement on one person already
  netted into another's total is not taken off twice. R092 asks to share (`not_shared`) or to update a total that no longer matches (`stale`);
  `share=false` removes it. Nobody else can create it: it is built from the caller's own private items only.
- **Pflege-Pauschbetrag (R093).** `tax_medical_care` (always private): the cared person's name, the highest
  Pflegegrad of the year (or Merkzeichen H), the number of carers and the confirmations «at home (EU/EEA)» and «unpaid»
  (CHECK true), optional Pflegegrad-Bescheid. Its item `agb.pflege` (600 / 1,100 / 1,800 € for PG 2 / 3 / 4–5 or H,
  divided by the carers; none for PG 1; §33b Abs. 6, params in `params_extra.go`) is written with the entry, confirmed,
  private until the owner sets `shared`. A Pflegegrad-like document of the owner without an entry gives a `candidate`
  hint; PG 1 an info. API `POST /tax/years/{y}/care`, `PUT|DELETE /tax/care/{id}`; deleting an entry deletes its item
  (grade and Merkzeichen H cleared first, since H alone gives 1,800 €).
- **Bonus (R094).** `health/port.BonusPayouts` (late-bound `Service.WithBonusPayouts`): a §65a SGB V bonus up to 150 €
  per insured person and Beitragsjahr is no Beitragserstattung (§10 Abs. 2b S. 2, 3 EStG since VZ 2025, before by the
  BMF letters of 16.12.2021/28.12.2023): `within` (no effect) or `excess`, a suggested private `vors.kv_refund` item of
  the excess (reduces the Basis-KV; reject it with the insurer's proof that it reimbursed costs). A flat bonus is no
  reimbursement of particular Krankheitskosten and leaves §33 alone.
- **UI/API.** `GET /tax/years/{y}/medical` (the caller's view: threshold, lines as `PurchaseLine`, reimbursements, persons
  with private/shared totals, care entries and Pflegegrad documents, bonus payouts); web Tax → Medical «Медицина»
  (`TaxMedicalView`), the filling sheet's Anlage AgB lines (Krankheitskosten, Erstattungen, zumutbare Belastung as
  information, Pflege-Pauschbetrag per person), `health.bonus_paid` invalidates the tax queries. The migration rebuilds
  `tax_items_category_check` and `tax_findings_form_check` from their current value lists plus the new values, so
  parallel tracks extending the same lists do not overwrite each other.

### 9.37 Steuerbescheid check, Vorauszahlungen and the Steuerklassen simulator
Migration `20261220040000_tax_notices.sql`; code `internal/tax/bescheid*.go`, `rules_bescheid.go`,
`params_bescheid.go`, `texts_bescheid.go`; web `TaxBescheidView`, `TaxSimulatorView` (tabs «Bescheid», Simulator «Симулятор»).
- **Reading.** Job `tax.notices_refresh` per member in their scope (event handler `tax_notices` on the owner's
  `document.extracted|updated|deleted` and, for an owner with notices, `finance.transaction_imported`, debounced
  2 min; daily fan-out `tax.notices_refresh_all` + on start as the backfill; Check now «Проверить сейчас»
  `POST /tax/notices/refresh`) reads the caller's **own** extracted documents that may be notices
  (`tax.NoticeDocumentSource`: documents' `DeadlineDocuments(own)`, a `tax_notice` or a text naming the
  Einkommensteuer) and parses the transcription deterministically (`ParseNotice`, `BescheidParserVersion`): kind
  (Steuerbescheid / Vorauszahlungsbescheid), year, date, Zusammen-/Einzelveranlagung, Änderungsbescheid, the
  Festsetzung line (ESt/SolZ/KiSt), the Besteuerungsgrundlagen per column (Person A/B), Steuerabzug vom Lohn,
  verbleibende Beträge → Erstattung (+) / Nachzahlung (−), Vorläufigkeitsvermerk (§165 AO), Vorbehalt der
  Nachprüfung (§164 AO), the Erläuterung that says the Finanzamt departed from the return, Finanzamt,
  Steuernummer and the quarterly prepayments it sets (an assessment: only dates after its year). Another member's
  documents are never parsed by the owner's run. `tax_notices` follows the document's visibility
  (`tax.NoticeDerived` in the documents transaction; FK cascade on delete).
- **Deadlines.** Bekanntgabe = notice date + 4 days (§122 Abs. 2 Nr. 1 AO from 2025, + 3 before; moved off weekends
  and Berlin holidays: §108 Abs. 3 AO, BFH IX R 68/98) and Einspruch until Bekanntgabe + 1 month (§355 Abs. 1 AO,
  §§187 f. BGB, moved likewise) — the household region's deadline rules (`region.DeadlineRules`, ADR 0005), the same arithmetic as the documents → tasks appeal
  to-do (§9.16), which stays the generic «check the Bescheid» reminder.
- **Comparison** (`CompareNotice`, pure): the notice against the year's calculation in the **viewer's** scope (the
  same `Compute` the filing sheet shows; joint or separate as the notice says; columns mapped to persons by the
  closest Bruttoarbeitslohn). Root rows: Bruttoarbeitslohn and Werbungskosten per person, Vorsorgeaufwendungen,
  Steuerabzug vom Lohn, §35a; a zvE row only when no root row explains it; the total is ESt + SolZ + KiSt
  (Abgeltungsteuer left out). Tolerance 2 € per row (notices print whole euros), 10 € on the total. Effect of an
  unfavourable income-side row = difference × the couple's marginal rate; of a tax-side row the difference itself.
  With the Festsetzung printed only `tax_higher` carries an Effect (the rows explain it; no double count).
- **Which notices count** (`bescheid_supersede.go`). A case = year + joint, else Steuernummer, else owner. Copies of
  one notice (same case and date: an ELSTER PDF and a scan, or each spouse's copy) fold into one, the viewer's own
  preferred (`distinctAssessments`: R097, settlement matching); an Änderungsbescheid replaces the earlier notice
  of its case (`currentAssessments`: R095, R096, R098's "assessed" check, the Einspruch to-do; the replaced
  notice's open to-do is closed via `tasks/port.Closer`).
- **Einspruch to-do.** For the owner's assessment that departs to the household's disadvantage while the period
  runs: `tasks/port.Creator` with key `tax.einspruch:<document id>`, due the last day, household only when the
  notice is and the owner's view of the year is all household data (`Snapshot.Shared`; the draft prints it), else
  private; it follows its document's visibility and deletion (`tasks.DocumentDerived` covers `tax.einspruch:%`),
  title in the owner's locale, notes = German draft (`EinspruchDraft`: Finanzamt, Steuernummer, Bescheid date,
  §347/§355 AO, each row «erklärt … / angesetzt …», the Erläuterung, AdV §361 AO only with a Nachzahlung).
  `GET /tax/notices/{id}/einspruch` returns the draft for any visible assessment; nothing is ever sent.
- **Bank.** Expected payments (`ExpectedPayments`): the refund from the notice date, the back-payment due one month
  after Bekanntgabe (§36 Abs. 4 EStG), each prepayment 10.3./10.6./10.9./10.12. (§37 Abs. 1, moved off holidays)
  from the newest notice made known by that day (`PrepaymentPlan`); a notice made known later raises quarters
  already due only by one Erhöhungsbetrag due a month after its Bekanntgabe (§37 Abs. 4 Satz 2 EStG), a decrease
  expects nothing. `MatchPayments` against the owner's bookings
  (`finance/port.Bookings`: own + shared accounts): a Finanzamt/Finanzkasse counterparty or the Steuernummer in the
  purpose; exact amount → `matched`, another amount in the window → `differs` (Aufrechnung §226 AO), nothing while
  the bank data reaches past the window → `missing`, else `pending`. Rows in `tax_notice_payments` and links
  `evidence_links` document → transaction (roles `tax_settlement`, `tax_prepayment`) are household only when the
  notice is and the booking is on a shared account; a verdict without a booking is the owner's alone. An account
  made private or deleted takes the owner's rows private / back to pending in the finance transaction
  (`tax.NoticePaymentDerived` in finance's Derived); `finance.account_updated|deleted` queues an immediate rematch
  of every notice owner with a matched row (another member's rows are theirs to rewrite).
- **Rules** R095 (rows `row_worse|row_better`, total `tax_higher|tax_lower|matches`, `deviation_note`), R096
  (`appeal_running|appeal_action`, `provisional`, `review_reserve`), R097 (`refund_received|refund_differs|
  refund_missing|backpay_due|backpay_paid|backpay_differs|backpay_missing`; Säumniszuschlag 1 % per started month on
  the amount rounded down to 50 €, 3 days Schonfrist, §240 AO), R098 (`prepay_missing|prepay_differs|prepay_ok`;
  `reduce`: prepayments exceed the expected tax beyond the withholding by ≥ 400 € → Herabsetzungsantrag §37 Abs. 3
  once the year is over (the wages to date are not projected) and not yet assessed, until the end of the 15th month
  after the year; `increase`; liquidity, so no Effect), R099 (Steuerklassen simulation: `backpay` when the
  current combination leaves ≥ 400 € to pay, unless R071 `iii_v_backpay` already says so from the actual withholding, `refund_large` when it overpays ≥ 1,000 € and another combination
  pays more net). A finding from a private notice, a private payment row or a calculation over private data is
  private (`Draft.Private`); another member evaluates a shared notice in their own scope with their own view.
- **Simulator** (`POST /tax/years/{year}/simulate`, nothing stored; optional what-if gross per person, contributions
  scaled below the BBG): joint vs separate (`Compute`), Günstigerprüfung (§32d Abs. 6: totals with capital income
  under the Abgeltungsteuer and in the tariff), Steuerklassen IV/IV, III/V, V/III, IV/IV-Faktor: annual Lohnsteuer
  approximated as wage − Arbeitnehmer-Pauschbetrag − 36 € − Vorsorgepauschale (RV, 0.96·KV, PV; 2025 at least the
  Mindestvorsorgepauschale 12 % ≤ 1,900/3,000 €; 2026 plus the AV Teilbetrag within 1,900 €) on §32a (III:
  Splitting; V: §39b Abs. 2 S. 7 with W1/W2/W3 2025 13,785/34,240/222,260, 2026 14,071/34,939/222,260, min 14 %),
  Soli with the class-III doubled Freigrenze (§3 Abs. 4 SolZG), Faktor = Y/X truncated to 3 decimals (§39f), and the
  settlement against the assessed tax; Pflichtveranlagung for V/VI or Faktor (§46 Abs. 2 Nr. 3a). Parameters with
  sources in `params_bescheid.go` (verified 2026-11-21).

### 9.38 Reisekosten, Bewerbungskosten, Umzugskosten (trips register)
Part of module `tax` (files `internal/tax/trips*.go`, `params_trips.go`, `rules_trips.go`, `texts_trips.go`,
`http_trips.go`), migration `20261220050000_tax_trips.sql`, API `/api/tax/years/{year}/trips`, `/tax/trips/{id}`,
`/tax/trip-costs[/{id}]`, `/tax/years/{year}/work-claims/{kind}`, `/tax/trip-applications/{id}`, web view Tax → Trips «Поездки»
(`?view=trips`). Law checked 2026-11-21 for VZ 2025 and 2026 (sources in `params_trips.go`, cited on every finding).
- **Everything is the owner's own and private.** `tax_trips`, `tax_trip_costs`, `tax_work_claims` and
  `tax_applications` carry `CHECK (visibility = 'private')` (RLS: the owner only; isolation tests). Detection runs in
  the owner's scope over the owner's own sources: the calendar's business-trip runs (`calendar/port.Trip` now carries
  the marking event's title and location), the owner's mail receipts (`MailPurchases`), documents, own bookings
  (payments and credits), application mails (new `mail/port.ApplicationMail`: a deterministic subject/sender scan of
  the owner's mailbox that returns only email id, day, kind sent/interview and sender domain, never subject, employer
  or text, §9.11), the contracts register's rent contracts and the owner's wage summaries of the year and the year
  before. Other members never read a trip, cost, application or move, and findings R100–R104 are always private.
- **Only the amount reaches the return, by the owner's action.** A claim per year and kind (`trips`, `application`,
  `move`+day) is suggested by the refresh; accepting it makes confirmed `tax_items` (category `wk.other`, origin
  `rule:R100`/`R103`/`R104`, no evidence links), kept in step on every change (`syncTripItems`; a rejected item stays
  the owner's decision; dismissing or excluding removes the amounts). Items are private unless the owner switches on
  «В общую декларацию» (Into the joint return; `share`): then household, so the joint return counts them and the
  spouse sees the Anlage N lines and amounts only. A shared Bewerbungskosten item is labelled «Weitere Werbungskosten» (never "Bewerbung")
  and carries origin `rule:R100`, never `R103`. Register items need no receipt (R005 skips them: Pauschalen, and the
  receipts stay in the private register).
- **Reisekosten** (§9 Abs. 1 S. 3 Nr. 4a, 5a, Abs. 4a EStG; BMF 25.11.2020): 14 € per one-day trip over 8 h and per
  day of arrival/departure, 28 € per 24-h day; abroad the BMF country/city table of the year (BMF 02.12.2024 for 2025,
  05.12.2025 for 2026, every row checked against a second official copy; an unlisted place takes Luxembourg's rates);
  Kürzung 20 %/40 % of the place's 24-h rate per employer-provided meal, per day and never below 0; three-month limit
  per destination with a four-week restart (not on 1 January: the year before's trips carry it over), starting
  only in the first calendar week with ≥ 3 days there (Rz. 55); one allowance per day when trips overlap (an
  accepted trip keeps the day, then a business trip, then the higher rate; BMF 05.12.2025 p. 2); each day counts
  in its own year at that year's rates and each cost in the year it was paid (§11 Abs. 2 EStG): a register year
  also reads the other years' trips with a day or a payment in it; the calendar's cut at 31.12 is joined back
  (`port.Trip.Continues`); Fahrtkosten = tickets + 0.30 €/km
  own car (§5 Abs. 2 BRKG); Übernachtung = actual bills, a bill with breakfast in one price cut by 20 % of the 24-h
  rate per breakfast the owner paid with the room (Rz. 118; a morning the employer provided is cut from the
  allowance only); tax-free employer reimbursements (§3 Nr. 16) typed by the owner or taken from linked
  credits («Reisekosten/Spesen»; `TripCalc.ReimbSplit`: the typed Kz 420/490 split as given; a total equal within
  0.01 € to the trip's Verpflegungspauschalen, before or after the Kürzung, all meals (Kz 490); any other total
  travel first, flagged `assumed` so R101 reports `credits_assumed`), each capped at what it reimburses. Payslip §3 Nr. 16 lines are not
  parsed yet (manual entry; R101 asks). Costs: carriers/hotels/parking matched by date (tickets and hotels bought up to
  60 days ahead only when they name the destination; pension funds, insurers, food delivery never), a booking equal
  to a receipt within a week counts once, as do a mail and the document made from its attachment and two mails of
  one merchant and amount within a day; a payment the purchase register holds as Werbungskosten, as a §35a cost or
  as Krankheitskosten (an item's payment key before `#` in the families wk / 35a / agb, or any member of a purchase
  with such a line not rejected/private, R013/R040/R090 suggestions included) is skipped — a removal firm on a §35a
  line or a taxi on a Krankheitskosten line is not a trips cost as well (§35a Abs. 5 S. 1, §33 Abs. 2 S. 2 EStG;
  integration of §9.34–§9.38); an excluded source is never offered again.
- **Anlage N lines** (2025 form, checked): Fahrt-/Übernachtungs-/Reisenebenkosten (Z. 66–68), Kz 410, 420, 470/471/472
  (days = item amount ÷ the day rate), 473, 474, 490; trips items leave «weitere Werbungskosten» (Kz 380), where the
  Bewerbungs- and Umzugskosten items go. R065 (calendar-only meal estimate) stays silent once a register exists.
- **Bewerbungskosten**: application mails × 2.50 € (FG Köln 7 K 932/03, administrative practice, marked unverified) +
  own costs; the owner may type the count and rate; interview trips are trips of kind `interview`. The mail scan
  (`internal/mail/applications.go`) never counts a tenancy application (housing words in the subject, a letting
  portal or landlord as the sender), a reply or forward in a thread (`Re:`/`AW:`/`WG:`/`Fwd:` — the thread's first mail
  counts), or one portal's identical subject again within 31 days. A refresh whose mail scan ran drops the stored rows it no longer
  finds, except those the person excluded or brought back by hand (`user_set`).
- **Umzugskosten** (R 9.9 LStR, §10 BUKG): a rent contract starting in the year next to one ending (≤ 3 months) within
  six months of a new employer's first wages suggests a move; Pauschale 964 € + 643 € per further person moving along
  (BMF 28.12.2023, from 1.3.2024; no later letter found, 2026 moves marked "to verify"), persons default to the household
  members, plus removal invoices (±45 days) and own costs. Moves can be added by hand.
- **Jobs**: `tax.trips_refresh` (per owner and year, advisory lock) is queued with the purchase register's refresh
  (bank/mail/document events, nightly members) and by Check now «Проверить сейчас»; a failing source only adds, never prunes;
  suggested calendar trips the calendar no longer has are removed, decided ones stay. Changes queue the year's
  evaluation.

### 9.39 Emergency binder («Папка на случай ЧП», Notfallordner)
Module `emergency`, migration `20261228010000_emergency.sql`, API `/api/emergency/*`, web module `emergency`
(`/emergency`, Emergency binder «Папка ЧП»).
- **Strict opt-in per item.** Candidates are read in the caller's scope through consumer-owned `emergency.Source`
  adapters (`server/wire_emergency.go`): finance accounts (bank, IBAN's last four, kind, currency — no balance,
  login, connection or consent), invest brokers (broker, account number), subscriptions/contracts (category → section
  insurance / housing (rent) / contracts / subscriptions; contract and customer number, the company's address, amount
  and cadence, term, notice, next cancellation day, Kündigung effective — never the subscription's notes or the
  receipts' product names), open receivables (Kaution under housing, the rest under claims), employers and the
  Deutsche Rentenversicherung from the caller's **own** canonical payslips (last month paid, bAV yes/no; no salary),
  the Krankenkasse from the caller's health profile (name, Krankenversichertennummer), and documents of the types
  insurance / contract / tax_notice / bank_letter / other / untyped by title, issuer and date — **mail-sourced documents
  are never offered** (§9.11; filtered by source in the query and paged, so mail never crowds out an old
  uploaded policy). Also (`wire_emergency_cross.go`, each over that module's own page in
  the caller's scope): **permits** (§9.40) — confirmed identity documents and residence titles (kind, the number's
  tail, issue day, valid-until; the holder's name in the title; never notes, the source document, a proposal or the
  eID PIN letter; another member only gets a shared one, prefix `permit:`), **pension** (§9.43) — the DRV dated by the
  newest confirmed letter (a letter in review, maybe another member's, does not count; it wins over the payslip entry)
  and each bAV/Riester/Rürup/private product not dismissed (provider, kind, expected monthly pension; no
  Entgeltpunkte or contributions), **rent** (§9.41) — running tenancies under housing (landlord and address, IBAN's
  tail, start/end, the confirmed rent in force today; no Mietspiegel values, requests or bank proposals; prefix
  `rent:`). A candidate must be the caller's own row or a household one (a source returning another
  member's private row is dropped). Marking stores a snapshot of an **allowlist of fields** (`emergency/model.go`;
  typed text/date/money/enum/notice, values validated, anything credential-like dropped) in `emergency_items`;
  nothing unmarked is ever stored. Manual entries (contacts — «кому звонить», whom to call —, pension, other) take a fixed set of
  fields. Title, note, location and manual fields that look like a password, PIN, TAN, token, seed phrase or private
  key are refused (422 `secret_like`, `emergency/secret.go`); a pointer to where access is kept («Пароль — в
  1Password», Password — in 1Password; «Zugangsdaten: im Tresor») is allowed, a credential word with a 3+ digit number is not. The `source_key` CHECK has no mail kind.
- **Visibility.** An item is `household` (the other members see it, RLS §9.1) while its owner's dead-man switch is
  off (the default) or has fired; `private` while the switch is armed. Settings are private (`CHECK`): other members
  never learn whether a switch is armed or when the member was last seen. Only the owner edits or removes an item
  (403 for other members, `FOR UPDATE` only after the ownership check because the UPDATE policy hides the row).
- **Dead-man switch** (7–365 days, UI 7/14/30/60/90/180, default off). Presence: the web module's sidebar hook
  (`useNavCount`) posts `POST /emergency/presence` when the app opens and on the person's own interaction (tap, key,
  tab becoming visible), at most every 10 minutes; background refetches never count; the server throttles writes to
  5 minutes. Job `emergency.check` per member (hourly at :17 and on start, fan-out over `users`): refresh the snapshots
  (a failing source keeps them; a vanished own row is `gone`, its last snapshot stays; an item over another
  member's household row (`foreign_source`) is deleted once that row is private again or gone — their data never
  outlives their sharing it; unchanged snapshots publish
  nothing), then the switch — with at least one marked item — a private warning to-do `emergency.deadman_warn:<last
  seen>` min(7, N/2) days before, then at N days the release: items → household, an `emergency_releases` row
  (household), event `emergency.released`, and job `emergency.notice` in **every other member's** scope that gives
  them a to-do («<owner>: открыта папка на случай ЧП», <owner>: the emergency binder is open; tasks port, so notify pushes it and the ICS feeds carry it). Texts name
  people and days only. The owner's next presence relocks: items private, release `ended_at`, `emergency.relocked`,
  the other members' to-dos closed, the warning closed and a private to-do telling the owner the binder was open. Mail and
  unmarked items are never revealed by any of this.
- **Yearly review.** With marked items, a to-do `emergency.review:<due>` opens 14 days before a year after the last
  review (or the first marked item); a cycle more than 11 months overdue rolls to the next year. `POST
  /emergency/review` refreshes the snapshots, records the day and closes it.
- **The binder.** `GET /emergency/binder.html?lang=ru|en|de&whose=all|mine|partner[&download=true]`: self-contained
  printable HTML (no script, image or external resource; own CSP `default-src 'none'; style-src 'unsafe-inline'`),
  printed to PDF from the browser (as the Kündigung letter, §9.20) or downloaded for offline keeping. German is there
  for helpers, banks and the Nachlassgericht. Sections in order: whom to call (with 112 / 110 / 116 117), «first steps»
  with sources, accounts, brokers, insurances, health, pension, employers, home, contracts, subscriptions, claims,
  documents with the location of each original, other; flags for gone rows and snapshots older than 45 days. First
  steps (verified on gesetze-im-internet.de, Nov 2026): § 1358 Abs. 1, 3 BGB (spouse decides on medical treatment and
  treatment/hospital contracts up to six months, not on finances; not when living apart or with a Vollmacht/Betreuer), § 28 PStG (report a death by the third working day), § 2353 BGB (Erbschein; a Vollmacht
  über den Tod hinaus or an Oder-Konto avoids the wait), § 1944 BGB (Ausschlagung six weeks, six months abroad),
  §§ 563, 563a BGB (the spouse enters the lease, may decline / terminate within a month), §§ 46, 67 Nr. 5–6, 99 Abs. 2
  SGB VI (Witwenrente, Sterbevierteljahr, at most twelve months back), § 31 Abs. 1 Satz 1 Nr. 2 AufenthG (a permit
  derived from the deceased spouse becomes an own right for a year if the deceased held an Aufenthaltserlaubnis —
  a Blue Card counts, § 4 Abs. 1 Satz 3 —, Niederlassungserlaubnis or Daueraufenthalt-EU; stated conditionally), § 32a Abs. 6 Satz 1 Nr. 1 EStG (Witwensplitting the year after).

### 9.40 Identity documents and residence permits («Документы и ВНЖ»)
Module `permits` (`internal/permits`; the name `identity` is the auth module), migration
`20261228020000_permits_permits.sql`, API `/api/permits/*` (overview, holders, documents + status / visibility, trips,
check), web module `permits` (IDs & permits «Документы и ВНЖ», `/permits`). Law checked 2026-11-21 on gesetze-im-internet.de and
berlin.de (sources in `http.go`, shown on the page).
- **Private per member.** `permit_holders` (the people whose papers the member keeps — themself, `is_self`, plus
  e.g. another member's or a child's documents the member scanned) and `permit_trips` are `CHECK (visibility = 'private')`.
  `permit_documents` are private until the owner shares **one item** (`POST …/visibility`, confirmed items only;
  dismissing makes it private again); other members then see it read-only with the holder's name copied on the row
  (`holder_name`) but without holder id, notes or source document. Only the last 4 characters of a number are kept.
  To-dos are always the owner's private to-dos (tasks/port, `Visibility = private`), so notify/ICS pick them up for
  the owner only.
- **Sources.** Proposals from the member's **own** extracted documents (new read `documents.Service.IdentityDocuments`,
  adapter `permitDocuments`): `parse.go` reads only labelled fields — eAT «ART DES TITELS», «KARTE GÜLTIG BIS» (card),
  «TITEL GÜLTIG BIS» / «TITEL UNBEFRISTET» (title; an NE/Daueraufenthalt is unlimited), «ANMERKUNGEN» (legal basis),
  «AUSSTELLUNGSDATUM»; passport «Date of expiry / Date of issue», MRZ country; eGK «9. Ablaufdatum»; EU licence 4a/4b;
  LEA «Bestätigung des erlaubten Aufenthalts / Fiktionsbescheinigung … bis zum … gültig»; the eAT PIN letter.
  Each reading carries the name its segment gives (eAT, eGK, passport name fields; MRZ or salutation when the
  document names one person); copies of one card in several scans merge (`Merge`: same dates, same person or no
  name; key = sha256 of kind, name tokens, dates). The member assigns a proposal once (existing person, «me», or a
  new person); the read name becomes an alias and the other open proposals with it follow. Trips abroad from the
  member's calendar (adapter `permitCalendar`; six years back and one ahead, read in pieces of three years because
  `calendar.Service.Events` refuses longer ranges): journeys out of Germany («Flight to X» at a German location, «A → B»,
  «Flug A nach B», trains/buses) open a trip, the next journey back closes it, leaving again closes an open trip
  without a return (the member adds it); hotel stays abroad no trip covers are trips; route-planner entries
  («Travel to …», «Take transit …») are ignored. A trip without a return date that started more than 14 days ago is
  saved only with `still_abroad: true` (the UI asks), so a calendar trip whose return was not found is not
  confirmed as a months-long stay by one tap. Proposals count only once confirmed; a dismissed one is never
  proposed again. Pension months: `payroll/port.KVContributions` months with an RV contribution (own payslips; the
  member's own entry only) plus months typed from the DRV Versicherungsverlauf up to a month (`rv_manual_through`).
- **To-dos** (job `permits.check` per member: on `document.extracted`, `calendar.synced`, `payroll.payslip_imported`
  debounced a minute, daily 07:55 and on start, «check now», after every edit; the key last made is stored on the
  row and closed when no longer due — superseded, deleted, dismissed, date changed): passport/ID card due 6 months
  before expiry (§56 Abs. 1 Nr. 1 AufenthV, entry rules abroad), a temporary residence title or
  Fiktionsbescheinigung 8 weeks before the title ends (berlin.de: extension from 8 weeks before, appointment 4–6 weeks
  before; §81 Abs. 4/5 AufenthG), an NE/Daueraufenthalt **card** 8 weeks before the card ends (the title has no end),
  driving licence 3 months (§24a FeV, 15 years), Gesundheitskarte 4 weeks; each made 60 days before it is due, an
  ended item still listed for a year (due today). A newer document of the same person and group supersedes
  (residence titles are one group; an NE supersedes any temporary title). `permits.ne:<person>:<track>` 8 weeks
  before the Niederlassungserlaubnis months are reached (closed once an NE is recorded);
  `permits.absence:<trip>:<day>` when a confirmed stay is going on and nears, or is planned beyond, six months;
  `permits.review:<batch>` while proposals wait — one key per batch, kept while any proposal is open (deciding one
  does not make a new to-do and notification) and closed when none is left.
- **Readiness** (`readiness.go`, pure): current title (settled first, else longest valid, else last ended).
  NE: Blue Card → §18c Abs. 2 (27 months with A1, 21 with B1; months since the first Blue Card or the typed date;
  contribution months for the period), §18a/18b/18d title → §18c Abs. 1 (36/36, B1), otherwise §9 Abs. 2 (60/60,
  B1; §9 Abs. 3 — one spouse's contributions — shown as a note); a Fiktionsbescheinigung keeps the track of the
  title before it; checks also «Leben in Deutschland» test and Lebensunterhalt (typed). Einbürgerung (§10 StAG since
  27.06.2024): 5 years from the typed residence start or the first residence title, restarted after a confirmed
  absence over 6 months (§12b Abs. 1; Abs. 2's up-to-3-years credit is a note), B1 (§10 Abs. 4), test (Abs. 5),
  Lebensunterhalt, a qualifying title (settled, Blue Card, or an Aufenthaltserlaubnis not listed in §10 Abs. 1 S. 1 Nr. 2
  StAG: §§ 16a, 16b, 16d, 16e, 16f, 17, 18f, 19, 19b, 19e, 20, 20a, 22, 23a, 24, 25 Abs. 3–5 (a § 25 without the
  paragraph counts as excluded) and 104c). Days abroad (confirmed trips, leaving and return days counted): last 12 months, since the residence start,
  longest, current trip with «back by» = left + the title's re-entry period: 6 months (§51 Abs. 1 Nr. 7), 12 for a
  Blue Card or the §§30/32/33/36 family title of a Blue Card holder's family (another person of the member holding a
  Blue Card in force, §51 Abs. 10) and for Daueraufenthalt-EU (§51 Abs. 9 Nr. 3).

### 9.41 Rent («Аренда»: Mieterhöhung, Mietpreisbremse, Nebenkosten)
Module `rent`, migration `20261228030000_rent_rent.sql`, API `/api/rent/*`, web module `rent` (`/rent`). Legal facts
checked 2026-11-21 on gesetze-im-internet.de and berlin.de; dated parameters live in the DE pack (`packs/de/regimes/rent`).
These are hints for the household, not legal advice (the page says so and points to a Mieterverein).
- **Rows.** `rent_leases` (the tenancy; household by default, any member edits a shared one, only the owner
  deletes, shares or unshares it — unsharing is refused, 409, while another member has entries on it), `rent_steps` (the
  net cold rent from a day on, kind `start|558|557a|557b|559|560|agreement|other`), `rent_requests` (the landlord's
  letter and the household's decision), `rent_statements` (Nebenkosten cost lines). Steps and requests carry the
  tenancy's visibility. The contract (`contract_id`, subscriptions) is an id only; the Mietvertrag document an FK.
- **§558 check** (`legal.go`, pure, computed on read): Sperrfrist — a request within a year of the last increase
  (§§559–560 left out) or within the tenancy's first year is void (§558 Abs. 1 Satz 2; BGH RE VIII ARZ 2/93); the rent must be unchanged 15 months on the day
  the new rent is owed, which is the start of the third calendar month after the Zugang at the earliest (§558b
  Abs. 1); Zustimmungsfrist = end of the second calendar month after the Zugang (§558b Abs. 2), the landlord's
  lawsuit within three further months, §561 notice until the same day; Kappungsgrenze = the rent three years
  before the owed day × 1.15 in Berlin (Kappungsgrenzen-Verordnung 14.03.2023, in force 11.05.2023–10.05.2028;
  periods back to 19.05.2013), 1.20 elsewhere, plus §559 increases in the window; comparative rent = the person's
  own Spanneneinordnung, else the field's mean × m², and the field's upper value. «Allowed» = the request cut to
  every known limit (never below the current rent) — the partial-consent figure. §558 is excluded on Index and
  Staffel tenancies (§557b Abs. 2, §557a Abs. 2). Index declarations (§557b): rent × VPI new / old, a year since
  the last change, owed from the month after next after the Zugang. Staffel steps less than a year apart are
  flagged. The Mietspiegel values are what the person typed (edition, field, lower/mean/upper, own value; nothing
  scraped).
- **§556d hint**: Berlin tenancies starting 01.06.2015–31.12.2029 (Mietenbegrenzungsverordnungen 2015, 2020,
  2025 and ABl. 2025 Nr. 48 from 01.01.2026), unless new build after 01.10.2014 / first letting after a
  comprehensive modernisation (§556f): cap = comparative rent at the start × m² × 1.10, or the previous tenant's
  rent when higher (§556e). Over the cap: a to-do «Rüge до …» (Rüge by …) due on the last day of the 30 months after the start (§556g Abs. 2; §§187 Abs. 2, 188 Abs. 2: start
  01.06.2024 → 30.11.2026) and the Rüge
  letter with the §556g Abs. 3 Auskunft request.
- **Bank and contracts** (run `rent.check` per member in their scope: events `finance.transaction_imported|
  transaction_categorized`, `subscription.updated`, `document.extracted|updated` debounced 2 min; a person's change
  to a shared rent row queues every member's run; daily 08:15 and on start; «check now»): a rent contract of the
  contracts register (read only, `rentContracts` over `subscriptions.Contracts`) no tenancy carries becomes a
  proposed tenancy (`contract:<id>`, the contract's visibility); the landlord's IBAN is filled from the rent series
  (`housing.rent` debits by IBAN, rent month = booking + 7 days) whose payee shares a distinctive word with the
  landlord, else the only open series for the only tenancy without one — never a series with a private booking into a
  shared tenancy; an active series of ≥ 3 months no tenancy claims becomes a proposed tenancy (`iban:<IBAN>`, private
  unless every booking is shared). Each level change that holds two months is a proposed step (gross amount, kind
  unknown; household only when the tenancy is and every booking is shared); the person names it (§558, §560 keeps the
  net rent, …). A rise within the last year asks «Аренда выросла: что это было?» (Rent went up: what was it?). Dismissed proposals stay as
  tombstones.
- **Nebenkosten**: `rentStatements` (cmd) joins the caller's own statement documents (documents, text) with what tax's
  §9.34 parser read (period, balance, advances, the entered Zugang; read only). The cost lines are read by BetrKV
  category (`costs.go`: the last amount of a line naming a category; totals, advances and the balance skipped);
  heating «by area / lump sum» vs «by consumption» is read from the text. A person's lines and heating facts are kept
  by later reads; the visibility follows the document (`rent.DocumentDerived`). Per category €/m²/month against the
  Berliner Betriebskostenübersicht 2026 (statements of 2024, mean and the upper value of the 4/5 range) or the DMB
  Betriebskostenspiegel (18.12.2025, statements of 2024); flags `high`, `above_avg`, `not_allowed` (Verwaltung,
  Instandhaltung: §1 Abs. 2 BetrKV), `cable_after` (§2 Nr. 15 BetrKV: only antenna lines naming cable TV user fees / broadband basic fees after 30.06.2024;
  electricity, checks and the fibre §72 TKG Bereitstellungsentgelt (Nr. 15 a–c) stay chargeable). §12 Abs. 1
  HeizkostenV: 15 % of heating + hot water when not billed by consumption; 3 % without remotely readable meters
  (only meters installed from 01.12.2021 before 2027) or without the §6a information. To-do «Heizkosten: вычесть …» (Heizkosten: deduct …)
  due on the objection deadline (Zugang + 12 months, §556 Abs. 3 Satz 5; dedupe key with
  `tasks/port.FollowDocumentPrefix` for a document's statement). The objection letter lists the cut, the
  non-allowable and cable positions and asks for the receipts.
- **One run per household at a time**: `Check` takes `pg_advisory_xact_lock('rent.check:<household>')` first, so the
  members' simultaneous runs do not each propose the same shared tenancy, steps and to-dos (the source-key indexes are
  per owner).
- **To-dos** through the tasks port, made and closed only in the row owner's run (dedupe per owner):
  `rent.reply:<request>` (due the Zustimmungsfrist; closed on a decision), `rent.mpb:<lease>`, `rent.step:<step>`,
  the heating one. An agreed or partly agreed request is a confirmed step from the owed day (`source request`,
  removed when the decision changes or the request is deleted).
- **Letters** (German, nothing stored or sent; explanation in the reader's locale): consent, partial consent,
  refusal (with the reasons), index objection, Rüge, Einwendungen gegen die Betriebskostenabrechnung. Every tenant
  signs; sent so that receipt can be proven.
- **Sources**: §§556, 556d–556g, 557a, 557b, 558, 558b, 561 BGB; §§1, 2 BetrKV; §§5, 6a, 12 HeizkostenV
  (gesetze-im-internet.de); Kappungsgrenzen-Verordnung Berlin (GVBl. 2023, berlin.de press release 14.03.2023);
  Mietenbegrenzungsverordnung Berlin (ABl. 2025 Nr. 48); Berliner Mietspiegel 2026 (qualified, §558d);
  Berliner Betriebskostenübersicht 2026 (berlin.de/sen/wohnen); DMB press release 18.12.2025.

### 9.42 Mahnungen / Inkasso («Mahnungen»; vzbv: Inkasso complaints +62 % in H1 2026)
Module `dunning`, migration `20261228040000_dunning.sql`, API `/api/dunning/*`, web module `dunning` (`/dunning`).
Law checked 2026-11-21 on gesetze-im-internet.de (sources in `internal/dunning/legal.go`, cited on every finding).
- **Private, per owner.** `dunning_letters` is `CHECK (visibility = 'private')` (RLS: the owner only, isolation
  test): a letter read from mail is mail-derived (§9.11) and a debt is nobody else's; no sharing, no
  `SetVisibility`. Links `dunning_letter → document|mail_extraction` (role `invoice`), `→ subscription`
  (`contract`), `→ transaction` (`payment`) live in `evidence_links`, always private. Event `dunning.updated`
  (private, ids only). Nothing is ever sent: reply letters are built on request and printed by the owner.
- **Sources** (job `dunning.check` per member in their scope: `document.extracted|updated|deleted`,
  `mail.email_classified`, `mail.google_disconnected`, `finance.transaction_imported`, `subscription.updated`
  debounced 2 min; daily 08:10 and on start; Check now «Проверить сейчас»): the caller's **own** extracted documents
  (`documents.Service.DunningDocuments`, keyword preselection) and own mailbox (new `mail/port.DunningMail`: subject
  or body head names a Mahnung/Inkasso/Mahnbescheid, no newsletters/offers, not the owner's sent mail; subject and
  body head reach only the owner's private rows; a mail whose PDF attachment was read as a document is skipped).
  The pure reader (`parse.go`, no LLM) classifies the stage (Zahlungserinnerung, n. Mahnung, Inkasso, lawyer,
  Mahnbescheid/Vollstreckungsbescheid only with the court form's «Antragsgegner» + court — a threat is no order)
  and reads creditor/collector, Aktenzeichen, invoice and customer numbers, IBAN, letter/claim/due/pay-by dates,
  principal, Mahngebühren, Inkassokosten (Geschäftsgebühr + Pauschale + VAT lines; a «davon» line is not added),
  interest and rate, the 40 € Pauschale, and public creditors (Finanzamt, Beitragsservice, Kassen, Zoll: AO /
  Verwaltungsvollstreckung — no BGB/RVG checks). A letter the owner corrected (`facts_manual`) keeps the owner's
  figures; a dismissed one is a tombstone; one whose source is gone leaves while untouched (a failing source
  never prunes). Letters can be typed by hand.
- **Linking** (`match.go`): the original invoice among the owner's receipt-matching sources (invoice documents,
  mail invoices/receipts/orders) — a shared invoice number, else name + principal or customer number + amount,
  dated before the letter, a tie links nothing; the contract by a contract/customer number (whole token), else a
  unique distinctive creditor name; the payment = the booking finance's receipt matching linked to that invoice
  (§9.18), else an own or shared debit of the principal / invoice total / letter total to the creditor or
  collector (reference or IBAN, else the name — the name alone only within 180 days of the letter), unique best
  only, never before the claim arose (invoice day, else 45 days before the due day); the owner may pick one
  (`PUT …/payment`, kept). Paid on/before the letter's day ⇒ finding `paid_before` (reply «bereits bezahlt»);
  after it ⇒ status `paid` set by the run (`status_auto`, undone when the booking goes) only for a sure payment
  (owner's pick, receipt matching, reference/IBAN, or the letter's total incl. fees) — a name + principal match
  may be next month's bill. Letters of one claim (shared reference, invoice,
  or creditor + principal within 18 months) form a case; only the newest open letter has a to-do.
- **Quality on real mailboxes** (migration `20261229050000_dunning_stale.sql`; without it a first run over several
  years of mail leaves nearly every letter open, most of them years old). Payments: amounts are the principal / invoice total / letter total and the
  principal or invoice **± the letter's fees** (Mahngebühren, interest, other costs; such an amount is sure); a
  name-only match counts from the claim's day to 60 days after the letter; same-score candidates within 7 days are
  one payment twice (a duplicate, a retried debit: the earliest), wider ties still pick nothing. A
  **Zahlungserinnerung** is paid by the debit to the creditor (reference, IBAN or name; whatever the amount when it
  names none) from 3 days before to 60 days after it (`reminder_debit`: a direct-debit merchant's «payment reminder»
  often only reports a failed or pending debit). **Instalments** (`instalments`, `payment_count`): debits whose purpose names the
  letter's or invoice's reference (never a customer number), any amount, paid the claim once they add up to it or
  the plan ended (only when the claim's amount is unknown: ≥ 3, the last smaller than the one before, 45 days without another; short of a known claim is no payment) — a factoring house's
  (Abrechnungsgesellschaft) Ratenzahlung to its own bank name. `payment_basis` records how a payment was found.
  Cases also join letters of one creditor within 90 days whose amounts, invoice numbers and file numbers do
  not differ from any letter of the case (no chaining of two claims through an amountless letter) (an amountless reminder mail and the 1. Mahnung five days later). The case timeline (`case_steps`:
  stage, day, status, total, sender) is shown as one card per claim; the Cases «Дела» toggle stays per letter.
- **Statuses the run sets** (`settle.go`, pure, every run; never over the owner's status): `paid` for a sure
  payment after the letter, a reminder debit or finished instalments, or a sure payment that crossed a
  reminder/Mahnung when the creditor stayed silent 60 days; a case whose newest letter is paid is paid as a whole, except earlier letters of another amount that share no
  reference or invoice with it (a month's debit after an amountless reminder does not pay an older Mahnung).
  `stale` («Архив / устарело», Archive / stale; `stale_reason`) when not paid and not a court order (title: 30 years) or public
  creditor: `time_barred` — the letter's or its case's newest letter's Verjährung finding, once the creditor has
  been silent 90 days (a fresh Inkasso letter about a barred claim stays open: the Einrede must be raised) — or
  `quiet` — 12 months since the newest letter of its case or from its creditor about what may be the same claim (a letter about another amount or number does not count, nor reopen it). Undone by the run when the reason
  goes (a newer letter, a booking found or removed; reopened letters get a new to-do). The owner may archive by
  hand (`archive`, reason `manual`) or reopen: `keep_open` — the run then never closes it by itself. Stale letters
  have no to-do, are left out of the open counts and are listed under `?status=stale` (summary `stale`: cases),
  shown collapsed under the open list and loaded when opened.
- **Checks** (`checks.go`, on read): Verjährung 31.12. of claim year + 3 (§§ 195, 199 Abs. 1 BGB; the claim day
  is the later of the invoice's and the due day, never the contract date § 13a RDG letters name), judged on today
  (§ 214 Einrede can be raised now) unless a Mahnbescheid of the case was served before the end (§ 204 Abs. 1
  Nr. 3 BGB); § 212 Neubeginn warned when it ends within 6 months; also on a Mahnbescheid — the court does not check);
  Inkassokosten vs § 13e RDG / Nr. 2300, 7002 VV RVG on the principal (RVG 2025 from 1.6.2025: 51.50 € to 500 €,
  § 13 Abs. 2: 31.50 € to 50 €; RVG 2021 before: 49 € / 30 €): above 1.3 + Pauschale + 19 % VAT ⇒
  `collection_over_max`, above 0.9 ⇒ `collection_high`, the 0.5 figure when paid on the first request;
  § 13f RDG lawyer after Inkasso; Mahngebühren on the first (verzugsbegründende) Mahnung, or above 3 € a letter
  (LG Erfurt 3 O 489/21, vzbv); § 288 Abs. 5 BGB 40 € against a consumer; interest above Basiszinssatz + 5
  (Bundesbank table, a row each January/July); § 13a RDG information missing; no invoice/contract/payment found
  (`unknown_claim`, vzbv + Inkasso-Check); Verzug not shown. Court: Widerspruch (§ 692 Abs. 1 Nr. 3, § 694 ZPO) /
  Einspruch (§ 700 Abs. 1, § 339 Abs. 1 ZPO) two weeks from service, off weekends/Berlin holidays; the service day
  is the one the owner typed (`received_manual`: set only when the owner changes `received_on`; correcting other
  facts keeps it off), else the order's own date (a scan's filing day could be too late). Replies to a court
  order are addressed to the Mahngericht (§ 694 Abs. 1 ZPO).
- **To-dos** through the tasks port (notify pushes them, ICS feeds carry them; private): «Mahnung/Inkasso … от X:
  проверить и ответить до D» (… from X: check and reply by D) or «Mahnbescheid: Widerspruch до D» (… by D), due on the court deadline, the letter's pay-by
  day or 14 days after the letter; notes list the main findings, never mail text. Dedupe
  `dunning.letter:<id>:<seq>` (`task_key`/`task_due`/`task_seq` on the row): a new key whenever the deadline
  moves or the letter is reopened (the tasks port only creates and closes), the old one closed; closed when the
  letter is paid/disputed/resolved/dismissed/removed or a newer letter of the case arrives. A letter without a to-do whose
  deadline passed more than 60 days ago gets none (the first run reads three years of mail: no wave of overdue
  pushes); it stays in the list as open.
- **Replies** (`POST /dunning/{id}/reply`, German, not stored): `paid` (§ 362 BGB, with the payment found),
  `time_barred` (Einrede, §§ 195, 199, 214, no acknowledgement), `disputed` (bestritten; § 13a Abs. 1/2 RDG
  information for Inkasso; objection to a credit-bureau report), `fees` (principal accepted, excess costs disputed
  per finding); on a court order the text is the cover letter of the Widerspruch/Einspruch. UI: ru/en, mobile,
  print/PDF and copy; sender remembered in the browser only.

### 9.43 Pension («Пенсия»: DRV Renteninformation, Kontenklärung, Rentenlücke)
Module `pension`, migration `20261228050000_pension_pension.sql`, API `/api/pension/*`, web module `pension`
(`/pension`). Every table (`pension_profiles`, `pension_statements`, `pension_periods`, `pension_products`) is
`CHECK (visibility = 'private')`: each member's pension is theirs alone, no `SetVisibility`, events `pension.updated`
private, to-dos private. `pension/port.Contributions` gives other modules the caller's own contribution months
(e.g. a future residence-permit check, §9 Abs. 2 Nr. 3 / §18c AufenthG: 60 / 36 / 27 or 21 months).
- **Statements.** The run reads the caller's **own** extracted documents whose title or transcription head names a
  Renteninformation, Rentenauskunft or Versicherungsverlauf (`documents.Service.PensionDocuments`, cmd adapter) with a
  deterministic parser (`parse.go`, no LLM): «bereits erreichte Rentenanwartschaft», the projection «wie im
  Durchschnitt der letzten fünf Kalenderjahre», the volle Erwerbsminderungsrente, «Summe der Entgeltpunkte», the
  Regelaltersgrenze, the Versicherungsnummer's birth date (hint only, never stored as such elsewhere), the
  «Beitragszahlungen» table (employee / employer per year) and Verlauf rows `dd.mm.yyyy – dd.mm.yyyy <Art>` classified
  as contribution / child / unemployment / school / illness / credit / foreign / gap. Implausible readings are
  `review`; a person's correction sets `edited` (never re-parsed); `parser_version` re-reads older parses; a statement
  whose document is gone is removed; a document statement is dismissed, a manual one deleted. Contents per §109 Abs. 3
  SGB VI; yearly from the completed 27th year, from 55 every third one is a Rentenauskunft, none once a pension is paid
  / at the Regelaltersgrenze (§109 Abs. 1). A statement whose Versicherungsnummer birth date differs from the profile's
  (else from the one most statements carry) is shown `other_person` / review and stays out of track, gap check and
  projection until the person saves its values or dismisses it (another person's letter uploaded by this member).
- **Track.** Entgeltpunkte per statement (printed, else entitlement ÷ the Rentenwert on the issue day) and the gain
  since the previous statement.
- **Gap check** (`gaps.go`), up to the last month the DRV can know (end of the year before the statement's year; from
  March, else one year earlier — the employer's yearly report is due by 15 February): months inside the newest Verlauf
  no row covers (or rows marked Lücke/ungeklärt), payslip months with an RV contribution (`payroll/port.KVContributions`,
  own canonical payslips) the Verlauf lacks as contribution, a year whose employee contribution in the statement
  differs from the Lohnsteuerbescheinigung line 23a (`payroll/port.Wages`, own certificates, tolerance max(10 €, 2 %)),
  and countries in the profile whose periods count — EU/EEA/CH (Regulation (EC) 883/2004), the UK (TCA protocol), the
  21 Sozialversicherungsabkommen states the DRV lists (AL AU BA BR CL IN IL JP CA XK MA MD ME MK PH RS KR TN TR UY US)
  — until the person marks them reported. China is posting-only; other states have
  no agreement: the page explains the Beitragserstattung (§210 Abs. 1 Nr. 1, Abs. 2 SGB VI: no right to voluntary
  insurance, 24 months after leaving; no Wartezeit condition). A year is compared with line 23a only when every own
  summary of it is fully certified (no payslip-only months, nothing set aside for review).
  The findings' signature drives one private to-do «Kontenklärung» per set (`pension.konten:<seq>`, form V0100 or the
  DRV online service, §149 Abs. 4 SGB VI): a new set closes the previous one, no findings close it. Months of
  contributions (∪ child-raising) show the allgemeine Wartezeit (60, §50 SGB VI).
- **Renteninformation fällig.** With the reminder on: the next statement is expected 12 months after the newest one
  (also from 55; kind Rentenauskunft when none came in the last three years); 45 days past that day (or none at all
  while payslips show RV contributions and the person is 27 or older / of unknown age) a private to-do
  (`pension.info:<YYYY-MM>` / `pension.info:first`), closed once a newer statement is in; status `ended` (no to-do)
  from the profile's pension start, else the Regelaltersrente start. The first-time to-do asks for the
  Versicherungsverlauf while fewer than 60 contribution months are known (the DRV sends the Renteninformation in
  practice only after about five years; §109 itself sets no such condition).
- **Products.** bAV / Riester / Rürup policies of the tax insurance register whose policyholder is the caller (or
  owned without one; `tax.Service.PensionPolicies`, cmd adapter), payroll's Entgeltumwandlung per employer (last 12
  months), and manual ones; the Standmitteilung's expected pension, capital and date are the person's and never
  overwritten; a detected product is dismissed (kept across runs); one gone from its source is removed unless it
  carries the person's values or dismissal (then kept as ended: no further contributions projected). While the
  register holds a not-dismissed bAV, payroll's Entgeltumwandlung is not a product of its own (same contract).
- **Projection** (`projection.go`, today's money): Entgeltpunkte now + future points per year × years to the
  Regelaltersrente (profile date > statement > birth date via §35/§235 SGB VI and §99 Abs. 1: the month after the
  age is reached) × today's aktueller Rentenwert (42.52 € from 1.7.2026, RWBestV 2026). Future points: payroll (≥ 6
  RV months of the last 12: RV ÷ 9.3 % × 12, capped at the BBG, ÷ the year's Durchschnittsentgelt; 2026: 101 400 € /
  51 944 €, SVBezGrV 2026 §§3–4; 2027 draft 106 200 € / 53 452 €), else the statement's own assumption ((projection −
  entitlement) ÷ Rentenwert ÷ years), or manual / none. Net = gross − 12.95 % (KVdR 7.3 % + half the average
  Zusatzbeitrag 2.9 %, PV 3.6 % + 0.6 % childless), before income tax. Products: the Standmitteilung's pension, else
  capital and contributions at 1 % real a year paid out at 3.5 % a year. Target: a monthly amount, or a share (default
  80 %) of the median Auszahlungsbetrag of the last 12 months (`payroll/port.Salary`, own payslips). Rentenlücke =
  target − (net + products). Parameters and assumptions are listed on the page.
- **Jobs.** `pension.check` per member in their scope (event handler on `document.extracted|updated|deleted`,
  `payroll.payslip_imported`, debounced a minute; daily 08:10 fan-out `pension.periodic`, also on start; «check
  now»). Notify pushes the to-dos through `task.created`; the ICS feeds carry them (private: «mine» only).

### 9.44 Documents: versions, paper originals, cases («Дела») and the price history
Migration `20261228060000_documents_versions_cases.sql`; new modules `internal/cases` (API `/api/cases…`, web
`/cases`) and `internal/prices` (API `/api/prices/…`, web `/prices`, no tables); `documents` gains
`versions.go`/`references.go`. Law checked 2026-11-21 on gesetze-im-internet.de (cited in code and UI).
- **Versions.** `documents.supersedes_id` points from the newer paper to the one it replaces (a renewed
  Versicherungsschein, a Mietvertrag Nachtrag, a geänderter Bescheid). A chain stays within one owner (trigger),
  never branches (unique index) or loops (checked), and survives deletion (`SET NULL`). The detection
  (`detectVersions`, run in a savepoint after each extraction of a contract, insurance or tax_notice, and by
  `POST /documents/versions/detect`; bank letters and other papers are linked by hand only) groups the owner's documents by type, folded issuer and a contract,
  policy, customer or Steuernummer (≥ 6 characters with a digit) — never invoice/order numbers — plus, for a
  Bescheid, the tax year and a Vorauszahlungsbescheid (by its title) apart; periodic letters (Rechnung, Mahnung,
  Bescheinigung, Abrechnung, Kündigung, Beitragsanpassung, Schaden-, Erstattungs-, Leistungs-, Mitteilungs- …) are
  never versions; each document gets the latest one dated
  strictly before it (same-day papers are copies or enclosures) and a predecessor goes to its earliest claimant.
  What a person linked or unlinked (`PUT /documents/{id}/supersedes`) locks the document (`versions_locked`).
  `GET /documents/{id}/versions` returns the chain the caller sees (newest first) and, for the owner, candidates;
  the list carries `supersedes_id`/`superseded_by` (both only when that version is visible to the caller — a shared
  paper never names the owner's private predecessor) and `current_only=true` hides replaced versions (UI badges
  «старая версия» / «есть прошлые версии», old version / has earlier versions; viewer card Versions «Версии»). Deadlines of superseded documents still reach the
  to-do sync (follow-up: the tasks module may skip `superseded_by` documents).
- **Paper original.** `documents.original_location` (≤ 200 chars, owner only, `PATCH /documents/{id}`); the viewer
  shows why the original matters for some kinds (no enforcement): handwritten Testament §2247 Abs. 1 BGB, notarial
  will / Erbvertrag §§2232, 2276 Abs. 1 BGB with the Urschrift in official custody §34 BeurkG (keep the
  Hinterlegungsschein), Pass/Aufenthaltstitel
  §48 Abs. 1 AufenthG, Urkunden for the Ausländerbehörde/Einbürgerung §82 Abs. 1 AufenthG / §10 StAG, evidence for
  the Kontenklärung §149 Abs. 4 SGB VI, signed contracts §416 ZPO (a scan is Augenschein only; §371b ZPO gives
  public-document weight only to scans made by an authority).
- **Cases.** `cases` (title, kind general/accident/insurance_claim/tax/residence/naturalisation/pension/dispute/
  move/health, status open/waiting/closed with `closed_on`, reference, notes, opened_on; private or household,
  household co-edited, share/delete owner only; unsharing is refused while another member has shared entries — their
  private ones stay dormant with them) and `case_items` (document, transaction, task, mail_extraction, email or
  note, and `dunning_letter` — a Mahnung of §9.42, resolved by `dunning.Resolver`, always
  private like an email (CHECK), added from the Cases «Дела» toggle on a letter in `/dunning`; ids without FK, §9.7). An item is resolved through `refs.Registry` in the viewer's scope (tasks gained a
  `task` resolver, cases a `case` resolver); it is household only when the case and the record are, an email item is
  always private (CHECK), a record the viewer cannot see is dropped (only its adder sees «unavailable»); the list's
  entry count and last activity are taken from the same filtered items.
  `cases.DocumentDerived` / `cases.TransactionDerived` make the caller's items private when the record is unshared
  and drop them when it is deleted. Suggestions (`GET /cases/suggestions`, computed per caller): documents naming the
  same case reference — Aktenzeichen/Geschäftszeichen (spaced court numbers like «12 C 345/26» end at the first
  ordinary word or date), Schadennummer, Vorgangs-/Fall-/Ticketnummer, Kassenzeichen,
  Steuernummer (grouped per letter year), Rentenversicherungsnummer; read from the transcription head and cached per
  document version — at least two, or one plus a booking whose remittance text or mandate carries it (or an order
  mail with that order ref); a case already holding the reference or a document gets the missing records instead;
  accept (`…/accept`, with the case's visibility) or dismiss (private `case_dismissals`). Other members never get a
  suggestion from the owner's private documents or mail. To-dos: `POST /cases/{id}/tasks` creates a task through
  `tasks/port.Creator` (source `case`, the case's visibility, dedupe per case and title — notify and the ICS feed
  pick it up) and puts it on the timeline. `GET /cases/{id}/steps` suggests steps per kind with due day and law:
  accident §104 Abs. 1 VVG (one week) and Verjährung §195/§199 Abs. 1 BGB (31.12. of year + 3); insurance claim
  §30 Abs. 1 VVG; tax Einspruch §355 Abs. 1 AO with Bekanntgabe on the 4th day §122 Abs. 2 Nr. 1 AO, via
  the household region's appeal against a tax notice (`de:einspruch`) from the date of the newest Bescheid in the case
  (no due day without one or in a region without that appeal; month ends by §188 Abs. 3 BGB, all month steps use the
  rules' `AddMonths`); residence
  §81 Abs. 4 AufenthG (Fiktionswirkung) and §82 Abs. 1 AufenthG; naturalisation §10 Abs. 1 StAG (five years);
  pension §149 Abs. 4 and Abs. 5 SGB VI (six calendar months); move §17 Abs. 1 BMG (two weeks). The viewer's
  Cases «Дела» card lists the cases holding a document and adds it to one (`GET /cases/for-subject`).
- **Price history.** `internal/prices` reads, in the caller's scope, mail receipts/orders/invoices
  (`mail/port.Payables`) and visible receipt/invoice documents with line items (`documents.ItemDocuments`), so
  visibility follows the sources by construction: the owner's unshared mail receipts never reach other members
  (§9.11), shared ones and shared documents do. EUR only, e-invoice net lines are made gross with their rate.
  Lines that are fees, deposits, discounts, totals or tips are left out, and so is everything that is **no
  repeatable product** (`basket.go`, in every group): lines of a carrier, transit operator or place to stay (the
  chain table's travel entries — DB, Flix, Uber, Bolt, Booking.com, airlines, OVpay… — and merchant words «Hotel»,
  «Airlines», «Verkehrsbetriebe»…), tickets and fares («Sparpreis», «ICE 597», «BahnCard», «Fahrkarte», «Pay as you
  go», rides), stays («Doppelzimmer», «2 Nächte», «Übernachtung»), tourist/city taxes («City Tax», «Kurtaxe»,
  «Beherbergungssteuer»), service and booking fees, and any line that carries a date or a date range («…
  04.05.2026», «07-05-2026», «12.06.–14.06.», «Mai 2026»; a train number is a capitalised code without a decimal
  part, so «Lipton Ice 1,5l» stays, and «1.5-2.5kg» or «Marmelade 2024» are no dates) — except a subscription's billing period, which is the same
  service each month. Each is another route, date or night: its «price change» says nothing about prices.
  **One purchase, several sources, counts once** (the earliest sighting): a mail's PDF attachment is skipped; for
  another source naming the same product at the same chain it is the same purchase when it states the same order
  number, or the same day and line total (a mail receipt and its scan), or the same unit price within 7 days (an
  order confirmation, the shipping mail and the invoice) — unless both are till receipts (mail receipts — a shop
  sends one per purchase — or documents of the everyday basket: two shopping trips in one week buy the same milk
  twice) or both state different order numbers (two orders). Two lines
  of one receipt are two purchases. Product key: lower case, umlauts folded,
  counts, pack sizes, prices and codes removed (≤ 6 words); pack sizes give a price per kg/l. A line printed in
  capitals reads in sentence case («BRUSCHETTA SCHIN» → «Bruschetta schin»; abbreviations stay, mixed case is the
  shop's own and stays). **Shops:** the receipt's legal entity collapses to the chain (`shop.go`: «REWE Markt GmbH»,
  «Rewe Markt <Inhaber> oHG» → REWE; «dm-drogerie markt GmbH + Co. KG» → dm); an unknown name keeps its words without
  legal forms, «Markt» and store numbers (its first word alone would merge every bakery). finance and subscriptions
  keep similar tables for bank counterparties, but unexported and modules talk through ports only, so the table is
  this module's own. **Subscriptions and services** (sold by an app store, streaming, software or telecom shop, or
  a line saying «Abo», «Mitgliedschaft», «subscription», «YouTube Premium»…) have no shelf price: group `services`,
  their own basket «Подписки и сервисы» (Subscriptions & services), never in a summary. **Everyday basket** (group `everyday`, what the page
  opens on): lines of a receipt whose payment finance categorised as groceries (`groceries.*`: supermarket,
  drugstore, bakery and market) — read through `finance/port.PaymentCategories` (evidence_links mail_extraction or
  document → transaction, role payment, in the caller's scope: a link the caller cannot see says nothing) —; when
  the payment has no telling category (none, cash, transfers, «other», or `shopping.online`/`shopping.other`, which
  say how it was paid — a marketplace, PayPal — not what it bought), the chain table's grocery, drugstore and
  household chains (REWE, EDEKA, Lidl, ALDI, Penny, Netto, Kaufland, dm, Rossmann, Müller, Flink…). Any other spending
  category, or an unknown shop, is `other` (Other «Прочее»): shown apart, never mixed into the everyday summary. Mail
  extractions carry no merchant kind, so there is no third signal; a product is in the group most of its purchases
  are (ties: everyday). Moving lines aside rather than dropping them keeps a misjudged one findable.
  Per product: purchases, shops, last price, the change against the previous purchase at the same shop (else any;
  per kg/l when both state a size), and the **period change**: the last price against the first purchase in the
  period at the last shop (else the first anywhere — another chain's price says little about this one). `spend` in
  the period, `yearly_spend` (spend × 12 / months of the period) and `impact` = period change × yearly spend (≈ € a
  year the change costs). A price **moved** beyond ±1 % (the web's grey chip agrees). **Summary per group**
  (everyday and other) over its goods bought more than once: how many got dearer / cheaper / held, and, for the
  everyday group only, the **personal inflation**: the spend-weighted median period change of the basket — everyday
  goods bought both in the first and in the last third of the span the receipts cover (from the first repeated purchase in the period to now; the summary's `from`), weighted by what was spent on each in it
  (half of that money went to goods whose price rose at most this much); with fewer than 10 such products
  (`MinBasket`) it is null and the page says «мало данных» (not enough data) with the count — five products made «+10 %» of noise. A median, not a mean, so one misread line (a pack size the receipt omitted: +300 %) cannot carry it; the
  idea follows personal-inflation calculators (Destatis «Persönlicher Inflationsrechner»: one's own spending
  weights) and receipt-app «Preisentwicklung» lists, which lead with what rose most. `GET /prices/products`
  (repeated by default, `q`, `months` ≤ 120; items with their group + `summaries.everyday|other`, the search
  narrows the items, not the summaries), `GET /prices/product?key=` (every purchase). Nothing is stored. **Web:**
  full width of the content area; a basket switch «Повседневные покупки / Прочее / Подписки и сервисы» (Everyday / Other /
  Subscriptions & services; opens on everyday; an empty other or services basket is hidden); for a basket of goods its summary tiles (the inflation
  tile and its one short line only for everyday) and «Подорожали / Подешевели / Все» (Dearer / Cheaper / All; opens on dearer, else cheaper,
  else all; unchanged goods only under All); an order control (by effect on the budget — default for goods, so the
  everyday list leads with the groceries that weigh most on the shopping bill —, by change, by last purchase —
  default for services —, by number of purchases); compact table rows Product · Shop · Last price · Change · Purchases «Товар · Магазин · Последняя цена ·
  Изменение · Покупок» (a signed chip, «≈ +X € a year», «vs. the previous» only when it says something else), stacked on a phone; History opens every
  purchase with a sparkline and each shop's last price, cheapest first («где дешевле», where it is cheaper).

### 9.45 Share bundles with expiry («Поделиться»)
Module `internal/share`, migration `20261229010000_share_bundles.sql`, API `/api/share/*`, public pages `/share/{token}`
(outside `/api`, next to `/ics/`, mounted by `app.publicRoutes`), web module `share` (`/share`, Share «Поделиться»).
Evidence: Paperless-ngx discussions #11358 (consolidated view of shared links), #13333/#11936 (password), #13037
(edit expiry), #11937/#13277 (log of link use), #10706 (destroy after opening / password), Homebox #735 (packs for
insurance/legal); for a household: Wohnungsbewerbung (Schufa, Gehaltsabrechnungen, Ausweis), Steuerberater.
- **Bundle.** A member picks documents they see (`share.Documents` port over `documents.Service` in the caller's scope)
  and optionally summaries (`share.Summaries`: the emergency binder «mine»/«all», §9.39, and a tax year's
  Ausfüllhilfe, `tax.WriteSheetHTML`), at most 40 items. Documents are read **at download time in the creator's
  scope**: a deleted document (FK `SET NULL`) or one another member made private again is no longer delivered and shows
  «больше недоступен» (no longer available); summaries are an HTML snapshot taken at creation (`share_items.snapshot`, ≤ 4 MiB), dropped
  when the bundle ends. Bundles, items and the log are private to the creator (`CHECK visibility = 'private'`); other
  members never learn about them.
- **Mail (§9.11).** A document with source `gmail` may only be added by its mailbox owner (`mail_foreign` 403 for other
  members; the picker shows it disabled) and only when listed in `confirm_mail` (409 `mail_confirm_required`; the UI
  shows a confirmation naming each one); the item stores `mail_confirmed_at`. Delivery re-checks the owner.
- **Link.** 32 random bytes, base64url (43 chars); only the SHA-256 and the last four characters are stored; the URL
  is returned once. The request has no session: the token is looked up on the system path, which may read only
  `(id, owner_id, household_id)` plus the granted `token_hash`, `revoked_at`, `expires_at`; everything else runs in
  the creator's scope. `share.RedactPath` (outside observability, like `notify.RedactFeedPath`) replaces the token
  with `{token}` before logs, metrics and traces see the path. Expiry default 14 days, 1–90, extendable while active;
  revocable; unknown token 404, ended link 410 (logged as `refused`). Pages are self-contained HTML (no script, own
  CSP `default-src 'none'`), `no-store`, `no-referrer`, `noindex`; German by default (en/ru selectable).
  Downloads are form POSTs (`/share/{token}/files/{item}`, `/share/{token}/all.zip`, ≤ 300 MiB), so link scanners
  and previews never fetch a file or inflate the counters. HEAD on the link answers headers only (no lookup, no
  view). At most 2 downloads are read/stamped/zipped at once (in memory); another waits ≤ 20 s, then gets 503
  with `Retry-After`, so parallel requests on a forwarded link cannot exhaust the server's memory.
- **PIN** (optional, 4–32 chars): PBKDF2-SHA256 (210 000 iterations, per-bundle salt). Unlock sets an HttpOnly
  cookie scoped to the link's path: issued time + HMAC keyed with the PIN hash (12 h; a token alone cannot forge it).
  Ten wrong PINs over the bundle's life lock it (`revoke_reason = pin_locked`) and give the creator a to-do.
- **Log and counters.** `share_access_log` (view, download, download_all, pin_failed, locked, refused) with the time,
  the item and the client address cut to /24 (IPv4) or /48 (IPv6) — `CHECK` refuses anything else; no user agent.
  Address = the client address `httpx.ClientIP` resolves (`X-Forwarded-For` only from `TRUSTED_PROXIES`, else the
  peer). Views/downloads per bundle and item; at most
  2000 log rows per bundle. The recipient's page says that access is logged.
- **Watermark** (default on): PDFs get a diagonal translucent «Nur für <Empfänger>, <TT.MM.JJJJ>» on every page
  (pdfcpu, core Helvetica, WinAnsi: Cyrillic transliterated); JPEG/PNG scans are placed on an A4 PDF and stamped; HTML
  summaries get a fixed band. The stored file is untrusted: stamping and image → PDF run in the documents module's
  parse worker (`share.Stamper`, wired to `parsebox.Stamp`/`ImageToPDF`, §9.49) under pdfops' bounds, never in the
  main process. A file that cannot be stamped (encrypted, broken, too large for pdfops or the worker, > 40 MiB) goes out unchanged and the
  log marks it `watermarked = false`. Other types go out as they are. A ZIP is logged `watermarked = true` only
  when every file in it was stamped.
- **Expiry job** `share.periodic` (hourly at :23 and on start) fans out (system path, granted columns only) to
  `share.expire` per creator: revoke expired links (`expired`), drop snapshots, event `share.updated`, a private to-do
  «Ссылка для «…» истекла» (The link for «…» has expired) with views/downloads (dedupe `share.expired:<id>`); bundles that ended over 365 days ago
  are deleted with their log. The link itself refuses from the expiry second on, independent of the job.
  Revoking (expired or PIN-locked) sets `todo_pending` in the same transaction; it is cleared only after the to-do
  exists, and the fan-out also selects creators with `todo_pending`, so a failed to-do is caught up later.
- **Deploy.** The authenticating proxy's exception without the OIDC login (the one `/ics/` and `/mcp` already use)
  must also cover the prefix `/share/` (GET and POST); without it a link works only for household members behind
  the login.

### 9.46 Fee audit («Комиссии»)
Module `fees`, migration `20261229020000_fees_fees.sql`, API `/api/fees/*`, web module `fees` (`/fees`).
Evidence: Firefly III #5265 (transfer fees, 13 👍, open since 2021), Ghostfolio #1950 (fees per account),
Portfolio Performance #1960; Empower's «Fee Analyzer».
- **Run** (job `fees.audit` per member in their scope: `finance.transaction_imported|transaction_categorized|
  account_updated|account_deleted`, `invest.events_imported`, `subscription.updated|price_changed`, `dunning.updated`
  debounced 3 min; daily 08:40 and on start; Check now «Проверить сейчас»; a dismissal queues the row owner's run). Window: the
  12 months ending today. A member's run writes only rows it owns, from its own sources; RLS shows each member their
  own rows and the household's shared ones.
- **Sources.** `finance/port.FeeBookings` (new, `finance.FeeReader`): payments (`amount < 0`, not `is_transfer` — except an ATM withdrawal that feeds a wallet §9.48, whose bank side
  still carries the ATM Entgelt and the conversion abroad —, not a cash wallet's entry — no account fee comes from a wallet,
  and a typed note «Gebühr …» is none) with
  `accounts.kind`, value day, GVC and the bank's FX record (Enable Banking `exchange_rate.instructed_amount` / rate /
  unit currency; Amex «Weitere Details»: Fremdwährungsbetrag, Umrechnungskurs, Provision; purpose «Original 25,00 USD
  1 Euro=1,0834 USD», «USD 25,00 Kurs …», a printed Auslandseinsatzentgelt — «1,75 %» is a rate, not a fee).
  `invest/port.FeeReader` (new, `invest.Service.BrokerFees`): `fee_eur` of every event plus fee events' cash effect.
  Dunning: the newest letter of each case (earlier letters' fees repeat in it), Mahngebühren + Inkassokosten + other
  costs (interest is no fee), `claimed` until the letter is paid; a disputed or resolved letter, or one the dunning run archived as `stale` (time-barred or 12 months quiet,
  §9.42), claims nothing; a
  booking that paid a letter is never counted as a separate Mahngebühr or Rücklastschrift fee. `subscriptions/port.Reviewer` (confirmed subscriptions' price rises: (new − old) × charges
  since the change by cadence, an estimate; the hint's saving is the yearly extra from now on, none once cancelled)
  and `.Planner` (insurances paid monthly/quarterly/half-yearly — not health/care insurers, told apart by the payee's
  name since subscriptions keep one flat `insurance` category — Ratenzuschlag estimated at
  5/3/2 % inside the yearly premium: yearly × r / (1 + r)).
- **Recognition** (`detect.go`, deterministic, one kind per booking): Rücklastschrift, Mahngebühr/Inkassokosten/
  Säumniszuschlag, Auslandseinsatzentgelt (a separate booking, or one starting with the fee's name), ATM (only with a
  fee word), card fees (Jahresgebühr…; Mitgliedsbeitrag/Membership only with a card issuer's name), PayPal/Klarna
  fees (wallet/bnpl accounts or the name, with a stand-alone fee word: «Parkgebühren», «Versandkosten» are
  purchases), Kontoführung (keywords — «Grundpreis» only with «Konto» —, GVC 805, `fees.bank`), other
  `fees.*`. A fee printed inside a larger booking counts with its printed amount; a booking that only names
  Rücklastschrift/Mahnung counts only up to 15 € (the bill is not its fee). **FX markup**: fair = foreign amount /
  ECB reference rate of the value day (the last fixing up to 5 days before: weekends, TARGET holidays); markup =
  |amount| − printed conversion fee − other fee printed in it (ATM Entgelt) − fair, and a printed amount both
  readings find (a wallet's «Provision») counts once, as the conversion fee; a difference above 10 % of fair is a mismatch (tip, partial capture), not
  a markup. Rates: the `Rates` port, cmd adapter over the ECB data API (`/service/data/EXR/D.<CCY>.EUR.SP00.A`, CSV,
  only the currency and the date range leave the app; 12 h cache; `FEES_ECB_URL` overrides the base, `off`
  disables); a currency whose rates fail keeps its stored markups.
- **Tables.** `fee_items` (owner, visibility of the source — shared account/broker account/subscription →
  household, private otherwise, a dunning letter's fees `CHECK` private; kind, source kind/id without FK, account
  key + label, counterparty, day, amount, `estimated`, `claimed`, detail, FX check: foreign amount, bank rate, ECB
  rate and day; `dismissed`), unique per (owner, source, kind); `fee_hints` (code × account key, paid, yearly saving,
  count, alternative card, `dismissed`, `task_key`; dunning hints private). Any member may mark a shared fee
  «not a fee» or hide a shared hint (co-owned UPDATE policy; the service changes only `dismissed`); a dismissed fee
  stays a tombstone while in the window. Rows whose source is gone leave on the next run. Event `fees.updated`
  (ids only; household when a shared row changed).
- **Hints** («что сделать», what to do; from the owner's live items; household only when every item behind it is): free account
  (Kontoführung), card fee, FX card (names a household account that converted at ≤ 0.5 % above the ECB rate on
  ≥ 2 payments without a printed fee — a shared hint only a shared card), PayPal conversion (wallet accounts), ATM,
  PayPal/Klarna, Rücklastschrift, Mahngebühren (→ `/dunning`), broker, price rise (Sonderkündigungsrecht),
  pay yearly (Ratenzuschlag). The three biggest with a yearly saving ≥ 20 € get a to-do through the tasks port
  (`fees.hint:<code>:<account>`, the hint's visibility, ru/en titles, no booking text); a hint that goes, falls below
  20 € or is hidden closes it; a closed key is not reopened.
- **Tax.** The Kontoführungspauschale (16 € Werbungskosten, tax rule R062) stays in the tax module: the page shows a
  note with a link to `/tax` when Kontoführung was paid, nothing is computed twice.
- **UI**: KPIs (paid, per month, estimated hidden costs, claimed in Mahnungen), hints with links (tax, dunning,
  subscription, accounts, invest) and hide/restore, totals per kind (bars, click filters) and per account, every fee
  with its source link (`/money?tx=`, `/subscriptions?sub=`, `/dunning`, `/invest`), the FX check line and «не
  комиссия» (not a fee); filter all/shared/mine recomputes the totals client-side. ru/en, phone layout.

### 9.47 Split a purchase by line items («Разделить покупку»)
Migration `20261229030000_finance_tx_splits.sql`; `internal/finance/splits*.go`, API
`GET|PUT|DELETE /finance/transactions/{id}/split` and `PUT /finance/transactions/{id}/split/labels`, web
`web/src/modules/money/split/` (a section of the transaction drawer). One bank payment (dm, Amazon, IKEA) is
split into 2–60 parts with their own category, tax tag and optionally the member whose spending a part is;
**the booking stays one payment**: the parts sum to its amount exactly (validated to the cent), only payments
that are not transfers can be split, and the parts *replace* the booking wherever spending is counted, so
nothing counts twice.
- **Where it counts.** finance's Money totals and category breakdown (`summary.go` joins `splitJoin`: one row per
  part, `count(DISTINCT t.id)`; a booking a story nets — a refund, a reimbursement — counts as a whole), the list
  filters by category and tax tag (a part's matches), `TaxReader.Totals`/`ListTaxRelevant` (a split booking is
  listed once per tagged part); `finance/port.Outflow.Parts` (+ `Portions()`) for every reader of
  `TaxPurchases.Outflows`: budgets (`budget.spends` emits a row per part — each in its own envelope, keyed by
  booking and part in the attribution), hence the forecast's planned spending and paying account; the review and
  its Sankey (`reports` flows per part; Sankey still balances to the cent); the tax purchase register (a
  bank-only purchase paid by one split booking gets a line per part with the part's tax tag; on a receipt's
  lines, the line the part was taken from (`OutflowPart.SourceID` + `ItemIndex`, so a clipped or edited name
  still finds it; else the same item name, or the line's start for a clipped name) carries that part's tag — the Arbeitsmittel line of
  a mixed Amazon order is a Werbungskosten line, the rest is not; a split with a candidate part makes the
  booking a bank-only candidate).
- **The booking itself** keeps the largest part's category with `category_source = split` and no tax tag of its
  own (the parts carry them). Rules (`applyRuleDecision`, `protected`), the category review queue, «why this
  category» and the stories run leave it alone — a rule can never override a manual split. Choosing one category
  by hand replaces the split (`setCategory` drops any split of the booking, whatever `category_source` says
  by then), and reverting a `finance.set_category` action drops a split made after it, so parts never outlive
  the category they explain; the drawer's «confirm» is not offered for a split booking.
  Undo (`DELETE`) restores the categorisation stored in the head before the split (an uncategorised booking goes
  back to its owner's pipeline); the drawer also offers «Вернуть как было» (Put back as it was) after a save or an undo (re-sends the
  previous parts). Pairing may still make a split booking a transfer; then it counts nowhere, as any transfer.
- **Suggestions.** `GET …/split` proposes one split per receipt or document the caller sees linked to the booking
  as its payment (`ReceiptService.ForTransaction`: mail extractions and documents, §9.18): a part per line with
  its gross amount — e-invoice lines (ZUGFeRD/XRechnung, net BT-131 with the line's rate; documents now pass
  `Net`/`VATRate` through `PayableItem`) are made gross, net lines without a rate share what the gross lines leave
  of the total, a cent of VAT rounding per line goes into the largest line — and a **remainder** part for what the
  lines do not explain (discounts, Pfand, shipping); lines adding up to more than the payment (an order charged in
  parts) are flagged `exceeds` without a remainder. A line's category is what the caller chose for that item name
  before (their own labels), else an item keyword (drugstore, pharmacy, electronics, Arbeitsmittel, books,
  clothing, home, toys, groceries; deposit lines keep the fallback), else the booking's category. The editor
  recomputes the remainder live (cents, no floats) and refuses parts above the payment.
- **Members.** A part of a **shared** booking may be named for a member (`person_id`): it is that member's
  spending — in Money «mine» and the review's «mine», in that member's own envelopes and allowance (also on the
  joint account), never in a household envelope. On a private booking the person is ignored (the owner paid).
- **Privacy.** Heads and parts carry the booking's owner and visibility (all members' totals must agree) and are
  co-owned like a shared booking's category: any member splits, edits or undoes a shared booking's split. The
  INSERT policy checks the booking under the writer's RLS (own or shared, same owner and visibility), so nobody
  writes into another member's private booking; a trigger keeps parts with their booking; changing an account's
  visibility moves its splits along (`setSplitVisibility`). Item names live in `finance_tx_split_labels`, owned by
  whoever wrote them, **private by default**: the owner's private mail receipt never reaches other members — no
  suggestion, no item name, no source id (§9.11) — they see only the categories and amounts of a shared
  booking's split (`labels_hidden` says names exist) until the writer shares the names (`share_labels` /
  `PUT …/labels`). A tax line of a household purchase uses an item name only when it is shared. Replacing or
  undoing a split drops the old names with the parts (FK cascade, which RLS does not narrow). A receipt the
  writer does not see linked never fails a save: the names keep its provenance only when the split being
  replaced carries it in names the writer sees (another member's shared names), else they are saved as the
  writer's own (`manual`) — so another member can edit, undo and restore a split from the owner's shared receipt
  names; the drawer keeps another member's shared names shared on such a re-save.
- **Tests.** Pure: suggestions (gross, e-invoice net + VAT, rounding, rate-less net lines, exceeds, discounts,
  long receipts), validation, categories. DB (finance): the owner's private receipt → split → the other member sees
  parts but no names until shared; totals, «mine», filters and tax totals count once; rules never override; undo by
  the other member restores the category; a category by hand drops the split and the other member's private names;
  access and RLS (no insert into the other's private booking, parts never move). Budget, review/Sankey and tax register over
  split outflows; Vitest for the drawer (pre-fill, live remainder, whose part, hidden names, undo, over-sum).

### 9.48 Quick cash entry («Наличные»)
Migration `20261229040000_finance_cash.sql`; new module `internal/cash` (API `/api/cash…`, web `/cash`, no tables of
its own) over the new port `finance/port.CashBook`, implemented by `internal/finance/cash.go`. The ledger stays in
finance so every reader of bookings sees cash without a change of its own.
- **Wallets are accounts.** A cash wallet is an `accounts` row with `source = kind = 'cash'` (CHECK keeps the two
  together; `kind_manual`, so the kind guess never touches it; `UpdateAccount` refuses a kind change), private (per
  person, the default) or household (optional, shared). Every movement is a `transactions` row with
  `source = 'cash'`, told apart by `source_tx_id`: `cash:<client id>` a quick-form entry (spending, or with
  `inflow` money received in cash), `atm:<bank tx id>` an ATM withdrawal's credit, `adj:<count id>` a count's
  difference, `open:<uuid>` the starting amount (a transfer, never spending). The balance is the sum of the
  wallet's bookings (= withdrawals − entries ± counts); the wallet owner's runs write it to `accounts.balance`, so
  net worth (class cash) and the forecast read it like any balance.
- **Entries.** `POST /cash/entries` is idempotent by `client_id` (dedupe hash = wallet + source id: an offline
  retry returns the stored entry, 200 instead of 201). An entry carries the category the person picked
  (`category_source = user`, never re-categorised; transfers and `cash.withdrawal` refused), the note as its name,
  the category's tax tag. Each member books their own entries (`owner_id` = who booked it); in a household wallet
  they are household and only their author edits or deletes them. The wallet's owner may not unshare or delete a
  household wallet while another member has entries or counts in it (409 `spouse_entries`, `cashGuard` in
  `UpdateAccount`/`DeleteAccount`); a member other than the owner queues the owner's pairing run for the balance.
- **ATM withdrawals feed the wallet.** `finance_cash_prefs` (private): the wallet the member's own withdrawals
  feed (own or household) and from which day. The member's pairing run (`pairTx`, which also runs on every import
  and categorisation) first calls `cashFeed`: every own bank debit categorised `cash.withdrawal` since that day,
  in no pair, not skipped and in no wallet yet gets a credit on the wallet and a **manual** `finance_tx_pairs`
  row of kind `transfer` (a = the debit, b = the credit; household only when both are), the debit flagged a
  transfer (`pre_pair` keeps `cash.withdrawal`). So the withdrawal counts nowhere (budgets, review, summary skip
  `is_transfer`) and the cash counts when the entries say so. A pair that goes (unpaired or rejected in the review
  queue, «это трата» (this is spending) / `pair_override = spending`, `UnlinkCashWithdrawal`) takes its credit along and the debit is
  remembered in `finance_cash_skips` (never fed again); `LinkCashWithdrawal` feeds one by hand (also from before
  the feed day; it clears an earlier «это трата» (this is spending) mark, else the next run would take the pair apart again). A run
  that feeds into, or takes a credit out of, another member's household wallet queues that owner's run for the
  stored balance. Cash accounts are left out of `pairAccounts` (never paired by evidence or suggested as a possible
  transfer) and of the duplicate finder (two equal coffees are not a copy); the feed guard skips them.
- **Count («сверить наличные», reconcile cash).** `POST /cash/wallets/{id}/counts` stores `finance_cash_counts` (the wallet's
  visibility, kept in step by `setAccountVisibility`) and books counted − expected as an `adj:` entry of category
  `cash` (Cash «Наличные», spending when money is missing, negative spending when more is found).
- **Receipts.** A photo taken with an entry is uploaded through the documents API (the caller's own document,
  checked by the cash module) and stored as a claim in `finance_cash_receipts` (private); once the extraction makes
  it a receipt the matcher reads, `applyCashClaims` turns the claim into a manual match (verdict + `evidence_links`
  document → transaction) unless a person decided otherwise. Matcher pass 6: a receipt that says cash (or a paper
  receipt document naming no method and no card) matches the single free cash entry of exactly its EUR total from
  the day before to three days after (confidence 0.8). A receipt saying cash keeps the reason `cash` whatever
  period the bank data covers (no bank booking will ever come); those of the caller with no entry are listed on the
  page («Чеки за наличные без записи», Cash receipts without an entry) and booking one from there matches it by hand (`receipt_mail_id`). Cash
  entries do not widen the bank-data coverage the reasons use.
- **Tax.** `finance/port.Outflow.AccountKind = cash` for a wallet's booking; the tax purchase register sets the
  payment channel `cash`, so a §35a line paid from a wallet gets `LineFlagCashPaid` and R040's «cash» warning
  (§35a Abs. 5 Satz 3 EStG: payment to the provider's account; BMF 09.11.2016 Rn. 50). The quick form warns when a
  §35a category is picked; the entry list marks such entries (`cash_35a`).
- **Split (§9.47).** A spending entry is a payment like any other, so it can be split in the money drawer (the
  entries list links Split «Разделить» to `/money?tx=`); its parts replace it in totals, budgets, the review and the tax
  purchase register (bank-only: a line per part, channel cash; with its receipt photo: the receipt's lines with the
  split's tags). `PATCH /cash/entries/{id}` keeps the parts when only the date or note change; a new amount,
  direction or category replaces them, and without a new category the entry gets back the one it had before the
  split (the head's `prev_category`), not the largest part's. A split *bank* booking is never fed into a wallet,
  automatically or by a link: a purchase with cash back split into «Bargeld» and groceries takes the largest part's
  category (`cash.withdrawal`), and feeding it would make the whole booking a transfer — its other parts counted
  nowhere, the wallet credited with the whole amount. (A fed withdrawal is a transfer and cannot be split.)
- **UI** (`web/src/modules/cash`): mobile-first quick form (amount with a decimal keypad, the last used categories
  as chips — `RecentCashCategories`, the caller's last six of half a year —, note, date, «получил наличными» (received in cash), receipt
  photo with the camera), wallet card (balance, this month in/out, last count, count, feed/share/delete), entries,
  ATM withdrawals (in a wallet / not / skipped, link/unlink), unrecorded cash receipts, a second (household) wallet.
  **Offline queue**: every entry goes to IndexedDB first (`queue.ts`, memory fallback; one database per signed-in
  person, `lifeholder-cash:<user id>`, so a shared device never sends or shows another member's) and is sent from there —
  the photo uploaded once (its document id kept on the item), the entry posted with its client id; a network or
  5xx failure leaves the rest for the `online` event or the 30 s retry, a 4xx refusal is shown with Delete «Удалить».
  `public/manifest.json` (linked from `index.html`) makes the app installable with a home-screen shortcut
  `/cash?new=1` (focuses the amount). No service worker: the page itself needs the network (the OIDC login); the
  queue covers the dead spot after it loaded.
  **Layout**: one column on a phone; on a wide screen the page fills the content area like the other pages
  (no page `max-width`): the quick form on the left, the wallet card and its lists beside it (`.cols`, wrapping
  under ~800px of content in the same order). The first wallet's setup puts name and starting amount side by side
  on a wide page (container query on the page); the lead is capped at 75ch, not the page.
- **Privacy.** A private wallet and its entries, counts, prefs, skips and claims are the owner's alone (RLS); in a
  household wallet each member sees an ATM credit fed from another member's private account as «Снятие» (Withdrawal)
  without the bank side (the pair is private); the withdrawals list shows only debits the caller sees and lets only their
  owner link them. Events `finance.cash_updated` (subject the wallet, published by the actor) only invalidate the UI.

### 9.49 Password-protected PDFs («Пароли PDF»)
Migration `20270105010000_documents_pdf_ops.sql`; `internal/documents/pdfops` (pdfcpu: decrypt, rotate, remove, select,
merge, image → PDF, page facts), `documents/passwords.go`, `documents/extract_paper.go`; API
`/api/documents/pdf-passwords`; web card PDF passwords «Пароли PDF» in /settings (`PdfPasswordsCard`).
- **Parse workers** (`internal/documents/parsebox`). Every pdfops call the module makes on a stored or incoming
  file (inspect, decrypt, rotate/remove/select/collect, merge, interleave, image → PDF, page facts, page texts,
  compression), the GiroCode search, the PDF side of the e-invoice reader and the share links' watermark (§9.45)
  run in a worker: the same binary re-run
  with a hidden first argument that `main` checks before reading any configuration, one process per call, an empty
  environment, the request and the files on stdin, the result on stdout (a gob header plus raw files), stderr
  dropped. On Linux the worker sets `RLIMIT_DATA` 512 MiB (not `RLIMIT_AS`: the Go runtime reserves ~1.2 GB of
  address space it never touches; a worker starts at ~76 MB of DATA), a Go memory limit of 400 MiB and
  `RLIMIT_CPU` 20 s (the costliest legitimate call, a 16-page 300-dpi colour ladder, takes ~4 s; a hostile file
  holds a slot until the limit); the parent runs at most 2 at once (2 × 512 MiB beside the main process fits a
  1536 MiB container limit), reads a response back within twice the input plus 16 MiB of files (a PNG's PDF within its decoded
  pixels: pdfcpu stores them without PNG's predictors; at most `pdfops.MaxBytes`)
  and a 4 MiB header (40 MiB for page texts), kills a worker past 1 minute or when the caller's ctx ends, and logs
  a WARN with op, exit, duration and input size only (a call's own run timeout counts as a stop; a caller that went
  away is a DEBUG line) (no RSS: a Linux child's rusage counts the parent's memory at
  the fork; a worker that answers reports its own VmHWM). A dead worker is `parsebox.ErrStopped`, a
  `pdfops.ErrTooLarge`, to the caller; the pages and duplex jobs retry on it (the kill may be memory pressure on the host)
  and give up as too large on their last attempt. A worker that cannot be started is `parsebox.ErrUnavailable`
  (retried like any internal error; the extraction then leaves the GiroCode unchecked for the backfill, which
  stops its batch, and does not fall back from an e-invoice to the LLM). The ops' own errors cross as their sentinels only (never the text), and the
  request's decode budget goes along and comes back charged. The GiroCode search's 45 s count from when a worker
  is free (`parsebox.WithRunTimeout`), so a search that only queued is not stored as «no code». pdfops' own bounds
  stay the first line of defense (they check a file's objects before pdfcpu validates it: validation parses the
  packed objects a page's /Annots reach without a bound). Startup runs a worker that touches 64 MiB (once more if it fails); if both fail,
  parsing stays in the main process with the ERROR log `parse workers unusable; parsing documents in the main
  process` and `lifeholder_documents_parse_workers_enabled` 0 (`PARSE_SANDBOX=off` does the same on purpose).
  **After a deploy** check that this gauge is 1 and the log has no such ERROR (the limits were measured on arm64;
  amd64 hosts may differ); `lifeholder_documents_parse_worker_stops_total{op,reason}` counts
  killed workers.
- **Store.** `document_pdf_passwords(owner, label, sender_match, secret)`: `CHECK (visibility = 'private')`; the secret
  is sealed with `crypto.Sealer` (purpose `pdf_password`, AD `table|row|owner`), never returned (the API lists label,
  sender match, use count and last use; tested), at most 50 per member. Without `SEAL_KEYS` nothing can be stored
  (`configured: false`, 503 `not_configured`).
- **Ingest.** Every path (mail attachment, Drive, upload, broker) goes through the extraction job: a PDF whose trailer
  names `/Encrypt` is opened first with the empty password (permissions-only encryption), then with the **job owner's
  own** passwords — those whose sender match is contained in the mail sender (address + name, read by
  `server` from `email_attachments`/`emails` in the owner's scope, in a savepoint) or the file name first,
  then the rest. One member's password is never tried on another's documents (explicit owner predicate plus RLS).
  The decrypted file becomes the working file; the locked file is kept as the **original** (`original_blob_key`,
  downloadable at `GET /documents/{id}/original`; its hash still deduplicates a re-delivery). Deviation from the
  first plan («the encrypted original as a version (§9.44)»): a second document row would be a duplicate card and a
  `supersedes` link means «renewed paper», so the original lives on the same row.
- **No password fits.** Status `needs_password`, event `document.needs_password` (private), no LLM call, and a private
  to-do «Введите пароль к PDF «…»» (Enter the password for the PDF «…»; dedupe `documents.pdf_password:<id>`, tombstones respected; it stays private when
  the document is shared, and is closed on unlock or delete). Adding a password (settings, or the prompt on the
  document) re-queues up to 200 of the member's `needs_password` documents; the next extraction unlocks them.

### 9.50 Clean-up after scanning: split, blank pages, rotate, delete, merge
`documents/pages.go` (use cases), `documents/pages_job.go` (`documents.pages`, queue `llm_bulk`), API
`/api/documents/{id}/pages/{detect,accept,dismiss,rotate,delete}`, `/merge`, `/reactivate`, `/restore-original`,
`/lineage`; web `PaperPanel` (page grid drawn by pdf.js, nothing cached) in the document viewer.
- **Detection.** A PDF from the Drive scanner folder queues `documents.pages` at upload (in the same transaction as the
  extraction); the owner can ask for it on any own PDF. Blank pages are found without a model: no text operators, no
  vector paint, and every image (JPEG/PNG; anything undecodable is never «blank») averaged into ~200 cells per width
  with < 0.2 % cells clearly darker than the paper (90th percentile), margins ignored. Letter boundaries come from one
  model call over the whole PDF (schema `document_pages.v2`: per page blank / first_page / sender / date / title, and since §9.69 printed page / total, mid-sentence start / end, upside down; one
  call instead of one per page, no transcription), only for 3–40 pages and only for Drive scans or a person's request;
  budgeted like every LLM call (`ErrBudgetExceeded` snoozes the job an hour), and a failed or refused answer falls back
  to blank pages only. The proposal (parts and pages to drop) is stored on the row (`pages_state = proposed`, shown
  to the owner only); a trivial one (one part, nothing blank) is not stored. **Decisions stick:** an automatic run
  never touches a document with any `pages_state` (proposed, accepted, dismissed); only a person's request re-runs.
- **Accept** (adjusted or as proposed; every page in exactly one part or dropped, optional `sha256` → 409 `stale`).
  One part: the dropped pages are removed in place. Several parts: each becomes a document of the owner with the
  source's visibility and source, `evidence_links` child → source role `split_from`, and is extracted on its own; the
  source keeps its file and extraction but becomes status `split` — every module reads `status = 'extracted'` only,
  its derived rows (search passages, to-dos, receipt matches, case entries, tax evidence …) are dropped through
  `Derived.DeleteSubject` exactly as on delete (they belong on the children now), the default list hides it, and it stays reachable from each child (`GET /documents/{id}/lineage`, «Отделён от скана», Split from a scan).
  `POST …/reactivate` makes a split or merged source live again (announced as `document.extracted`, no new LLM call);
  deleting the last document made from a source does the same, so a retired source is never left unreachable.
  Re-extraction requests (password added, pages deleted, restore, reactivate) carry a fresh `rerun` nonce in
  `ExtractArgs` — by-args uniqueness covers completed jobs for 24 h — and a running extraction whose document was
  reset meanwhile drops its stale result. The blank check measures each page image's ink and drops it at once
  (no decoded scan in memory) and reads form XObjects, so a page drawn inside a form is never "blank".
- **Manual tools.** Rotate (90/180/270, no re-extraction) and delete pages (at least one stays; re-extracted) replace
  the working file; the first change keeps the file as received as the original, later ones drop the replaced working
  file, `POST …/restore-original` undoes all edits (not for decrypted PDFs). Merge appends another **own** PDF or photo
  (JPEG/PNG become an A4 page) into a new document — household only when both were — linked `merged_from` to both,
  which become `merged`. Anything across owners is refused (403 `not_owner` / 404), as is page work on another member's
  shared document. A split part, and a merged document, take the source's paper location (`original_location`; a merge
  the first source's, else the second's), so the retention schedule (§9.52) follows the paper to the parts.

### 9.51 GiroCode / EPC payment QR
`internal/documents/girocode` (EPC069-12 parser, finder) and `girocode/qr` (a pure-Go QR decoder: hybrid binariser,
finder/alignment patterns, projective sampling, format/version BCH, Reed-Solomon, numeric/alphanumeric/byte/ECI; the
encoder is for fixtures). Validated against an independent encoder (node-qrcode 1.5.4 fixtures in `testdata`).
`go.mod` stays as pinned (§9.7): no QR library was added.
- **Where.** After each extraction (LLM or e-invoice) the worker looks at the first three pages and the last one of a
  PDF — embedded images (JPEG/PNG; small ones upscaled with a quiet zone, inverted ones retried) and QR codes drawn as
  vector squares (`re … f`, TCPDF/FPDF style) — or at a photo (its header first: above 50 MP it is not decoded, so
  a small PNG declaring a huge canvas allocates nothing); 45 s bound, a decoder panic is «no code», never fails the
  extraction. A payload that
  is no EPC code is ignored; an EPC code with a bad IBAN checksum (or country length), BIC, amount or both references
  is rejected (logged without content). Stored as `documents.epc` with the document's own visibility.
- **Use.** `PaymentDocuments` lets the code overwrite the text: amount (EUR), the IBAN first, the creditor reference
  or the free-text tokens with a digit first in `Refs`, payee as issuer when none, hint `transfer`; `PaymentSource
  "epc"`, confidence 1. A letter with a code but no receipt/invoice type (a Rundfunkbeitrag notice) becomes a payable
  invoice. finance's matcher then links the debit through the exact reference / IBAN (end-to-end test with a fake model
  that reads a wrong amount). Follow-up for finance: a dedicated reason `epc_reference` on the verdict (finance owns it).
- **Backfill.** `documents.epc_periodic` (on start and every 2 h) fans out on the system path (granted columns
  `status`, `epc_checked_at` only) to members with unchecked extracted documents; `documents.epc` looks at 40 per member
  per run, newest first, marks each as checked, no LLM. A page edit or restore clears the mark (looked at again).
- **UI.** The viewer's «GiroCode» card shows payee, IBAN (grouped), BIC, amount and Verwendungszweck with copy buttons.

### 9.52 Retention and shredding schedule («Хранить до», Keep until)
Migration `20270105020000_retention_utilities.sql`; new module `internal/retention` (API `/api/retention…`, web
`/retention`), reading through `documents.RetentionDocuments` (`internal/documents/retention_reads.go`, read-only, the
caller's scope). The source of a split or merge (§9.50, status `split`/`merged`) is not listed: its parts stand for it
and inherit its paper location when they are made (a merge takes the first source's, else the second's). Law checked 2026-11-21 on gesetze-im-internet.de; every rule cites its source (shown on the page).
- **Rules** (in code, `rules.go`; the first that matches wins, chosen by doc_type, the extraction's tax relevance and
  year, the transcription head and the evidence links): never — identity papers and permits (Pass, Aufenthaltstitel,
  Einbürgerung, Führerschein: §48 Abs. 1, §82 Abs. 1 AufenthG, §10 StAG, §4 Abs. 2 FeV) and Urkunden, Zeugnisse,
  Testament, Erbschein, Grundbuch (§§415–418 ZPO, §§2247, 2259 BGB, §55 PStG), never for an invoice, receipt,
  payslip, Bescheid, broker statement or policy that merely names one; payslips and the Lohnsteuerbescheinigung until
  the Kontenklärung (§149 Abs. 4 SGB VI: the owner's own newest Versicherungsverlauf covers the year and the gap check
  has no open findings, `pension.Service.Overview`; another member's payslip waits for its owner); a lease and the
  Kaution (by its words, or a contract linked to a Contracts «Договоры» subscription that speaks of the flat) until six months after its Mietkaution is repaid (§548 Abs. 1 BGB; `receivables`, kind deposit: only one naming
  the same landlord by a distinctive word — legal forms, «Berlin», «Hausverwaltung» and the like do not count —
  owned by the lease's owner or shared, and not settled before the lease's date; none such means keep); a Handwerker/haushaltsnahe invoice (§35a) 2 years after the end of its year (§14b Abs. 1 Satz 5 UStG),
  longer only when a known Bescheid of its year keeps it; other tax evidence and the Einkommensteuerbescheid itself, once a Bescheid of the year
  is known, until its Festsetzungsfrist ends (changes under §§172–175 AO stay possible): 31.12. of the Bescheid's
  year + 4 (§169 Abs. 2 Nr. 2, §170 Abs. 1 AO; never before the Einspruchsfrist, §122 Abs. 2 Nr. 1, §355 Abs. 1 AO,
  by the household region's deadline rules), labelled «Vorbehalt» under Vorbehalt der Nachprüfung (§164 Abs. 4 AO), without a Bescheid
  at the latest 31.12. of year + 7 (Anlaufhemmung); other invoices the regular limitation period (31.12. of year + 3,
  §§195, 199 BGB); receipts the warranty (2 years, §438 BGB). Nothing is stored about rules.
- **Lists** (each only what the caller sees): «may shred now» — a rule's date has passed with no open condition,
  a digital copy exists (`size_bytes > 0`) and `original_location` is recorded; «never shred»; «keep» with «Хранить
  до» (Keep until) or the condition; «shredded». Papers without a rule or without a copy are only counted.
- **Shredding** is the person's confirmed act (`PUT /retention/documents/{id}/shredded`, 409 `not_shreddable`):
  `retention_shreds` (one per document; owner and visibility of the *document*, `shredded_by` who did it — any
  member marks a shared document without the others' consent, co-owned INSERT/DELETE policies for household rows;
  `retention.DocumentDerived` moves the row with a share/unshare). The owner's paper location is cleared at once
  (`documents.Service.Update`); after another member shredded, the owner's job `retention.clear_location` (ids only, in
  the owner's scope) does it. The digital copy always stays. `DELETE …/shredded` undoes the mark (location stays
  cleared). Event `retention.updated` (subject `retention_document`) only invalidates the UI.

### 9.53 Multi-currency: EUR equivalents by date
Module `fx`, migration `20270105030000_fx_rates.sql`, API `/api/fx/*` (status, one currency's fixings). Evidence: Actual
#1132 (352 👍), #5191; Firefly III discussion 11444.
- **Rates.** Job `fx.sync` (unscoped; daily 16:40 and 07:05 Berlin, and on start) copies the ECB's euro reference rates
  into `fx_rates(currency, day, per_eur)` — `eurofxref-hist.zip` when nothing from the last 80 days is stored (fixings
  since 2015), else `eurofxref-hist-90d.xml`; it downloads nothing while the newest fixing that should exist (today after
  16:30 on a weekday, else the previous weekday) is stored. One request, one upsert (unchanged rows are not rewritten),
  3 min timeout. `FX_ECB_URL` overrides the base, `off` stops syncing (stored rates still convert). Public data without
  owner (schema-test allowlist): only the sync job writes it, on the system path; every read (`Table`, `Rates`, the
  endpoints) runs in the caller's scope — RLS lets any scoped member read, the app role cannot write — so a money view
  takes no system connection (§9.1); finance's pairing reads inside its own scoped transaction (`TableTx`). Two fixed
  URLs are fetched; nothing about the household leaves the app. After a sync that stored the history (the first load,
  or a reload after an 80-day gap) net worth queues every member's full re-snapshot, so the stored months before the
  last two count the non-EUR accounts too.
- **Conversion** (`fx/port`): a `Reader` loads a `Table` of the needed currencies and days once per computation;
  `Table.ToEUR(amount, ccy, day)` uses the day's fixing, else the last earlier one within 31 days (a weekend uses Friday;
  a currency the ECB stopped quoting has no rate), rounded to the cent; `SplitToEUR` converts a split booking so its
  parts add up exactly to the converted total. Without a rate an amount stays out, as before. The tax purchase register converts
  foreign purchases without an EUR booking the same way (§9.72).
- **Money views.** Budget (`spends`): a non-EUR booking counts at its booking day's rate (parts too). Review
  (`reports.Compute`): bookings and anchors are converted before every total (each total is the sum of its rows); an
  active subscription in another currency costs its amount at the period's last fixing. Net worth: a non-EUR account's
  balance (walked back through its bookings) is converted at each day's fixing, also in the snapshots; it is counted when
  the last day has a rate (else `excluded`); the item carries `currency`, `native_value`, `fx_rate`, `fx_day` and the page
  shows «≈ € (ECB d.m.)»; «Валюты» (Currencies; `exposure`) groups the view's held assets by currency (the viewer's share in «Мой» (Mine),
  100 % in «Семья» (Household); broker accounts and manual assets count as EUR — invest values them in euros). Forecast: payments in
  another currency (subscriptions, invoices, receivables) count at the latest fixing, estimated, the native amount kept on
  the item; a non-EUR account is projected in its own currency (an item in its currency moves it natively, others at the
  fixing) and enters the euro total at the latest fixing; the forecast's net-worth timeline converts per day. Liability
  matching (§9.30) still compares EUR instalments with EUR bookings only. `archtest` fails on any `Currency == "EUR"`
  comparison in budget, networth, reports or forecast.
- **Pairing** (§9.14/§9.15): a debit and a credit on own accounts in different currencies pair as a transfer when they
  are within 3 % of each other in euros at the debit day's rate, with the same evidence an exact pair needs (IBAN,
  institution words, a shared reference) and ranked below an exact pair; a bank ↔ broker link across currencies (EUR to
  the IBKR USD cash) likewise, and only with evidence (never offered from amounts alone).
- **Fees** (§9.46): the FX markup check reads `fx.Service.Rates` (the stored fixings by day; `ErrNotSynced` while the
  newest fixing is over a week older than the asked day, so the audit keeps its stored markups). The fee module's own ECB
  data-API adapter is gone; `FEES_ECB_URL=off` still disables the check.
- **Privacy.** Only public rates are stored; every booking and account is still read in the viewer's scope.

### 9.54 Settle-up between the spouses (Who owes whom, «Кто кому должен»)
Module `internal/settle`, migration `20270105060000_settle.sql`, API `/api/settle…`, web `/settle`.
- **What counts.** A per-member run (`settle.run`: after the member's `finance.transaction_*`, `account_*`,
  `cash_updated` and `payroll.salary_checked` events debounced 2 min, daily 08:50 and on start as the backfill,
  «Проверить сейчас» (Check now), a booking counted by hand) reads **only the member's own bookings** since the effective start
  month (below) through `finance/port.TaxPurchases.Outflows` (`OwnOnly`, with inflows) and classifies each: a payment from a
  private account in a counted category (default housing, groceries, children, insurance.household/liability,
  shopping.home; a top-level key covers its children; split parts §9.47 count by their own category; refunds in a
  counted category lower it) is a **cost**; a booking on a shared account counts
  only when its owner marked the account «paid by me» (`settle_accounts.mode = payer`; default `joint`: its
  spending is paid from both members' deposits and counts for nobody); money from a non-joint account into a
  joint account's IBAN is a **deposit** (money back from it a negative one); transfers between own accounts
  (`is_transfer`), loans to a person (stories `none`) and non-EUR bookings count nowhere. The member may count or
  exclude any own booking by hand (`settle_overrides`, private). Nothing reads the other member's bookings.
- **Consent: the spouse never widens what is shared.** The counted categories are each member's own choice
  (`settle_members.categories`, saved with the split; the defaults until then) and a key counts — for both — only
  when every member chose it (or a parent of it: {groceries} and {groceries.supermarket} agree on the latter).
  Either member may move the household's `start_month`, but a member's run reads, and the ledger counts, only from
  the **effective start** = the latest of it and each member's `share_from` (the start that member last submitted;
  the row's `created_month` until then). So B asking for «health» and five years back changes nothing of A's until
  A saves the same. The page shows the own choice, what counts now and a start still waiting for the other.
- **Settlements.** Each run stores sha256 hashes of the member's own IBANs (household id as salt) in
  `settle_members`; the other member's run recognises a debit to (or credit from) such an IBAN as a transfer
  between the spouses (`settle_entries` source `bank`, rewritten by every run). When both members' runs record the
  same transfer (same payer, payee, amount, ≤ 5 days apart) it counts once — the payer's record. Manual entries:
  a settlement paid in cash («Отметить: перевёл(а)» (Mark: I transferred)) or an adjustment with a note; only the author deletes one.
  «Remove» on a recognised bank transfer (a gift, not a settlement) **voids** it (`settle_entries.voided`, the
  booking excluded for good so every run keeps it voided): it counts nowhere, and the other member's record of the
  same transfer is voided with it — either side can say it was no settlement.
- **Split and balance (computed on read).** Shares: equal, fixed % for one member (the other the rest), or by net
  pay — each member's run averages the Auszahlungsbetrag of their last three payslip months of the past year
  (`payroll/port.Salary`, bonus months left out) and stores it **sealed** (`crypto.Sealer`, AD
  `settle_members|<member>|<member>|net_income`) only while the mode is `income` (cleared otherwise); the share
  is rounded to whole percent and only the percentage leaves the module (`income_missing` = equal until both have
  payslips). Per month: total T = all members' costs + deposits; each member's share = T × pct (the last member
  takes the rounding rest); delta = paid − share. Balance = Σ deltas since the start month + settlements
  (payer +, payee −); with two members «B owes A X». Example: 60/40, A paid 1,000 € → B owes A 400 €; B's
  transfer of 400 € to A's IBAN settles it. A deposit into a joint account settles at the creditor's share
  (the page also offers «deposit X / creditor share» into the first joint account).
- **To-do.** At or above the threshold (default 20 €) the debtor's run opens one private to-do per month through
  `tasks/port` (`settle.pay:YYYY-MM`, due in 7 days, in the debtor's locale, naming only the other member and the
  sum); it closes when the balance drops below the threshold, and the three previous months' keys are closed.
  No to-do opens until a member saved the split once (`settle_settings.configured`): the defaults a deploy
  creates (equal split, start = the current month) compute a balance but never nag.
- **Privacy.** The other member sees per-category monthly totals (`settle_contributions`, household) and the
  entries — never a booking row, merchant, purpose, private account name or IBAN (only hashes), never an income
  figure. `/settle/bookings` lists the caller's own bookings only; overriding someone else's booking is 404;
  only the owner of a shared account sets its mode. The split, start proposal and threshold are co-owned (either
  member); the counted categories and the start a member's own bookings count from are that member's alone. A run that changed the
  household's rows queues the other member's run (30 s), which is how both views converge. Event
  `settle.updated` (household, subject the household) only invalidates the UI. No LLM.
- **Layout** (`web/src/modules/settle`): one column on a phone; on a wide screen the page fills the content area
  (no page `max-width`): balance and split settings on the left, month history, entries, accounts and own bookings
  beside them (`.cols`, wrapping under ~800px of content in the same order); the lead is capped at 75ch.
- **Tests.** Pure: classification, aggregation, shares (income rounding), ledger 60/40 → 400, dedupe of a transfer
  both runs recorded, the joint-deposit proposal. DB: acceptance flow with RLS-like fakes, privacy of the HTTP
  responses, sealed income bound to its row, settings validation, isolation of private tables. Composed binary
  (`server/e2e_settle_test.go`): real camt.053 imports, B sees «B owes A 400 €» and nothing of A's
  purchase, B's bank transfer settles it.

### 9.55 Change history and "revert this run" (History, «История»)
Migration `20270105040000_entity_history.sql`. Many writers change data — both members, the agent, MCP clients,
rules, the categoriser, imports — and a silent change moves money and tax figures. Every change of `transactions`,
`finance_tx_splits`, `finance_tx_split_parts`, `documents`, `tax_items` and `subscriptions` (contracts) is recorded
in `entity_changes` by generic triggers; module code is not touched.
- **What is kept.** Updates: only the changed columns, `{"col": [old, new]}` (row-level `lh_history_update`);
  `updated_at`, embeddings, raw bank payloads, extraction JSON and search vectors are never copied (trigger
  arguments). Inserts and deletes: a marker per row without values (statement-level `lh_history_marker` over a
  transition table), so imports stay cheap and a deleted record's content is not kept behind. Measured on a
  statement upload (`server` `TestHistoryImportOverhead`, `LIFEHOLDER_HISTORY_BENCH=1`): about 5 %.
- **Who and which run** (`sdk/history`): `db.SetScope` sets `lh.actor`, `lh.run_id`, `lh.run_label`
  next to the RLS scope in the same statement, from the `Actor` in the context, which exactly three entry points put
  there: `history.Middleware` in the API chain (after auth: `user` — `import` for statement uploads —, a fresh run
  per request, label = the matched route pattern, never the path), `history.MCP` around `/mcp` (`mcp`; an MCP
  apply runs as `mcp` with the proposal as its run, label `mcp:<kind>`, and an MCP plan approved in the app
  resolves to `mcp` too: `lh_history_actor()` maps origin `mcp` like `rule` → `pipeline`, §9.67) and the jobs
  `ScopeMiddleware` (`history.ForJob`: `finance.categorize` → `categorizer`; syncs, mail, Drive, extraction,
  payroll parsing → `import`; `actions.execute` → `action` with the proposal as the run, resolved by the trigger
  to `agent` or, for a rule's proposal, `pipeline`; `actions.revert` → `user`; everything else `pipeline`; the run
  id is derived from the River job id, so retries are one run). No actor ⇒ `system`, no run; a malformed setting
  degrades to that, never fails the write; a write without a scope (pg_restore, owner migrations) records nothing.
  The actor id is the scope's user.
- **Privacy.** A history row copies the record's owner and household; its visibility is `household` only when the
  record was shared both before and after the change, so a value from a private period never reaches the spouse,
  even after the record is shared. INSERT policy: own row, or a household row (a member changing the spouse's
  shared booking writes the owner's history row), and `actor_id` must be the writer. When the owner un-shares or
  deletes a shared record, the triggers turn its earlier household rows private (`entity_changes_hide`: UPDATE of
  `visibility` only, own rows only, towards `private` only), so the spouse keeps no old values of a record they no
  longer see. Otherwise append-only for the app; DELETE only by the owner (prune). The system role sees `(id, owner_id, household_id)` only. A private change of
  the spouse's record inside the writer's statement (a foreign-key action: deleting a household rule nulls
  `category_rule_id` on the spouse's private bookings; a cascade from a shared tax year) is not recorded, so history
  never fails the module's write. The owner's own delete leaves a private marker, so to the spouse deleting and
  un-sharing look alike.
- **API** (`api/history.yaml`, module `internal/history`): `GET /history/{table}/{id}` (newest first),
  `GET /history/runs?days&actor&limit` (recent runs among visible rows), `GET /history/runs/{run_id}` (changes +
  a preview: the revert run in a rolled-back transaction), `POST /history/runs/{run_id}/revert`. A revert folds
  the run per record (first old, last new value per column), locks each record (`FOR UPDATE`, lock order by table
  and id) and restores the old values only where every column still holds the run's new value; otherwise the
  record is listed (`changed_since` with the columns, `not_allowed` when RLS or a guard refuses — each record is
  a savepoint —, `gone`, `not_revertable` for generated columns only, and for a booking, split head or split part when the
  run also created or deleted rows of that booking family — saving a split cannot be undone column by column; the
  split's own undo is the way back; for a document whose stored file the run replaced — rotation, deleted pages, an
  unlocked PDF, «restore the original» — whose replaced blob is gone, `fileColumns`; the document's own «restore the
  original» is the way back). Columns a pipeline derives from data history does not keep (a document's status,
  page count, page proposal, GiroCode and extraction stamps, `derived`) are never restored. Records the run
  created or deleted are counted as skipped, never touched. At most 5 000 updated records per revert (`run_too_large`, 409; the run detail then says `too_large` instead of an
  empty preview). The revert is a run
  of the person's own and can be reverted again. It bypasses module events: the UI invalidates all queries;
  derived server-side figures follow on their modules' next run.
- **Retention.** `history.periodic` (03:47 Berlin, not on start) fans out over members; `history.prune` deletes the
  member's own rows older than two years, 20 × 5 000 per run.
- **UI** (`web/src/components/history`): `HistoryDrawer` (one line in a module's detail view:
  `<HistoryDrawer table="transactions" id={open ? tx.id : null} onClose={…} />`) lists who changed what (old → new,
  common columns and run labels named in ru/en) and opens a run's review with the revert preview and an explicit confirmation;
  `HistoryCard` in Settings lists the last 30 days' runs by actor. `HistoryButton` (the one line a view adds) opens
  the drawer over the view: in the booking drawer (money), the document page header, each tax item row and the
  subscription drawer. `ui/Drawer` keeps a stack of open drawers: Esc closes only the top one and closing it hands the
  docked layout and focus back to the drawer below.
- **Cross-wiring (wave f).** A bulk edit of bookings (§9.57) takes the request's history run as its own id, so the
  bulk run, its undo and «Отменить этот запуск» (Revert this run) name the same run (a second bulk edit in one run gets a fresh id); the
  undo is a run of its own. A documents bulk edit is the request's run. Unlocking a checkpoint or a booking and locking
  it again (§9.56) record the request's run (`unlock_run_id`, `run_id`, `relock_run_id`) beside the reason. A revert
  honours a reconciliation lock like the module's own edits: a locked booking, or a split head or part of one, is
  `not_allowed` (`revertGuards`; the lock trigger's `LH409` counts as a refusal, never fails the revert).

### 9.56 Reconciliation checkpoint and lock after filing (Reconciliation, «Сверка»)
Migration `20270105050000_finance_reconcile_views.sql`; `internal/finance/reconcile.go`, `reconcile_http.go`,
`reconcile_tax.go`, `internal/tax/filed_guard.go`; API `GET|POST /finance/reconciliations`,
`GET /finance/accounts/{id}/reconcile`, `POST /finance/reconciliations/{id}/unlock`,
`GET /finance/transactions/{id}/lock`, `POST /finance/transactions/{id}/unlock|relock`; web
`web/src/modules/money/ops/` (`ReconcilePanel`, `TxLockSection`).
- **Checkpoint.** `finance_reconciliations` (owned by whoever reconciled, the account's visibility: either member
  reconciles or unlocks a shared account; a trigger on `accounts` carries the owner's rows along when the account is
  shared or unshared) stores day, statement balance, computed balance, basis, status `matched|mismatch|unlocked` and
  the count and sum of the account's bookings through the day. The computed balance is the latest matched checkpoint
  on or before the day plus the bookings since (`checkpoint`), else the opening balance of the account's earliest
  CAMT.053 file (OPBD, or PRCD + 1 day; `finance_imports.opening_balance|opening_from`) plus the bookings from its
  first day (`opening`), else the sum of all bookings (`zero`) — never the bank's or a file's closing balance, which
  is what the statement is checked against (it would always «match»); confirmed duplicates and other
  currencies are left out (as the feed guard does). Equal to the cent → `matched`; else `mismatch`, which locks
  nothing and gives the caller a private to-do «Сверка … не сходится» (Reconciliation … does not match; tasks port, dedupe `finance.reconcile:<id>`),
  closed by a later match of the account. A matched checkpoint shows **drift**: the bookings through its day now
  against then (stored late, changed or removed since).
- **CAMT one click.** `GET …/accounts/{id}/reconcile` pre-fills the last statement file's closing balance (CLBD,
  already stored as the account balance) and day when the latest import is a CAMT.053 (`source camt`, the import id;
  only the importer sees the import), else the bank's balance; the import result in Accounts offers «Сверить: остаток
  X на дату» (Reconcile: balance X on date) right away.
- **Lock.** A booking is locked when a matched checkpoint of its account covers its day and it has no active unlock
  (`finance_tx_locked(tx, account, day)`, read under the caller's RLS). The trigger `transactions_lock_guard` refuses a
  change of amount, currency, day or account and a delete (SQLSTATE `LH409`; deleting the whole account still takes
  its bookings); the service refuses a person's category/tax tag (`setCategory`: hand, actions, bulk), split, pairing
  decision and cash entry edits (`ErrLocked`), and «apply rule to existing» / undoing a category action skip or refuse
  locked bookings (person-started). The API answers **409 `locked`**. Pipelines (categoriser, import-time rules,
  stories, pairing) are not blocked — what they change after filing is the filed guard's business.
- **Unlock.** One booking: `POST …/unlock {reason}` (`finance_tx_unlocks`, the booking's visibility, either member on a
  shared booking) until «Закрепить снова» (Lock again) or the next matched checkpoint covering it; a whole checkpoint: `POST
  /finance/reconciliations/{id}/unlock {reason}` (status `unlocked`). Both keep who, when and why; events
  `finance.reconciled` and `finance.transaction_lock_changed` (ids and status only). With the change history (§9.55)
  the unlocked booking's edits are recorded like any other, and the unlock and relock keep the request's history run
  (`unlock_run_id` on the checkpoint, `run_id`/`relock_run_id` on the booking's unlock); a history revert never
  changes a locked booking.
- **Lock after filing (tax).** When a tax year is `filed`, `assessed` or `final`, the guard keeps the state of every
  booking and document behind a non-rejected tax item of that year (`tax_filed_snapshots`: date, amount, currency,
  account, category, tax tag, split parts; document type, date, total, tax category, file hash) the first time it
  sees it, through the consumer port `tax.FiledEvidence` (adapted in main from `finance/port.BookingStates` and
  `documents.Service.RecordStates`). A later difference is finding **R110** «Изменено после подачи {year}» (Changed after filing {year}) with the
  changes in both languages (`.removed` when the record is gone — reported only by the run of the record's owner,
  `record_owner_id`: the spouse cannot tell removed from made private and leaves those findings alone); key = record + digest of the
  new state, so another change after a dismissal is a new finding. Back to the filed state → resolved; `Evaluate`
  never resolves R110 (`resolveStale`). A year opened again drops its snapshots and R110 (a
  `tax.year_updated` queues every member, each clearing their own private snapshots). Runs on
  `finance.transaction_categorized`, `finance.cash_updated`, `finance.transaction_lock_changed`,
  `finance.account_updated`, `document.extracted|updated|deleted`, `tax.year_updated|item_changed` (only for members
  who see a filed year; debounced 1 min, `tax.filed_guard`) and nightly (`tax.filed_guard_all`, run on start, one job
  per member of a household with a filed year; no LLM; dismissed findings stay dismissed). Baseline of years already
  filed at deploy = their state at the first run.
- **Privacy.** Snapshots and findings are household only when the tax item is shared and the record is visible to both
  (a finding follows the record's visibility now, not the baseline's: a record made private gives its owner a private
  finding);
  a private booking's or document's snapshot and finding stay with its owner (the spouse's run never sees them).
- **Tests.** DB (finance): CAMT import → one-click match → categorise/split/amount/delete refused (409 via HTTP) →
  unlock with reason → edit → relock; checkpoint basis, mismatch to-do and its closing, drift from a late booking,
  unlock of checkpoints, account deletion with locked bookings; spouse on a shared account, private account invisible,
  sharing carries the checkpoint. DB (tax): recategorised booking behind a filed 2025 item → R110 (ru/en text),
  Evaluate keeps it, revert resolves, removed variant, re-open clears; private record stays private; handler
  queueing. Vitest: drawer lock/unlock, account reconcile form with drift, one-click after a CAMT import.

### 9.57 Bulk edit and saved views on bookings and documents
Migration `20270105050000_finance_reconcile_views.sql`; `internal/finance/bulk.go`, `views.go`,
`internal/documents/bulk_docs.go` (hand-written `POST /api/documents/bulk`, mounted in `server/app.go`); API
`POST /finance/transactions/bulk`, `GET /finance/bulk-runs`, `POST /finance/bulk-runs/{id}/undo`,
`POST /finance/transactions/search`, `POST /finance/transactions/export`, `GET|POST /finance/views`,
`PATCH|DELETE /finance/views/{id}`; web `/money/views` («Виды» (Views), `ops/ViewsTab.tsx`), selection mode and `BulkBar` on
the transactions list, `PinnedViews` on the overview.
- **Bulk edit (bookings).** By ids or by a view filter, at most 500, in one transaction: `set_category` (through
  `setCategory`, so tags, pairing and events behave as a category set by hand; no rule learning), `set_tax_tag` and
  `remove_tax_tag` (manual tag). Skipped and counted: locked (§9.56), split (§9.47: edit the parts), the other member's
  private bookings (`forbidden`), already so (`unchanged`); each booking in a savepoint. Every changed booking's state
  before and after is kept (`finance_bulk_runs` / `finance_bulk_run_items`, private), so **undo** restores the run as
  a whole; a booking changed again since (state ≠ after) or locked now is left alone. Owner-only columns (transfer,
  pairing) are restored only for the owner's bookings. The run id is the change history's run of the request
  (§9.55), so «История» (History) reverts the same bookings. Booking visibility is not a bulk operation: it follows the account (§9.14). Member and trip are not
  booking columns (split parts, tax trips register) and stay where they are edited.
- **Bulk edit (documents).** Share / make private and «где бумажный оригинал» (where the paper original is) for up to 200 of the caller's own
  documents in one transaction (derived rows follow, `document.updated` per document); the other member's are counted,
  never changed. Adding to a case uses the cases API per document.
- **Views.** `saved_views(owner, module bookings|documents, name, filter jsonb, pinned, visibility)`, private by default,
  shareable, at most 100 per person, unique name per module. A bookings filter is validated as `BookingFilter`:
  scope, day range, account, category (parent includes children and split parts), tax tag or `none`, direction,
  absolute amount min/max, counterparty (contains, also merchant / display name), IBAN (exact, normalised), has
  receipt (a visible mail/document payment link), text. A documents view stores the documents list's query
  parameters (whitelisted keys and characters). Pinned views (the caller's own) show on /overview.
- **Search and CSV.** `search` pages the matching bookings (keyset) with the count and EUR sums of **all** matches;
  `export` writes the same rows as CSV (semicolon, UTF-8 BOM, decimal comma, headers in the caller's language,
  formula-safe cells, at most 10 000 rows, else 400), so the CSV's sum equals the view's total. Documents CSV is made
  in the browser from the list shown (up to 500 rows).
- **Tests.** DB: 30 bookings tagged at once and restored by undo (a tag of its own comes back); filter run by the
  spouse with locked/split/forbidden counts; undo leaves a booking changed since; «Amazon > 50 €, 2026, no receipt»
  saved, reloaded (pinned), searched with paging and totals, CSV sum = total; sharing, spouse cannot edit; documents
  view validation; documents bulk with the spouse's and an invisible document; HTTP round trip of every endpoint.
  Vitest: select and tag two bookings, undo; view filter → search body, save, export; documents share; pinned views
  on the overview.

### 9.58 Source health (Status, «Состояние»)
Module `syshealth`, migration `20270105030100_syshealth_sources.sql`, API `/api/syshealth/*`, web module `syshealth`
(`/health-sources`, section «Помощник» (Assistant)). Evidence: Actual (GoCardless errors not shown), Lunch Money «status active despite
sync issues», Firefly III #3456.
- **Read.** The page reads River's `river_job` live in the caller's scope (River's tables have no RLS: the filter is
  explicit): the caller's own jobs (`args.user_id`) and unscoped system jobs (`fx.sync`, fan-outs, the dispatcher), finished
  within 8 days or unfinished, the newest 25 per (kind, account, state) so a burst of one kind hides no other (20 000 rows
  at most); the LLM counts are a separate count over all of them. Never `args` beyond a hash of `account_id` /
  `connection_id` (the subject, never shown), never the trace — only kind, state, attempts, the redacted error class
  (§9.2) and times. Unscoped fan-out kinds of a member's own source (`mail.sync_all`, `drive.poll`, `calendar.poll`,
  `finance.periodic_sync`, `invest.ibkr_daily`, `shipments.poll`) count as background jobs: they neither keep the
  member's source fresh nor show it (or alert it) to a spouse without that connection. Kinds map to sources: Gmail (`mail.sync_*`, backfill, attachments, labels), Drive,
  Calendar, banks (`finance.sync_*`, plus finance's feed health: accounts in view, stale ones, the last sync), IBKR, DHL,
  embeddings, ECB rates, LLM (any kind on `llm_live`/`llm_bulk`), other background jobs. Status per source: failing (its
  latest outcome is a failed attempt), stale (last success older than the source's interval: Gmail 12 h, Drive 24 h,
  Calendar 48 h, banks/IBKR 72 h, ECB 4 days; or a stale bank account), ok, idle (left out).
- **Remembered.** Job `syshealth.scan` per member (every 15 min and on start, fan-out over `users`) stores per job kind —
  and within it per subject (account), so one account's success never hides another's failures — the last success and
  failure, the failed attempts since that subject's last success and the last error class in `syshealth_kinds`
  (private; a subject without jobs for 8 days is forgotten), so «last success» outlives River's 24 h retention. A row is
  rewritten only when a failure changed or a last success moved by an hour, and `syshealth.updated` is published only
  when a source's status changed or an alert opened or closed. After 3 failed attempts in a row an integration gets one
  private to-do through the tasks port (`syshealth.failing:<source>:<last success>`, ru/en title, source name, count and
  error class only) and the event `syshealth.source_failing` (private; ids/enums); it closes when the source succeeds
  again (`syshealth_alerts`). `syshealth.updated` (private) refreshes the page.
- **Retry.** `POST /syshealth/jobs/{id}/retry` makes a discarded, cancelled or failed-retryable job available again as
  River's `JobRetry` does (one more attempt when all were used) — only the caller's own jobs and system jobs; a unique job
  already queued, a running one or the spouse's job is 404.
- **LLM.** Today's spend from the accountant (`llm.Accountant.SpentToday`, the same figure the budget gate uses) against
  `LLM_DAILY_BUDGET_USD`, the last 7 days from `llm_usage`, and the LLM-queue jobs' calls and failed attempts over 24 h
  (the caller's and system jobs). Household-wide spend, no content.
- **Freshness.** `GET /syshealth/freshness` lists the integrations in view with status and last success, for the
  «as of» stamps on /networth, /forecast and /budget: `FreshnessStamps` (web `syshealth`) under each page's title
  names the integrations behind its figures — banks, IBKR and ECB on /networth, banks and ECB on /forecast and
  /budget — with «N ago», a stale or failing one marked, linking to «Состояние» (Status); idle sources and sources not in view
  are left out, and nothing shows while loading or on an error.
- **Privacy.** The spouse never sees the owner's mail, bank or broker jobs, alerts or rows: a joint account's sync that
  ran in one member's scope shows only to that member (its staleness reaches both through the feed health).

### 9.59 Phone capture: share target, camera, offline outbox
Web module `web/src/modules/capture` (`/capture`), service worker `web/src/sw.ts`, middleware
`sdk/httpx/idempotency.go`; the key table is in `20270105060000_settle.sql`.
- **Share target.** `public/manifest.json` declares `share_target` (POST multipart to `/capture/share`: `files`
  (PDF, images), `title`, `text`, `url`) and a second shortcut `/capture?camera=1`. `src/sw.ts` is built as its own
  Rollup entry to `/sw.js` (no imports, classic script, scope `/`; registered by the capture module in production
  builds). It **caches nothing** and touches only two requests: the share POST — files stored in IndexedDB
  (`lifeholder-share-inbox`, ≤ 20 files / 60 MB, else `?shared=too_big`), answered with 303 to
  `/capture?share=<id>` — and the sign-out navigation `/oauth2/logout`, on which it deletes the share inbox and every
  `lifeholder-capture:<user>` outbox and `lifeholder-cash:<user>` queue (a shared photo filed as cash waits there). A
  share POST another web site sent (`Sec-Fetch-Site` cross/same-site, or a foreign referrer) is refused with
  `?shared=foreign` and stores nothing; a site that also hides its referrer is not caught, but its file only waits
  in the inbox until the person files or discards it. Without an installed worker the POST reaches the server: a public route
  (`captureShareFallback`, outside `/api`, reads no body) answers 303 `/capture?shared=lost` instead of 405.
  iOS Safari has no Web Share Target (as of iOS 18): there the page's file picker («Выбрать PDF или фото» (Choose a PDF or photo), which
  opens Files) and camera button cover it.
- **Filing.** `/capture` lists what was shared and what the camera or file picker took, and asks what it is:
  «Документ» (Document) or «Чек к покупке» (Receipt for a purchase) — the files go to the person's outbox and are uploaded as the person's **private**
  documents (the receipt matcher, §9.18, links a receipt to its payment), or «Трата наличными» (Cash expense) — a small form that
  enqueues a cash entry with the photo through the cash module's own queue (§9.48) — the photo is a **private**
  document also on a household wallet. An item leaves the inbox only
  once filed (or discarded).
- **Layout.** One column on a phone; on a wide screen the page fills the content area (no page `max-width`): camera
  and waiting items on the left, the outbox beside them (`.cols`, wrapping under ~800px of content in the same
  order, camera first so its two big buttons stay at the top on a phone). The outbox card is always there: with
  nothing waiting it says «Очередь пуста» (The queue is empty) and what happens to a file (private documents, read for dates and amounts,
  a receipt finds its payment, offline it waits on the phone) with a link to the documents — an empty queue used to
  leave the right half of a wide screen blank. The cash form's fields keep 32rem, the lead 75ch. `styles/components.test.ts` fails on any module's
  `.*-page` rule with a `max-width` in px/rem/em, so no page goes back to a narrow cap.
- **Camera.** `<input type=file accept=image/* capture=environment>`; `edge.ts` crops the photo to the paper
  (median border brightness as background, rows/columns with ≥ 10 % differing pixels on a 160 px probe, kept
  when the box is < 15 % or > 92 % of the frame) and re-encodes JPEG ≤ 2400 px, all with canvas, no pdf.js; any
  failure keeps the original.
- **Offline outbox.** `outbox.ts` (IndexedDB per signed-in person, memory fallback): items carry an
  Idempotency-Key (`cap-<uuid>`), are sent oldest first on load, on `online` and every 30 s while something waits;
  a network error, 5xx or 409 `idempotency_in_progress` (the first request still running, another tab sending
  the same item) stops the run and leaves the rest — the item is not written back, so a tab never revives what
  another tab sent; any other 4xx marks the item with its reason («Удалить» (Delete)).
  Items are removed once the server took them.
- **Idempotency-Key (server).** `httpx.Idempotency` sits in the authenticated chain after CSRF and acts only on
  `POST /api/cash/entries` and `POST /api/documents` carrying the header (8–100 of `A-Za-z0-9_.:-`, else 400):
  the first request claims `(owner, key)` in `http_idempotency_keys` (private, RLS), its response (status,
  content type, body ≤ 256 KiB) is stored and replayed for a retry with `Idempotent-Replayed: true`; a retry while
  the first still runs gets 409 `idempotency_in_progress`, the key on another endpoint 422; a 5xx, an oversized
  body, a failed store write or a 4xx written after the client hung up (a multipart body cut between parts)
  releases the key so the retry runs again; a claim without a response for 10 min (its request died in a
  restart; longer than the server's read + write timeouts) is given up; keys expire after 24 h (pruned on the
  owner's next claim). Clients that send no key see no change; the cash entry's own `client_id` dedupe stays.
  The cash queue (§9.48, also the capture page's «as cash») sends keys too: the entry's is its `client_id`, the receipt
  photo's upload `<client_id>.photo`, so a retry after a lost response neither stores the photo twice nor books
  twice; 409 `idempotency_in_progress` waits for the next flush like the outbox. The chain is auth → history actor
  (§9.55) → CSRF → Idempotency-Key; a replayed response writes nothing, so it records no history.
- **Tests.** Vitest: the worker (share POST → inbox + 303, empty share, pass-through, sign-out clears), outbox
  (three captures made offline go out exactly once after reconnecting, also when a response was lost), edge crop,
  the page (shared PDF filed offline then sent with the key, photo → cash entry with receipt, notices). Go: the
  middleware against the real table (replay, per-owner keys, 5xx release, expiry, 409 while running) and through
  the composed chain on `/api/cash/entries` and `/api/documents` (`TestEndToEndWaveFCrossWiring`).

### 9.60 Energy and utilities: meter readings, Abschlag check, Preisgarantie end (Meters, «Счётчики»)
Migration `20270105020000_retention_utilities.sql`; new module `internal/utilities` (API `/api/utilities…`, web
`/utilities`).
- **Contracts** (`utility_contracts`): electricity, gas, water, district heating; provider, the name the debits carry
  (`payee`, default the provider), Kunden-/Vertragsnummer, Zählernummer, meter unit (kWh / m³ with a kWh-per-m³ factor
  for gas, 10.5 assumed when missing and flagged), Arbeitspreis (ct per billed unit), Grundpreis (€/year), monthly
  Abschlag, start of the billing year, Preisgarantie end, an optional «Договоры» (Contracts) subscription id (§9.20, no FK),
  reading reminders. Household-visible by default and co-edited by both (co-owned UPDATE policy); only the owner
  shares, unshares or deletes. Readings (`utility_readings`, one per contract and day, source manual / photo / bill)
  and payment sums (`utility_payments`) belong to the contract's owner with its visibility (`entered_by`/`payer_id`
  name the member; co-owned INSERT for a shared contract). Unsharing drops the other member's payment sums.
- **Meter photo** (`POST /utilities/scan`, multipart, allowed past CSRF like documents): Claude reads the counter and
  the Zählernummer (`meter_reading.v1`, strict schema, «never guess a digit»; the photo is untrusted data and never
  stored), the meter number picks the contract, the person confirms (or corrects) and saves it as a reading. Bounded
  by the daily LLM budget (`ErrBudgetExceeded` → 429) and 30 photos per member and day; no model → 503.
- **Run** (`utilities.run` per member: debounced on finance booking events when the household has a contract, daily
  08:50 and on start — the fan-out selects only members of households with a contract): the member's **own** EUR
  debits of the last 24 months that name one contract (customer number in the purpose wins over the name, which must
  stand as whole words — «EWE» never matches «Gewerbeamt»; a debit fitting several by name only is skipped; more
  than 3 × the Abschlag, or without one 3 × the median debit found, is a Nachzahlung, not an Abschlag) are summed
  per month into `utility_payments` (sums only: a contract paid from a private account shows the spouse the sum,
  never the account). For the member's own contracts it keeps the to-dos (tasks port, the contract's visibility,
  source `utility_contract`, resolver to `/utilities`): the Preisgarantie deadline six weeks before the end (a new end
  closes the old one; the note says the guarantee excludes Netzentgelte, levies and taxes and names §41 Abs. 5 EnWG),
  «Nachzahlung/Guthaben ≈ X € expected» when the projected balance is off by more than 15 % of the year's cost (closed
  once it is not), and the reading reminder: one to-do per month (`utilities.readings:YYYY-MM`, due the 1st, made on days 1–15
  only, the previous month's closed when it opens; a dismissed month stays closed; reminders off on every own
  contract, or deleting the last one, closes the open one and makes no more). Events `utilities.updated` only invalidate the UI.
- **Projection** (computed on read, `projection.go`): readings after the last meter change within 400 days, at least
  14 days apart; consumption per day × a year (gas and heat spread by the Gradtagzahlen ‰ table) × Arbeitspreis +
  Grundpreis, against the Abschläge of the billing year (paid ones found in bookings + the Abschlag for the months
  left, valued at the average paid when no Abschlag is set; the planned twelve when no debit was found; whole
  months from the first of the billing year's month) → expected Nachzahlung/Guthaben, gap %, a fitting Abschlag.
- **Jahresabrechnung check** (on read): the caller's visible extracted documents that contain the meter or customer
  number (`documents.BillDocuments`: one lookup per page for all contracts, numbers of ≥ 6 characters with ≥ 4
  digits, documents of the last five years, each bill with the numbers it names) are parsed for the Abrechnungszeitraum, consumption, Abschläge and the
  Nachzahlung/Guthaben; the Abschläge are compared with the debits found (when they cover ≥ 80 % of the period's
  months; off by > 5 € and > 3 %) and the consumption with the readings interpolated at the period's ends (> 10 %).
  A private bill stays its owner's: the spouse's view of a shared contract never includes it.
- **Amended by §9.71 (meters).** Readings belong to the meter (`utility_readings.meter_id`, unique per meter and day;
  `contract_id` is only the contract supplying that day, set null when it is deleted; sources gain `letter` and
  `portal`, kinds `actual`/`estimated`/`supplier_estimate`), so a reading on a switch day serves both contracts and
  `ConsumptionBetween` runs per meter. The meter photo matches the meter by `meter_norm` or MaLo (two contracts on one
  meter no longer cancel each other out; a number on meters of several owners still picks none) and saves on the
  meter (`POST /utilities/meters/{id}/readings`); the contract route maps to its meter. The projection runs within the
  contract's supply window and across its price steps.

### 9.61 Full open-format export per member (Data export, «Экспорт архива»)
Module `export`, migration `20270112010000_export.sql`, API `/api/export*` (`api/export.yaml`), web module `export`
(`/export`, section «Бумаги и дела» (Papers & cases) after «Поделиться» (Share)), wiring `server/wire_export.go`. Evidence: Grocy #129
(54 👍), Paperless-ngx discussion #9904 (52 👍) and CSV list export (112 👍), Maybe archived July 2025 with CSV only, HN
37520374 (lock-in, heirs). Not the backup (that is a `pg_dump` of the database): the archive is for a Steuerberater, a move to
another tool, and the surviving spouse when the app is gone.
- **Scope.** What the member sees: own rows always, the spouse's **shared** rows only when «общие данные» (shared data) is ticked;
  the spouse's private rows never (RLS, plus the builder's explicit owner/shared filter on every row and document).
  Mail (§9.11): the `mail/emails` table and documents made from mail attachments are written only when the member
  ticked mail **and** confirmed it for this run (`confirm_mail`, else 422 `mail_confirm_required`;
  `mail_confirmed_at` stored), and only the member's own; the spouse's mail never, even shared mail-derived documents.
  The mail adapter reads `emails` in the member's scope with an explicit owner predicate (mail exports no read
  service; the rows are private by CHECK).
- **Contents.** Per table one CSV (`;`, UTF-8 BOM, header in the chosen language, decimal comma for de/ru, ISO dates,
  formula-safe text) and one JSON file (`{schema_version, table, columns, rows}`; exact values: amounts as decimal
  strings, dates ISO 8601, `null` unknown); the builder prepends `owner` (`me`/`partner`) and `shared`. Sources
  (consumer-owned `export.Source`, adapted in main): finance accounts + bookings, contracts/subscriptions, tax
  years + items (with visible evidence refs), payslips, broker accounts + positions, receivables, inventory, to-dos
  (open + last 200 closed), mail, comments (`comments/comments`: every comment of a thread the member sees, owned by
  its author, so the spouse's replies go in only with household data; `comments/requests`: questions and review
  requests, owned by the asker; §9.63) and the member's own LLM call log (`llmlog/calls`: no content, classes as
  `class:count` lists; §9.62). Documents: `documents/index.{csv,json}` and the files in
  `documents/<year>/<doc_type>/<YYYY-MM-DD>_<title>_<id8>.<ext>` (ASCII names, umlauts/Cyrillic transliterated;
  PDFs and images stored, text deflated). Summaries (`summaries/`): the Ausfüllhilfe per tax year
  (`tax.WriteSheetHTML`) and the Notfallordner (§9.39). The household tick reaches summaries too (`Query.Household`):
  without it the binder is «mine» without open releases, and the joint Ausfüllhilfe (`Summary.Household`) is left
  out as skipped `household`. Tables a module reads only in part (to-dos: 200 open + 200 closed) are listed as
  skipped `limit`; mail of the tax year is bounded in Europe/Berlin. `manifest.json` (schema_version 1, preset, scope
  ticks, CSV dialect, every table with columns/types/rows, every file with size + SHA-256, skipped items with a
  reason code), `schema/export-v1.schema.json` (JSON Schema of the manifest and table files), `README.{de,en,ru}.md`.
  A module that fails is listed as skipped (`source`), the rest is written; documents beyond 8 GiB are `too_large`.
- **Restore-readability.** `export.ReadArchive` reads an archive without the database: refuses a newer
  `schema_version`, checks every file's checksum and size against the manifest, that no file is unlisted, each
  JSON table's columns and row objects, and that each CSV has the same header width and row count. Every test
  archive goes through it.
- **Steuerberater preset** (`tax_advisor`, one tax year ≤ the current one): tax year + items, the year's Ausfüllhilfe,
  the year's tax documents (`documents.TaxDocuments`), the year's tax-tagged bookings, the year's payslips (and own
  mail of the year when ticked). The README (German first) names the filing deadline with an advisor — § 149 Abs. 3
  AO, last day of February of the second following year; 2023/2024 Art. 97 § 36 Abs. 3 Nr. 1 EGAO (31.05.2025 →
  02.06.2025, 30.04.2026) — and without one (§ 149 Abs. 2 Satz 1 AO, 31 July), each moved off a weekend (§ 108 Abs.
  3 AO; e.g. 2025 → 01.03.2027) and marked when passed; § 57 Abs. 1 StBerG (secrecy) and § 147a Abs. 1 AO (retention
  duty only above 500 000 € Überschusseinkünfte, per spouse when joint, six years). Checked on gesetze-im-internet.de
  2026-11-22 (`export/readme.go`).
- **Build.** `POST /export/runs` inserts the run and enqueues `export.build` (default queue, priority 4, 2 attempts,
  13 min timeout — below River's 15 min rescue) in one transaction; one queued/running run per member (409
  `already_running`). The zip streams through a part writer into the blob store (envelope-encrypted parts of ≤ 16 MiB;
  each part's key is recorded on the row at once, so a crash leaves no unknown blob); tables are buffered in temp
  files (the zip has one open entry; document files are read fully before their entry). A retry starts over and
  drops the earlier parts; a failure stores a content-free class (`timeout`, `interrupted`, `storage`, `archive`,
  `temp_files`, `internal`) and deletes the parts. No LLM, no external call.
- **Download.** `GET /export/runs/{id}/download` (owner only; 409 `not_ready`, 410 `expired` from the expiry second
  on, 503 `busy` beyond 2 concurrent downloads after 20 s) streams the parts one at a time as `application/zip`
  (`no-store`, `nosniff`, sandbox CSP), moving the write deadline on per MiB so `WriteTimeout` does not cut a large
  archive; the browser takes it as a plain link. Counts downloads.
- **Expiry and to-dos.** A ready archive stays 7 days; a private to-do «Скачайте архив экспорта до …» (Download the export archive by …; tasks port,
  dedupe `export.ready:<run>`, due the expiry day, ru/en) is closed by the first download, a delete or the expiry.
  `export.periodic` (hourly at :41 and on start) fans out (system path; granted non-content columns only) to members
  with a due run — on start with nothing due it enqueues nothing — and `export.expire` deletes expired parts
  (status `expired`), fails runs still running after an hour or queued after a day (`interrupted`), and deletes runs
  ended over 30 days ago. A running run cannot be deleted (409 `already_running`). Event `export.updated` (private, ids only)
  refreshes the page; the page also polls every 3 s while a run is in the making.
- **Tests.** Pure: full round trip through `ReadArchive` (own + shared rows, the spouse's private row dropped, CSV BOM /
  decimal comma / formula safety / quoting, document tree, summaries, three READMEs, JSON Schema), own-only, mail
  ticked (own mail and own mail documents only), files off, failing module skipped, Steuerberater README deadlines
  (ru/de), deadline table with weekend shifts, tampered file and newer schema refused, cell formatting, slugs,
  table rules, part split/join. DB: isolation (`PrivateOnly`), create → build → download → spouse 404 → expiry
  → fan-out → purge, input rules and mail confirmation, one at a time per member, spouse's archive without the
  other's mail documents, stale run, failed storage with a content-free class, HTTP round trip. Main: the mail adapter
  reads only the own mailbox and nothing without the tick; e2e over the real modules (documents of both members,
  every table present, no module skipped). Vitest: list/download/delete, mail confirmation gate, Steuerberater year,
  busy state, translated errors.

### 9.62 LLM redaction and «which model saw what» («Что видели модели»)
Redaction in `sdk/llm` (`redact.go`, `redact_model.go`); new module `internal/llmlog` (API `/api/llmlog…`,
web `/llm-log` under «Помощник» (Assistant), the switches also in Settings); migration `20270112020000_llm_log.sql`.
- **Where.** `Provider.Model` wraps the whole route (Claude, the OpenAI-compatible backend, fallback either way) in one redaction
  layer, so every caller — mail triage, documents, payroll, finance, tax, subscriptions, invest, utilities, search,
  the agent — passes through it and both backends see the same masked request. It masks the system instruction,
  every text part, tool results (`FunctionResponse`) and the history's tool calls; the caller's request is copied,
  never changed. Answers (text and tool-call arguments) get the originals back, so an extraction's JSON, a chat
  answer or a tool call carries the real value: placeholders are reversible and per request (`[IBAN_DE_1]` — an
  IBAN keeps its country, nothing else; `[TAX_ID_1]`, `[SV_NR_1]`, `[DOC_NO_1]`, `[CARD_1]`, `[PHONE_1]`; the same
  value is one placeholder; a bracket the model dropped is tolerated). Files (PDFs, images) cannot be masked and
  go as they are; the log counts them.
- **Classes** (detection priority; an earlier class wins an overlap), each checked, not just pattern-matched:
  `iban` (country length + ISO 13616 mod 97; a valid prefix is cut from «… 00 BIC»; the SEPA creditor id fails it),
  `card` (13–19 digits, ISO/IEC 7812 Luhn, Visa/Mastercard/Amex/Maestro/UnionPay/JCB prefixes; `****1234` stays),
  `social_security` (Versicherungsnummer: §147 Abs. 2 SGB VI, check digit of §2 Abs. 6 VKVV — the letter as its
  alphabet position, weights 2,1,2,5,7,1,2,1,2,1,2,1, sum of digit sums mod 10), `tax_id` (Steuer-ID: §139b AO,
  §1 StIdV «zehn Ziffern und eine Prüfziffer», ISO 7064 MOD 11,10, first digit not 0, one digit two or three times
  in the first ten — and only next to its label «Steuer-ID/IdNr/Identifikationsnummer/Tax ID/ИНН» or printed
  2-3-3-3, since any 11-digit number passes the check one time in ten), `id_document` (passport, ID card and
  residence-permit numbers — §4 Abs. 2 PassG, §5 PAuswG, §78 AufenthG: a serial of letters and digits — next to
  their label, German, English or Russian; MRZ number lines per ICAO 9303), `phone` (+/00 with a country code;
  national 0… numbers only next to «Tel/Telefon/Mobil/Handy/Fax/тел»). Amounts, dates, VAT ids and order numbers
  are not masked (tests). The legal basis for doing it at all is data minimisation and privacy by design (Art. 5
  Abs. 1 lit. c, Art. 25 DSGVO) towards the processors (the configured LLM providers), and §139b Abs. 2 AO
  limits what a private party may do with the IdNr.
- **Per-task allowlist** (`taskKeeps`): `document_extraction.v1` keeps `iban`, `tax_id`, `social_security`,
  `id_document` — its `full_text` is the verbatim record that GiroCode/payments (§9.18, §9.51), pension (§9.43),
  permits (§9.40) and the Bescheid check (§9.37) parse, and a placeholder the model failed to copy would corrupt it
  for good; phones and cards are still masked there. Every other task masks every class (extractions that return
  a value get it back through the placeholder). A caller may add `Policy.Keep` for one call. `Policy.Task` names
  the call (the Extractor fills it from `ExtractRequest.Task`; the agent uses `agent.turn`/`agent.memory`).
- **Switches** (`llm_redaction_settings`, private, per member, default: every class masked): a member may send a
  class as it is («Отправлять как есть» (Send as is)); the member's switches apply only to calls in the member's own scope
  (the spouse's never route the owner's data), read through a 30 s cache; a settings read error masks everything.
  Calls without a scope are masked and not logged.
- **Log** (`llm_calls`, private by `CHECK`, append-only for the app role): one row per request a backend received
  (`metered`, under the Fallback), so a fallback shows both providers: task, provider, model, start, duration,
  tokens (input, output, cache read/write), outcome ok/error/refused, distinct values masked per class, values kept
  per class with the reason (task / setting), files sent as is. Never prompt or answer text. A call the budget
  stopped (`ErrBudgetExceeded`) sent nothing and is not logged. The write is synchronous, bounded to 5 s, and never
  fails the LLM call (a failure is a warning). Rows older than 400 days are pruned on the member's first call of a
  day; «Очистить журнал» (Clear log) deletes the member's own rows. No events, no jobs, no LLM calls of its own.
- **Page** `/llm-log` («Что видели модели» (What the models saw)): 30-day summary (calls per provider/model with tokens, masked and kept
  per class, unmasked files), the switches with each class's rule and the task allowlist explained, and the calls
  newest first (filter by task, keyset paging «Показать ещё» (Show more)). The spouse never sees it: the API reads under RLS.
- **Tests.** Go: detectors per class with false-positive cases (amounts, dates, USt-IdNr, Gläubiger-ID, bare 11-digit
  order numbers, `Passwort`, `****1234`), the VKVV and IdNr examples, round trip, masked request on both backends
  with an untouched caller request, tool results and tool calls, task keeps, fail-closed settings, unscoped and
  budget-stopped calls not logged, extractor JSON unmasked; module: provider → log → page, per-member switches,
  no content in the rows, paging, append-only, prune, clear, HTTP, `AssertIsolation` (private only) for both
  tables. Vitest: the page (rows, summary, paging, filter, switch, clear, en) and Settings.

### 9.63 Comments: «What is this charge?» («Что это за списание?»), ask the spouse, review assignment (Discussions, «Обсуждения»)
Module `internal/comments`, migration `20270112030000_comments.sql`, API `/api/comments…`, web `/comments` (section
«Главное» (Main), badge) and the panel `web/src/components/comments` hooked into the transaction drawer, the document page and
the contract drawer.
- **Threads follow the record's audience.** A comment on a shared booking (its account), document or contract goes to
  the record's household thread (both members); on the caller's own private record to their private thread (only the
  owner can see the record, so only the owner writes there). A thread never changes its audience: a record shared later
  gets a new household thread and the private notes stay private; a record made private again keeps its household thread
  read-only for its owner. Mentions (`@Name`, the first word or the full display name; explicit ids) count only in a
  household thread. Comments are not indexed for search and never reach the agent, MCP or an LLM.
- **Privacy by construction.** On top of the standard policies a RESTRICTIVE policy on `comment_threads`, `comments`
  and `comment_requests` passes a row only while `lh_comment_subject_vis(kind, id)` — a SECURITY INVOKER function that
  reads the record's visibility under the caller's own RLS — is not NULL (a new thread or comment also needs that
  visibility to equal its own). When the owner unshares the account or the document, the household thread, the
  spouse's **own** comments in it and the requests vanish for the spouse in the same instant, without a sync job; the
  owner still reads them. The service reads visibility through the same function, so the other member's private record
  is 404 like a missing one. This read and the cascading foreign keys below are the module's only reach into other
  modules' tables.
- **«Спросить супруга» (Ask the spouse) and review.** On a shared record a member asks the other one a question (text required) or
  assigns its review to either member (self included, note optional); one open request per thread, member and kind. The
  person asked (not oneself) gets a private to-do through `tasks/port` in **their** scope and locale (job
  `comments.request_task`), which notify pushes as `task.created` (no due day: at once, quiet hours respected). Its
  title names the asker and the kind of record only («Анна спрашивает про платёж» (Anna asks about a payment), «Проверить документ (просит
  Анна)» (Check a document (Anna asks))), the notes link the record — never the merchant, the amount or the question, because a to-do outlives a
  record made private again. The asked member's own comment answers their open questions; «Готово» (Done)/«Проверено» (Reviewed; either
  member), «Отозвать» (Withdraw; the asker), «Разобрались» (Sorted out) on the thread (closes all) or the sweep close a request, and the to-do
  closes with it (directly in the caller's scope, else job `comments.close_task` in the assignee's scope).
- **Sweep** (`comments.sweep` per member: daily 04:20 and on start, and 1 min after the member's
  `finance.account_updated`, `document.updated`, `subscription.updated` while they have open requests): open requests
  on records that are private now (only their owner sees them) are withdrawn, ≤ 200 per run, no LLM.
- **Deleted records.** `comment_threads` carries the record once more as a stored generated column per kind
  (`transaction_id`, `document_id`, `subscription_id`) with `REFERENCES … ON DELETE CASCADE`: deleting an account
  with its bookings, a cash entry, a document or a contract deletes its threads with every comment, request and
  read mark in the same statement — nobody could open them any more, so no comment text outlives its record (the
  system role keeps its fan-out columns only, §9.1). The to-do of the person asked is noted in their private
  `comment_todos` (ids only) before it is made; each member's sweep closes their to-dos whose request is no longer
  open in their sight. `finance.account_deleted`, `finance.cash_updated`, `document.deleted` and
  `subscription.updated` with `change=deleted` queue a sweep for every member (1 min later), the daily run catches
  the rest. A request closed while its to-do was being made closes that to-do at once.
- **Unread.** `comment_reads` (private) holds each member's «read up to» per thread; opening the panel marks the
  record's threads read. The badge (`GET /comments/summary`) counts threads with unread comments of the other member or
  an open request for the caller; the inbox (`GET /comments`, ≤ 100 threads) lists unread first with «для меня» (for me)
  (requests for the caller, unread mentions) and «мои вопросы» (my questions).
- **Why both spouses care.** A transaction either spouse concludes for the appropriate covering of the family's
  everyday needs entitles and binds both, unless the circumstances indicate otherwise (§1357 Abs. 1 BGB,
  https://www.gesetze-im-internet.de/bgb/__1357.html; not while they live apart, Abs. 3; who paid is irrelevant), and under joint assessment the spouses' incomes are added and they are treated as one taxpayer
  (§26b EStG, https://www.gesetze-im-internet.de/estg/__26b.html) — so «whose charge is this?» is a household question.
  The page cites §1357 as context only; it decides nothing legal.
- **Events** `comment.posted`, `comment.updated`, `comment.requested` (subject `comment_thread`, the thread's
  visibility, ids only) invalidate the UI; refs resolver `comment_thread` → the record's page.
- **Tests.** DB (`internal/comments`): a private record's note is invisible to the spouse through the service and SQL
  and no household thread can be planted on it; the ask flow (to-do in the asker's absence, title without merchant or
  amount, badge, the answer closes it); unsharing hides the thread and the spouse's own comment at once, a new comment
  goes private, the household thread takes no comment, the sweep withdraws and queues the close, sharing again brings
  it back; deleting the record takes its threads (comments, requests, reads) and the spouse's sweep closes their
  to-dos, records that still exist keep theirs, delete events sweep every member, a late to-do closes; review, resolve, authorship; contracts; isolation of
  all tables. Composed binary
  (`server/e2e_comments_test.go`): real camt.053 imports, the to-do through the real tasks module, the answer
  closes it, unsharing the account hides the thread from the spouse. Web: panel, inbox, badge, ru/en.

### 9.64 Small tax checks: bAV subsidy, §39a Freibetrag, Freistellungsauftrag, Kirchensteuer, ELSTER notices

Part of `tax` (no new module or section): a «Проверки» (Checks) view on the Tax page (`GET /tax/years/{year}/checks`, the
caller's view of the year) and four rules that land in the findings like every other (`rules_small.go`,
`params_small.go`, texts in `texts_small.go`; every value with its primary source and a verified flag).
- **R110 bAV employer subsidy.** Payroll now keeps the employer's bAV wage lines apart from the employee's
  Entgeltumwandlung (`payslips.bav_employer`, migration `20270112040000_tax_small.sql`; a bAV label with
  «AG-Zuschuss/AG-Anteil/Zuschuss/Arbeitgeber/employer» — not a bare «AG» in an insurer's name; ParserVersion 5, so
  `payroll.reparse` re-reads older rows deterministically, no LLM). `payroll/port.WageSummary.BAVEmployer` /
  `BAVMonths` reach tax. Per person and employer with an Entgeltumwandlung on the payslips: due = 15 % of the
  converted wage up to the SV-free 4 % of the BBG RV (§1 Abs. 1 Satz 1 Nr. 9 SvEV), «soweit der Arbeitgeber
  SV-Beiträge einspart» (§1a Abs. 1a BetrAVG; agreements before 2019 from 2022, §26a): 15 % while the wage before the
  conversion is within the (pro-rated) BBG KV, the employer's RV + AV share (10.6 %) up to the BBG RV, nothing above it.
  `none` (no employer line: hint, the subsidy may go to the insurer directly or a Tarifvertrag may deviate, §19),
  `below` (shortfall > 1 €: warn), `low` (paid but < 20 %, the Verbraucherzentrale rule of thumb: info). LLM-read
  payslips carry no employer line. Private when the wage summary is.
- **R111 Lohnsteuer-Ermäßigung.** The §39a Freibetrag a year's figures give: per spouse Werbungskosten above the
  Arbeitnehmer-Pauschbetrag (union fees on top from 2026) plus half (§39a Abs. 3) of Sonderausgaben §10 Abs. 1 Nr. 4
  (Kirchensteuer) and §10b above 36 € each, agB (Krankheit after the zumutbare Belastung, Pflege-Pauschbetrag,
  Unterhalt §33a) and 4 × the §35a credit (Abs. 1 Nr. 5c). The 600 € Antragsgrenze (Abs. 2 Satz 4) counts WK above
  the Pauschbetrag, Basis-Vorsorge §10 Abs. 1 Nr. 3 Satz 1, Sonderausgaben, §33 costs before the zumutbare Belastung
  and §33a/§33b Abs. 6. Timing: last year's figures project the running year until 30.11. (spread over the months
  after the application, Abs. 2 Satz 6 — in November only December), and from 1 November (Abs. 2 Satz 2; not
  1 October) the running year's figures project next year (one filed in January works from 1 January). Shown with
  the existing `lst_ermaessigung` deadline; NetMonthly ≈ Freibetrag × the marginal rate ÷ months; the text says a
  Freibetrag makes the return mandatory (§46 Abs. 2 Nr. 4). Below 100 € no finding; below the limit `below_limit`.
- **R112 Freistellungsauftrag split.** The Sparer-Pauschbetrag (1,000 €, spouses 2,000 € as one gemeinsamer
  Auftrag per bank, §20 Abs. 9, §44a) across the domestic banks by this year's positive income there (rounded up to
  10 €, the rest to the bank with most income); foreign brokers (IBKR) take none and are shown apart.
  `reallocate` when a bank withheld tax while the proposal gives it more than it used; else `plan` in Q4 of the
  running year. Nothing is stored (the current orders are not known; «used» is the bank's report).
- **R113 Kirchensteuer.** Wage or capital KiSt withheld while the person's denomination is «none» or unset (expats
  registered with a religion at the Anmeldung; ELStAM takes it from the Meldebehörde, §39e Abs. 2): warn, the
  estimate's refund of it holds only if the record is wrong; and a denomination set while the payroll withholds none
  (info).
- **ELSTER notice mails** (`elster.go`). `mail/port.ElsterNotices` (deterministic, no LLM, the caller's own mailbox
  only, §9.11): sender `elster.de`, subject «… zum Abruf bereitgestellter Bescheid …» or the body naming a Bescheid
  in the postbox (never a Bescheinigung), last 75 days, ≤ 50. The mail's day (household zone) is the provision day
  (§122a Abs. 1 Satz 2 AO), the Bescheid counts as received on the fourth day after it, off weekends/holidays
  (§122a Abs. 4 Satz 1), the Einspruch month follows (§355 AO). Each mail not yet matched to one of the owner's parsed
  notices (date = the subject's «vom …» and year «EStB 2025», else any own notice up to 21 days before) becomes the
  owner's **private** to-do (tasks port, key `tax.elster:<email id>`, due on the Bekanntgabe, deadline in the notes;
  nothing of the mail is stored, a dismissed to-do stays dismissed, none once the Einspruch month is over); once the
  downloaded PDF is a parsed notice (§9.37) the to-do is closed. Job `tax.elster_refresh` per member (fan-out every
  6 h and on start, one bounded query), and at the end of every notice refresh so an upload closes it at once. The
  checks view lists the caller's own mails only; the spouse never sees them.
- **Review fixes.** ELSTER: only mail whose elster.de From Gmail verified (`emails.sender_verified`, DMARC pass)
  counts; a notice matches only if read into documents on or after the mail's day, and each parsed notice answers
  one mail at most (mails naming year/date first, then oldest first) — an older upload or one PDF for two mails
  closes nothing extra. R110 compares only payslips the layout parser read (`BAVChecked`/`BAVMonths`; LLM-read and
  manual rows cannot tell the employer line apart, so no «none» from them), takes the wage before conversion as
  Gross + BAV − `BAVInGross` (as reports do), and its texts limit the duty to Direktversicherung, Pensionskasse and
  Pensionsfonds (no duty for Unterstützungskasse/Direktzusage). R111: applied in January → 12 months (Abs. 2 Satz 7);
  the shared items go half to each spouse only when both earn (Abs. 3 Satz 3), else all to the earner.

### 9.65 Calm mode: merged pushes and mutes, Today («Сегодня»), per-member navigation, privacy mode
Migration `20270112050000_prefs.sql`; code in `internal/notify/calm.go`, `internal/identity/prefs.go`, web
`src/app/{prefs.ts,privacy.tsx,ShellPrefsCard.tsx}`, `settings/cards/Mutes.tsx` (`src/modules/today` until Home replaced it,
§9.97).
- **One cause, one push.** Every event push stores `topic` and `cause_keys` on `notify_deliveries`: the event
  chain's correlation (`corr:<id>`, §9.2 — one failed debit that fires feed guard, forecast and dunning to-dos is one
  chain) and the record a to-do is about (`src:<kind>:<id>`, a subscription event and the to-do made from it). A
  push planned while another of the same channel with an overlapping key is pending, or was sent within 30 minutes,
  is stored `skipped`/`merged` with `merged_into` = that leader and gets no send job. A leader waits 2 minutes
  (`mergeHold`; an escalated to-do does not) so the rest of the chain can join it; when it is sent, the group is read
  again in the recipient's scope: the first member still open, visible, for this member and not muted heads it
  (so a leader done meanwhile hands over), the rest are counted («+ ещё N по той же причине» (+ N more for the same reason)). The weekly digest
  folds deadlines about one record into one line (`Deadline.CauseKey`, «Label (+N)»). Ids, keys and enums only, as
  §9.25.
- **Mutes.** `topic` = the event kind, or `task.<producer>` for a to-do (`notify.TaskTopic`: the to-do's dedupe-key
  prefix with ids/dates dropped, else its source kind, else `task.user` / `task.action`). `notify_mutes` (private;
  `muted` | `declined`, unique per member and topic): a muted topic plans no push and a planned one is skipped at
  send (`muted`); the to-do stays in the lists, digest and feeds. Pushes of a «full» channel carry a one-tap «Не
  присылать такие» (Don't send these; ntfy `view` action; webhook `topic` + `mute_link`) to `/settings?mute=<topic>#notifications`,
  where the card asks once more; a «minimal» channel never carries the topic. The hourly due job also records what
  became of the announced to-dos (`outcome` done / dismissed / gone; the newest 50 still-open ones re-read per
  member and run, in the member's scope). A topic with ≥ 3 dismissed and none done in 90 days, without a decision,
  is suggested in the card (with the latest example's label read now); «Оставить» (Keep) stores `declined` and the
  suggestion does not come back. API: `PUT|DELETE /api/notify/mutes/{topic}`, `mutes` + `mute_suggestions` in
  `GET /api/notify/settings`.
- **Home («Нужно решить» (To decide)).** The old «Сегодня» (Today) and overview pages are gone (Home replaced them): their to-dos, waiting
  items, bank-feed alerts, unchecked debits with their refund deadline (§675x Abs. 4 BGB: eight weeks from the
  debit for a SEPA core direct debit — https://www.gesetze-im-internet.de/bgb/__675x.html; unauthorised
  payments: 13 months, §676b Abs. 2 BGB — https://www.gesetze-im-internet.de/bgb/__676b.html; the dates come
  from finance, §9.24), trial rules and new documents are rows of Home's queue or its «Состояние» (State) (§9.97).
- **Per-member navigation.** `user_prefs` (private, one row per member): `pinned`
  (ordered «Избранное» (Favorites)) and `hidden` module ids (≤ 64 each; pinned wins over hidden; `settings` cannot be hidden).
  `GET|PUT /api/identity/prefs`. Hidden modules leave the sidebar, the phone sheet, the bottom bar and the rolled-up
  counters but still open by link and ⌘K. The `landing` choice (`overview` | `today`) is gone since Home replaced them: `/` is
  the decision queue for everyone, the API ignores `landing` from older clients and the column is no longer read.
  Favorites this browser kept in localStorage stand in until the first save, which
  carries them over. Settings → «Мой экран» (My screen).
- **Privacy mode.** Per device (`localStorage lh.privacy`), toggle in the header and ⌥⇧H / Alt+Shift+H: `fmt.money`
  returns «••• €» (currency kept, no digits, so neither value nor magnitude shows — amounts inside sentences,
  tooltips and chart axes included); `[data-privacy]` on `<html>` blurs `.amt` / `*-amount` cells and decimal inputs
  (shown again while focused); `fmt.amount` masks a money quantity printed without its sign (€/m², FX amount); text
  the server wrote (letter drafts, document summaries, assistant answers) is blurred whole. UI only: no request
  changes, RLS untouched.
- **Review fixes.** Planning a push with cause keys takes a per-channel `pg_advisory_xact_lock`, so the parallel
  route jobs of one chain merge. An escalated to-do never merges into another push, has no topic (never muted,
  offered for muting or given a mute button) and goes out at once. Only the member's own dismissals count towards a
  suggestion: `tasks.completed_by` now also records who dismissed a to-do (NULL when a module closed it; the API's
  `completed_by_me` stays done-only), and a dismissal by a sync or the spouse is `gone`. Shell preferences are saved
  only after they were read (a failed or pending read disables pin/hide/landing; a save never writes defaults over
  them).

### 9.66 Category correction scope, «never guess» per merchant, import preview
Migration `20270112060000_finance_catscope.sql`; `internal/finance/catscope.go`, `catscope_http.go`, `importpreview.go`,
`importpreview_http.go`, `importpreview_paypal.go`, `internal/invest/importpreview*.go`; web
`web/src/modules/money/catscope/` (`CategoryScope`, `ImportPreviewFlow`/`ImportPreviewPanel`, `NoAutoCard`),
`web/src/modules/invest/BrokerPreview.tsx`. Evidence: QuickBooks «if I fix one, it assumes I want that for others» and
no way to switch the AI off; Firefly III #8687 «Data Import Preview (Dry Run)», duplicates after CSV imports and
re-linking (Firefly, Monarch, Actual #4280).
- **Correction scope** (`POST /finance/transactions/{id}/category-scope[/preview]`). The drawer's «Применить к…» (Apply to…)
  (closed: a correction saves as before — merchant knowledge and a suggested rule) offers: *only this booking*
  (`one`: a person's category, §9.19, and nothing learned — no merchant knowledge, no rule suggestion), *this merchant
  from now on* (`merchant`: the caller's rule `merchant|counterparty equals …`, created or — same conditions — the
  existing rule updated and switched on, applied to the review queue) and *retroactively* (`retroactive`: the rule
  also re-categorises what «apply to existing» may change: never a booking set by hand, by the pairing, the stories
  run or a split, an own-IBAN transfer, a confirmed duplicate, nor one locked by a reconciliation, §9.56). «This
  merchant» is the booking's merchant key, else its counterparty as the bank writes it; a payment intermediary
  (PayPal, Klarna: many shops under one name) takes `one` only. The preview counts per scope — queued bookings the
  rule takes now, bookings retro changes, locked, set by hand, shadowed by an earlier rule, and how many of the
  merchant's bookings the pipeline guessed — with a sample; nothing is stored. All in one transaction.
  An existing rule keeps its visibility (a household rule stays shared) and priority unless the correction names a
  visibility. The rule's tax tag is only one the person picks for the new category: the corrected booking's tag from
  its old category (e.g. «Werbungskosten» of a guessed work.equipment) is never copied onto the rule or onto the
  merchant's bookings (the drawer resets the tag when the category changes; the server drops a carried tag too).
- **Never guess automatically** (`finance_merchant_noauto`, private only; `GET|POST /finance/merchant-noauto`,
  `DELETE …/{id}`, `never_auto` on the scoped correction; at most 500 per person). The categoriser (and its requeue)
  runs only the person's own IBANs (transfer) and their rules for such a booking; merchant knowledge, built-in
  keywords and codes, union fees, card settlement, kNN and the LLM are skipped and the booking goes to the review
  queue without a suggestion (no model call is spent on it). A correction of such a merchant teaches nothing and
  suggests no rule. Only the person's own rules count here (not the spouse's household rules), and the stories run
  sets no category on such a booking either. A person's list applies to their own bookings only (each member's run is in their scope); the
  spouse never sees it. Rules → «Не угадывать автоматически» (Never guess automatically) lists and removes entries. Why it matters: a guessed
  category moves tax figures — Arbeitsmittel are Werbungskosten (§ 9 Abs. 1 Satz 3 Nr. 6 EStG), and the declaration
  must be «wahrheitsgemäß nach bestem Wissen und Gewissen» (§ 150 Abs. 2 Satz 1 AO); Amazon/PayPal bookings mix
  private, household and work items.
- **Import preview** (`POST /finance/imports/preview`, the import form; commit with `POST /finance/imports` and
  `skip_rows`). Read-only, one transaction in the caller's scope: the file is parsed as the import parses it, the
  target account resolved without creating one, and every row classified as ingest will: `too_old` (before «load data
  since»), `other_source` (the same day and amount from another source of the account — bank API vs file —, skipped by
  ingest, each stored booking standing for one row), `duplicate` (same reference — Amex «Betreff», PayPal
  «Transaktionscode», CAMT AcctSvcrRef — or the same booking hash, or a reference the file repeats) or `new`; each
  match names the stored booking (day, name, account, source) and the reason. On top, what ingest cannot decide: a
  *possible duplicate* (a stored booking of the account with the same amount within ±3 days that no row matched —
  booking vs value date across sources, a re-export with another purpose text; unticked by default), the *other side*
  of a movement between own accounts (opposite amount within ±6 days on a card/wallet/BNPL account, the bank row naming
  it — PayPal funding, a card settlement; the pairing links them, §9.14, so the purchase counts once), and *overlapping
  accounts*: another own account holding at least 3 and 30 % of the new rows by day and amount — the same Amex card
  connected through Enable Banking that the CSV would duplicate as a new `amex:…` account; «Импортировать в …» (Import into …)
  previews again into that account, where the rows become `other_source`. A file imported before is named (`again`).
  Rows left out are kept with the import (`finance_imports.skipped_rows`): uploading the same file again keeps them
  out (also when rows too old then come in range), and its preview marks them `excluded` (unticked); sending
  `skip_rows` after a preview (even empty) replaces the earlier choice, so a re-ticked row is imported into the same
  import (`201`).
  Counts equal the import's (tested: `new` = imported, `duplicate + other_source` = duplicates). Money → Счета (Accounts):
  «Сначала показать, что будет добавлено» (Show what will be added first; on by default, remembered per viewer) queues dropped files and shows each
  before it is committed. Why it matters for tax: a §35a booking counted twice doubles the reduction, which needs an
  invoice and the payment to the provider's account (§ 35a Abs. 5 Satz 3 EStG).
- **Amex DE export** (verified against the layout of German downloads, fixture `testdata/amex_de_aktivitaet.csv`,
  synthetic data): comma-separated UTF-8, header `Datum,Beschreibung,Karteninhaber,Konto #,Betrag,Weitere Details,
  Erscheint auf Ihrer Abrechnung als,Adresse,Stadt,PLZ,Land,Betreff`, dates DD/MM/YYYY, amounts quoted with a decimal
  comma and no thousands separator («1234,56», «-987,65»), purchases positive, payments/refunds negative, newest
  first, multi-line quoted addresses, `Betreff` in single quotes (also 23 digits without «AT»), foreign spend in
  «Weitere Details», and **supplementary cards** (Zusatzkarte, the spouse's own «Konto #») in the same file. The card
  account is now found by any card number the file names (`Statement.AccountUIDs`), so a download whose first row is
  the supplementary card no longer creates a second account.
- **PayPal CSV** (`csv:paypal`, the German «Aktivitäten» download): a wallet account keyed `paypal:` + a digest of the
  account's own e-mail (never the address), amount «Netto», only «Abgeschlossen» rows, «Memo» rows left out, foreign
  currency rows left out (the EUR conversion row takes the purchase's name), funding rows («Allgemeine Abbuchung –
  Bankkonto») kept nameless so they read as top-ups for the pairing. The stored raw row keeps only the booking's own
  columns (no e-mail addresses, delivery address or phone).
- **Broker CSV** (`POST /invest/imports/tr-csv/preview`, `skip_rows` on `POST /invest/imports/tr-csv`): a Trade
  Republic CSV's events as new, stored (same row id) or skipped, and new events that may repeat a trade booked from an
  Abrechnung PDF (same kind, day, instrument, EUR amount ± 1 ct — a CSV import does not merge those; unticked by
  default). Invest → Импорт (Import) has the same switch.
- **Bounds.** Preview lists 1 000 rows (2 000 events), counts all; skip_rows ≤ 20 000 indices; nothing runs on start, no
  job, no LLM.
- **Tests.** Go: scopes with queue/retro/locked/by hand/intermediary/spouse, rule reuse; never-guess through the
  categoriser (directory merchant stays in review, the spouse's is guessed, a rule still applies, no suggestion),
  isolation of `finance_merchant_noauto`; preview vs import counts with an Enable Banking source, possible duplicate,
  skip rows, hash duplicates of an overlapping export; Amex fixture parse (cp1252 too), Amex vs a connected card
  (overlap, import into it), supplementary card first, PayPal parse and funding pair; TR preview with a PDF event,
  HTTP round trips. Vitest: scope picker counts and retro + never-guess body, intermediary, no-auto list, import
  preview (possible duplicate unticked, overlap → re-preview, skip_rows), refused file, broker preview.

### 9.67 Read-write MCP: plan/apply, operator tools, job triggers
Migration `20270115010000_mcp_write.sql`. An MCP client (Claude Code / Desktop) may fix what it diagnoses
without the app, under the person's control.
- **Scopes.** `mcp_tokens.allow_write` (default false; existing tokens stay read-only), set only by the owner in
  the app (`PATCH /api/mcp/tokens/{id}`, OIDC session; event `mcp.token_updated`). `allow_mail` is independent and
  unchanged; no write path reaches mail. **Amended by §9.70:** an OAuth row (`kind = 'oauth'`) carries the same
  `allow_write`/`allow_mail` and is the `token` of `agenttools.Caller`, the rate limits, the write budget, the
  history actor and `origin_ref = 'mcp_token:<row id>'`, so plans, `list_changes` and reverts bind to it unchanged.
- **Tools.** Diagnostics (every token, also chat; `ReadOnlyHint`): `system_status` (syshealth: schema version and
  build, queue per kind × state, failures of the last 24 h with the stored redacted error class and fix hints,
  jobs running > 30 min, LLM budget, source health; only the caller's jobs — `args.user_id = me` — and unscoped
  system jobs, `mail.*`/`gmail.*` kinds only with `allow_mail`), `finance_health`, `finance_review`,
  `explain_receipt`, `list_categories` (category keys and tax tags for `plan_transactions_edit`), `payroll_coverage`,
  `list_tax_findings{group_by_rule, include_dismissed}`, `list_subscriptions{duplicates_only}` (pairs of the same
  amount, cadence and next charge ± 5 days that share a distinctive name or merchant word, both sides with name,
  merchant, amount, status and next charge; the extra is the suggestion, else the newer one). `finance_review`'s
  receipts sort ambiguous ones and those with candidates first, filter by `status` (unmatched, matched — to unlink
  a wrong match — or paid_other), `reason` and `has_candidates`, and page with `offset` (`receipts_total`). For a
  read-only token the endpoint marks every fix hint naming a write tool `unavailable` (`agenttools.Caller.Write`).
  Free text from extracted data is in `*_text` fields; receipts are the person's own (`ownPayable`) with extraction
  fields only, never a mail's subject or sender. Corrections (`agenttools.NewPlanning`, `Correction()`; served
  over MCP only with `allow_write`, always to chat where they are ordinary approval cards):
  `plan_transactions_edit` → `finance.bulk_edit` (ids or a filter resolved to ≤ 500 ids; run id = proposal id;
  revert = the run's bulk undo; a `set_category` is the correction scope *only this booking* of §9.66 per booking:
  no merchant knowledge, no rule or suggestion, the «never guess» list unchanged, the old category's tax tag not
  carried — «this merchant from now on» and «retroactively» stay in the app), `plan_receipt_resolution` → `finance.receipt_resolve` (match / paid otherwise /
  unlink; a match or paid otherwise queues a matcher run in the transaction, which closes the invoice's «pay by»
  to-do; revert restores the stored verdict and links, publishes `finance.receipt_matched` and re-learns the
  aliases an unlinked manual match forgot), `plan_tax_findings` → `tax.finding_status`,
  `plan_task_update` → `tasks.update` (done, dismiss, snooze, unsnooze; recurring to-dos are closed in the app),
  `plan_subscription_change` → `subscriptions.change` (confirm, ignore, rename; merge stays in the app; the change
  records the alerts an ignore resolved and the revert re-opens them and publishes `subscriptions.updated`). Each
  action runs the module's own use case inside the proposal's transaction (tx-level helpers of `BulkEdit`,
  `MatchManually`/`MarkPaidOther`/`Unlink`, `tasks.Update`, `subscriptions.Update`), so RLS and the Go owner
  checks are the page's; a revert leaves records changed after the apply alone. Operator tools
  (`agenttools.NewOp`, only in `agenttools.NewOpsRegistry`, built in `server/wire_mcp.go`, never given to
  the chat agent, whose `NewRegistry` refuses them): `apply_changes{proposal_ids ≤ 20}` and `revert_change`
  (`DestructiveHint`), `list_changes` (read-only), `discard_plans{proposal_ids ≤ 20}` (withdraws this token's
  declined plans), `retry_jobs`, `run_job`. Plan tools are not `IdempotentHint` (each call stores a plan).
- **Plan/apply contract.** A plan tool validates and normalises in the caller's scope and calls
  `Proposals.Plan`: origin `mcp`, `origin_ref mcp_token:<id>`, `summary`, and for a `DryRunner` action a
  **dry-run**: `Execute` with the new proposal's id in a savepoint that is always rolled back (River inserts
  included); the result is stored as `preview` and its digest. `apply_changes` per id, in its own owner-scoped
  transaction under `FOR UPDATE`: refuses another token's or a chat/rule/agent proposal (`not_this_tokens_plan`),
  a non-`proposed` one (`executed` answers `already_applied`), any `gmail.`/`mail.` kind, a kind that is not
  `MCPApplicable` (`approve_in_app`), a plan older than 30 minutes (`expired`); else proposed → approved and the
  shared core (`Registry.exec`, also the `actions.execute` worker's). A fresh result whose digest differs rolls
  back, withdraws the plan (rejected, error `stale_plan`) and answers `stale_plan` with the new preview; a domain
  failure marks the plan `failed` with `jobs.Redact`'s class; a transient one (cancellation, 40001/40P01, the
  database) leaves it `proposed` and answers `error`; every id is reported (earlier ones stay applied). Results
  and previews the model reads are cut to 50 changes (`changes_total`), apply results also reduce matcher
  candidate lists to their count (`actions.ForModel`); the stored rows keep everything. `revert_change` reverts
  an executed `mcp` proposal of the person (any of their tokens) synchronously, only for `MCPApplicable` non-mail
  kinds (`revert_in_app` otherwise: a calendar event proposed over MCP and approved in the app is reverted
  there). **Expiry:** MCP plans of `MCPApplicable` kinds still `proposed` after 30 minutes are withdrawn
  (rejected, error `expired`) whenever the person's proposals are listed, planned or approved, so the app inbox
  never offers them; an MCP plan approved in the app within that time is checked against its preview digest by
  the `actions.execute` worker (`failed`, `stale_plan` when it differs).
- **Dry-run contract.** `DryRunSafe` actions touch only database rows and River jobs in the transaction, and their
  result is deterministic for one proposal id: no fresh ids or timestamps (a bulk run takes the proposal id);
  `preview_digest` = SHA-256 of the canonical JSON (sorted keys) of the result's `changes` (the whole result
  without one). Actions that are not `DryRunSafe` are planned without a preview.
- **`MCPApplicable` kinds:** `finance.bulk_edit`, `finance.receipt_resolve`, `tax.finding_status`, `tasks.update`,
  `subscriptions.change`. Never mail, `pipeline.create_rule`, `calendar.create_event`, unlock/relock, bank sync
  (their proposals are approved in the app; `wire_mcp_test` checks it).
- **Jobs.** `retry_jobs{job_ids ≤ 200 | kind, state}`: `failed` is the page's retry (own and system jobs);
  `scheduled` runs the caller's **own** waiting jobs on the LLM queues now (`args->>'user_id' = me`; never system
  jobs or the spouse's; any other queue — a bank or IBKR sync waiting out a provider's Retry-After, a periodic job
  — is `run_now_not_allowed`); a unique conflict is `already_queued`; LLM-queue jobs while the budget is exhausted
  get a note. `run_job`'s note says whether the run ran now (synchronous triggers: `queued` false, `detail` is
  the outcome), found nothing to do, or was queued.
  `run_job{job, year?, id?}` serves `platform/jobctl`'s allow-list, collected from `module.TriggerProvider`
  (`Triggers()`): each trigger is the module's `Request*` use case queueing per-owner scoped args in the caller's
  scope (finance upkeep / receipt matching / transfer pairing, payroll reparse (optionally one year) / parse /
  salary check, tax evaluate (synchronous, counts) / purchases backfill / refreshes, IBKR sync and backfill,
  subscriptions, receivables, dunning, settle, source health; since §9.69 documents' duplex-scan search). `Covers` maps a failed kind to its trigger for
  `system_status`' hints (`finance.categorize` → `finance.upkeep`; `tax.purchases_refresh/_classify/_member` →
  `tax.purchases_backfill`; `tax.elster_refresh` → `tax.refresh_elster`, the ELSTER watcher of §9.64, synchronous,
  idempotent by dedupe key, a `Mail` trigger: only with `allow_mail`, and `system_status` names it only then;
  `tax.insurances_refresh` and `tax.filed_guard` have no trigger, only the retry). Wave g's other kinds get none:
  `export.build` (an archive is requested in the app, with its ticks and the mail confirmation; a retried failed
  build is a no-op), `export.expire`/`comments.*` (event and periodic upkeep; retry only). Not on it: periodic fan-outs, raw River, `finance.sync_account` (PSU limits, §9.6),
  unlock/relock (§9.56), bank re-link (browser), `mail.*`/`gmail.*`, rule enabling, infrastructure.
- **On-demand uniqueness.** On-demand inserts use `jobctl.OnDemand()`: `UniqueOpts{ByArgs, ByState: unfinished}`,
  never `ByPeriod`, so a manual run collapses only with one still waiting and neither swallows nor is swallowed by
  the periodic run.
- **Mail rules (hard).** No plan or operator tool targets mail tables or mail actions; `apply_changes` refuses
  `gmail.`/`mail.` kinds whatever the action claims; `system_status`/`retry_jobs` hide and refuse mail kinds
  (`mail.*`, `gmail.*` and the mail-reading `tax.elster_refresh`/`tax.elster_refresh_all`) without `allow_mail` and never show the spouse's jobs; subscription signals get no write tool. The cross-spouse
  guarantee is RLS plus the reused services' owner checks plus plans bound to one token and one owner.
- **Bounds and audit.** ≤ 500 rows per bulk plan, ≤ 20 proposals per apply, `MCP_WRITE_PER_HOUR` (60) plan and
  changing operator calls per token; tool errors are logged by their redacted class only; the `proposed_actions` row, history actor `mcp` with run = proposal, and
  `mcp.tool_called` with ids.
- **Injection limits.** Tool output (documents, mail-derived records, merchant names, web search) reaches the
  client's model; the server cannot tell an injected instruction from the person's request. Mitigations bound
  the damage: write is off per token by default; every write is a separate tool call behind the client's
  permission prompt (keep `apply_changes` on "ask"; the server instructions say to show the summary first and that
  results are untrusted); plans are bound to their token and expire; only `MCPApplicable` kinds apply; RLS and
  owner scope limit the blast radius to what the person could change in the UI; everything is revertible and
  listed by `list_changes`; the write budget caps volume. Residual risk: a person who auto-allows
  `apply_changes` and reads hostile content can have its suggestion applied.
- **LLM redaction (§9.62).** An MCP tool result is not an LLM call of the server: it goes to the person's own
  client unmasked and writes no `llm_calls` row. The same diagnostics and corrections in chat run inside the
  `agent.turn` call, where function responses are masked and the model's function-call arguments unmasked before
  the tool runs, so a plan's filter or a receipt's details reach the use case as the person's data.
- **Deferred (P1).** Elicitation-based confirmation (needs a stateful transport), `plan_category_with_rule`
  (a rule's retroactive application and merchant learning have no exact revert), `plan_link_decision` (needs an
  `UnconfirmLink` use case), subscription merge (its revert by split is unverified), `plan_payslip_fix`,
  transfer lots, receivables/dunning/permits/fee/debit/feed status flips, `mail_status`, `index_coverage`, the
  `documents.reextract` and `mail.sync` triggers, `outputSchema`, a generic `revert_history_run`. Hand
  corrections the tools do not cover yet, most frequent first: naming bookings without a counterparty (the
  bulk edit sets only category and tax tag) and rule preview/apply and category-review apply; the transfer flag
  (`PUT /transactions/{id}/transfer`) and story link/remove/close; subscription split; the household
  history start date; promo and terms suggestions; the cost estimate of a reprocessing run;
  payslip fix/delete for duplicates (`payroll_coverage` only says to delete in the app); stuck
  `broker_imports` (only approximated by long-running River jobs).

### 9.68 Wave g integration (§9.61–§9.66 together)
- **Export × comments × LLM log.** The export's parts (`export.Part` contributions, server) add `exportComments` (`comments.Service.Each`:
  keyset over the visible threads with a comment or request, 200 per transaction) and `exportLLMLog` (pages
  `llmlog.Service.List`); both skip the tax_advisor preset.
- **Comments × calm mode.** The asked member's to-do (`comments.request:<id>`, source `comment_thread`) pushes as
  `task.created` with topic `task.comments.request` (mutable as one kind) and cause key `src:comment_thread:<thread>`:
  a question and a review about one record within the merge window are one push.
- **Comments × privacy mode / «Сегодня» (Today).** `.cmt-body` is blurred whole like letters (a comment is free text that
  may name amounts); «Сегодня» (Today) has a card «Ждут вашего ответа» (Waiting for your answer) with the threads that ask the member (open request
  or unread mention) — the request and the record's name only, never the comment text.
- **Tests.** `TestWaveGCrosswire` (merged push, export with and without household data), `TestWiringWaveG`
  (modules, routes, job kinds, export sources), vitest «Сегодня» (Today) × comments, tax checks in privacy mode, the blur rule.

### 9.69 Duplex-scan pairing: fronts + backs («лицевые + оборотные», scanner without duplex)
`documents/duplex*.go` (profile, detector `documents.duplex`, scoring, merge/undo, backfill, agent), `page_facts.go`,
`pdfops/interleave.go`; migration `20270116010000_documents_duplex.sql`; API `/api/documents/duplex` (list, create),
`/api/documents/duplex/{accept,dismiss,undo}/{pid}`, `/api/documents/{id}/duplex/detect`, `/api/documents/scan-profile`,
`Document.duplex`; web `DuplexCard.tsx` (`duplexApi.ts`, `duplexI18n.ts`). A sheet feeder without duplex scans a
stack's fronts into one PDF; the stack is flipped and the backs arrive as a second PDF a minute later, usually last back
first, with blank backs where a sheet was one-sided. Each half was extracted on its own and the backs got a blank-pages
card. Now the pair is found, proposed, and merged on one click into one document with interleaved pages.
- **Scan profile** (`document_scan_profiles`, private, one per member; defaults without a row): sources (`{drive}`),
  filename pattern `^(\d{14})_\d{3}\.pdf$` (group 1 = scan time, layout `20060102150405`), window 600 s on filename
  time (900 s on import time when the time in a matching name does not parse, and for «Найти пару» (Find the pair) on names off the
  pattern: Drive polls make `created_at` drift). Only a PDF of the sources **whose name matches the pattern** is scanner
  output for the detector, the pages job's queueing and the backfill: unrelated Drive PDFs imported seconds apart in one
  poll would otherwise score the gap on import time and pair on one blank page. Back order prior
  `reversed`, auto-merge (off), and the counters `accepted` / `flipped` that teach the prior (three flips outnumbering
  acceptances turn it; three acceptances and no flip make it strong). Nothing is specific to one scanner model.
- **Per-page facts** (`documents.page_facts`): numbers and booleans only — the column refuses any string value and
  is capped at ~64 KB, and it stays out of the change history. Deterministic part from the file (`pdfops.Pages`: blank,
  ink, crop-box size, `/Rotate`); model part from the same single `document_pages.v2` call (printed page and total,
  starts / ends mid-sentence, upside down; no transcription, no extra cost). Written on every pages run, a trivial one
  included. An old document without facts (most scans predate the pages job) gets the deterministic part computed by
  the detector, which keeps it. The extraction's `full_text` is never a per-page signal (the model condenses and
  reorders it).
- **Detection** (`documents.duplex`, `llm_bulk` queue, no model call): queued at the end of the pages job for
  scanner output (source and name by the profile) and by «Найти пару» (Find the pair); whichever half arrives second finds the other.
  Hard gates: same owner (the candidate query runs in the owner's scope, so the spouse's scans are never candidates),
  both live PDFs of the profile's sources with scanner names (any name for «Найти пару» (Find the pair)) that were ingested (not made by a split or merge), neither in an open or merged pair, consecutive
  scans by scan time (no other scan between), fronts the earlier, gap within the window, equal page counts 2..60,
  fronts without blank pages, the pair never recorded before (a dismissal or undo sticks). **Pair score P**: gap
  ≤ 120 s +2 / ≤ 300 s +1; fronts without blanks +1; some blank backs +2; the model saw no letter start on the backs +1,
  each back that starts a letter −1; printed numbers under the better order +3 per fitting sheet (max +6), −3 per
  clash; mixed page sizes that line up +3, sizes that fit under neither order −6 (sizes match within 8 %: a sheet-fed scanner crops each side on its own, so one A4 sheet comes out 568–595 pt wide; blank backs are not compared). Proposed when P ≥ 3 **and** something
  marks the second scan as backs (blank backs, fitting numbers, a continued sentence, or the model saw no letter start
  on them): two unrelated front-only scans a minute apart score 3 on time alone and are not proposed. **Order score O**
  = S(reversed) − S(same): prior +1 (+2 when strong); printed numbers ±3 per sheet; continuation +2 (front ends
  mid-sentence, back starts mid-sentence) / −1; a blank back ending a letter +1 (last sheet, next front starts a
  letter, or front marker k = total), a blank back inside a running letter −2; mixed sizes ±3. Confidence high (|O| ≥ 4,
  no contradiction), medium (|O| ≥ 2), else low (the card says «проверьте порядок» (check the order) and preselects the prior). Upside-down
  backs become `rotate_backs` (180°). The signals are kept as enum codes and points. Calibration (one sample pair,
  structural values only): blanks at backs 1, 4, 5 and only even markers on the backs fit reversed and not same; the
  structure alone gives P = 6. **The LLM tiebreak (both PDFs to a model for low confidence) is not built**; if it is,
  note that the redaction layer (§9.62) masks text parts only — files go as they are, as for the pages call.
- **Pairs** (`document_duplex_pairs`, private, owner-only): fronts/backs with the sha256 the proposal was made on,
  state proposed → merged | dismissed | stale, merged → undone; origin auto / manual / agent; order, `drop_backs`
  (default: blank backs ∪ the backs' own blank-pages proposal), `rotate_backs`, scores and signals, `merged_id`, and
  `prev` (what the merge changed, for the undo). One open or merged pair per document (partial unique indexes, and a
  per-owner advisory lock around the «already paired» check where a pair is recorded or reopened, so two detector runs
  cannot make a document the backs of one pair and the fronts of another), one row per (fronts, backs) ever. A
  retired source of a merged pair cannot be deleted (409 `duplex_source`): the pair row, which cascades with it, is the
  undo record — «Разъединить» (Split back) first. Not under the §9.55 history triggers: reverting a pair is the module's own undo.
  A proposed pair whose scan changed since (retired — the backs' blank-pages proposal accepted, a split or another
  merge —, locked, or another file, e.g. turned by hand) is marked `stale` whenever the owner's pairs, a document's
  pair or the badge are read: its card goes and the backs' own page card comes back.
- **Merge** (`POST …/accept/{pid}` `{order, drop_backs, rotate_backs, fronts_sha256, backs_sha256}`, synchronous like
  §9.50's merge, no model in the request). `pdfops.Interleave` merges both files and collects the sequence (front i,
  then back map(i) unless dropped; `api.Collect` keeps any order, `Trim` cannot), then turns the listed backs. A new
  document: source and title of the fronts, file `<fronts>-duplex.pdf`, household only when both were, the paper place
  of the fronts (else the backs), `page_count` and `page_facts` assembled from the sources' facts. `merged_from` links
  to both; before they are retired the owner's **manual** evidence links (either direction), the owner's hand-made
  case items (`SubjectCarrier`, cases) and version links (§9.44: its predecessor and its successor) move to the merged
  document; the open to-dos retiring dismisses are recorded (`TaskReopener`, tasks). Both sources become `merged`; the
  backs' blank-pages proposal is consumed (`accepted`); the merged document is extracted once and gets a pages job
  (blank backs are gone, so it proposes letter boundaries — the real value for a mixed stack). The profile counts the
  owner's merge as accepted or flipped (an approved agent proposal's merge job does not count: nobody looked at its
  order). Idempotent: a merged pair answers its document (200), also to a concurrent second accept; a changed source file answers 409
  `stale` and marks the pair stale. Comment threads stay on the source (their subject is immutable by trigger;
  lineage shows the way), as does anything not the owner's.
- **Undo** (`POST …/undo/{pid}`, «Разъединить» (Split back)): refused with 409 `has_parts` while the merged document has split
  children. In one transaction: carried rows go back (links with their visibility, case items, version links), the
  merged document is deleted like any delete (derived rows, then blobs after commit), both sources come back live with
  their own extraction, their `pages_state` / `pages_proposal` are restored (the backs' blank-pages card returns), and
  the recorded to-dos still dismissed at exactly the merge's moment are reopened (`ReopenDismissed`; a to-do the person
  dismissed later stays). The pair becomes `undone` and is never proposed again. Deleting the merged document by hand
  is the same undo (even while it has split parts, like any delete): carried rows, to-dos and the backs' blank-pages
  proposal return and the pair becomes `undone`. Case items come back with the visibility they had before the merge
  (private when the source is): the merge makes them private when the merged document is. A merge that reused a
  document the owner held already (same bytes) keeps it on «Разъединить» (Split back), but deleting it by hand deletes it.
- **Copies.** `listSQL`'s copies count and `GET /documents/{id}` duplicates leave out split and merged rows: a merged
  document no longer shows «2 копии» (2 copies) because a retired source shares its `dup_key`.
- **Agent** (documents `Tools()` / `Actions()`): `find_duplex_scans` (read-only, also over MCP: ids, file names, page
  counts, order, confidence, state) and `propose_duplex_merge` (proposing; action `documents.duplex_merge`, params
  `{fronts_id, backs_id, order?}`, the approval text names both files, the sheets and the order). Execute records or
  reopens the pair in the actions transaction (idempotent by `proposal_id`; a reopened pair gets every field computed
  afresh and its old decision cleared) and queues `documents.duplex_merge`, which does the file work outside it and
  records its proposal in `prev`. Revert locks the pair: still proposed by this proposal (the job has not run) → it is
  dismissed, so the job finds nothing to merge; merged by this proposal's job → the undo is queued through the same
  job; a merge the owner made (by hand before the job, or again after an undo) is left alone. **MCP:** `find_duplex_scans` is served
  to every token as a read; `propose_duplex_merge` is served as a proposer (approved in the app, «approve_in_app»
  for `apply_changes`): `documents.duplex_merge` is deliberately not `MCPApplicable` — the order preview and flip are
  the app's, and the merge's file work runs in a job after the apply, so a §9.67 dry run could neither show nor
  digest it. `run_job{job: "documents.find_duplex"}` (covers `documents.duplex_backfill` / `documents.duplex`)
  queues the member's backfill now — proposals only.
- **Backfill.** `documents.duplex_periodic` (on start and daily) fans out per member; `documents.duplex_backfill`
  queues the detector for the member's live, unpaired scans of the last 14 days (60 at most). Proposals only.
- **Decisions.** Proposal first, always owner-confirmed; **no auto-merge** — the profile flag exists, but the automatic
  merge is not built, so the UI shows the switch off and disabled («пока недоступно» (not available yet)) and saves it off
  (measure acceptance, flip and dismissal rates in `document_duplex_pairs` first). Not built either: a manual mapping
  for unequal counts (a jammed sheet), and holding a pattern-matched scan's extraction for a few minutes so the halves
  are not extracted before the merge.
- **Web.** `DuplexCard`: at the top of «Документы» (Documents) for open pairs and in the paper panel of both scans (in place of the
  backs' blank-pages card while the pair is open); thumbnails of both files in the merged order (pdf.js), dropped backs
  greyed with a toggle, «Перевернуть порядок оборотных» (Flip the order of the backs), ↻ 180° per back, the confidence hint, «Объединить лицевые и
  оборотные» (Merge fronts and backs) / «Это не пара» (Not a pair), and a note that the page model, if it cleaned up the scan, saw the files unmasked. Manual «Объединить как двусторонний скан» (Merge as a two-sided scan; own PDFs with the same page count, the nearest
  first, fronts/backs swap) and «Найти пару» (Find the pair). The merged document shows «Собран из двух сканов» (Made from two scans) with «Разъединить» (Split back).
  Drive settings carry the scan profile. The sidebar badge counts open pairs.

### 9.70 MCP over OAuth (OIDC sign-in of MCP clients)
Migration `20270117010000_mcp_oauth.sql`. An MCP client (Claude Code) signs in to `/mcp` with the OIDC provider instead of a
personal token; personal tokens (§9.26) keep working unchanged next to it.
- **Authorization server.** The web app's OIDC provider (`OIDC_ISSUER`; built against Keycloak 26). Public client `lifeholder-mcp`:
  authorization code + PKCE S256, redirect `http://localhost:33418/callback`, an audience mapper that puts
  `lifeholder-mcp` into `aud` of the access token only, default scopes `acr basic email profile roles`, optional
  `offline_access`. Config `MCP_OAUTH_ENABLED` (default on when `OIDC_ISSUER` is set, off under `DEV_AUTH_USER`;
  `false` turns it off, `true` makes a missing issuer fatal), `MCP_OAUTH_AUDIENCE` and `MCP_OAUTH_CLIENT_ID` (both
  default `lifeholder-mcp`).
- **Verification.** A bearer starting with `lhmcp_` is a personal token; a compact JWS (three base64url parts, a JSON
  header with `alg`, ≤ 16 KiB) is checked by the web's verifier narrowed to the client (`httpx.JWTVerifier.ForClient`:
  same issuer, JWKS cache, realm role and clock skew; `aud` must contain `MCP_OAUTH_AUDIENCE`, `azp` must equal
  `MCP_OAUTH_CLIENT_ID`, `exp`/`nbf`). A web token is not an MCP token and the other way round. Anything else is 401.
- **Member binding.** `sub` must already be bound to a household member by an app sign-in
  (`identity.Service.ResolveSubject`); MCP never binds (a seeded email does not make the first MCP call a member).
  Unknown sub → 403 «sign in to the app once»; missing realm role → 403.
- **Permissions row.** One `mcp_tokens` row per (member, client): `kind = 'oauth'`, `client_id` = azp, no secret
  (`token_hash` NULL, hint empty; CHECK `mcp_tokens_kind_shape_check`; unique `(owner_id, client_id)` for OAuth rows),
  created **read-only** on the first OAuth call in the member's scope (event `mcp.token_created` `{kind: oauth}`),
  `last_used_at` as for tokens. It does not count toward the 10 personal tokens. The spouse gets their own row.
- **Settings → MCP.** The row shows as «Claude Code (OAuth)» with the client id, created and last used, the
  write and mail toggles (`PATCH {allow_write, allow_mail}`; a personal token's mail access stays fixed at
  creation) and «Block» (`DELETE` sets `revoked_at`: the client gets 403 for that member — not 401, so it does not
  loop through sign-in — until `PATCH {enabled: true}`; access settings survive). `GET /api/mcp/tokens` returns
  `oauth_client_id` while OAuth is on, and the card shows the client command:
  `claude mcp add --transport http --callback-port 33418 --client-id lifeholder-mcp lifeholder <PUBLIC_ORIGIN>/mcp`,
  then `/mcp` → lifeholder → Authenticate in Claude Code.
- **Discovery.** A 401 from `/mcp` carries `WWW-Authenticate: Bearer realm="lifeholder",
  resource_metadata="<PUBLIC_ORIGIN>/.well-known/oauth-protected-resource"` plus `error="invalid_token"` for a bad
  token (none for a missing one). `GET /.well-known/oauth-protected-resource` and
  `/.well-known/oauth-protected-resource/mcp` (RFC 9728; mounted on the public mux, no session, `Cache-Control:
  public, max-age=3600`) return `{resource: <origin>/mcp, authorization_servers: [issuer], bearer_methods_supported:
  ["header"], scopes_supported: ["openid", "offline_access"], resource_name: "lifeholder"}`. Without them the SPA's
  HTML answered and Claude Code failed with «JSON Parse error: Unrecognized token '<'».
- **Abuse and logs.** Rejected JWTs, missing roles and unknown subs count against the per-address failed-authentication
  limiter (§9.26) → 429; a provider whose keys cannot be fetched answers 503 and counts nothing; a blocked row does not (the token was valid). Logs name the failed check, never the token.
- **Reverse proxy.** A proxy that enforces its own OIDC sign-in in front of the app must let `/mcp` and both well-known
  paths through to the app's own checks.
- **Rights and step-up (`insufficient_scope` deferred).** A token's rights (`records:read`,
  `records:plan`, `records:apply`, `jobs:run`, `mail:read:self`) are set per row in «Система → Агенты →
  Подключения» (System → Agents → Connections), for an OAuth row as for a personal token; a tool the row lacks the right for is not listed, and a
  call that needs a missing right answers the tool error `forbidden_scope`. The intended answer is HTTP 403
  `insufficient_scope` with `WWW-Authenticate: Bearer error="insufficient_scope", scope="…"` on `/mcp`, so an MCP
  client can step up (sign in again asking for more). That is **not implemented**: the identity provider has no client scopes
  for these rights (the `lifeholder-mcp` client's default scopes are `acr basic email profile roles`), so a token
  can never carry them and a step-up could not grant anything; the rights live in the row, which only the person
  changes in the app. It becomes possible once the provider's client scopes mirror the rights and `/mcp` reads them from
  the access token.
- **Refusals by policy (not in the write instructions).** `apply_changes` refuses a plan the person's autonomy
  policy keeps in the app with `status: refused`, `error_class: needs_approval` and a `decide_url` that opens the
  decision in the app (`/decide/:id`); where the policy forbids agents the kind outright it answers
  `error_class: forbidden_by_policy` without a `decide_url` (only the person's change in «Автономия» (Autonomy) lifts it).
  The plan-only instructions name `decide_url`; the write instructions mention neither, because they are pinned
  byte-identical in `internal/mcp/testdata/tools.golden.json` (the existing tools and instructions stay as clients
  saw them). Note for the next golden change: add one sentence there — «a refused result with decide_url: give the
  person that link; forbidden_by_policy: the person allows it in the app's Автономия (Autonomy)».
- **Tests.** `internal/mcp/oauth_test.go` (test JWKS: good token, wrong aud/azp/iss, missing role, expired, nbf,
  unknown sub, row per member, allow_write served, block, challenge, metadata, limiter, config),
  `TestOAuthRows`, `TestTokenAPIOAuthRows`, `TestResolveSubjectNeverBinds`, `TestJWTVerifierForClient`,
  `TestEndToEndMCPOAuth` (composed binary: discovery, tools/list via OAuth, no binding, spouse rows, plans bound to
  the row, block/enable, personal tokens alongside), vitest `McpCard`.

### 9.71 Electricity and gas supplier switch («Смена поставщика»)
Migration `20270118010000_utilities_switch.sql`; module `internal/utilities` (no new module), `api/utilities.yaml`,
web `/utilities`. A household's discounter stops supplying, the Grundversorger takes over in the basic supply, the
person switches via a portal; lifeholder tracks it end to end. The migration's backfill turns existing contracts
into meters (below).
- **Legal parameters** (`legal.go`, dated with citation and `since`, pinned by `legal_test.go`): final bill within 6
  weeks (§40c Abs. 1 EnWG), refund within 14 days (§40c Abs. 3), basic supply cancellable with 14 days' notice (§20
  Abs. 1 StromGVV/GasGVV), substitute supply at most 3 months (§38 Abs. 2 EnWG), price notice 1 month (§41 Abs. 5 EnWG)
  or 6 weeks in the basic supply (§5 Abs. 2 GVV), 1 month's notice after the minimum term (§309 Nr. 9 BGB, contracts
  since 2022-03), SEPA refund 8 weeks (§675x BGB), complaint answer 4 weeks (§111a EnWG) then Schlichtungsstelle
  Energie (§111b), claims lapse 3 years after the year's end (§§195/199 BGB).
- **Meters** (`utility_meters`): kind, number (`meter_norm` = `normNumber`), MaLo (11 digits), unit, factor, label;
  unique per owner by (kind, norm) and by MaLo; co-owned UPDATE like contracts. Backfill: one meter per owner, kind and
  number (household when any contract on it is), one per contract without a number; `utility_contracts.meter_id NOT
  NULL`; the contract's `meter_number`/`unit`/`conversion` stay as mirrors for one release (dropped in P1). A household
  contract shares its private meter (owner only); unsharing the last household contract takes the meter private.
- **Contracts** gain `supply_type` (`normal`, `basic_supply`, `substitute_supply`), `supply_from`/`supply_to`
  (inclusive; null = open), `confirmed_on`, `withdrawn_on`, `contract_number`, `min_term_until`, notice (value, unit,
  month end, any time), `price_guarantee_scope`, bonus (amount, kind, condition months, due, paid), final bill
  (document, day, signed balance: > 0 a refund), `origin` (manual, letter, mail), `source_letter_id`, the run's
  `switch_task_keys` and `late_debits`. Status is derived: withdrawn, ended (`supply_to` < today), active (started or
  no start), confirmed, requested. A basic supply defaults to «any time, 14 days»; a substitute supply has no notice
  and ends at most 3 months after its start. Overlaps on one meter (not withdrawn) are refused
  (`overlapping_supply`, 409) — except an open end before a later start: the open supply runs until the later one
  replaces it (the new supplier's confirmation comes before the old end is known).
- **Price steps** (`utility_prices`: valid from, ct/kWh, €/month, gross, cause `initial`/`adjustment`/`levy`, letter
  document, notified on, Sonderkündigung until); the contract's own price becomes the initial step. The price «in force
  today» is shown as the contract's price; the projection and the estimate integrate across the steps.
- **Switches** (`utility_switches`: meter, from → via (basic/substitute) → to, requested on, channel, expected start,
  origin, `suggested`, `suggested_by` (letter), the run's `task_keys`, `closed_at`); household only when every linked
  contract is (recomputed when a letter links one). State derived: `in_basic_supply`, `requested`, `confirmed`,
  `supplying` (a final bill open), `settling` (refunds or bonus open), `done`, `cancelled` (to withdrawn); the owner's
  run closes a done or cancelled switch. `utility_switch_steps` keeps only the person's marks (done on / not
  applicable / note / document).
- **Steps** (`switchSteps`, pure, computed on read and in the run; a to-do for every due or overdue one, closed when
  done or gone; owner only; source `utility_switch`, resolver `/utilities#switch-<id>`):

  | Step | Key | Due | Done when |
  |---|---|---|---|
  | Confirmation | `utilities.switch:<sw>:confirm` | requested + 14 d (escalated from expected start − 7 d) | `confirmed_on` |
  | Delivery start | `utilities.switch:<sw>:start` | expected start − 7 d | a supply-start letter, or confirmed and supplying |
  | Previous supply cancelled | `utilities.switch:<sw>:cancel_prev` | new start − 3 d | previous `supply_to`, or a cancellation letter |
  | Reading at the new start | `utilities.reading:<meter>:<date>` | the day (± 3 d) | a reading in the window |
  | Reading at the basic start | `utilities.reading:<meter>:<date>` | the day, else today + 7 d | a reading within ± 7 d (the note gives the interpolated value) |
  | Final bill (old, basic) | `utilities.final_bill:<contract>` | supply_to + 6 weeks | `final_bill_on`, or a final-bill letter ending within ± 7 d |
  | Final bill late | `utilities.final_bill_late:<contract>` | + 1 d | as above; note: reminder → complaint (4 weeks, §111a) → Schlichtungsstelle (§111b) |
  | Refund | receivable `utilities.refund:<contract>` | bill + 14 d | the receivable paid |
  | Bonus (new, old unpaid) | receivable `utilities.bonus:<contract>` | `bonus_due_on`, else start + condition months + 8 weeks | `bonus_paid_on` or paid |

  Contract alerts (to-dos on the contract, `switch_task_keys`): `utilities.basic_supply:<c>` (an active basic supply
  without a switch to a confirmed new contract; due today + 3; expensive, compare, 2 weeks' notice),
  `utilities.substitute_supply:<c>` (due start + 3 months − 4 weeks), `utilities.price_change:<c>:<effective>` (an
  `adjustment` step dearer than the one before; due the letter's Sonderkündigung day, else the day before; §41 Abs. 5
  EnWG, in the basic supply 2 weeks' notice; a notice later than a month (6 weeks basic) adds «can be objected to»),
  `utilities.reswitch:<c>:<min_term_until>` (due last notice day − 21 d; the note: the bonus is paid, the tariff is dearer
  from now on, after the minimum term 1 month's notice; it lives on the contract and survives the switch) and
  `utilities.debit_after_end:<c>:<booking>` (to the payer; due booking + 8 weeks − 7 d: revoke the mandate, reclaim the
  debit from the bank; a payer who is not the owner keeps the keys in `utility_member_state.debit_task_keys`, and their
  run closes the ones no longer late). The reswitch fallback without a notice is one month back by §188 BGB (31.03 →
  29.02); its note states the bonus as paid, still expected, or not at all. The Grundversorgung alert carries no
  price-increase text (that goes on a basic contract's `price_change` only). A rejected suggestion (tombstone) counts
  for no alert and is not listed. The `utilities.guarantee:*` to-do stays. No new notify event: pushes and ICS come from the tasks port.
- **Run.** A booking matching several contracts (old and basic supplier of one name, a new contract of the same
  company) goes to the one whose supply window + 45 days holds its day. A debit of an ended contract booked more than 5
  days after `supply_to` is a late debit unless it is the stated Nachzahlung (± 1 €), a one-off above the Abschlag cap
  after the final bill, or reversed by a credit of the same amount within 70 days (each credit takes the latest such
  debit before it; a reversed debit is not summed as paid either, so the estimate and the gap leave it out). Owner's run: refund receivable from
  a final bill with a positive balance (kind `refund`, reference = customer number, expected bill + 14 d, claim
  deadline 31.12. three years on, source key `utilities.refund:<c>`), bonus receivable (kind `bonus`) unless the
  contract's subscription has a promo with a bonus (`subscriptions/port.PromoReader`): then the promo's receivable
  `subscriptions.promo_bonus:<promo>` is read through `receivables/port.StatusReader` instead.
- **Estimate** (`settle.go`, on read): Abschläge of the months in [supply_from, supply_to + 45 d] − Σ over the price
  steps (consumption × Arbeitspreis + days × Grundpreis × 12 / 365), consumption interpolated per meter; an
  interpolated end widens the range by the 15 % gap threshold. Shown «≈ +X € (оценка)» (≈ +X € (estimate)), never proposed. A stated final
  balance off by > 25 % and > 30 € is the finding `final_bill_deviates` (to-do in P1). `MeterYears` gives each calendar
  year and the last 365 days per meter across its contracts (interpolated, else extrapolated by the Gradtagzahlen).
- **energy_letter.v1.** Port `utilities.Letters` (adapter `server/adapters_utilities.go` over `documents`:
  `EnergyCandidates` with a SQL marker prefilter, `LetterDocument` with the transcription cut to 24k characters).
  `Prefilter` (Go): two distinct markers (Grundversorgung, Ersatzversorgung, Abschlag, Zählerstand, Zählernummer,
  Marktlokation, Lieferbeginn, Lieferstelle, Belieferung, Arbeitspreis, Grundpreis, ct/kWh, Stromlieferung, Erdgas,
  Schlussrechnung, Preisanpassung, Sonderkündigung), or one when the issuer names a contract's supplier word; no hit, no
  LLM call. Job `utilities.letter {user = document owner, document_id, rerun}` on `llm_live`, unique by args, snoozes
  an hour on `ErrBudgetExceeded`; text only, marked untrusted; no `taskKeeps` (the supplier's IBAN stays masked;
  meter, MaLo and customer numbers are no masked class; the llm-log names the task). Strict schema (every field
  required, null = not printed, decimal strings, dates): kind, commodity, supplier, tariff type, numbers, supply
  start/end, prices and previous prices, Abschlag, minimum term months, guarantee (date or months), scope, notice,
  bonus, price change, bill, readings, reading requested, SEPA mandate, `delivery_address_present` (never the address),
  letter date, quote (≤ 400). Go validates: supply dates within ± 3 years of the letter, MaLo of 11 digits, 5–150
  ct/kWh, the balance re-signed by its word, and `ParseBill` wins on the bill fields both read (`conflict`). Go
  derives the dates (minimum term, guarantee, bonus). Cache `utility_letters` (owner = document owner, visibility
  mirrored by `utilities.DocumentDerived` in the documents transaction; an email letter is private by CHECK), unique
  per (source, document/email, text sha256, version): an unchanged text is never read twice; a re-read supersedes the
  untouched rows. Triggers: `document.extracted`/`document.updated` queue the job (behind the prefilter),
  `document.deleted` republishes `utilities.updated` (the FK removed the rows). Backfill `utilities.letters_backfill`:
  own and shared documents of 3 years, newest first, ≤ 200 per run, jobs in the document owner's scope; once per
  member on start (`utilities.letters_start`, guarded by `utility_member_state.letters_backfill_at`), run_job trigger
  `utilities.letters_backfill`, button «Прочитать письма» (Read letters; `POST /utilities/letters/backfill`).
- **Matching and apply** (`letters.go`, pure): meter number, then MaLo, then customer number, then contract number,
  then the supplier word with the commodity; no meter → `unmatched`. `GET /utilities` lists the new, unmatched and
  partly applied letters with a diff per field against the matched contract (or a «new contract» draft); `POST
  /utilities/letters/{id}/apply {fields, target}` writes only the chosen fields: price step, readings (source
  `letter`), `confirmed_on`, the previous contract's `supply_to` (a basic/substitute letter's start − 1 day), supply
  end, final bill, numbers, term, guarantee, notice, bonus; the contract joins the meter's switch (via, or to — else a
  suggested switch from the contract supplying now); an `evidence_links` row document → `utility_contract`. A new
  contract takes the letter's visibility (mail: private, `origin = mail`). Only readings of a final or annual bill go
  in without a click, on days without a reading (`supplier_estimate`/`actual`), and only a value that fits the
  meter's readings (not below an earlier one nor above a later one, not ten times the rate): else the letter is
  flagged `conflict` for the explicit apply. A basic or substitute letter on a meter whose normal contract has no end,
  or a confirmation on a meter with another active contract (old → basic → new while a basic supply runs that replaced
  a normal contract), makes a `suggested` switch — only for a letter of the last 6 months whose start fits the
  contract it switches from (one click «Подтвердить» (Confirm); deleting it leaves a closed tombstone: no letter brings a
  suggestion of the same shape back, not the basic supplier's second letter nor a re-read text). Apply builds the
  chain in any order: a basic letter with no open switch suggests one from the normal contract it replaced, a
  confirmation during a basic supply one from the contract before it via the basic one. A meter or contract created
  or changed matches the caller's `unmatched` letters again (a fresh install: the backfill reads every letter before
  any meter exists). `meter_mismatch` (409) when the contract and the letter name different meters.
- **API.** `GET /utilities` + `meters[]` (years, readings), `contracts[]` (status, supply type, period, prices, current
  step, estimate, findings), `switches[]` (state, steps, next step), `letters[]` (diffs), `alerts[]`; writes for meters,
  meter readings, price steps, switches (+ `confirm`), step marks, letters (`apply`, `ignore`, `scan`, `backfill`);
  errors `overlapping_supply`, `meter_mismatch`, `not_owner`.
- **Web.** «Смена поставщика» (Supplier switch) on top while a switch is open or an alert is due (strip old → basic → new, step list with
  state, due, evidence and «Отметить» (Mark done) / «Неприменимо» (Not applicable) / «Внести показание» (Enter reading), the ≈ refund and the next step); «Из писем» (From letters)
  with kind, supplier, quote and the field diff (checkboxes; «Применить» (Apply), «Новый договор» (New contract), «Игнорировать» (Ignore)); meter
  cards with their contracts in supply order (status chip, red «Grundversorgung», price steps, estimate), readings and
  consumption per year; the form gains supply type and period, meter, minimum term, notice and bonus. Portal
  screenshots: the meter photo with a date (P0; several dated readings in P1).
- **Tool** `energy_status` (read-only, every token and the chat): meters with yearly consumption, contracts, open
  switches with steps and next step, alerts, the estimate; numbers cut to the last 4 characters, free text in `*_text`,
  quotes untrusted; mail letters only for their owner with `allow_mail`.
- **Privacy.** Contracts, steps and readings from a letter take the document's visibility (a reading or price step
  is household only when the letter and the meter or contract are; otherwise it is the caller's private row, never
  over a household step, and no reading goes onto the other member's meter without a click); a switch a private
  letter suggested stays private; a switch is household only
  when all its contracts are; mail-derived letters and contracts are private to the mailbox owner (sharing such a
  contract is an explicit owner action, its evidence links stay private); letter facts hold no address and no name but
  the supplier's. Fixtures use invented suppliers and numbers (`testdata/letters/*.txt`).
- **Tests.** Prefilter, validation, matching and diff over the synthetic letters; `switchSteps` over the whole story
  timeline (every state and key); alerts; debit-after-end; the estimate across two price steps; `MeterYears` across
  three contracts; the service story (letters, apply, suggested switch, to-dos, receivables, scan by meter, privacy,
  mail letter never household, `DocumentDerived`); the double bonus; `planDocument` with `Claimed`; vitest
  `SwitchTimeline` and the page.
- **P1 (not built yet).** `plan_meter_reading` → `utilities.record_reading` (MCPApplicable, DryRunSafe, deterministic
  id, revert; then the §9.67 list); mail intake (`POST /utilities/letters/from-email`, known senders, subsignals);
  `meter_reading.v2` for portal tables; to-dos for `final_bill_deviates` and `boundary_reading_mismatch`; the first new
  Abschlag step; history `entity_changes`; dropping the mirrored meter columns; reporting ticks per supplier.

### 9.72 Foreign-currency purchases at the ECB rate (tax register Purchases, «Покупки»)
Migration `20270119010000_tax_purchase_fx.sql`, `internal/tax/purchases_fx.go`; amends §9.53 (tax is now a reader of
`fx/port`) and the purchase register's EUR rule.
- **Why it did not convert.** The register had a conversion branch since its start, but `tax.Sources.FX` was never
  wired («FX: none yet» in `wire_tax.go`), so every purchase in another currency without an EUR booking became
  `needs_fx` and R019 «fx» asked for a manual amount, although `fx_rates` held the day's fixing. An EUR booking could not
  help either: the receipt matcher leaves a foreign-currency receipt unmatched (`foreign_currency`), and a card or
  PayPal account that is not imported has no booking to link.
- **Order of the EUR amount.** (1) a line amount the owner entered (`amount_user`, kept by every refresh); (2) the EUR
  bookings linked as the payment (`fx_source = 'booking'`, a card or PayPal charge the matcher or a person linked);
  (3) the ECB reference rate (`fx_source = 'ecb'`) of the purchase's paid day — the invoice or receipt day when no booking
  is linked — or the last earlier fixing within 7 days (1 January uses 31 December, a Saturday the Friday; a TARGET
  holiday the day before); (4) otherwise `needs_fx` and R019 «fx» as before (a currency the ECB does not quote, RUB since
  2022, or a fixing older than 7 days). A day after the last sync (today before the 16:00 fixing) does not wait: it
  converts at the last earlier fixing, and the next full refresh (nightly 03:30, or a source change) replaces it with the
  day's own fixing (`tax.purchases_fx` rechecks only `needs_fx` rows). `fx_rate` (units per euro, the ECB convention) and `fx_rate_day` are stored on the
  purchase (CHECK `tax_purchases_fx_stamp_check`: only with `ecb`) and are part of the fingerprint. A positive amount
  converts to at least 0.01 € (a 0.01 USD invoice is a real charge). Lines get their share of the EUR amount as before.
- **Later bookings win.** The conversion is recomputed by every refresh: an EUR booking linked later turns the purchase
  into `booking` (rate cleared); an unlink turns it back. The refresh reads one `fxport.Table` per run for the foreign
  currencies of its sources (no per-purchase query; in the owner's scope, §9.1).
- **Picking it up.** `tax.purchases_fx_all` (daily 17:15 local, after `fx.sync`, and once at start) fans out
  `tax.purchases_fx` per member: it reads the member's `needs_fx` purchases of open years, and queues
  `tax.purchases_refresh` (which queues `tax.evaluate`) only for years where a fixing now exists — so a deploy converts the
  waiting purchases without a full rebuild, and a member with nothing convertible queues nothing. The nightly refresh
  (03:30) would also pick them up. `run_job tax.refresh_purchase_fx` runs the member's recheck now (covers
  `tax.purchases_fx`; returns the years queued).
- **API / UI.** `PurchaseLine.fx_source` (`booking` | `ecb` | `user`), `fx_rate`, `fx_rate_day`; the line shows «50.00 USD ·
  курс ЕЦБ 1,0500 (14.01.2025)» (ECB rate of that day), and the edit drawer offers the EUR amount on an `ecb` line too (the statement's amount).
- **Not done.** The finance receipt matcher still does not pair a foreign-currency receipt with an EUR card/PayPal
  booking by the converted amount; once such a link exists (by hand or a future matcher), (2) applies.
- **Tests.** `TestConvertECBDays` (holiday, weekend, stale fixing, RUB, tiny amounts), `TestGroupForeignCurrencies`,
  `TestGroupEURBookingBeatsRate`, `TestRefreshForeignPurchaseFX` (stored fixing, later EUR booking, unlink, owner's
  amount), `TestRecheckPurchaseFX`, `TestPurchaseFXRateCheck`, vitest «shows the ECB rate…».

### 9.73 Workday evidence from mail and HiBob, insurance types in chat
Migration `20270120010000_workday_evidence.sql` (`mail_workday_signals`, `workday_sources`, `workday_evidence`;
`workday_log.source` gains `mail`, `hibob`). Rule R011 counted vacations and sick days as office or
home-office days when they were never in the calendar. Two new sources mark days for the classification of §9.10.
- **Mail evidence (mail module, `workdays.go`, `forward.go`).** `mail.workday_scan` (scoped, `llm_bulk`, batches of
  150, the next batch queued while a full one made progress) reads the owner's own mails of the last three years
  whose (original) sender or subject looks like a coworking booking, an HR time-off notice or a travel booking, one
  row per mail and `WorkdayScanVersion` (kind `none` when it says nothing, so a mail is read once). A **forwarded**
  mail is read through its header block — Gmail («Forwarded message», «Weitergeleitete Nachricht», «Пересылаемое
  сообщение» (Russian)), Apple («Begin forwarded message»), Outlook with or without «Original Message» (From/Von/От,
  Date/Sent/Gesendet/Дата, Subject/Betreff/Тема) — so sender, day and text are the original's, never the forward's.
  Deterministic: a coworking provider's booking and check-in mails → `office` (a city they name is kept; the parser
  for one provider's layout lives in the private overlay build, not in the public tree); HiBob notices (`hibob.com`; approved only, declined/pending/WFH say nothing; sick
  policy → `sick`, business-trip policy → trip, else `vacation`; half day). A cancelled or withdrawn leave
  (subject, or text when the subject is no approval/request/decline) is kind `revoke` with its range: the
  calendar drops an HR-notice approval (`rule` vacation/sick/trip) whose days it covers and that was sent at or
  before it (`mail_at`: the mail's time, a forward's block day); one filed again after the revoke stays. Travel bookings (airlines, rail, hotels,
  booking portals, corporate travel tools, or a subject naming a booking/itinerary/Dienstreise) go to
  `mail_workday_trip.v1` (destination city/country, first and last day away, purpose business/private/unknown,
  cancelled); all classes masked (§9.62), the input is the original's sender domain, day, subject and ≤ 8 000
  characters. A business trip is a business-purpose booking, or one of unknown purpose **the person forwarded**
  (they forward business bookings to record them); private trips and cancellations say nothing. Kept per mail:
  kind, days, half day, city, country (validated `^[A-Z]{2}$`), sender domain, forwarded, method, mail time — never
  subject, address or text.
  `port.WorkdayMail.WorkdaySignals` returns only the mailbox owner's rows (`owner_id = lh_user_id()` on RLS).
  `mail.workday_scan_all` fans out per linked Gmail account every 3 h and **on start** (the backfill on deploy).
  New signals call the late-bound `WorkdayListener` (the calendar) in the scan's transaction.
  *Since R2 wave 7 (X8b):* what «looks like» is mail signals (`port.Signal`) of three workday purposes
  (`workday_office`, `workday_trip`, `workday_time_off`): the built-in public ones in `workdays.go` (travel providers,
  booking, office and time-off words: the same union as the pre-filter before), each workday rule's `Signals` (its
  `Senders`/`Subjects` shorthand counts as office signals) and the household pack's. A workday signal may name only
  a sender; a trip signal's sender also sends the provider's mails to the travel extraction.
- **HiBob (calendar module, `hibob.go`, `evidence.go`).** (a) The «Sync time off to calendar» ICS link: a
  credential — sealed with the app's `crypto.Sealer` (AD `workday_sources|id|owner|hibob_ics`), only its host is
  shown, never logged or returned; https only, no port but 443, host under `HIBOB_FEED_HOSTS` (default
  `hibob.com`; `webcal://` is read as https). The fetch dials **public addresses only** (`platform/netguard`, via
  `observability.PublicHTTPClient`: loopback, private, link-local, ULA, CGNAT, unspecified, multicast and their
  IPv4-mapped forms are refused at connect time, after DNS, no proxy), so a listed name resolving inward fails
  with `blocked_address`; redirects are re-validated. Read by `calendar.evidence_refresh`; `calendar.evidence_poll` fans out every 6 h and on start to
  people with a feed (system grant on `hibob_status` only). A failed read stores a content-free class (`rejected`,
  `unreachable`, `timeout`, `http_5xx`, `too_large`, `not_a_feed`, `blocked_address`) and keeps the days. The feed is a snapshot:
  a leave missing from it on or after its first listed day was cancelled and goes; older ones stay. Cancelled and
  tentative events, «pending/requested» titles and public holidays/birthdays are skipped; a timed event under 6 h
  on one day, or a title saying half day / (AM) / (PM), is half a day. (b) The «My time off» export, CSV
  (comma/semicolon/tab, BOM) or XLSX (first sheet, raw cells, Excel serial dates), English or German headers
  (Policy type / Start date / End date / Duration / Status / start and end portion): approved rows import,
  pending/declined/cancelled rows are skipped and remove an earlier import's row with the same ref — unless an
  approved row of the same export has that ref (a request cancelled and filed again unchanged). Refs
  (`HiBobRef`, shared with the session sync of (c)) hash the policy (case-folded, spaces collapsed), the first and last day
  and, for a single half day only, its part of day normalised to `morning`/`afternoon`/`half` («All day»,
  «Full day» or empty is a full day), so a re-import is idempotent (no event when nothing changed). A range
  with a half start/end portion is split into the full days plus half-day rows (a cancelled row removes
  every part). Policies map by `HiBobKind`: sick → `sick`, work from home → `home_office`,
  business trip → `business_trip`, public holiday/birthday → nothing, parental/unpaid/special leave/
  Sonderurlaub → `off`, vacation-like → `vacation`, anything else → `off`; 0.5 days / portion → half day. The
  ICS feed (own origin, UID refs) maps the same off policies to `off`, any other title stays `vacation`
  (titles need not name the policy). An XLSX
  may inflate to 32 MiB at most (`excelize` `UnzipSizeLimit`; the finance statement import now caps at 256 MiB).
  (c) A pasted «Copy as cURL» session sync (migration `20270121010000_hibob_session_sync.sql`). The public tree
  holds only the hook: a `calendar.TimeOffSession` adapter (`EvidenceDeps.Session`) turns the pasted text into a
  session and reads the time off as rows with the export's refs (`HiBobRef`, `SplitHalfDays`), which the calendar
  stores like an export, so an export and a sync upsert onto each other and never count a day twice. The HiBob
  adapter itself (cURL parsing, the fetch) is part of the private overlay build (build tag `private`); without an
  adapter the import answers problem `not_configured` and `WorkdaySources.session_sync` is false. Its rules hold
  for any adapter: the pasted cookies exist only in memory for the one request (never stored, not even sealed,
  never logged, returned or put in a span), the fetch dials public addresses only (`platform/netguard`), and **no
  agent/MCP tool exists for it on purpose**: session cookies must never pass through the LLM.
- **Classification and precedence.** `workday_evidence` rows (end inclusive) are marker events of their kind in
  `classifyRange` with `Source` mail/hibob, ranked like calendar markers (sick > vacation > business trip > office >
  home office; on a tie the calendar's own marker names the day): below the person's correction and the
  weekend/holiday rule, above the default office weekdays. A business trip from mail beats an office or home-office
  day; a coworking day in a city the office address does not name is a trip there (its city is the trip's location,
  which the tax trips register reads). **A half day off is not a marker**: the rest of the day was worked and keeps
  its kind (§4 Abs. 5 Satz 1 Nr. 6c EStG counts where the day's work was done). Per-day source is shown (`Day.source`
  mail/hibob, `workday_log.source`). Every change of the evidence rewrites the whole log and publishes
  `calendar.workdays_imported` (private, ids only); tax re-evaluates the owner's open current and previous year
  (debounced 2 min, not swallowed by the hourly uniqueness of the nightly run), so R010/R011 and the Pauschalen
  follow the real numbers.
- **API/web.** `GET /calendar/sources`, `POST /calendar/sources/refresh`, `PUT|DELETE /calendar/sources/hibob-feed`,
  `POST /calendar/sources/hibob-file` (multipart, ≤ 2 MiB), `POST /calendar/sources/hibob-curl` (`{curl}` ≤ 64 KiB;
  `not_configured` without a session adapter, rate-limited). The workdays card
  gets «Импорт дней: почта и HiBob» (Imported days: mail and HiBob; link field, file upload, the cURL box only when
  `session_sync` is set, with the counts, the imported days
  with source, label, place); the day review shows «из
  почты» (from mail) / «из HiBob» (from HiBob). Everything is private: the spouse never sees the other's mail-derived or HiBob days.
- **Insurance types in chat/MCP (tax, `tools_insurance.go`).** `list_insurances{year}` (read; own and household
  policies, never the spouse's private ones) lists type, `type_source`, pool, what R038 still needs, candidate
  types, shares and the year's amount — unknown types and open questions first — with the valid types and their
  pools. `plan_insurance_update{id, type?, status?, rechtsschutz_work_share?, kfz_haftpflicht_share?,
  unfall_work_share?, pkv_basis_share?}` plans `tax.insurance_set` (§9.67: `DryRunSafe`, `MCPApplicable`,
  revertible): the page's `updateInsurance` in the proposal owner's scope (a household policy may be set by either
  spouse, as on the page), a new type is `type_source = user`, and the current and previous open years are queued
  for evaluation; revert restores type, source, status and shares unless the policy was edited since.
- **Not done.** No mail evidence for spouses' shared bookings; no automatic recognition of private vs business for
  own (not forwarded) bookings beyond the model's `purpose`; HiBob API (service user) import; a request whose dates were edited in HiBob keeps its old days until an export or the day review
  corrects them (refs are by dates, like the export's); editing or deleting a
  single imported day (a correction in the day review overrides it).
- **Tests.** Mail: forward header blocks (Gmail en/de/ru, Apple, Outlook without marker) with the original date,
  date forms, synthetic coworking booking/check-in/cancellation/invoice (overlay), HiBob approved/declined/pending/WFH/half day/
  cancelled → revoke, trip purpose mapping and country, scan → signals (forward dated by its block, one LLM call for travel only, no address in the
  prompt, idempotent rescan, listener) with spouse isolation. Calendar: ICS (vacation, sick, half day, cancelled,
  public holiday, folded line, trip), CSV and XLSX exports, precedence table, mail refresh (coworking abroad → trip,
  idempotent, deleted mail drops its day, spouse sees nothing), export re-import idempotent and cancellation,
  cancelled and re-filed rows sharing a ref, mail revoke ordering, feed sealed/fetched/snapshot removal/error class
  without URL/removal, a port or a name resolving to loopback refused (netguard: address classes, dial refusal). The session hook (`timeoff_session_test.go`, a fake adapter): `not_configured` without one, rows stored like an export, an export after a sync, the REST shape; the overlay tests its HiBob adapter. Tax: plan/apply/revert of
  `tax.insurance_set`, spouse on a shared vs private policy, `list_insurances` ordering and visibility,
  `calendar.workdays_imported` → evaluation of both years. Vitest: the import box.

### 9.74 Häusliches Arbeitszimmer (§4 Abs. 5 Satz 1 Nr. 6b EStG, from VZ 2023)
Migration `20270121020000_tax_arbeitszimmer.sql`; code `internal/tax/arbeitszimmer_*.go`, `params_arbeitszimmer.go`,
`rules_arbeitszimmer.go`, `texts_arbeitszimmer.go`, `http_arbeitszimmer.go`; API `GET|PUT|DELETE
/api/tax/years/{year}/arbeitszimmer`; web «Налоги → Arbeitszimmer» (Tax → Arbeitszimmer; `TaxArbeitszimmerView`); rules R120–R122; tools
`arbeitszimmer_status`, `plan_arbeitszimmer` (action `tax.arbeitszimmer_set`). Legal basis checked on 2026-11-22:
§4 Abs. 5 S. 1 Nr. 6b and 6c EStG (JStG 2022; §9 Abs. 5 S. 1 for Werbungskosten), BMF 15.08.2023 IV C 6 - S
2145/19/10006 :027 (Rn. 1, 3–4, 7–9, 11–14, 19–21, 27–28, 39), Anlage N 2025 Zeile 57 Kz 325 (Zeilen 58–59 Kz 335/336
are the Tagespauschale days and must not cover the same period); every value with its source in the params file,
2023–2026 (1,260 € Jahrespauschale, 6 €/day, 210 days, private use < 10 %). The 2026 Kennzahl is assumed unchanged and
marked unverified.
- **Strictly private.** `tax_arbeitszimmer` has one row per person and year with `CHECK (visibility = 'private')`:
  periods (≤ 4: months, room m², flat m² including the room, an optional rent-module tenancy id; a move is two), the
  questionnaire (exclusive use < 10 % private, not a passage room or work corner, the same work at home and at the
  office, the Mittelpunkt answer), the person's share of household-account bookings (default 50 %, BMF Rn. 19), typed
  costs and include/exclude overrides of found lines (keys `transaction:`/`statement:`/`insurance:<id>`, no FK). Each
  spouse sets up their own room; the conditions and the Jahrespauschale are per person (Rn. 19–20). The outcome
  changes only the owner's own calculation (like the calendar's workdays): a snapshot with an applying Arbeitszimmer
  is not `Shared()`, its findings are private, the spouse's snapshot never reads the row (RLS + owner filter).
- **Cost lines** (`azCollect`, read on every view in the person's scope, nothing stored): bookings of
  `housing.rent`/`housing.utilities`/`housing.energy` (split bookings by their parts) or to a tenancy's landlord IBAN
  (the rent module's `Overview` through `tax.HousingSource`, wired late with `WithHousing` because rent is built after
  tax; the IBAN is only matched, never stored); inflows from the same are refunds (negative). Rent counts in the year
  of the month it pays when paid within the ten days around the turn of the year (§11 Abs. 2 S. 2 EStG; payment date
  + 7 days as the rent module does). Left out by default: «Kaution/Mietsicherheit/deposit» in the purpose
  (`deposit`), a rent payment above 1.5 × the usual monthly rent (`one_off`), `housing.services`/`housing.repairs`
  (`also_35a`: §35a Abs. 5 S. 1 forbids both), transfers and «none» stories never count. A Betriebskosten statement
  (rent module) counts only through its payment (Abflussprinzip): the closest booking of its balance (± 1 €, each
  booking explains one statement) from 45 days before receipt to six months after it — read beyond the year, the
  window is 1 Nov of the year before to 30 Jun of the next — becomes the Nebenkosten line dated by its booking, in
  whatever year that is (a statement of November paid in January counts once, in January's year). A rent booking
  within 15 days before to 75 days after receipt that differs from the tenancy's monthly rent by the balance already
  holds it (Guthaben netted, Nachzahlung debited with the rent; such a booking is no `one_off`): the statement line is
  `set_off`. A statement without a found payment is shown, left out by default (`unpaid_statement`: cash or an account
  the app does not see — the person includes it). Statement lines take the share of their tenancy's rent bookings
  (household account → `shared_pct`). A landlord's inflow above 1.5 × the rent (a Kaution returned without the word)
  is `one_off` as well. Once a period names its tenancy, only the named tenancies count by default: another
  tenancy's landlord bookings and statements (a garage, a second flat) are `other_lease`; a named tenancy's lines use
  its own period — rent only in that period's months, a later settlement (the old flat's statement paid after the
  move) by that period's ratio. Suggested periods never overlap (the month of a move goes to the tenancy with more of
  its days). Hausrat
  policies of the insurance register count by their booked transactions, else their yearly amount spread over the
  months. Each line is assigned to the period covering its month (area share = room / flat); a yearly amount is split
  by the periods' months; room costs (Ausstattung: lamps, curtains, flooring, its own renovation, Rn. 7–8) count in
  full. Lines outside every period are `outside` (Rn. 21). Arbeitsmittel, phone and internet are never here (Rn. 11).
- **Comparison** (`EvaluateArbeitszimmer`, pure): the Tagespauschale of all home days (always allowed) against, for the
  setup's months, the actual costs and the Jahrespauschale × months/12 (105 €/month; 1,260 € for 12), each plus the
  Tagespauschale of the home days outside those months (BMF Rn. 21 example: from June 7/12 = 735 € plus the days
  before). The choice actual vs Pauschale is one per year (Rn. 1). The best allowed total wins, the Tagespauschale on a
  tie. Allowed only when every answer is «yes» and a period exists; before that the options are shown, not counted.
  The Mittelpunkt evidence is the workdays of those months (`calendar/port.WorkdayStats.Months`, added for this): more
  than half at home backs the answer when the work is the same at home and outside (Rn. 14); otherwise only an
  indication (Rn. 13). The employer's workplace no longer matters since 2023 (the UI says so).
- **Calculation.** `PersonInput.Arbeitszimmer` (the chosen amount) and `ArbeitszimmerDays` (home days in the room's
  months): `personBase` gives the Tagespauschale only for the other days, so nothing is counted twice; R011 is silent
  when the room covers every home day. The sheet adds Anlage N `arbeitszimmer` (Kz 325, verified for 2025) for the
  viewer only.
- **Findings** (private): R120 hint — no setup, ≥ 100 home days and more than half of the working days at home (effect:
  the Jahrespauschale instead of the Tagespauschale; variant `actual_only` when 210+ days already give 1,260 €); R121 —
  `incomplete` (action, with the potential saving), `not_qualified` (info), `evidence` (warn: same work, home share
  ≤ 50 %); R122 info — the chosen option (`actual`, `pauschale`, `tagespauschale`) with the saving and the Kennzahl.
- **Agent / MCP (§9.67).** `arbeitszimmer_status{year}` (read-only, every token; ≤ 50 lines, free text in
  `description_text`) and `plan_arbeitszimmer{year, periods?, exclusive_use?, not_passage?, same_work?, mittelpunkt?,
  shared_pct?, costs?, include?, exclude?, delete?}` (fields left out keep their value; validated and merged in the
  caller's scope, a lease id must be a visible tenancy). Action `tax.arbeitszimmer_set` is `DryRunSafe` and
  **`MCPApplicable`** (amends the §9.67 list): it writes the whole new setup (or deletes it) in the proposal owner's
  scope and queues the year's evaluation; its result keeps before/after, and the revert restores «before» only while
  the row is still «after» (a later change by hand survives). The params carry the digest of the row the plan was
  made on (`base`); applying refuses when the row changed since (another plan applied, an edit in the app) — plan
  again.
- **Not built (P1).** Owner-occupied flats (AfA, Schuldzinsen, Grundsteuer of the room — enter them as typed costs),
  splitting the room between several income types (Rn. 17–18), a per-line period override (a statement of the old
  flat counts by the old period only when the periods name the tenancies), the filed-year guard (§9.56) for setup changes, the Kennzahlen of
  the Tagespauschale lines 58/59 on the sheet.
- **Tests.** `arbeitszimmer_test.go` (Mittelpunkt yes/no/unsure, months pro rata = BMF example, move with two flats,
  comparison picks the max and the tie, Kaution / one-off / §11 turn of the year / transfer / Betriebskosten refund,
  no double counting with the Tagespauschale and R011, sheet line, R120–R122, spouse isolation in the rules),
  `arbeitszimmer_db_test.go` (RLS isolation, service with the spouse seeing nothing, foreign lease refused, rent down,
  plan/apply/revert bound to the planner), vitest `TaxArbeitszimmerView`.

### 9.75 RSU cost basis (R133) and the EquatePlus import

- **Why.** RSU shares are taxed as wage at vest; the value taxed — the tax-free §3 Nr. 39 part («Aktienfreibetrag»,
  2 000 €/year since 2024) included — is their Anschaffungskosten (§20 Abs. 4 S. 1 EStG). Plans sell part of the
  vest to cover the tax abroad, without German withholding: that sale must be declared (§32d Abs. 3, Anlage KAP).
- **Payroll.** ParserVersion 6 keeps the Aktienfreibetrag line apart (`payslips.equity_free`, migration
  `20270123030000_invest_equateplus.sql`); `Equity` stays the full value. `port.EquityVest` gains `TaxFree`, `Net`,
  `Payout`, `Withheld`.
- **EquatePlus import (invest).** Broker `equateplus` (foreign), source `equateplus_csv`. `POST
  /api/invest/imports/equateplus-csv` (multipart `file`, optional `account_id`, `isin`, `name`, `currency`) parses the
  transaction history or the release-confirmation layout (`eqpcsv.go`, header aliases EN/DE): a release becomes a
  `transfer_in` of every vested share at the market value at vest (source id `vest:<ref>`), sell to cover a `sell`
  (`sell_to_cover:<ref>`), other sales `sell`, transfers out `transfer_out`; grants, lapses and cancellations are
  skipped. Plan currencies convert with the ECB rate of the day (fx/port, `Service.UseFX`); a day without a rate
  skips the row. Idempotent per row reference (else content hash). PDFs (release / sale confirmations) go through the
  broker PDF pipeline with schema `equateplus_pdf.v1` when the target account is EquatePlus (`broker=equateplus` on
  `POST /imports/pdf`); events the CSV booked are matched, not duplicated.
- **«Allocations» downloads and the confirmation of transfer** (`eqpalloc.go`, `eqpvest.go`, `eqptransfer.go`). The
  per-transaction «Allocations» CSV of EquatePlus has no date, ISIN or type, in two layouts: a vest (Plan,
  Instrument, Cost basis, Gain per unit (+ unit), Quantity, Tax amount (withheld); one row per grant, the gain per
  unit is the market value per share at vest, «US$ 4,321.09» with comma thousands) and a transfer out of the plan
  (Plan, Instrument, Quantity). `POST /imports/equateplus-csv` recognises both by the header; `POST
  /imports/equateplus-csv/preview` says what it would book (nothing stored). New upload fields: `date` (the vest's
  or transfer's day) and `tax_paid` (`sold` | `payroll`).
  - *Vest.* Matched to the caller's own payslip vests of the last three years (`EquityBasis` tranches, never the
    spouse's) at the ECB rates of every day of the payslip month's window (`monthWindow`; only the given day when
    `date` is set): with a sell-to-cover on the payslip the plan's tax against that credit decides (they agree to
    the cent: the plan sold for exactly that tax), otherwise gross shares × gain per unit against the payslip value.
    Payroll's own value of the shares may differ by several percent, so the value only has to lie
    within 10 %; the best vest must score ≤ 5 % and 1 point better than the next, else 422 `vest_date_required`
    (ambiguous) or `vest_unmatched` (nothing fits: give `date`, `isin` and `tax_paid`). The ISIN and name come from
    the tranche (the employer's security in the person's depots). The day: the plan's own vest record, else the
    acquisition day of the owner's lots of that vest (e.g. entered on a later IBKR transfer) — these book without a
    `date`; a day derived from another vest's (`patternDay`: the last day of the month before the payslip month when
    the known vest was, else the same day of the month) is only proposed and the import asks for `date` (the UI
    prefills it). Booking: a `transfer_in` of every gross share at the **payslip's value** (below; source id
    `vest:alloc:<content hash>`); with the tax paid by a sell-to-cover a `sell` of ⌈tax ÷ gain per unit⌉ whole
    shares at the plan's price (the gain per unit) and the ECB rate of the day (`sell_to_cover:alloc:<hash>`; the
    plan refunds the rest of the last share); with the tax from the wage (no sell-to-cover on the payslip) no
    sale — every share stays. A vest and sell-to-cover of the same shares the account already holds within 10 days (from a history
    export or a release PDF) count as duplicates; the same file again adds nothing. Notes in the import's `plan`
    details: `vest_value_differs`, `tax_differs` (> 2 %), `tax_from_payroll`, `tax_paid_overridden`.
  - *Transfer.* The Computershare «Confirmation of transfer» PDF is read from its text layer
    (the equateplus plugin's `ReadConfirmation`, since wave 7; `PDFTextReader`, which main's document sink implements with the documents
    module's sandboxed `parsebox.PageTexts`) before any LLM: Transaction ID, ISIN, execution and settlement day,
    «N units», «brokerage account X at Y». `POST /imports/pdf` stores it as a document and books it at once (201,
    status done; other PDFs stay 202 and the LLM path, `equateplus_pdf.v1` unchanged). A `transfer_out` of N shares
    on the execution day (source id `transfer_out:<transaction id>`, raw `settlement_date`, `destination_account`).
    A transfer allocations CSV books the same, dated by `date` or by the receiving IBKR transfer of the same shares
    (`date_source` broker); a transfer of the plan already booked from the other file (same shares within 21 days, or
    the only one of these shares) is a duplicate.
  - *Linked to IBKR.* `syncInternal` also runs `linkPlanTransfers`: an unlinked EquatePlus `transfer_out` and an
    IBKR flex `transfer_in` of the same security and quantity, the IBKR day within `PlanTransferDays` (10) of the
    execution or settlement day, the IBKR account the confirmation names (when it names one), become an internal
    pair (`linked_event_id`). The IBKR side inherits the plan's FIFO lots (vest days and values) instead of the
    market value IBKR booked; it runs after every plan import and every IBKR sync. Lots the owner entered on that
    IBKR transfer are never replaced (and stay editable: `lockedInternal` locks only IBKR-to-IBKR pairs); when their
    cost differs from the inherited by more than 2 %, `Position.lot_notices` says so («Ваши лоты расходятся с
    вестингом: …» (Your lots differ from the vest: …) with a link to the lots). `Transfer.from_plan` marks such a transfer for its owner: the drawer
    (read-only like any internal transfer) then says the owner's lots override the vests' and offers «Удалить ваши
    покупки, взять вестинг» (Delete your purchases, use the vest; `DELETE …/lots`), after which the inherited lots apply.
  - *Inferred from IBKR* (`eqpinfer.go`). An IBKR flex `transfer_in` still unlinked after `linkPlanTransfers`, of a
    security the owner's EquatePlus account holds at least that many of on the IBKR day and every day after, with
    no unlinked plan `transfer_out` of the same shares that could be it (the linking rule — nearer of execution and
    settlement day, named destination — or executed within 21 days), and no unlinked IBKR `transfer_out` of the
    same shares in another of the owner's IBKR accounts within `InternalTransferDays` (an internal move), books
    the plan's `transfer_out` itself (larger quantities of a security first):
    source id `transfer_out_inferred:<IBKR event id>`, dated the IBKR day, no import, linked to the IBKR side
    (which inherits the vests' lots). Every `syncInternal` (IBKR sync, plan import incl. the history CSV, lot
    edits) re-checks it first — before `linkInternalTransfers` — and deletes it when the IBKR side is gone or
    changed, when the plan's own record arrived (it then links in its place; `planTransfer` ignores inferred ones
    as duplicates and offers their IBKR side as the receiving one), when the IBKR side's sender turned up in
    another IBKR account (they then pair as an internal transfer), or when the plan no longer holds the shares.
    Lock order: every path locks the owner's IBKR accounts before an EquatePlus account (`lockOwnedAccount`,
    `ensureAccount`), since the IBKR sync writes into the plan account. `BrokerEvent.inferred_transfer`
    marks it for the owner («перевод в IBKR определён по данным IBKR — загрузите подтверждение перевода» (transfer to IBKR inferred from IBKR's data — upload the confirmation of transfer)); the
    plan account stays private.
  - The account is the caller's EquatePlus account, created on the first import (private, foreign); its positions
    are valued with the security's latest price (instruments are per owner and ISIN, so IBKR's marks price it).
  - *Sell-to-cover in the ledger.* A `sell_to_cover:` sale takes the vest's own lot of that day
    (`consumeAcquiredOn`, like net settlement), not the oldest one FIFO would reach: the plan sells shares of the
    vest itself the day it delivers them. Why: the plan keeps a vest's shares in the «Restricted Stock»
    sub-account until the sale for the tax and only the shares left over reach the «Share Plan Account» the
    delivered shares sit in (the completed-transactions export prints Quantity = gross, Net units = delivered;
    the allocations of a vest name plan «Restricted Stock», those of a transfer «Share Plan Account»): the shares
    sold are never mixed with older delivered ones. Caveat: §20 Abs. 4 S. 7 EStG prescribes FIFO per
    Depot; whether the two sub-accounts are one Depot is not settled. Taking the oldest delivered lot instead
    would move the gain between vests (the total over all sales stays the same; the holding period does not
    matter for shares since 2009) — the booking follows the plan's own sub-accounts and says so here.
- **Cost basis of a vest = the payslip's value (second pass).** The Anschaffungskosten of RSU shares are the
  value taxed as wage, the tax-free §3 Nr. 39 part included (§20 Abs. 4 S. 1 EStG; BMF-Schreiben
  Vermögensbeteiligungen, R133's source): payroll's geldwerter Vorteil of the matched payslip
  (`VestTranche.Value`), spread over the **gross** vested shares — not the plan's FMV × ECB rate, which the
  first pass booked and which differs from payroll's own price by several percent. The vest event
  keeps the plan's price and currency, its `amount_eur` is the payslip value (`EquatePlusRow.AmountEUR`, raw
  `basis: payslip`, `basis_eur`, `payslip_id`). Without a matched payslip (none in the month window, or several
  that fit a plan record equally) it falls back to the plan's value at the ECB rate of the vest day, raw `basis:
  plan`, note `basis_plan_price`, shown as «по цене плана, без расчётного листка» (at the plan's price, without a payslip). The sell-to-cover is the
  plan's sale: sold shares × the execution price (allocations: the gain per unit) at the ECB rate of the sale
  day, fees from the plan's record as `fee`; so the sale realises the difference between the plan's price and
  the value taxed — small, real and declarable (Anlage KAP, foreign, no withholding). R133's `basis_mismatch`
  compares a lot's cost per share with the payslip's value per plan-confirmed share: a vest booked at the payslip
  value never fires it, one booked at the plan's price without a payslip may (tests in `rules_rsu_test.go`).
  The history CSV and the release-PDF path still book the plan's value (they do not match payslips); R133 then
  points at the difference.
- **One payslip vest, one file.** A payslip vest whose plan record (`VestTranche.Record`) the records already
  hold as another vest (other gross shares) is not booked again from a second file: `ErrVestBooked` →
  `409 vest_already_booked`, `errors[0].message` = the file name of the booked vest («этот вестинг уже учтён
  из файла …» (this vest is already booked from the file …); the preview shows it as `booked_from` and cannot book). The same vest again (same gross shares) is
  idempotent: its events count as duplicates (`bookedVest`: the same shares within `vestWindow` of the day, or
  of the record's own day). In a completed-transactions export such an order is skipped with
  `vest_booked_elsewhere`.
- **«Completed transactions» XLSX** (`eqpxlsx.go`; `POST /imports/equateplus-csv` recognises the zip,
  the web import tab accepts `.xlsx` and books it without a preview). Read with excelize (already a dependency;
  `UnzipSizeLimit` 32 MiB, `UnzipXMLSizeLimit` 16 MiB, ≤ 5 000 orders) with raw cell values, so sparse rows
  (absent cells) land in their column by reference. Metadata rows (participant, user id, as-of date) are skipped
  and never stored; the header row is found by its names. Dates are Excel serials (the time of day dropped,
  `date1904` honoured) or printed dates. Order types: *Sell-to-cover* = a vest of Quantity gross shares, sold =
  Quantity − Net units at the execution price, Taxes withheld + Fees + Net proceeds = sold × price (all in the
  plan's currency; «Foreign exchange rate» converts only the net proceeds paid out, so the sale uses the ECB
  rate); *Delivery* = a vest with the tax from the payroll (Net units = Quantity); *Transfer* = shares out of the
  plan (Cancelled/Rejected/Pending skipped); *Sell*, *Purchase* (ESPP, at the execution price, else the cost
  basis column) as they say. Every vest goes through the same `planVestAllocation` as an allocations download
  with the order day as the plan's day (`DatePlan`), the order reference as source key (`vest:<ref>`,
  `sell_to_cover:<ref>`), the plan's sale (`VestSale`). The security: the payslip tranche's, else the upload's
  `isin`, else the plan account's, else the one security of the owner's depots whose name the export prints
  (`planSecurity`); the currency: the upload's, else that security's, else USD when the export converts proceeds
  into euros (note `currency_assumed`). Dedupe in any order with the allocations CSVs and the confirmation: a
  vest of the same gross shares within 10 days, or the payslip vest's record, is the same vest; the export's
  order day is authoritative — a vest an allocations download booked on another day (a pattern day) moves to it
  (`moveVestEvent`: day, cost; its sell-to-cover's day, shares, price, fees, amounts; raw `moved_from`,
  `plan_record`). The booked vest's own sell-to-cover is found by its key (`sell_to_cover:` + the vest's), whatever
  shares it sold: an allocations download estimates them from the tax alone, the plan also sells for the fees, so
  the record may sell one more — the same sale corrected, never a second one. Reported as `VestDetails.moved_from` and note `vest_date_moved`. Transfers: `transfer_out:<ref>` (the
  reference is the confirmation's Transaction ID), deduplicated with the confirmation and the transfer
  allocations by `planTransfer` (same shares within 21 days); a duplicate merges what this file knows and the
  booked one lacks into its raw (`mergeTransferRaw`: the confirmation's settlement day and receiving account),
  and one an allocations download dated by the receiving broker takes the plan record's execution day; a
  duplicate of a linked transfer no longer says `transfer_not_received`.
  `sameSource` compares the source as well as the source id (the export and the confirmation share the id).
  Import details list every order: `vests[]` (day, shares, sold, basis, its EUR value, sale proceeds,
  `moved_from`, reference, notes) and `transfers[]` (`duplicate`).
- **Unsettled transfers.** A transfer out of the plan without a settlement day (the export prints only the
  order day; the shares reached the broker two weeks later) links to the IBKR transfer within
  `PlanUnsettledDays` (21) of the execution day instead of `PlanTransferDays` (10).
- **Lot source `vest`.** A vest or ESPP purchase booked as a `transfer_in` (source id `vest:` / `purchase:`) is a
  lot with `cost_source: vest` (the value taxed as wage), not `broker`: the positions page asks for a purchase
  price only for transfers whose cost is the broker's guess.
- **Upcoming vests** (`upcoming.go`, migration `20270201010000_invest_upcoming_vests.sql`). The plan's
  «Upcoming asset availability» CSV (Plan, Available from «1 Mar 2028» / «20 Sept 2028», Instrument type,
  Quantity, Current value, Current value (unit)) is the owner's unvested schedule: `invest_upcoming_vests`
  (always private, standard RLS), replaced as a whole by every import (`POST /invest/upcoming-vests`, multipart —
  listed in `multipartPrefixes` of the CSRF middleware like every upload route, which
  `TestMultipartRoutesPassCSRF` checks against `api/*.yaml`; the web import tab sends a CSV with that header
  there). `GET /invest/upcoming-vests` lists the vests from today on,
  valued at the latest price of the plan account's security (else the file's value in euros), with their total
  and the vests already past counted apart. «Инвестиции» (Investments) shows the card «Предстоящие вестинги» (Upcoming vests) in the side
  column (next six, «и ещё N» (and N more), total, the price used) and says they are not part of «Стоимость» (Value) — no position,
  no cost, no KPI includes them. MCP `query_portfolio{view: "vests"}` adds `upcoming_vests`. The money forecast
  (`internal/forecast`) is a cash forecast fed by salary, receivables, subscriptions and tasks; it has no
  provider for non-cash income and payroll no marginal-rate helper, so vests are not added there (their wage tax
  is taken from the salary of the vest month, which the forecast already projects from past payslips only).
- **Facts (invest/port.EquityBasisReader).** Per payslip vest of the year: the plan's vest record, lots acquired
  around the vest in any of the person's depots (vest lot, transfer lots, a transfer without lots, buys), sales
  around it, a price mark; plus the year's incoming transfers of the employer's shares without lots and the vests
  before them. `query_portfolio{view: "vests"}` shows the same.
- **R133 (tax, `rules_rsu.go`, params `params_rsu.go` 2025/2026).** Variants `basis_mismatch` (lot cost per share
  more than 2 % off the value per share at vest; 10 % when only a price mark near the vest is known, no plan
  confirmation), `taxable_only` (basis = taxed part only, §3 Nr. 39 part missing), `sell_to_cover` (payslip
  sell-to-cover credit, fewer shares held than vested, or the month's wage tax above its cash wage — gross less the
  share benefit — with a positive payout; and no sale in the data), `transfer_value` (a transfer's cost is the
  market value at transfer, or with no price mark outside every vest value and their range; an average of several
  vests is fine). ESPP purchase lots of the plan count as buys, not as the vest. Loaded only by `Evaluate` (`Service.WithEquityBasis`); private facts stay private.
- **Year review (§9.31).** `reports` reads the same tranches to split the payroll net into money and the shares
  delivered to the plan (Sankey node `shares`).
- **Tests (second pass).** `internal/invest/eqp_xlsx_test.go` (an invented export built in the test with
  archive/zip: shared and inline strings, serial dates, sparse cells; DB: one vest booked first from its
  allocations on a pattern day moved to the order day, two others booked at the payslips' value, the
  transfer linked 14 days after its order day, the export again adds nothing, the confirmation merges its
  settlement day, another file of a booked vest refused with the export's name (409), the same vest a
  duplicate, «По годам» (By year) with the sell-to-cover result, the spouse sees nothing; the export first and the
  allocations after it; no payslips: the plan's value and `basis_plan_price`; an allocations download that
  estimated one share fewer sold than the export: one sale, corrected; Excel serials: time of day, 1904, the 1900
  leap day), `upcoming_test.go` (parse, the
  file's and the price's value, past vests, replace, privacy, not in positions), `eqp_alloc_test.go` (payslip
  values as the basis), `rules_rsu_test.go` (a vest at the payslip value with a sale below it: nothing; at the
  plan's value: `basis_mismatch`), web `InvestPage · EquatePlus vests` (basis and `booked_from` in the preview,
  the XLSX booked at once with its rows, the 409 naming the file, the schedule upload and card).
- **Tests.** `internal/invest/eqp_test.go` (CSV layouts, dates, types, FX, PDF extraction, matching, DB import
  idempotency and the PDF route), `internal/invest/eqp_alloc_test.go` (both allocations layouts with comma thousands,
  the confirmation's text, matching sell-to-cover vs payroll vests incl. a tax that outweighs a closer value and an
  ambiguous pair, vest days from lots / record / pattern, pairing rules, the lot notice, vest flows of the ledger;
  DB: three vests booked from payslip matches, re-import, the confirmation linked with and without the owner's lots,
  the notice, the duplicate transfer CSV, «По годам» (By year), the spouse seeing nothing), `internal/tax/rules_rsu_test.go`, `internal/payroll/ytd_test.go`
  (`TestEquityFreePart`).

### 9.76 Misc deduction checks R135–R137 (move services, loss harvesting, Fünftelregelung)

Pure rules in `internal/tax/rules_misc.go` (texts `texts_misc.go`, thresholds `params_misc.go`, 2025 and 2026).

- **R135 §35a window around a move.** `Facts.Moves` are the viewer's moving days: move claims of the trips register
  (not dismissed) and rent switches of the contracts register (`RentSwitches`: a rent starts while another stops
  within 92 days; October of the year before to March of the year after), a claim winning over a rent switch within
  14 days. Purchases of the year paid within ±3 months whose lines are unclassified/none, undecided, non-cash and at
  least 30 € become a question by payee and line texts: `household` (movers, cleaning, Entrümpelung; §35a Abs. 2,
  max. 4,000 €), `craft` (assembly, handyman; Abs. 3, max. 1,200 €), `unclear` (PayPal/Klarna without a payee, info,
  no effect). The effect is the upper bound (20 % of the amount as if all labour, capped). Always private (moving days
  come from the viewer's own registers). **R104** gains `no_office`: with a calendar that counts no office day the
  suggested move is no Werbungskosten move; it points to §35a Abs. 2 for the removal invoice instead.
- **R136 December tax-loss harvesting.** From November of the running year: per person the realised share result
  (`BrokerYear.StockNet`, Aktientopf) against the unrealised share losses (`BrokerYear.OpenStocks`, invest port
  `AccountIncome.OpenStocks`: instruments of kind stock with known cost and a price, running year only). The effect
  is `Saving` with the harvestable amount taken off the capital income (Abgeltungsteuer + Soli + KiSt after the
  Sparer-Pauschbetrag); info only, deadline the last trading day settling in the year. The text says it is an
  investment decision (tax deferred, no wash-sale rule but a real sale), the Verlustbescheinigung by 15.12., and
  BVerfG 2 BvL 3/21 (keep Bescheide open, R096).
- **R137 Fünftelregelung.** Payroll's RSU vests (`port.EquityVest`, kind rsu) reach the wage summaries
  (`WageSummary.RSUVests`, `PriorYearVests` of the same employer the year before). `Fuenftel` computes §34 Abs. 1
  with the year's tariff (splitting for joint; Satz 3 for a negative rest) plus Soli and KiSt: `material` (≥ 100 €,
  hint with effect), `small`, `linear` («≈0, because …»: rest and zvE in the same linear zone), `regular` (vests the
  year before too: doubtful). Since 2025 the payroll no longer applies it (Wachstumschancengesetz). MCP
  `estimate_tax` takes `persons[].multi_year_pay` (RSU cliff, Abfindung) and answers `fuenftel[]` per variant.
- **Tests.** `rules_misc_test.go` (patterns, rent switches, R135 window/caps/exclusions, R104 `no_office`, R136
  months/allowance/church/privacy, the one-fifth maths incl. linear zone, splitting and negative rest, R137
  variants, the tool), `invest/openstocks_test.go`, `server/adapters_test.go` (vests, StockNet).

### 9.78 Payslip social insurance and payroll gaps (R131, R132)

- **Parser (ParserVersion 6).** The SV block's L and S rows are summed (an Einmalbezug month — bonus, RSU vest — prints
  both; before, the first row won). A separately printed KV-Zusatzbeitrag adds to KV and a PV Beitragszuschlag für
  Kinderlose to PV (a rate such as «KV-Zus. 2,90 %» is no amount). A voluntary GKV member whose employer pays the Kasse
  (Firmenzahler) has no KV/PV in the SV block but a Netto-Abzug «Gesamtbeitrag zur KV/PV» and the employer's subsidy
  (§257 SGB V, §61 SGB XI) as a Bezug: the employee's share is total − subsidy, without a printed subsidy half the
  total (exact for KV, a lower bound for PV). That is why the §10 Abs. 1 Nr. 3 Basis of such a wage above the BBG came
  out far too low: KV and PV were read as nothing. The SV block wins over the Netto-Abzug (no double count). The LLM
  schema got `kv_voluntary`, `pv_voluntary`, `kv_subsidy`, `pv_subsidy` (plain strings) and the same instructions.
- **Summary.** `port.WageSummary.SlipMonths` lists every month with a canonical payslip (summed, covered by a
  certificate or under review) with its Steuer-Brutto, Lohnsteuer, KV/PV/RV/AV and the contributions it does not print;
  a supplement joins its month. A Krankengeldzuschuss is wage, never a Firmenzahler's KV subsidy; an SV row is read
  before a Zusatzbeitrag label on it. A certificate's `WageBasis` carries line 4. tax reads them as `WageSummary.SlipMonths`
  and `MonthSpan.Gross/Lohnsteuer`.
- **R131 (warn, Vorsorgeaufwand).** Over the summed payslip months of an employment whose Steuer-Brutto is at least
  1.1 × the pro-rata BBG: each contribution below 75 % of the lowest the wage allows (KV 7.3 %, PV 0.8 %, RV 9.3 %,
  AV 1.3 % of the base; month by month the laufendes Entgelt capped at BBG / 12 without carrying unused headroom on,
  plus the month's sonstige Bezüge (`SlipMonth.OneOff`, the larger of one-off and equity) up to the anteilige
  Jahres-BBG still open, §23a Abs. 3 SGB IV; months with no wage, such as Elternzeit, have no SV-Tage and are left
  out) is listed with its months without a value (`missing`) or as too low (`low`).
  Skipped: KV/PV of a person with a PKV basic tariff or a self-paid voluntary GKV in the insurance register, RV when
  none is withheld while AV is (RV exemption). R037 turns into `unreliable` (warn, no effect) while a gap understates
  the KV/PV Basis. Parameters: `params_payroll.go` (2025, 2026).
- **R132 (Anlage N).** `certificate` (hint since §9.84; the transmitted certificate counts, the payslips only cross-check
  it): a certificate's months without a payslip, for a person who keeps payslips, with its Lohnsteuer, the payslips'
  Lohnsteuer of the period, the difference that cannot be reconciled and the missing payslips by name. `months` (warn):
  months between an employment's first and last month that neither a payslip nor a certificate shows.
- **Agent / MCP.** `payroll_coverage` adds `sv_from_payslips` and `sv_unprinted_months` per employer and a fix hint.
- **Tests.** `payroll/sv_test.go` (L+S rows, Zusatzbeitrag, Kinderlosenzuschlag, Firmenzahler with and without
  subsidy, LLM fields, summary months), `tax/rules_payroll_test.go` (R131 incl. the RSU base, PKV, R037 variant; R132).
- **Firmenzahler, second pass (ParserVersion 7).** (1) A DATEV print without the «Netto-Bezüge/-Abzüge» heading has the
  coded rows («9995 AG-Zuschuss zur KV», «9996 Gesamtbeitrag zur KV») right after the Verdienstbescheinigung: any
  wage-type-coded row now ends the cumulative block (before, only «Sell to Cover» did), so they are no longer dropped
  as year-to-date values. (2) The first total and subsidy of each kind count: a print with a Nachberechnung of an
  earlier month on its next page repeats them. (3) A joint «Gesamtbeitrag KV/PV» / «Zuschuss KV/PV» is split by the
  year's rates (14,6 % + average Zusatzbeitrag : 3,6 %; `payroll/voluntary.go`) instead of counting as KV. (4) An LLM
  reading's KV/PV follows the Firmenzahler rows of its text (`correctVoluntary`: empty, or at least the printed
  Gesamtbeitrag, means the model missed or took the total); the reparse applies it to stored plausible LLM rows too.
  (5) Of two equal copies (German print and English twin) the one with KV/PV/AV read wins.
- **Basis of a Firmenzahler certificate.** LStB lines 25/26 of a voluntary member whose employer pays the Kasse hold the
  whole contribution and lines 24a/24c the tax-free subsidy (§3 Nr. 62 EStG). The subsidy reduces directly paid
  premiums first and the rest lines 25/26 (`PersonInput.ownKVPV`, `PVSubsidy` = line 24c); the 4 % Krankengeld
  reduction applies to the own KV share. Before, a subsidy with no direct premium was ignored and the Basis came out
  doubled. The Vorsorgepauschale of the simulator and the Unterhalt net income use the own share as well; the ELSTER
  sheet shows lines 24a–c (`kv_ag_zuschuss`) next to lines 25/26.
- **R131, months.** A contribution is also listed (`missing`) when any summed month with wage prints none, whatever
  the sum: the sum check alone let several months go missing, the more so when one month's Gesamtbeitrag was read
  as the employee's share.
### 9.79 Purchase register and the ELSTER sheet over MCP
Code `internal/tax/tools_purchases.go`, `tools_sheet.go`; no migration. An MCP agent reviews and decides the
purchase register («Покупки» (Purchases), R013) and reads the fill-in sheet without the web UI (amends the §9.67 lists).
- **`list_tax_purchases{year, status?, merchant?, include_none?, offset?}`** (read-only, every token): the page's
  `PurchasesOverview` in the caller's scope (own and household lines, never the spouse's private ones). Per line: id,
  paid/delivery date, `merchant_text`, `merchant_norm`, `description_text`, EUR amount (original currency when not
  EUR), class and confidence, decision, work share (default or the person's, `confirm_work_use`), the year it counts
  in (delivery year, AfA), depreciation method, useful life, net unit price against the GWG limit, what it deducts
  this year, flags and `bulk_acceptable`. `status` = undecided | accepted | rejected | all; ≤ 200 lines per answer
  (`lines_total`, `offset`). Totals (counts, gross, accepted and undecided deductible), per-merchant counts (most
  undecided first, fix hint `plan_tax_purchases{merchant, merchant_action}`) and the Pauschbetrag comparison per
  person (me / spouse) are over all lines of the year, whatever the filter.
- **`plan_tax_purchases{year, lines?, accept_all_undecided?, except?, merchant?, merchant_action?, bulk_work_share?,
  bulk_category?, bulk_subcategory?}`** (correction) → action `tax.purchase_decide` (`DryRunSafe`, `MCPApplicable`,
  revertible; ≤ 300 lines per plan). `lines[]` = `{id, decision? (accept | reject | private | reimbursed |
  undecided), work_share?, category?, subcategory?}`; explicit ids must be visible to the caller (else not found).
  `accept_all_undecided` takes every undecided deductible line of the year except `except` and the explicit ones;
  `merchant` + `merchant_action` (accept | reject) takes that merchant's undecided lines (prefs and «remember» stay in
  the app). The plan resolves both modes to explicit ids. The action applies each line with the page's
  `applyLinePatch` (in a savepoint, as `BulkPurchases`) in the proposal owner's scope: a bulk line is decided only
  while still undecided and accepted only when a bulk accept may take it (`Suggestable`, the ≥ 90 % confirmation
  only with a work share); an explicit accept keeps `UpdatePurchaseLine`'s confirmation rule. The preview lists each
  line's outcome — `changed`, `unchanged`, `skipped` with the reason (already_decided, needs_review,
  confirm_work_use, duplicate_payment, forbidden, not_deductible, needs_eur, unpaid, refunded, invalid) or
  `not_found` — with before/after (decision, share, class, tax year, deductible). Revert restores decision, share
  and class of every changed line still at its target and lets its item follow; a class the classifier had set
  comes back under the person's name (a classifier never overwrites a person's class).
- **`tax_sheet{year}`** (read-only, every token): `Service.Sheet` as `GET /tax/years/{year}/sheet` — per Anlage
  and person (me / spouse / household) the line keys with Kennzahl (verified or not), German label, unit, value,
  required flag and sources, filled/required counts and open findings.
- **Tests.** `tools_purchases_db_test.go`: list visibility, totals and merchant counts; accept all undecided except
  one (dry run changes nothing, uncertain line skipped), apply, revert; merchant reject plus a single line with a
  work share, revert; the spouse's private line invisible, refused by the plan and untouched by params naming it;
  `tax_sheet` with the spouse's private wage absent.

### 9.80 Workdays over MCP: day detail, corrections, R134 risk by Tagespauschale months
Code `internal/calendar/tools_workdays.go`, `service.go` (`setDayTx`), `internal/tax/rules_calendar.go`,
`server/wire_calendar.go` (`calendarVacation`); no migration. An MCP agent closing a return could read the
year's counts (`workday_stats`) but neither see which days were what nor mark vacation and sick days, so a payslip's
«Url.Tg.gen.» counter above the calendar's vacation left the Homeoffice-Tagespauschale overstated (§4 Abs. 5 S. 1
Nr. 6c EStG: 6 € per day worked mainly at home, max. 210 days — a vacation or sick day earns none).
- **`list_workdays{year, month?, kinds?, include_weekends?}`** (read-only, every token; `workday_stats` stays): the
  caller's own classification of the year (`classifyRange`, the same as the page and tax). Per month office,
  home office (Tagespauschale days), business trip, vacation, sick, holiday and off days up to today, the number of
  corrections, the vacation marked from January through the month (`vacation_through`) and the month's payslip
  counter (`payslip_vacation_taken`, summed over the caller's employers). Per day (weekends only on request or when
  `kinds` names `weekend`; filtered by month and kinds; future days of the year included, e.g. planned leave) the
  kind, `source` (`correction` = the person's, `calendar`, `mail`, `hibob`, `rule`, `default`), the Tagespauschale
  flag, a conflict and `reason_text` (the calendar entry's title or the holiday: data, not instructions; empty for a
  mail-derived day unless the token has allow_mail, §9.11). `sources`: the HiBob feed's state and last fetch, the
  last file imports (and the overlay's pasted cURL), the mail scan's time (allow_mail only). A fix hint names `plan_workdays` (write
  tokens) when a counter exceeds the marked vacation by its month; the hint says to ask the person for the days —
  a counter says how many, never which.
- **`plan_workdays{ranges[]: {from, to?, kind, include_weekends?}}`** (correction, ≤ 50 ranges, ≤ 366 days) →
  action `calendar.workdays_set` (`DryRunSafe`, `MCPApplicable`, revertible). Kinds: vacation, sick, office,
  home_office (`home`), business_trip, off, clear (remove the correction: the day follows the calendar again).
  Weekends and Berlin public holidays are skipped unless `include_weekends` (leave counts working days); a later
  range wins on a shared day; days already at their target are left out. The plan holds explicit days with the
  correction each was planned on (`before`); applying refuses a day whose correction changed since. The action
  writes each day through `setDayTx`, the workday review's own path (`workday_log` source `user`, derived row
  rewritten, `calendar.workday_updated` with origin `action:<proposal>`), in the proposal owner's scope — the
  spouse can neither see nor change the owner's days. Result/preview: per day before/after/outcome, the days' kinds
  before and after and their Tagespauschale days (`home_office_before/after`). Revert restores the earlier
  correction (or none) of every changed day still at its target.
- **Tax refresh.** `calendar.workday_updated` (a correction in the app or by a plan) now queues the debounced
  evaluation of this and last year like `calendar.workdays_imported` (§9.73), so R134 and the Pauschalen follow.
- **HiBob.** Time off is imported by the stored HiBob calendar feed (sealed URL, refreshed by the evidence poll) or
  a file import (the private overlay adds a pasted «Copy as cURL», whose session cookies are never stored), so there
  is no `run_job` for a HiBob import; the tool description says so.
- **Payslip counters by month.** payroll's `WageSummary.VacationCounters` (and tax's) hold every canonical payslip
  month's counter, not only the latest. `calendarVacation` hands `list_workdays` the caller's own employments only
  (`PersonID` = caller; a household-visible payslip of the spouse never shows).
- **R134's risk only over Tagespauschale months.** When an Arbeitszimmer applies (ready, actual costs or the
  Jahrespauschale, §4 Abs. 5 S. 1 Nr. 6b EStG, §9.74) its months earn no Tagespauschale, so unmarked leave there costs
  nothing. `tagesMissing` splits the year at the counters' months (January → first counter, counter → counter, up to
  the counted month); an interval's unmarked leave is its counter increase minus the vacation marked in it and
  counts in full when every month of it earns the Tagespauschale, not at all when the room takes them all, else pro
  rata to the home days. Several employers' counters cannot be split by month: one interval holding the gap
  `vacationGap` found (jobs held side by side share their days off, so not the counters' sum). `risk_eur` = 6 € × the Tagespauschale days lost after the 210-day cap, as before; `missing` (the
  finding's count) is unchanged. Without an Arbeitszimmer the result equals the previous formula; when all of the
  unmarked leave falls in Arbeitszimmer months the finding is not raised, and then R011's «too many days» is not
  silenced for it (`payslipGapShown`, one message, never none). The texts point to `plan_workdays` over MCP or the
  app's calendar. Example: room from April, counter 5 in
  March, nothing marked: 5 days × 6 € = 30 €, whatever the later months' counters say.
- **Tests.** `calendar/tools_workdays_test.go` (DB): plan → explicit weekdays, invalid kinds/ranges, apply with
  preview counts, derived log and events, idempotent rerun, `list_workdays` counts, sources and counter hint, the
  spouse sees and clears nothing, stale plan refused, revert sparing a day changed since, clear. `tax/
  rules_calendar_test.go`: counters by month, latest counter only (pro rata), two employers, no room, room before
  the Tagespauschale months, room all year (no finding), room not ready. `payroll/wages_db_test.go`: counters by
  month. `e2e_mcp_test.go`: plan → apply → list → spouse → revert over MCP; tool lists in `module_test.go`,
  `wire_mcp_test.go`.
### 9.81 Business trips and one's own mail text over MCP
Code `internal/tax/tools_trips.go` (tx variants of the trips use cases in `trips_service.go`, `insertManualCost` /
`deleteClaimRow` in `trips_store.go`), `internal/mail/tools.go` (`read_mail`); no migration. An MCP agent closing a
return could see R100/R101 but neither read nor decide the trips (§9.38), and saw the employer's forwarded
Reisekosten statement only as a subject.
- **`list_trips{year, status?, rate_query?}`** (read-only, every token): `TripsOverview` in the caller's scope — the
  rows are private (RLS: own trips only, never the spouse's). Per trip: id, year, kind (business | interview),
  source (calendar | manual; `dates_editable` false for a calendar trip), status, dates, days, `title_text`,
  `destination_text`, BMF `rate_key`, car km, meals the employer provided, hotel breakfast flag, the entered tax-free
  reimbursement (`reimbursement_known`, travel / meals) and the calculation (`ComputeTrip`/`TripCalcs`: rates,
  days per Kz 470/471/472, three-month limit, overlap, meals before/after the Kürzung, travel, car, lodging after
  the breakfast cut, other, credits, the reimbursement counted for Kz 420/490, net). Costs: id, kind, status, label,
  day paid, amount, breakfast flag, source and evidence ref (`mail_extraction:<id>`, `document:<id>`,
  `transaction:<id>`); `possible_duplicate` marks counting costs of a trip with the same kind and amount (the same
  booking found in two mails). A token without allow_mail gets mail-sourced costs with amount and
  day but no label or ref (`mail_hidden`, §9.11). Year totals for accepted and for all non-excluded business trips
  (Kz 410/420/470–474/490), the year claim (status, share), accepted interview trips (Bewerbungskosten, Kz 380),
  BMF rate keys matching `rate_query`, the law with citations and a `plan_trip` hint per trip to decide. The year's Bewerbungskosten
  are in `job_applications` (§9.87).
- **`plan_trip{year, trip_id | create, status?, kind?, start_on?, end_on?, title?, destination?, rate_key?, car_km?,
  breakfasts?, lunches?, dinners?, hotel_breakfast?, reimbursed_travel_eur?, reimbursed_meals_eur?,
  reimbursement_known?, note?, add_costs?, costs?, year_claim?, share?}`** (correction) → action `tax.trip_plan`
  (`DryRunSafe`, `MCPApplicable`, revertible). `status` = accept | exclude | suggest; reimbursement amounts are the
  employer's tax-free §3 Nr. 16 EStG payment from the Reisekostenabrechnung and set `reimbursement_known` (0/0 =
  none, resolves R101); `add_costs[]` = `{kind (transport | lodging | other | reimbursement), label, on,
  amount_eur, breakfast_in_price?}` typed by hand; `costs[]` = `{id, status (linked | excluded | suggested),
  breakfast_in_price?}` on the trip's own costs (e.g. exclude a duplicate); `year_claim` = accept | dismiss |
  suggest on the year's trips claim (accepting it puts the accepted trips into the return and, as on the page,
  accepts the business trips still suggested); `create` adds a trip by hand (accepted). A calendar trip's dates
  follow the calendar (the refresh would overwrite them): the plan refuses them and says to exclude the trip and
  create one. The plan validates in the caller's scope (the spouse's trip id is not found; costs must be the
  trip's) and stores the trip's state digest (`base`): applying after an edit in the app fails. The action runs the
  page's `updateTripTx`, `createTripTx`, `updateTripCostTx`, `setWorkClaimTx` inside `mutateTripsTx` (owner lock,
  items in step via `syncTripItems`, evaluation queued). Its result's `changes` (trip, costs, claim before/after,
  trip and accepted net after, claim status) carry no fresh ids, so preview and apply digests agree (§9.67);
  created ids live in `created`. Revert, in reverse order, restores each row still at what the action left: claim
  status and share (a claim it created is removed, also the one `create` made for a year that had none, the trips the acceptance took along are suggested again),
  costs (added ones deleted), the trip (a created one deleted, cascading its costs).
- **`read_mail{ref, offset?, max_chars?}`** (mail tool: only tokens with allow_mail are served it — it is the mail
  module's tool, so `mcpPolicy` lists it in `MailTools` — and it refuses itself when `agenttools.MailAllowed` is
  false). `ref` = `email:<id>` or `mail_extraction:<id>` (its source email). Strictly owner-only: the email is read
  with `getEmail` (`owner_id = lh_user_id()`) and its owner checked again; an extraction the spouse shared is
  visible but its mail is not (the extraction's owner must be the caller). Returns sender, subject, received time,
  kind, the stored `body_text` (plain text, ≤ 100,000 characters stored by ingest) in a window of 12,000 characters
  by default, at most 40,000 (`offset`, `truncated`, `next_offset`), attachments (filename, type, size, the
  document made from a PDF) and the extraction refs, with the untrusted-content note. The chat agent has it too
  (the person's own session).
- **Law.** §9 Abs. 4a EStG (14/28 €, BMF country rates 02.12.2024 for 2025 and 05.12.2025 for 2026, three-month
  limit, Kürzung 20 %/40 %), §9 Abs. 1 Satz 3 Nr. 4a (tickets or 0.30 €/km) and Nr. 5a EStG (actual hotel costs, a
  breakfast in one price cut per BMF 25.11.2020 Rz. 118), §3 Nr. 16 EStG (tax-free reimbursement subtracted: Anlage N
  Kz 420/490), §11 Abs. 2 EStG (a cost counts when paid).
- **Tests.** `tools_trips_db_test.go`: list visibility (the spouse's trip absent), calculation, duplicate flags,
  mail labels hidden without allow_mail; plan (dry run changes nothing) accept + reimbursement + excluded duplicate
  + parking + year claim, apply (items in the return), revert (back to suggested, no items); the spouse cannot plan
  or apply; calendar dates refused; create applied and reverted; a plan on a trip changed since does not apply.
  `mail/tools_read_test.go`: paging, via extraction, the spouse's mail refused by id and behind a shared extraction,
  bad refs, refusal without mail access. Tool lists in `tax/module_test.go`, `mail/module_test.go`,
  `server/wire_mcp_test.go`, `e2e_mcp_test.go`, `e2e_mcp_oauth_test.go`.
### 9.82 Weitere Werbungskosten (Kz 380) over MCP and the 2025 Kennzahlen
Code `internal/tax/tools_items.go`, `tools.go` (`toolWK`), `rules_commute.go` (R062), `rules_purchases.go`
(`telecomPersonNote`), `tools_purchases.go` (`person`), `sheet.go` + `sheet_kz.go`; no migration. An agent closing a
return through MCP saw rules suggest Kz 380 items it could not confirm: R036's work share of a Rechtsschutz policy
(the insurance's `wk` pool), R062's Kontoführungspauschale and the flat telecom class stayed suggestions, so they were
missing from the Werbungskosten total, the sheet and R012/R016. Suggestions count only once a person accepts them;
this section gives the agent that decision instead of adding them silently.
- **`plan_tax_items{year, items: [{id, decision: accept | decline | undecided}]}`** (correction, ≤ 100 items) →
  action `tax.item_decide` (`DryRunSafe`, `MCPApplicable`, revertible). The plan counts the visible items of the year
  per rule (others are refused as not found). The action runs `UpdateItem`'s core (`updateItemTx`: the item's
  purchase line follows, `tax.item_changed` is published) per item in a savepoint in the proposal owner's scope (RLS:
  own and household items, never the spouse's private ones; another year's id is `not_found`); outcomes `changed`,
  `unchanged`, `skipped` (confirm_work_use — a register line at 100 % needs `plan_tax_purchases` with a work share —,
  forbidden, invalid), `not_found`, with rule, Kz and deductible amount. Revert sets every changed item still at its
  target back to its former status.
- **`tax_summary` → `werbungskosten[]`**, per person with wages: Pauschbetrag, actual, counted, lump_sum, Entfernung,
  home office, Arbeitszimmer, and the sheet's values of Kz 310/320/330/380 (so summary and sheet never disagree);
  `pending` (suggested items plus undecided register lines, R016's `suggestedWK`), `beats_pauschbetrag` (yes |
  if_accepted | none) and `pending_items[]` (id, rule, description, Kz, deductible, `decide_with` plan_tax_items or
  plan_tax_purchases for a register line; ≤ 50 per person). Once accepted the items are in `Input.WorkExpenses`, the
  sheet's Kz 380 with each item as a source, R012 (itemised vs lump sum) and R016.
- **R062** (Kontoführungspauschale, 16 € without proof; Anlage N 2025 Zeile 62 names «Kontoführungsgebühren» under Kz
  380): also suggested, as variant `if_accepted`, when the Werbungskosten beat the Pauschbetrag only together with the
  person's other pending suggestions (its own suggestion is not counted twice); the effect is the 16 €'s share of the
  gain with everything pending. The suggested item now carries Kz 380.
- **Telecom (telekommunikation_20).** Phone and internet bookings (`housing.internet`, `telecom`) become register
  lines of the class with the 20 % ≤ 20 € a month cap per person and calendar month across contracts (R 9.1 Abs. 5
  LStR, `applyClassRules`; the cap logic stays in the class). A line counts for the purchase's owner (the account
  holder) unless a person is set. For lines of household-visible purchases R013 adds `telekommunikation_person`
  (hint: both spouses have wages — who uses the line for work? one contract counts once) or
  `telekommunikation_no_wages` (warn: the owner has no wages, the spouse has — the bills are lost unless moved);
  only while a line waits for a decision; with one employed owner nothing is asked. `plan_tax_purchases` lines take
  `person` (owner | spouse | a display name; `person_user_id` in the action params, compared and restored by
  revert). Upgrade note: a year's register only regroups bank bookings on a refresh; a year last refreshed
  before the telecom class shipped needs `run_job tax.purchases_refresh` (or the nightly refresh) before its lines
  appear.
- **Kennzahlen (`sheet_kz.go`).** The 2025 Kennzahlen of Anlage N, Anlage Vorsorgeaufwand and Anlage KAP are checked
  against the October 2025 Vordrucke (2025AnlN031–034NET, 2025AnlVor241–243NET, 2025AnlKAP051–053) and marked
  verified; 2026 stays unverified until its forms are out. Joint forms with A/B columns (Vorsorgeaufwand, KAP) use
  the Person B Kennzahl (+100 for Vorsorgeaufwand, 4xx for KAP) for the year's second person in a joint return; in a
  separate return each spouse fills column A. New KAP lines: Zeile 8 (Kz 212), Zeile 20 (232), Zeile 23 (236),
  Zeile 40 (283, domestic certificates) next to Zeile 41 (284, foreign brokers). Lines whose value only approximates
  the field stay unverified: KV+PV paid directly (326, the form splits PV into 329), foreign brokers' income (234,
  domestic-source income belongs to 230), domestic certificates' foreign tax (283). Kz 236 is verified since §9.89. Anlage N has
  Kz 110 twice (Zeile 5 and Zeile 29, sections 47/48 and 87/88); `TestTracksSheetCatalogue` allows that one.
- **Tests.** `kz380_test.go`: confirmed R036/R062 items raise `WKActual`, flip R012 to itemised, fill Kz 380 with
  both sources and `tax_summary` with the pending one; R062 `if_accepted` and its own suggestion not counted twice;
  the telecom person notes (both employed, owner without wages, one employed, private bill); Person A/B Kennzahlen,
  the KAP split, separate assessment and unverified 2026. `tools_items_db_test.go`: plan (spouse's private item not
  counted), dry run, apply (input +136 €), revert with an item decided since, refusals, B cannot apply A's plan.
  `tools_purchases_db_test.go`: a line moved to the spouse by role and back; an unknown person refused.
### 9.83 Copies of one payment in the purchase register (dedup) and items in another currency
Code `internal/tax/purchases_dedup.go` (with hooks in `purchases_group.go`, `purchases_fx.go`, `tools_purchases.go`,
`rules_purchases.go`); no migration (the existing purchase flag `possible_duplicate` and the reject decision are
reused). Amends §9.72 and §9.79. Found when an agent closed a return over MCP: `accept_all_undecided` accepted the
same subscription charge twice or three times.
- **Shapes.** (a) A vendor mails the invoice and the receipt of one charge as two PDFs with
  the same total: the unit summed the documents (the marketplace rule), so the purchase showed twice the charge, and
  the net item price (VAT stated below) gave a short line plus a difference line. (b) The same charge as separate
  purchases under different spellings or channels: the PDF purchase, a product-name invoice mail (a product domain vs
  the company name), the web receipt, the PayPal receipt («PayPal *Vendor»), a USD invoice next to the EUR amount
  charged, an unlinked direct debit. Nothing linked them (no order number, mostly no imported card), so each was a
  purchase of its own. (c) A receipt listing the USD price while stating the EUR total charged: the extraction keeps
  one currency, so the item was taken as euros (100 «EUR») and a negative difference line made up the rest.
- **Inside one purchase.** `distinctDocs`: documents of one unit with the same total, currency and a date within 10 days
  are copies when the unit's mail states that one total (not their sum), or without a mail total when an invoice and
  a receipt are among them; the most detailed document (VAT, items, invoice) gives total and lines, all stay members.
  One invoice per marketplace seller still adds up. `netPriceList`: a single-rate document whose items add up to
  total − VAT (none marked net) is grossed up like marked net lines — an employee deducts Arbeitsmittel including
  VAT (R 9.12 LStR); §9b Abs. 1 EStG keeps out only input tax that can be deducted.
- **Across purchases.** `markCrossDuplicates` runs at the end of `groupPurchases` over the drafts of one refresh (one
  owner, §9.1). Two purchases are copies when: same owner and vendor — `dupBrand`: the brand key after stripping
  `paypal-`, `pp-`, `www.`, with aliases of public vendors (`claude`→`anthropic`, `chatgpt`→`openai`, `aws`→`amazon`);
  intermediaries alone (PayPal, Klarna, Stripe) name no vendor — ; dates within 10 days; amounts equal (± 0.01), net and
  gross at 19 % or 7 % (§12 Abs. 1, 2 UStG; a reverse-charge invoice, §13b UStG, shows no VAT and is equal), or in
  different currencies within 6 % of each other's EUR amount (card and PayPal conversion spreads); a different kind of
  evidence (document, invoice mail, receipt mail, order, payment, PayPal) — two receipts of the same kind are two
  purchases (rides, tickets, app charges), two linked debits are two payments, and distinct order numbers of one
  numbering scheme are never copies (see «Reference schemes and the loose fallback» below). Per owner the best purchase is kept (an EUR amount actually charged before an ECB conversion, a document with
  VAT, a document, a payment, an invoice, more lines, the vendor's paper before PayPal's), each other is a copy of the
  first kept one it relates to and gets the flag `possible_duplicate` (in the fingerprint; status stays `paid`, so an
  accepted copy's item stays in the return). A bank-only booking next to an unlinked receipt keeps its status
  `possible_duplicate`.
- **Reference schemes and the loose fallback (amendment).** A monthly subscription charge reaching the
  register as the vendor's receipt mail with its PDFs (legal-entity name, the vendor's receipt number) and as the
  payment service's mail (product domain, Klarna's reference) was linked only when its mail carried no reference;
  otherwise it was bulk-accepted twice, because the two reference numbers differed. Now
  `dupRefsConflict` vetoes only order numbers of one scheme (`dupRefShape`: digits → 9, letters → A, the rest kept;
  "A-1" vs "A-2" still apart, "2101-3344-5566" vs "7QXK2M4P" no conflict). `dupBrand` also strips `klarna-` and
  `sumup-`. `dupLoose` links two spellings the brand key keeps apart: a bank debit and a paper without one (receipt,
  mail or document), the same amount in one currency (± 0.01, no VAT or FX variants), dated within 3 days, and a vendor
  token in common (`dupTokens`: the brand and every further token of at least four letters, aliases applied, legal
  forms, places and channel words such as `gmbh`, `sepa`, `online` dropped) — e.g. «SEPA Nimbus Labs» vs «Nimbus Labs,
  Inc.»; two papers, two debits or unrelated merchants of equal price are never linked by it. The grouping now runs
  per owner instead of per brand (same order, so same-brand results are unchanged). Pairs already accepted twice get
  the copy flagged on the next refresh and so R019 «accepted_duplicate».
- **What the flag does.** The line flag `possible_duplicate` makes the line no `Suggestable` line: never in
  `accept_all_undecided`, a merchant accept, the page's bulk accept or the preference auto-accept, never suggested by
  R013. A kept purchase whose copy is already accepted is blocked the same way (`dupBulkBlocked`), so the payment is
  never accepted twice by a bulk mode. An explicit accept of either still works (the person knows it is a payment of
  its own). An accepted copy still takes part in the telecom monthly cap. Nothing is rejected automatically.
- **Read side.** `duplicateGroups` maps each stored copy to the best unmarked purchase of the same owner it relates to
  (the same relation; stored purchases carry no order numbers, so the flag decides who is a copy). Visible purchases
  only: the spouse's private purchases are never in the caller's groups. `list_tax_purchases` lines carry
  `duplicate_of` (the kept purchase's main line) on a copy and `duplicates` on the kept line; `bulk_acceptable` is false
  for blocked lines. **R019 «accepted_duplicate»** (warn, Anlage N, private when any copy is) names a payment accepted in
  more than one copy, with the copies; it is gone once one stays accepted.
- **`plan_tax_purchases{lines: [{id, duplicate_of}]}`** rejects `id` as a copy of the visible line `duplicate_of` (of
  another purchase; a decision other than reject is refused); the preview shows `duplicate_of`; revert restores the
  decision as for any line. A bulk accept shows the copies as `skipped` with `possible_duplicate`; a `duplicate_of`
  that names no visible line of another purchase is `skipped` with `duplicate_of_invalid` (the plan refuses it).
- **Items in another currency.** `foreignItemsFixed`: when a unit's items (all with amounts) do not add up to its total
  but do in USD, GBP or CHF at the day's ECB rate (the total 0.99–1.05 × the items' ECB value: the charge's own rate
  is a little worse), the items take their share of the total — no 100 «EUR» line and negative difference line. Only
  items adding up to more than the total qualify, so a rescale only lowers them: items adding up to less (net prices
  with the VAT below, unlisted shipping, a partial item list) would match GBP or CHF by accident and move the difference
  line, never deductible, into a deductible item on a guess (EUR receipts whose total is ≈ 1.19 × the net items are common). The
  refresh reads those fixings whenever it has receipts or documents. The mail classifier now says item amounts are in
  the total's currency, else null (new mails then split the total over their items). Retro-fix: `tax.purchases_fx`
  (`RecheckPurchaseFX`, daily and on start) also queues the refresh of open years holding a purchase with a difference
  line whose item lines fit that shape (none negative or estimated: those are never rescaled and would requeue the
  year on every recheck), so a deploy repairs stored rows without waiting for the nightly refresh.
- **Not done.** Invoice → debit gaps over 10 days (a SEPA debit two weeks after the invoice) are not paired; a copy
  across two owners' registers (one spouse's PDF, the other's mail) is not compared; the finance receipt matcher still
  does not link a foreign-currency receipt to its EUR booking (§9.72).
- **Tests.** `purchases_dedup_test.go`: invoice and receipt PDFs count once (marketplace still adds up), net price
  list grossed up, aliases and net/gross copies with the next month apart, PayPal + USD invoice + USD items on an EUR
  receipt, shapes kept apart (same kind, order numbers, window, amounts, vendors, two debits), an unlinked debit next
  to the PDF, `itemsCurrency` band, read-side groups, blocking and the R019 finding, `dupBrand`.
  `purchases_dedup_db_test.go`: list links, bulk skip (copies, then the kept line after a copy was accepted), the
  finding, `duplicate_of` apply/revert and bad input, the spouse's private line refused; the recheck queues and the
  refresh repairs a stored USD-items receipt.
### 9.84 MCP tools for fund types and estimated prices; R132 wording
Code `internal/invest/fundtype.go`, `internal/invest/tools.go`, `internal/tax/tools_purchases.go`,
`rules_purchases.go`, `rules_payroll.go`, `events.go`; no migration. What an MCP agent needs to finish a return
through the tools alone (amends §9.67, §9.78, §9.79).
- **`plan_fund_type{isin, fund_category, kind?}`** (correction, invest module, with a Planner) → action
  `invest.fund_type_set` (`DryRunSafe`, `MCPApplicable`, revertible). Sets the InvStG §2 fund type of one of the
  caller's own securities — the Teilfreistellung of §20 Abs. 1/3 InvStG: `aktienfonds` 30 %, `mischfonds` 15 %,
  `immobilienfonds` 60 %, `auslands_immobilienfonds` 80 %, `sonstiger_fonds` 0 % (bond, money-market and commodity
  ETFs). `kind` is etf | fund (default: the current fund kind, else etf). It answers R025 `unclassified_fund`. The
  action takes the page's store path (`classifyInstrument`: kind, category, `confirmed`, `invest.instrument_updated`).
  Instruments are per owner: the plan finds the caller's own ISIN (the spouse's private ones are invisible by RLS,
  their shared ones are refused — not found in the plan, forbidden in the action). Revert writes the earlier kind,
  category and `confirmed` back while the instrument is still at the target, so the next import can refine an
  unconfirmed guess again.
- **`query_portfolio` view `instruments`**: every visible security (sold ones included) with kind, `fund_category`,
  `teilfreistellung`, `fund_type_unknown`, `confirmed` and `mine`, funds without a type first. Positions also carry
  `teilfreistellung`.
- **tax follows `invest.instrument_updated`** (`evaluateSoon`, this and last year): R025 and the capital figures
  change after the classification without waiting for the nightly run.
- **R019 `estimated`**: the hint names the split amount (`line_eur`), the order total (`total_eur`), the part of it split
  evenly (`split_eur`: the total less the items the receipt prices) and the count of the items it was split over, says that the price is an estimate and not the price paid, and asks for the invoice's price.
  `plan_tax_purchases` lines take `amount_eur` (the existing `LinePatch.AmountEUR` → `setLineAmount`: owner only,
  `amount_user`, the refresh keeps it; also a needs_fx line). The line state in preview and result carries
  `amount_eur`, `amount_user` and `amount_estimated`; Revert restores them (an estimate comes back as an estimate).
- **R132 `certificate`** is a hint now, with citations §41b Abs. 1 EStG and §150 Abs. 7 Satz 2 AO. A part-year
  LStB (a certificate covering only some months, e.g. after a change of payroll provider) is attributed
  to employer and period correctly; the missing document is that month's payslip. The text now names it (`slip_months` as MM/YYYY), explains why a part-year LStB exists, and says
  the return is not blocked: the certificate counts, it was transmitted electronically and ELSTER's prefill
  (Belegabruf, eDaten) carries it into Anlage N.
- **Tests.** `invest/fundtype_db_test.go` (plan, schema, apply with the warning gone and the event, idempotence,
  spouse private/shared, revert, a later classification left alone), `invest/module_test.go` (instruments view,
  plan tool with a Planner, action), `tax/tools_purchases_db_test.go` `TestPurchaseToolsAmount`,
  `tax/rules_test.go` `TestR019EstimatedPrice`, `tax/rules_payroll_test.go` (R132 params, severity, cites),
  `tax/events_invest_db_test.go`, `server/wire_mcp_test.go` and `e2e_mcp_test.go` (tool and action lists).

### 9.85 Messages inside mail: forwarded .eml/.msg attachments and inline forwards

People forward mail to their own mailbox to record it — often «as attachment» (Outlook «FW:» with the
originals as `.eml` or `.msg`), sometimes inline. Before this, only the outer mail was read: its body was empty
(or cut), so no document came from the attached PDFs, `mail.workday_scan` found no office day in a mail with dozens of
attached desk bookings, and an employer's travel expense statement never reached the trips register (R101 stayed
open).

- **Root causes.** (1) enmime keeps a `message/rfc822` part as a leaf; senders label `.eml` as
  `application/octet-stream`, and Outlook `.msg` is a CFB/OLE compound file: nothing parsed them. (2)
  `index.StripQuotes` ran on every body at ingest and cut a Gmail forward at its `From:`/`Date:` lines (Outlook
  header block), leaving only «---------- Forwarded message ---------».
- **Parsing (`nested.go`, `msg.go`).** `expandNested` walks a parsed mail's attachments depth first: a message is
  found by type (`message/rfc822`, `message/global`, `application/vnd.ms-outlook`), name (`.eml`, `.msg`) or — for
  unnamed octet-stream/text parts — a header sniff (two known header lines, among them From/Date/Subject, before
  the first blank line). `.eml` is parsed like an outer mail (headers, text or HTML→Markdown, its own attachments);
  `.msg` through `github.com/richardlehane/mscfb` (pure Go, already in go.mod) with a minimal MAPI read: subject
  `0037`, sender `0C1A`/`5D01`/`0C1F`, submit/delivery time `0039`/`0E06` from `__properties_version1.0` (else
  the transport headers' Date), body `1000` or HTML `1013`, attachments `__attach_version1.0_#n` (`3707`/`3704`
  name, `370E` type, `3701` data; an attached Outlook message `3701000D` is re-rendered as an RFC 5322 text
  message). Limits: depth 3, 64 messages per mail, 32 MiB per embedded message, 16 MiB per stream and 48 MiB read
  per `.msg`, 4096 directory entries, 30 000 runes of text per inner message. No network, no link resolution. A
  compound file that is not named or typed `.msg` (a `.doc`) is not a message; a broken one is skipped.
- **Inline forwards.** `bodyWithoutQuotes`: a forward (subject `Fwd:/FW:/WG:/TR:…` or a forward-only marker) keeps
  its quoted block; replies are stripped as before. `unwrapForward` (§9.73) then gives the readers the forwarded
  sender, subject and **original sent day** (Gmail «Forwarded message», Apple, Outlook EN/DE «Von/Gesendet/An/
  Betreff»).
- **Storage (`20270126010000_mail_nested_messages.sql`).** `email_parts` (one row per inner message by attachment
  path "3", "3/1": format, sender, subject, `sent_at`, text; `CHECK (visibility = 'private')`, owner-only RLS, cascade
  with the email). `email_attachments.message_path` ('' = the outer mail; unique `(email_id, message_path,
  part_index)`): a PDF inside an inner message is a row like any other and `mail.attachment` hands it to the same
  private `DocumentSink` (the document keeps the mail's privacy; the worker re-finds it by path in the stored raw
  mail). `emails.nested_version` = `NestedParseVersion` the raw mail was parsed with.
- **Readers.** The classifier and the search chunker read the email's text plus its inner messages rendered as
  forwarded blocks (`withParts`). `mail.workday_scan` scans email_parts rows as their own candidates (dated by their
  own sent time, `forwarded`), one `mail_workday_signals` row per `(email_id, part)`; the calendar's evidence ref is
  `<email id>#<part>`.
- **Desk bookings (`workdays_desk.go`).** «Buchung des gemeinsamen Arbeitsbereichs bestätigt für <date> in
  <address>», «Shared workspace / desk booking confirmed for <date> at …»: an office day. The subject's dashed
  date mixes day-first and month-first, so the day is a subject reading the body also writes, else a labelled body
  date, else the subject's only reading (a part > 12), else of two readings the only one from the day before the
  message to three months after it; otherwise nothing (never guessed). Cancellations say nothing. The city comes
  from the address or the text (the calendar turns an office day in another city than the office address into a
  business trip, §9.73).
- **Travel expense statements.** `mail_workday_trip.v2` (passes `llm.CheckStructuredSchema`) adds
  `expense_statement`, `reimbursed_amount` (decimal string) and `currency`: an employer's settled statement
  (Reiseübersicht «abgerechnet», Reisekostenabrechnung) is a business trip of its days with the reimbursed total
  stored in `mail_workday_signals.reimbursed/currency`. `port.TripReimbursementMail` (owner-only: email id, days,
  place, amount) feeds `tax.Sources.Reimbursements`; `CandidateFromMailReimbursement` makes a `reimbursement` cost
  with `source_kind 'email'` (`20270126010100_tax_trip_costs_email.sql`) dated on the trip's last day, which matches
  only the trip that day falls in (±1 travel day). A bank credit of the same amount within 75 days after it is that
  statement's payout and is dropped. R101 then reports `credits` (the total equals the Verpflegungspauschalen:
  meals) or `credits_assumed` (travel first, assumed) instead of `unknown`.
- **Retro job.** `mail.reparse_nested` (scoped, `ByState` incl. running; fan-out `mail.reparse_nested_all` on start
  and daily) re-reads the owner's raw mails with `nested_version` < current that are forwards or carry a possible
  message attachment, 40 per run: forward-aware body, parts, inner attachments (PDF jobs only for rows without a
  document), drops the mail's workday signals (rescanned; a scan is queued), resets a classification the model made
  as `personal`/`other` from the empty forward (re-queued on `llm_bulk`), publishes `mail.email_updated` (search
  re-index). Idempotent by the version marker. Not a run_job trigger: the allow-list holds no `mail.*` run
  (§9.67, `TestMCPWriteComposition`); it runs on every start and daily, and River retries a failed run.
- **Privacy.** Inner messages, their attachments and signals are the mailbox owner's alone (owner-only queries on
  top of RLS); across the boundary go only ids, days, places, provider domains and amounts. A tool that reads one
  own mail's content calls `mail.Service.GetEmail` (body, `Parts` with sender, sent time, subject and text,
  attachments with `MessagePath`); it returns `ErrNotFound` to anyone but the owner.
- **Tests.** `nested_test.go`: nested `.eml` with PDF and a deeper `.eml`, depth/size/false-positive limits, a
  generated `.msg` (test CFB writer) with PDF and an attached Outlook message, Gmail and German Outlook inline
  forwards, desk booking dates (day-first, month-first, ambiguous by body, by sent date, unresolvable), the expense
  statement answer. `nested_db_test.go`: ingest → parts, inner PDF to documents, one office day per attached
  booking, spouse sees nothing; the retro job restores a cut forward and finds attached messages, once.
  `trips_mailreimb_test.go`: statement → trip reimbursement, bank payout deduplicated, R101 `credits`.
- **MCP (with §9.81).** `read_mail` returns `messages` — each inner message's path, format, sender, subject, sent
  time and body (cut at the window size, all of them together ≤ 40,000 characters, on the first page only) — and
  every attachment's `message_path` next to its `document_ref`; owner-only as the mail. `list_trips` hides an
  expense statement's `email:<id>` source and label from tokens without mail access, like a mail extraction's. A
  statement's reimbursement is a trip credit; once the person enters the reimbursement by hand (`plan_trip`
  `reimbursed_*`, `reimbursement_known`) those figures replace the credits, so the two never add up
  (`TestMailAndManualReimbursementCountOnce`, `tools_read_test.go` `TestReadMailInnerMessages`).
- **Open.** The API's `EmailDetail` does not list parts yet (the web inbox shows the attachments only); amounts
  only in a statement's PDF are not read by the mail extraction (the PDF becomes a document whose own extraction
  runs); `WorkdayScanVersion` stays 1, so statements scanned with v1 before are not re-asked (only mails the retro
  job touches are rescanned).

### 9.86 Commute claim per person and year: Entfernungspauschale only (R010)
Code `internal/tax/model.go` (`CommuteMode`), `store.go` (`listPersons`, `upsertPerson`), `compute.go`
(`personBase`), `build.go`, `rules.go` (`ruleCommute`), `texts.go`, `tools_person.go`, `TaxPersonsCard.tsx`; migration
`20270127010000_tax_person_commute_mode.sql`. R010 compared the year's public-transport pass costs from the bank
bookings with the Entfernungspauschale and claimed the higher (§9 Abs. 2 S. 2 EStG). With a handful of office days a
full-year pass bought for private use then replaced a Pauschale of a few euros by the whole pass: the claim is
legal only for passes used for the commute, and a person may prefer the conservative Pauschale.
- **`tax_persons.commute_mode`** (`auto` default | `pauschale`), per person and tax year next to `commute_km`. `auto`
  keeps the behaviour above. `pauschale` claims the Entfernungspauschale only (office days × km at the year's
  rate): `personBase` never sets `Transit`, so the pass costs never replace it, the sheet has no `oepnv_kosten`
  line and R017 subtracts the employer's payments from the Pauschale. The passes are still read
  (`PersonInput.TransitCost`) and their months still make the office days public-transport days
  (`TransitOfficeDays`), so the 4 500 € cap and `car_only` work as in `auto`.
- **R010 in `pauschale` mode.** `transit` cannot fire; with passes found the info finding is variant `pauschale`
  (the Pauschale, the passes named as not claimed, how to switch back), without passes the plain one; the cap
  finding is `capped_pauschale` (no «pass costs count above the cap» way out); `two_tickets` and `shared_pass`
  (whose pass is it) stay silent, there is nothing to decide.
- **Editing.** The year settings' person card has a select (ru/en labels with a hint); `PATCH
  /tax/years/{year}/persons/{user}` takes `commute_mode`, `TaxPerson` returns it (required). Over MCP
  **`plan_tax_person{year, person: owner | spouse | display name, commute_mode: auto | pauschale}`** (correction) →
  action `tax.person_commute` (params `{year, user_id, commute_mode}`, `DryRunSafe`, `MCPApplicable`, revertible): it
  runs the page's use case (`updatePersonTx`, `tax.year_updated` is published) in the proposal owner's scope —
  either spouse may set either person, as on the page; outcome `changed` or `unchanged` with from/to; revert sets
  the former mode back only while the person is still at the target. `tax_summary` `persons[]` ends with
  `commute_mode …`.
- **Tests.** `commute_test.go` `TestCommutePauschaleMode` (a few office days and a full year of passes: auto
  claims the passes and Kz `oepnv_kosten`, pauschale only the Pauschale and no such line, R010 `pauschale`, no `two_tickets`, the
  office days still public-transport days); `tools_person_db_test.go` (plan, dry run, apply, revert, unchanged,
  spouse by role, refusals, the spouse cannot apply the owner's plan); `service_test.go`, `http_test.go`,
  `TaxPage.test.tsx`.
### 9.87 Bewerbungskosten over MCP (R103)
Code `internal/tax/tools_applications.go` (list section, action, tool), `tools_trips.go` (`list_trips` carries the
section), `module.go`; no migration, no HTTP or UI change. The Bewerbungskosten (§9.38: application mails × the
2.50 € flat, own costs, the share flag) could be read and decided only on the Trips → Bewerbungskosten card.
- **`list_trips` → `job_applications`** (read-only, every token): from `TripsOverview`'s `ApplicationView` in the
  caller's scope — the rows are private (RLS: own applications only). `exists`, `status` (suggested | accepted |
  dismissed), `share`, `detected` (sent mails not excluded), `interviews`, `count` with `count_manual`, `rate_eur`,
  `extra_costs_eur`, `interview_trips_eur`, `amount_eur` (count × rate + own costs + accepted interview trips, as
  the item), `mails[]` (≤ 200: id, received_on, kind, excluded, `portal_text`, `ref` = `email:<id>`); a token without
  allow_mail gets the mails without portal or ref (`mail_hidden`, §9.11). A write token gets a
  `plan_job_applications {year, status: accept}` fix hint while the decision is open and something is to claim.
- **`plan_job_applications{year, person?, status?: accept | reject | undecided, count?, count_detected?, rate_eur?,
  extra_costs_eur?, share?, mails?: [{id, excluded}]}`** (correction, with a Planner) → action
  `tax.applications_plan` (params `{year, claim?: {status, share, count, count_detected, rate, extra}, mails?}`,
  `DryRunSafe`, `MCPApplicable`, revertible). `person` may only name the token's own person (the spouse's
  Bewerbungskosten are private: refused with a hint to use their own token or the app); `count` and
  `count_detected` exclude each other; amounts are non-negative with at most two decimals; a mail must be the
  caller's and of the year (the spouse's ids are not found). The summary names each change from → to. The action
  runs the page's `setApplicationExcluded` and `setWorkClaimTx(ClaimApplication)` inside `mutateTripsTx` (owner
  lock, items in step via `syncTripItems` — accepted: Kz 380 «Bewerbungskosten (n Bewerbungen)», shared:
  «Weitere Werbungskosten» with the register's general origin —, evaluation queued). Its result's `changes` (claim
  before/after, mails before/after, status, count and amount after) carry no fresh ids, so preview and apply
  digests agree (§9.67); a claim it created is in `created_claim`, with status, count and amount before beside
  them. Revert restores the claim (status, share, count, rate, own costs; a created one is removed) and each mail
  while still at what the action left; a row changed since is left alone.
- **Tests.** `tools_applications_db_test.go` (list for the owner, nothing for the spouse, mail fields hidden without
  allow_mail; plan with count, own costs, share and a mail out previews without changing anything, the spouse can
  neither plan nor apply, apply puts the shared item in, revert restores; `count_detected` + reject; a revert after
  an app edit leaves the claim; a plan creating the claim of an empty year and its revert; refusals); tool and
  action lists in `wire_mcp_test.go`, `e2e_mcp_test.go`.
### 9.88 Findings follow a decision at once; list_tax_findings says when they are stale
Code `internal/tax/jobs.go` (`EvaluateArgs`, `queueEvaluation`), `store.go` (`Freshness`, `markChanged`,
`markFresh`), `service.go` (`Evaluate`, `FindingsFreshness`, the year, person and item use cases),
`purchases_service.go` (`addLineYears`, `UpdatePurchaseLine`, `BulkPurchases`), `tools_items.go`, `tools_purchases.go`,
`medical_service.go`, `events.go`, `tools.go`; migration `20270128010000_tax_year_freshness.sql`. Found: after
`apply_changes` of a `plan_tax_purchases` or `plan_tax_items` decision `list_tax_findings` kept the old R019/R012
figures for a while. The decisions queued no evaluation at all, and `tax.evaluate` was unique by args for an hour, so
the evaluation a refresh queued after a run of the same hour was dropped (only the nightly fan-out or the page's
«evaluate» caught up).
- **Uniqueness.** `tax.evaluate` is unique by args while unfinished (`unfinished`: available, pending, running,
  retryable, scheduled), no longer per hour: a finished run never swallows a later request. A request that collapses
  into a *running* evaluation (it may have read before the change) queues the follow-up `rerun: true` instead
  (`queueDebounced`, as the register refreshes); a second request while that follow-up waits collapses into it. The
  nightly `tax.evaluate_all` stays unique per hour and rules version.
- **What queues it.** `queueEvaluation(year)` in the mutation's transaction, at once (events keep their 2-minute
  debounce): the item decision action (`tax.item_decide`, apply and revert, once per plan), the purchase decision
  action (`tax.purchase_decide`, apply and revert) and the page's line edit and merchant bulk — each for the years the
  changed lines reach (`addLineYears`: the payment's year, the line's tax year and the later years up to now, an
  asset's AfA runs on; at most 6) —, the page's item create and edit, year settings, person settings (also
  `tax.person_commute`), the medical care entries and the shared medical total, the insurance action. These person
  decisions queue it for every member who sees the shared year (the spouse's figures move too); source events,
  register refreshes and the registers' own edits (`Service.queueEvaluate`) keep queuing the owner's only. A year
  that is not open is not evaluated.
- **Freshness.** `tax_year_freshness` (private, one row per member and year; RLS standard) holds `changed_at` (stamped
  by `queueEvaluation` for the caller) and `evaluated_at` (the time the caller's last evaluation *started reading*,
  written after its findings in a transaction of its own). Not columns of `tax_years`: the evaluation locks the year
  row and then items, a decision locks items and then would lock the year row — a deadlock. `list_tax_findings`
  returns `evaluated_at` (the caller's, else the year's last evaluation by anyone), `inputs_changed_at`, `stale`
  (`changed_at > evaluated_at`) and, when stale, a `note` to list again in a moment. The HTTP findings list (a bare
  array) and the page are unchanged: the page evaluates on «evaluate» and shows `TaxYear.evaluated_at`.
- **The spouse's flag.** The freshness row is private, so a decision on the shared year could stamp only the
  decider's: the spouse's `list_tax_findings` read fresh while their queued evaluation had not run. When
  `queueEvaluation` queues every member it also stamps the decider's row of `tax_year_changes` (household-visible,
  one per member and year, RLS standard; migration `20270128030000_tax_year_changes.sql`, `markSharedChange`);
  `getFreshness` takes `changed_at` as the later of the caller's own and any member's shared change. A change that
  queues only the owner's evaluation (a private year, a refresh) stays in the owner's private row and flags no one else.
- **Overlapping evaluations.** A follow-up rerun runs while the evaluation it follows still works (and the page's
  «evaluate» beside a job), so the older one could commit last and overwrite the newer findings, with `evaluated_at`
  still reading fresh. Each evaluation stamps `started_at` (migration `20270128020000_tax_year_freshness_started.sql`,
  `markStarted`, its own transaction) before it reads; its write, under the year lock every write takes, skips
  (no findings, no `evaluated_at`) when a later start of the same member and year is stamped (`supersededSince`, a
  plain read so the year lock never waits on the freshness row). A later start stamped after that check writes after
  this commit. Reruns are not serialised: the work of an overlapped run is discarded, never committed over newer.
- **Tests.** `freshness_db_test.go`: through a real River client, an item accepted by the plan's action queues one
  evaluation per member and `list_tax_findings` says stale; with both running, the page's item edit queues one
  follow-up each; the follow-up turns R012 from `lump_sum` to `itemised` and clears the flag; the spouse's
  findings say stale until their own evaluation runs; a change only the caller's evaluation follows flags no one else. An evaluation that started before a later one's stamped start writes nothing, the later one writes. A purchase decision queues the line's years for both members, a plan that changed nothing none.
### 9.89 Anlage KAP: the re-assessment request, «darin enthalten» lines, KapESt/Soli/KiSt apart
Code `internal/tax/compute.go` (`PersonTax.CapitalReview`, `capitalAssessed`), `sheet.go` (`capital`),
`sheet_kz.go`, `capital_withheld.go` (`SplitWithheld`), `service.go` (after `Gather`), `sources.go` (`BrokerYear`),
`server/adapters_tax.go` (`taxCapital`); no migration. Found on a joint return with a broker without
Freistellungsauftrag:
- **Refund without a request.** The estimate re-assesses all capital income and credits all withholding, so an unused
  Sparer-Pauschbetrag came back as a refund, but the sheet had neither Zeile 4 (Kz 201, «nein») nor Zeile 5. Without
  one of them the Abgeltungswirkung stands (§43 Abs. 5 EStG); Zeile 5 «Überprüfung des Steuereinbehalts» (Kz 202/402,
  §32d Abs. 4 EStG, the Anleitung's first example is the unused Pauschbetrag) asks for it. Each variant now keeps per
  person the capital tax it assesses and the withholding; `CapitalReview` = withholding above the assessment. The
  sheet sets Kz 202/402 «ja» whenever the chosen variant has it (and Zeile 4 is not requested: the Günstigerprüfung
  includes the review). A difference under 1 € counts as the withholding (`capitalAssessed`), so the estimate never
  counts a refund the sheet does not request. Kz 201 stays the R024 decision: §32d Abs. 6 S. 1 compares the taxes
  («wenn dies zu einer niedrigeren Einkommensteuer … führt»), jointly for both spouses (S. 3), not a rate threshold.
- **Zeile 8 above Zeile 7.** Without a Jahressteuerbescheinigung the domestic broker's Kz 212 took the gross share
  gains. The certificate's «davon: Gewinne aus der Veräußerung von Aktien» is the positive difference of share gains
  and losses (BMF 16.05.2025, Rn. 32), after the other losses were set off (it is part of Zeile 7; the «vor
  Verrechnung mit sonstigen Verlusten» figure is only nachrichtlich). The adapter now passes the net share gain for
  domestic brokers and the sheet caps each broker's part at its Zeile 7. Zeilen 12/13 (Kz 215/216) are the
  Verlustbescheinigung's losses, not part of Zeile 7. Foreign brokers: Zeile 19 (Kz 234) now holds the share loss
  (`StockLossesGross`, the Anleitung: Zeilen 18/19 hold gains and losses, Zeilen 20/22/23 repeat them), Kz 236 the
  gross share losses; the estimate keeps `Income` (a share loss only offsets share gains).
- **KapESt with Soli in Kz 280.** A Trade Republic CSV has one «tax» column, so every event's withholding was
  unsplit and the adapter put the total in KapESt. The adapter now passes the itemised parts and the rest as
  `WithheldCombined`; `SplitWithheld` (in `Snapshot`, where the persons' church membership is known) spreads it as
  K × (1 + 5.5 % + k) (§4 SolZG, §51a EStG; k = 8 %/9 % for a church member) and marks the lines derived, each with
  the rate it was split by: Kz 280 §43a Abs. 1 Nr. 1 EStG (25 %), Kz 281 §4 SolZG, Kz 282 §51a EStG with the Landes-KiStG
  (8/9 %); a certificate's figures replace them.
- **Kennzahlen.** Anlage KAP 2025 re-checked line by line against two copies of 2025AnlKAP051–053 («- Oktober 2025 -»;
  `sheet_kz.go` lists them), Kz 202/402 added and verified, Kz 236 verified. Zeilen 9/14/15 (Termingeschäfte,
  Forderungsausfall) are still on the form though the JStG 2024 dropped their loss limits from §20 Abs. 6; the broker
  data does not tell Termingeschäfte apart, so the sheet leaves them empty.
- **Tests.** `sheet_kap_test.go`: Kennzahl pins (A/B, verified), Zeile 8 ≤ Zeile 7 with other losses, Zeilen 19/20/23
  consistent, Kz 280/281/282 apart; `SplitWithheld` with and without church tax, rounding, idempotent; a refund needs
  Zeile 5 (spouse 402, owner 202 through the joint pool; none when taxed exactly; none for a sub-euro difference).

### 9.90 Finding texts that match their numbers: R037, R036 vs Kz 502, R011 with an Arbeitszimmer

- **R037 «other».** `VorsorgeBreakdown.Other` is every sonstige Vorsorgeaufwand sharing the 1,900/2,800 € cap
  (§10 Abs. 1 Nr. 3a, Abs. 4 EStG): the LStB's Arbeitslosenversicherung (Kz 370/470), Zusatz-KV/PV and the confirmed
  policy items (Kz 501–504). The texts labelled the sum «Haftpflicht, Unfall, BU …», so with every policy still a
  suggestion it showed exactly the AV under the policies' name. The finding now carries `av_eur`, `zusatz_eur`,
  `policies_eur` (confirmed) and `pending_eur` (suggested or not yet itemised sonstige parts, an old capital policy at
  88 %) and names each.
- **R036 vs the sheet.** Anlage Vorsorgeaufwand 2025 (2025AnlVor243, «- Oktober 2025 -») checked: Zeile 43 Kz 370/470
  AV laut LStB, 44 Kz 500 other unemployment insurance, 45 Kz 501 BU, 46 Kz 502 Unfall/Haftpflicht/Risiko (death-only),
  47 Kz 503, 48 Kz 504. The sheet's Kz 501–504 sum confirmed items only, so an unconfirmed policy's «can be entered
  (Kz 502)» stood next to Kz 502 = 0. A sonstige-pool policy with no confirmed part now drafts `suggested` /
  `absorbed_suggested`: the amount reaches Kz 502 once the item is confirmed (and, when the cap is used up, has no
  effect); `""` / `absorbed` say it is on the sheet.
- **R011 days.** The title showed the calendar's home days, the detail and Kz 335 the days left once Arbeitszimmer
  months drop the Tagespauschale (§4 Abs. 5 Nr. 6c S. 3). The title now carries the counted days; with a room the
  variants `arbeitszimmer` / `capped_arbeitszimmer` add «N at home, M of them in Arbeitszimmer months»
  (params `az_days`, `free_days`). RulesVersion 2026.12.4 (the texts use params older findings lack).
- **Tests.** `TestR036AgreesWithSheet` (finding variant vs Kz 502 value, suggested/confirmed × absorbed/headroom),
  `TestR037NamesWhatOtherHolds`, `TestR011DaysWithArbeitszimmer`.
- **R036 for Rürup.** A Basisrente policy (`PoolAltersvorsorge`, Kz 303/403) took variant `""`, whose text says the
  amount is on the sheet and shares the sonstige Höchstbetrag with basic KV/PV; the sheet's `ruerup` line also sums
  confirmed items only, and Rürup is Altersvorsorgeaufwand under §10 Abs. 3 EStG (own cap, `AltersvorsorgeCap` per
  person, with the RV contributions, less the tax-free employer share), not §10 Abs. 4. It now drafts
  `altersvorsorge` / `altersvorsorge_suggested` with param `av_cap_eur` and cites §10 Abs. 3. RulesVersion 2026.12.5.
  Test `TestR036RuerupAgreesWithSheet` (variant vs Kz 303 value, citation, texts).

### 9.91 A policy's tax items follow the policy

- **Problem.** `list_insurances` showed a Haftpflicht and a Zusatzbeitrag policy `confirmed` / `type_source
  user`, yet Kz 502 and Kz 338 were 0 and R036/R037 called them unconfirmed: the policy status (`tax_insurances.status`)
  and its R036 items' status (`tax_items.status`) were two decisions. Confirming or typing a policy (page, HTTP,
  `tax.insurance_set`) changed the policy only; R036 always drafted suggestions, and the sheet and R036/R037 read the
  items.
- **One notion.** `InsuranceStatus.itemStatus`: a confirmed or ended policy's R036 items are confirmed, a detected or
  dismissed one's are suggestions; a part the person rejected stays rejected. `syncInsuranceItems` applies it in the
  same transaction as `UpdateInsurance`, the action's Execute and Revert, the refresh (all years) and every evaluation
  (before the drafts); `Snapshot` applies it in memory (`followInsuranceStatus`), so sheet, Höchstbetrag and findings
  agree before an evaluation has written it. R036 drafts carry the policy's status (`suggest` lets a policy's item
  follow it either way); an evaluation that stores new confirmed items runs once more so its findings include them.
  Typing a detected policy confirms it (`typedStatus`). A decision on a policy's item in the Items view moves the
  policy (`followInsuranceDecision`: confirm → confirmed, a confirmed part back to suggested → detected) and its other
  parts with it; restoring a rejected part (rejected → suggested, also the revert of a reject) only puts that part back
  under the policy, which keeps its status (an ended one stays ended). A policy made private takes the owner's R036
  parts with it whatever their status (`followInsuranceVisibility`, and `suggest` narrows a policy's part even when
  confirmed), and the spouse's confirmed household parts go back to suggestions; a private policy never moves another
  person's item (`syncInsuranceItems`, `followInsuranceStatus`).
  Deleting a manual policy deletes its items. The legacy R014 re-key confirms the policy of a confirmed item.
- **Repair.** Migration `20270130010000_tax_insurance_item_status.sql` (data only, idempotent): a detected policy typed
  by hand or with a confirmed R036 part becomes confirmed, then every R036 item takes its policy's status.
  RulesVersion 2026.12.6 (the start-up evaluation re-runs).
- **Tests.** `TestInsuranceItemsFollowPolicy` (confirm → item confirmed, Kz 502 = amount, R036 not `*_suggested`, R037
  `pending_eur` the detected policy alone; type via the action → Kz 338, revert → back; un-confirm; Items-view confirm
  and take-back move the policy; rejected part stays; restoring it leaves a confirmed or ended policy as it is), `TestInsurancePrivateTakesConfirmedItems`, `TestInsuranceItemsRepair`; `TestSheetKAPDerivedCites`.

### 9.92 Handing a document's file to its owner (get_document_file)
A person filling an online form (e.g. an authority's upload: an ID scan, the last three payslips, ≤ 5 MB per
file) asks the agent for the files. Module `documents`, files `files.go`, `file_tool.go`; no migration.
- **Delivery: links into the app, not the bytes.** `get_document_file` (read-only, every token, chat agent too)
  returns `PUBLIC_ORIGIN/api/documents/{id}/content` per document and, with `combine`, one
  `GET /api/documents/combined?ids=…&filename=…` link. Both routes need the app's sign-in (the session); the
  row is read under RLS again when the link is opened, so a link is no credential (in a transcript, a log or another
  person's hands it opens nothing). Rejected: a signed no-session link (a bearer secret in the model's transcript, a
  new table and an auth exception next to `/ics/` and `/mcp`); an MCP embedded resource / base64 (the file would
  go through the model provider, and scans of a few MB do not fit a tool result).
- **Refs.** `document:<id>` (search_records), a bare id, `payslip:<id>` (list_payslips) and `wage_certificate:<id>`:
  `documents.RecordDocuments` maps a record to its document in the caller's transaction (adapter
  `server/adapters_documents_files.go` reads `payslips.document_id` / `wage_certificates.document_id`), then
  `getDocument` reads the document under RLS. At most 10 refs; repeats fold; what the caller does not see (the
  spouse's private document or payslip) is listed in `not_found`, never described. Mail-derived documents are
  documents like any other here (as in search_records without `allow_mail`).
- **Output.** Per file: title, file name (untrusted), MIME type, size, `mine`/`shared`, `over_limit` against `max_mb`;
  the combined link with the summed size (estimate) and the files that cannot go into a PDF (`skipped`).
- **Combine.** `Service.Combine`: PDFs appended as they are, JPEG/PNG as A4 pages (`pdfops.ImageToPDF`, `Merge`),
  nothing stored; any hidden part → 404, a locked/unreadable PDF or another type → 400; same sandbox CSP, nosniff,
  no-store and attachment disposition as a download.
- **Tests.** `TestFilesOfVisibility`, `TestCombine`, `TestGetFileTool`, `TestHTTPCombine`,
  `TestEndToEndMCPDocumentFile` (over /mcp: own payslip and the spouse's shared scan found, the spouse's private
  document and payslip not; the links open in the owner's session only).

### 9.93 Page selection and compression of handed-out files (get_document_file)
Upload forms take only the pages they ask for, within a size limit (e.g. an authority's portal: JPG/PNG/PDF,
≤ 5 MB per file, ≤ 30 MB in all). A DATEV payslip printed after a Rückrechnung (an RSU vest booked late) carries
the recomputed payslips of earlier months: an 8-page print may hold only two pages of its own month. Scans (an ID
document, a PDF with an insurance card and a second ID) are too large or hold pages the form does not want.
Files `page_months.go`, `files.go`, `file_tool.go`, `pdfops/text.go`, `pdfops/compress.go`; no migration. Read-only:
everything is built in memory per request, the stored file never changes.
- **Which month a page is for.** No per-page OCR is stored (the extraction keeps one `full_text` for the whole
  document), so `pdfops.PageTexts` reads each page's text layer from its content stream: the strings of
  `Tj`/`TJ`/`'`/`"`, decoded through the font's ToUnicode CMap (bfchar/bfrange, 1- or 2-byte codes) or, for a simple
  font, WinAnsi with `/Differences`; a composite font without ToUnicode gives no text. `monthsFromTexts` finds the
  title «Abrechnung der Brutto/Netto-Bezüge für <Monat> <Jahr>» (English «Pay Advice for …», «für 08/2026»;
  matched with white space removed, so a title split over text runs is found); a page with text but no title
  continues the page before (`continued`, a payslip's sheet 2). The map is **reliable** only when every page has a
  month from the file's own text. A scan without text layer falls back to the transcription's titles in order, one
  per page, and only when their count equals the page count — marked `transcription`, never reliable.
- **Choosing pages.** Per ref, `pages: {ref: "1-2,5"}` (pages in the written order: `3,1` puts page 3 first; an
  out-of-order selection is cut page by page and merged, since `pdfops.Select` keeps document order) or `own_month` (payslip refs only: the pages whose month is
  the payslip's `period`; `RecordDocuments.DocumentsOf` now returns `RecordDocument{ID, Month}`, the payroll adapter
  reads `payslips.period`); `own_month_only` applies it to every payslip ref without its own entry. Every payslip
  PDF answers with `page_months` (page → month, source). When own_month cannot be resolved (map not reliable, or no
  page of that month) the file's link keeps all pages, `pages_problem` says why, and no combined link is given —
  the agent picks `pages` from `page_months` with the person and calls again. Rejected: guessing (a wrong page in
  an official form is worse than asking).
- **Compression.** `pdfops.ShrinkPDF` re-encodes only image XObjects that are 8-bit DeviceGray/DeviceRGB (or
  ICCBased with N 1/3) without masks or Decode, at least 32 KB: scaled to at most `DPI` on the document's largest
  page and written as DCTDecode JPEG; a JPEG already at or below that resolution, and any image whose new encoding
  is not ≥ 10 % smaller, keeps its stream. Text, fonts, vector content and an OCR text layer are untouched, so a
  text PDF comes back byte for byte. `pdfops.ShrinkImage` does the same for a JPEG/PNG file (taken as A4; the result
  is `image/jpeg`). Steps `pdfops.Ladder` (200 dpi q80 → 80 dpi q45): with a size to reach, the mildest that fits
  (nothing when the file fits already), else the smallest; without one, `DefaultShrink` (150 dpi q75).
  The tool's `compress`: true always, false never, absent = only what is above `max_mb`. For a combined PDF the
  merged result is compressed as a whole.
- **Links.** `GET /api/documents/{id}/content?pages=1-2&compress=true&max_mb=5` and
  `GET /api/documents/combined?ids=a,b&pages=1-2||2&compress=true&max_mb=5` (`pages` of the parts in the order of
  `ids`, `|` between them, empty = all; `;` would be dropped by Go's query parser). The combined route takes a
  document more than once (different pages of one scan around another document); the tool's refs still fold repeats. Without `pages`/`compress` the
  content route streams the stored file as before. Both read every document under RLS, refuse a locked PDF or
  another type with 400 and keep the sandbox CSP, nosniff and no-store. The tool builds each file once to measure
  it (`result_bytes`, `compressed`; the combined `estimated_bytes` and `before_compress_bytes`) — the bytes stay on
  the server; the link rebuilds the same deterministically (a merged PDF's ID/date may differ by a few bytes).
- **Tests.** `TestPageTexts` (WinAnsi and CID/ToUnicode fonts, a scan page without text), `TestShrinkPDF` (a 300 dpi
  color scan to ~100 dpi with its OCR line kept, a text PDF and a small scan unchanged), `TestShrinkImage`,
  `TestMonthsFromTexts` (an 8-page print with Rückrechnungen of five earlier months, a cover page, the
  transcription fallback), `TestParsePages`, `TestRenderPagesAndMonths` (DB: own pages rendered, page out of range,
  locked PDF, the spouse gets 404, pages of three documents merged, pages in the asked order and one document twice), `TestRenderCompress`, `TestGetFileToolPages`,
  `TestHTTPDownloadPages`, `TestHTTPCombine`, `TestEndToEndMCPDocumentFilePages` (over /mcp: own_month of that
  print → pages 1-2, page 1 of the card scan compressed under the limit, the combined PDF of both; links
  serve what the tool measured, only in the owner's session; stored files unchanged).

### 9.94 Investments by year: one year picker, year-end values, By year («По годам»)

The depot is shown per year, not only for the running one.

- **One year for the page.** «Инвестиции» (Investments) has the shared `PeriodPicker` in year mode in the page head (next to the
  view tabs and the scope switch), kept in `?year=` (absent = the running year; a later year is not accepted). Its
  new `minYear` prop bounds the year grid and the ‹ step to the first year with data (from `/invest/years`). The KPI
  row (`GET /invest/summary?year=`), «События» (Events; `GET /invest/events?year=`) and «Доходы и налоги» (Income & tax) follow it; the
  income view lost its own picker. «Sparer-Pauschbetrag {year}» names the year. «Позиции» (Positions) stays today's list; under
  a past year it says so and points to the card and «По годам» (By year) for the 31.12 value.
- **A past year's value is never today's.** `Ledger` snapshots its holdings (quantity, cost, last trade price) on
  31 December of every year from the first event to the year before now while it replays (`snapUntil`, nothing
  changes between two events, so the state before an event of a later year is each year end in between).
  `Ledger.YearEndValue(y)` prices them with a mark inside the Vorabpauschale's year-end window (16 days before to
  6 after 31.12., `PriceBook.Near`) or, failing that, the account's own trade within the window's December part;
  without either the position counts at cost (`AtCost`). `Summary` for a past year sets `year_end` and values
  `by_account` / `by_broker` that way; the card then reads «Стоимость на 31.12.Y» (Value on 31.12.Y; some at cost: «без цены на
  конец года: n» (no year-end price: n)) or, with every position at cost, «Себестоимость на 31.12.Y — цен на конец года нет» (Cost basis on 31.12.Y — no year-end prices). The running
  year keeps today's value from `positions`. Without marks for past years (a broker connected late), past years
  show the cost basis until year-end prices are entered (Доходы (Income) → missing price form) or synced.
- **`GET /invest/years?scope=`** (`Service.Years`; per row also `transfers_in`, `transfers_out`, their counts,
  `transfers_at_market`, `transfers_unpriced`): every calendar year from the first event in the scope to now
  (at most `MaxYears` = 40), newest first. Each account is replayed **once** (`replayAll`) and every year goes
  through the same `incomeOf` → `accountReport` as `/invest/capital-income` and `/invest/summary`, summed by the
  same `yearTotals` the KPI row uses — so a year's dividends (fund distributions included), Quellensteuer, realized
  result, Vorabpauschale (in the tax year it accrues), German tax withheld (`Withheld.Total`) and Pauschbetrag used
  are the KPI figures of that year by construction. New in the ledger: `YearResult.Bought` (buys incl. fees) and
  `Sold` (proceeds after fees); transfers and corporate actions are neither. Value per row as in the summary
  (running year: today's positions; past: `YearEndValue`), with `cost_eur`, `positions`, `at_cost`;
  `withholding` says whether any account in the scope is domestic (else the column is hidden). Scope and
  visibility are the other endpoints' (`listAccounts` under RLS): the spouse sees their own accounts and shared ones only.
- **Shares that came by transfer.** RSU/ESPP vests delivered to the depot, a depot transfer from another broker and
  units the IBKR reconciliation books are `transfer_in` events (out: `transfer_out`), neither buys nor sales, so a
  year with such shares showed a small «Вложено нетто» (Net invested) next to a large value. The ledger now adds each transfer to
  `YearResult.Transfers` (`TransferFlow`: `In`, `Out`, counts, `AtMarket`, `Unpriced`) at its recorded value: the
  lots it carries at their cost (the owner's acquisition lots, or an internal transfer's inherited ones), the rest
  at the amount booked with it (`amount_eur`: IBKR's cost basis, the manual transfer's known cost, the vest value),
  else its unit price × FX; a `transfer_out` at the amount booked with it, else the cost of the FIFO lots it took.
  Units with none of these count at a market price within ±6 days of the transfer (a mark, else the account's own
  trade) and in `AtMarket`; without one they are left out of the sum and counted in `Unpriced` (per transfer). An
  internal transfer between two IBKR accounts of the owner is keyed by the other account: `Years` leaves it out
  when both accounts are in the scope (they cancel), and counts it when only one side is visible.
- **Vests apart («Вестинг» (Vesting)).** A share plan's vest or ESPP purchase lot (`IsVestEvent`) is wage paid in shares, not a
  transfer: the ledger adds it to `YearResult.Vests` (`VestFlow`: `Value` at its recorded value, `Count`) instead of
  `Transfers`; a sell-to-cover sale (`IsSellToCoverEvent`) is summed in `Vests.SoldToCover` only, **not in `Sold`**:
  its proceeds paid the wage tax of the vest and never reached the owner, so counting them in «Вложено нетто» (Net invested) showed
  the same money twice (once as «продано на налог» (sold for tax) under the vest, once in «продано» (sold)) and a year of large vests
  looked like a big withdrawal. Its realised result stays in `StockGains`/`StockLosses` («Реализовано» (Realized): a real
  Anlage KAP sale), so `/invest/summary` and `/invest/capital-income` are unchanged. Shares withheld for the tax
  (net settlement) count in `Vests.Withheld`, not as a transfer out (they never were proceeds either).
  `/invest/years` rows carry `vested`, `vested_count`, `vest_sold_to_cover`, `vest_withheld`; the tab shows a
  «Вестинг» (Vesting) column (only when some year has a vest, a sell-to-cover or a withholding: a December vest may be sold
  to cover in January, and that year's cell then shows «0,00 €» with «продано на налог X» (sold for tax X), since the proceeds are
  in no other column) before «Поступило переводом» (Transferred in), with «продано на налог X» (sold for tax X) / «удержано на налог X» (withheld for tax X) under it; «Вложено нетто» (Net invested) then has the title «Покупки минус продажи, без продаж на налог при
  вестинге» (Purchases minus sales, without the sell-to-cover sales of vests). «без вложений» (without new money) = change − (buys − sales + transfers in − transfers out + vested − sold to cover −
  withheld): only the net vest is new money, so a vest and its sell-to-cover in the same year add exactly the
  delivered shares' value. A move of plan shares to IBKR is an internal pair, so with both accounts in the list it
  nets out. `TestLedgerVestFlows` checks `Sold` holding an ordinary sale only, the sell-to-cover's result at zero and
  the new-money identity, `TestLedgerVestSoldToCoverNextYear` a sell-to-cover in the year after the vest; web
  `InvestPage` «shows vests in their own column…» the net cell and the gain, «shows a sell-to-cover in the January
  after a December vest…» its cell and gain.
- **«По годам» (By year) tab.** Fits a desktop content area of 1000 px without sideways scrolling: Год (Year; button: opens
  «Доходы и налоги» (Income & tax) of that year with `?year=`), Вложено нетто (Net invested; buys − sales without the sell-to-cover sales, «куплено X» (bought X) / «продано Y» (sold Y) under it),
  Поступило переводом (Transferred in; `transfers_in`, «выбыло Y» (out Y), «без цены: n» (no price: n), «по рыночной цене: n» (at market price: n); «—» without transfers),
  Дивиденды (Dividends; Quellensteuer under it), Реализовано (Realized), Удержано налога (Tax withheld; domestic only, the Vorabpauschale under it),
  a Vorabpauschale column only without the withheld one and when some year has one, Pauschbetrag (used, «из 1 000 €» (of 1 000 €)
  under it), Стоимость на конец года (Year-end value; short notes «по цене покупки» (at cost) / «без цены 31.12: n» (no price on 31.12: n), the long text as a
  title), Изменение (Change) = value − the previous year end (0 before the first year) with «без вложений» (without new money) = change −
  (buys − sales + transfers in − transfers out + the net vests), «—» when either end has a position at cost, and «без вложений —» (without new money —)
  when a transfer of the year has no price. Sub-lines never widen a column (`.inv-sub`: width 0, min-width 100%),
  headers wrap, cells have 6 px side padding. The totals row sums the flows and transfers; its Pauschbetrag is «—»
  (it applies per year). On a phone (≤760 px) the table keeps a 900 px minimum and scrolls sideways with the year
  column sticky (`.inv-years`). Measured with Chromium on the rendered card: 1056 px and 958 px content widths
  without overflow (six-figure values, all notes), 316 px scrolls.
- **Tests.** `TestLedgerYearEndValue` (marks in and out of the window, today's mark never used for a past year,
  December trade price, empty ledger), `TestLedgerTransferFlows` (a transfer with a recorded amount, with a unit
  price only, valued at a mark three days later, without any price, with the owner's lots one of unknown cost, a
  transfer_out at its lots' cost, an internal transfer counted alone and left out with both sides, a transfer_out
  of more than held; transfers are neither buys nor sales), `TestYearsScopes` (DB: A's private + shared depot, B's
  own; years and figures for A/B × all/mine/household, B never sees A's private depot nor its unpriced transfer,
  the shared depot's priced transfer counts for both, B's own unpriced one only for B; in every scope, the
  spouse's included, each row's dividends, Quellensteuer, realized, withheld, Vorabpauschale, Pauschbetrag, value and at-cost count equal `Summary`
  and `Income` of that year; a past summary's `year_end` value; a buy on 31.12 is in that year end, a sale on 1.1
  is not), `TestHTTPYears` (incl. the transfer fields), `TestIBKRMultiAccountInternalTransfer` (DB: the move
  between two IBKR accounts is left out of the owner's «Мои» (Mine) list with both accounts, and counts as an arrival in
  the household list holding only the receiving one; the spouse's view of it equals that list); web `InvestPage years` (picker bounded to the data years
  drives the KPIs incl. the cost-basis label, events follow the year, the table with totals and change, a year opens
  the income view, the withheld column hidden without a domestic account, empty state, the «Позиции» (Positions) today note
  under a past year; net invested with its parts, transfers in/out with the at-market note and the change without
  new money including them, no buy/sale/VP columns, the VP under the tax withheld, the Pauschbetrag «из» (of); no VP
  column without one; an unpriced transfer says so and leaves «без вложений —» (without new money —)).
- **Limits.** The year-end window reaches 6 days into January (as for the Vorabpauschale), so in the first days of a
  year a fresh mark can price the year just ended. Beyond `MaxYears` the oldest row's change is against zero.
  A transfer's recorded value is what was booked with it (for IBKR the cost basis it reported, for lots the owner
  entered their acquisition cost), not necessarily the market value on the transfer day; only units without any
  recorded value fall back to the day's price.

### 9.95 The decision queue: server-built diffs, computed classes, agent sessions, shared approvals

Every plan or proposal (`proposed_actions`) is
reviewed by what the server knows about it, not by the agent's text.

- **Diff and summary.** On Plan/Propose the server builds a typed field diff from the stored dry-run preview
  (or, for an action that cannot be previewed, from its params): `[{entity, id, label, field, before, after,
  reason, shared, free_text}]` (`actions.GenericDiff` reads `changes` with `before_x/after_x`, `before/after`
  and `from/to` pairs; an action declares its record kind with `DiffSpec` or builds the rows with `Differ`).
  Labels and «shared» come from the refs registry in the author's scope. `summary` stays the agent's own
  explanation and is shown under the diff.
- **Class.** An action declares only its base class (`RiskClasser`; default X for mail, C1 for MCP-applicable,
  C2 otherwise; rules and duplex merges C3, calendar events and web search X). The server raises it: a
  household-visible record → ≥ C2, more than 20 records → ≥ C2; free text in a session that read untrusted text
  → `human_in_app`; a mail-tainted session writing what the spouse sees → `human_in_app`; C3 on shared records →
  the spouse's second approval. Approval and MCP apply assess again with what the session read since and only
  raise (`risk_class`, `risk_reasons`, `approval`, `needs_second`). `apply_changes` refuses anything but
  `agent_apply` (`needs_approval`) and records `consent = conversation`; the app records `consent = app` and
  `decided_by`. A schedule's plan can only ever get consent `app` (CHECK).
- **Sessions and taint** (`agent_sessions`, owner-only). The MCP endpoint and the assistant track every call:
  an MCP token's calls within 30 minutes are one session, a conversation is one session. Each call marks the
  session with what its tool can bring in (`agenttools.SourceTable`, declared in the composition root; the result
  envelope adds what its fields carried, §9.96): mail tools and mail-derived records (workdays, parcels, receipts)
  taint it with the owner's mail. A token that may read mail is tainted for good (`mcp_tokens.mail_tainted_at`,
  also after `allow_mail` is switched off); marks never go down (triggers). A plan copies its session's marks
  into `provenance`.
- **Expiry.** `expires_at` for every origin: MCP plans of applicable kinds 30 minutes, everything else 7 days.
  A schedule's plan of the same `plan_group` supersedes the older open one; at most 50 open plans per schedule.
- **Spouse.** `action_shared` is the spouse's view of a plan on shared records: the shared rows only, never the
  summary, params, private rows, cites or session; a mail-tainted plan is invisible (RLS) until its author
  approved it and then shows «private source». A trigger mirrors every state change from `proposed_actions`.
  The spouse objects before the decision, gives the second approval or vetoes a C3 plan, and reverts a change
  that touched shared records only (`action_reactions`; the transaction switches to the author's scope only for
  the author's row, the action's Revert runs in the spouse's scope). Events are household-visible only when the
  spouse may see the plan.
- **Revert.** One path for every origin (`revertLocked`: the REST job, MCP `revert_change`, the RPC and «revert the
  whole session»): the action's Revert reports what it left alone (`Run.Skip(ref, changed_since|deleted|locked)`),
  `NotUndoer` what it never takes back; the report is stored in `revert_report` with `reverted_by`.
- **API.** `lifeholder.actions.v1.ActionsService` (queue with filters, class counts and groups; get, count,
  approve, reject with a note, edit params as a new plan of the person, batch approve of C1/C2 only, object,
  second approval, veto, revert, revert session) and `lifeholder.home.v1.HomeService` (brief: decisions, month
  figures, the forecast sparkline, the sources line, the caller's agent sessions of the day; changes since a
  cursor; the caller's sessions of the last days or of one assistant conversation, `ListSessions`). `GET /api/actions` stays and carries the diff, class and provenance. Events `actions.proposed`,
  `actions.decided`, `actions.executed`, `actions.reverted`, `actions.objected` (rules do not listen to them).
- **Tests.** `sdk/actions` (`TestAssess`, `TestGenericDiff`, `TestSpouseNeverSeesMailTaintedContent`,
  `TestSharedPlanObjectionAndSpouseRevert`, `TestSecondApprovalAndVeto`, `TestRevertSessionAndReports`,
  `TestBatchEditAndQueue`, `TestMCPApplyFollowsTheClass`, `TestDecisionConstraints`, `TestActionsServiceRPC`),
  `internal/mcp` (`TestEndpointTracksAgentSessions`, `TestMailTaintIsPermanent`), `internal/agent`
  (`TestTurnMarksTheAgentSession`), `internal/home` (`TestBriefAndFeed`).
- **Not yet.** Amount thresholds and autonomy policies (`agent_policies`), the agent's own source refs in
  `provenance`, `agent_calls` and token modes (every token is treated as interactive). The web app's side is
  §9.97; count-only agent notifications are §9.96.

### 9.96 The result envelope and the injection suite

Every tool result a model receives, on MCP and in the
assistant, hand-written, generated from proto or operator, goes through one function, `agenttools.Sealer.Seal`
(`sdk/agenttools/envelope.go`); a tool cannot skip it because the surfaces call it, not the tools.

- **Additive.** The 51 frozen tools keep their names, input schemas, annotations and answers (the golden is
  unchanged): the envelope is one more top-level key, `envelope`, next to the tool's own fields:
  `{untrusted: {<path>: {source, owner?}}, sources, next_cursor?, truncated?, hint?}`. Paths use `[]` for
  every element (`results[].untrusted_excerpt`). A tool's own `envelope` key is dropped.
- **Untrusted fields.** Free text is recognised by name (`purpose`, `counterparty`, `merchant`, `title`, `name`,
  `label`, `subject`, `excerpt`, `body`, `reason`, …, every `untrusted_*` and `*_text`; the server's own `note`,
  `fix`, `hint` are not) and by `common.v1.UntrustedText` objects, which carry their run-time source. A field's
  source is its row's record kind when the row names one (`kind`, or the kind of `ref`/`document_ref`:
  `email`/`mail_extraction`/`shipment` → mail, `document`/`payslip`/`wage_certificate` → scan, `transaction` →
  statement, `task`/`comment` → user), else the most sensitive source the tool's `SourceTable` entry declares,
  else statement. A tool declared with no sources (`list_categories`) marks nothing of its own. Mail marks carry
  the caller as `owner` (no surface reaches another member's mail).
- **Session marks.** The static `SourceTable` still marks the session before the call; after it the envelope's
  sources are added (`agenttools.SessionMarker`, `actions.Sessions.Mark`), so mail that reaches the agent through
  another tool (a search hit of kind email, a parcel, a receipt) taints the session whatever the table says.
- **Size.** 64 KiB per result: the second half of the largest list goes first, then the tail of the longest
  text; `truncated` and a hint to narrow the call say so.
- **Errors.** A failed call answers `{code, message, retryable?, hint?}` (`agenttools.Classify`): codes
  `invalid_argument`, `not_found`, `stale_plan`, `plan_expired`, `needs_approval`, `forbidden_scope`,
  `budget_exceeded`, `rate_limited`, `conflict`, and `failed` for anything else; the composition root maps the
  modules' sentinels (`toolCodes`). This replaces the bare message the hand-written tools answered.
- **Cursor.** `EncodeCursor`/`DecodeCursor` make opaque page cursors bound to their tool for the v2 tools; the
  frozen tools keep their own `offset`/`next_offset`, and a generated list's `page.next_page_token` is lifted
  into `next_cursor`.
- **Session hint.** An MCP client may send `_meta["lifeholder/session_hint"]`: calls with the same hint stay one
  session, another hint starts a new one that keeps the marks of the one before (`agent_sessions.hint`), so a
  hint groups calls and never clears what the client's context holds.
- **Notifications.** A to-do an agent's plan created (`action:<id>` origin of an agent's proposal) and a plan a
  schedule prepared push a template with a number and a deep link (`notify.Subject.ByAgent`: «Помощник добавил
  задачу» (The assistant added a to-do), «Агент подготовил 3 решения» (An agent prepared 3 decisions) → `/`); the label is dropped before any text is built.
- **Chat links.** An external link in an answer is `ui/kit/ExternalLink`: it shows the domain and opens after a
  confirmation; one with a query string or fragment is shown as text with its address.

The injection suite (`internal/mcp/injection_test.go`, `sdk/actions/injection_test.go`,
`internal/agent/turn_test.go`, `internal/notify/agent_test.go`, `web/src/modules/chat/markdown.test.tsx`)
covers: mail and scan payloads come back as marked data and create no plan; mail through search hits and
workday reasons taints the session; a mail-marked session's plan on a shared record needs the author in the app,
MCP apply refuses it and the spouse sees nothing; a new session hint keeps the taint; the history run label is
the job kind or `mcp:<kind>`, never the agent's text; agent pushes are templates; injected links are not
clickable. Already covered before: web search needs a confirmation after private retrieval
(`TestWebSearchNeedsConfirmationAfterPrivateRetrieval`), and the assistant has no revert tool (operator tools are
refused by `agenttools.NewRegistry`).

### 9.97 Home: To decide («Нужно решить») and the assistant panel

The web side of §9.95. `/` is the same page for everyone (the
landing preference is gone; `/today` and `/status` redirect to it).

- **Queue** (`web/src/modules/decisions`). The open decisions of `ActionsService.ListDecisions` and what people
  have to do (the caller's deadlines and to-dos, discussions addressed to them, their bank-feed alerts and
  unchecked debits, their trial rules), grouped overdue / today / this week, filtered by «Планы агентов» (Agents' plans),
  «Задачи и сроки» (To-dos and deadlines), «Мне» (For me; a spouse's plan waiting for the caller's second approval is theirs). Two densities:
  cards or a table by session. Keys J/K move, X selects,
  ⌘↵ approves the selection or the plan under the cursor, E edits. Batch approval takes only what the server
  marks batchable (`batch_block` empty: C1/C2 of the caller's own); a group says how many it leaves out and a
  C3/X card shows a lock with the server's reason. `?decision=<id>` opens one plan first, open or decided;
  `?session=<id>` narrows the queue to one session.
- **Card** (`web/src/components/decisions/DecisionCard.tsx`, the same in the queue, the panel, the sessions tab and
  the journal): the server's diff first, the agent's explanation under it labelled «Пояснение агента» (Agent's explanation; never a
  link), the author chip «surface · client», the class the server computed, `основание: письмо|скан|выписка|веб` (basis: mail, scan, statement, web)
  from the session's provenance, «станет видно: <spouse>» (becomes visible to: <spouse>) on a record the spouse sees, second-approval and
  expiry chips, the notes for mail-tainted shared records and untrusted free text, and the buttons the server's
  `can` allows (approve, edit as a new plan, reject or object with a note, second approval, veto, revert with
  the report of what it set back and left alone).
- **Kinds.** A module manifest names the action kinds its plans have (`decisionKinds`: title message with `{n}`
  records, icon); the first manifest that names a kind renders its title, any other kind gets the generic one.
- **«Состояние» (State) and the feed.** `HomeService.GetBrief` in the page's scope: up to four month figures, the
  balance forecast as a Recharts sparkline (`ui/kit/Sparkline`, its own chunk, with a table alternative), the
  sources line, the views pinned to Home; «Что сделали агенты» (What the agents did): the caller's sessions of the day with «Решить» (Decide)
  and «Откатить всё» (Revert all; with the report), the day's reverts and one count line for the spouse's agents.
- **Live changes** (`web/src/app/agentRuns.tsx`). On `actions.executed` the shell reads the plan; when an agent
  applied it (not the person pressing a button in this app) it toasts «Агент изменил записи: N · Посмотреть ·
  Отменить» (An agent changed N records · View · Undo) and marks the plan's card and the records of its diff for two minutes (transaction rows today).
  The listener loads in its own chunk.
- **Assistant panel** (`web/src/modules/chat/panel`). ⌘J, the header's spark button, the palette's «Спросить
  агента» (Ask the agent) and a card's «Спросить агента» (Ask the agent) open «Помощник» (Assistant) over any page: docked beside it from 1280px, an overlay
  below, a sheet on a phone. The page (crumbs, scope, the open record, what the page offers through
  `useAssistantContext`) or the request's own context shows as chips the person can remove; nothing is sent until
  they press send, and no URL fills the composer. The conversation shows its tool calls (`ui/kit/ToolCallRow`) and
  each plan as its decision card linking to Home; a conversation whose session read mail carries a «почта» (mail) mark
  and a notice that what the spouse would see needs their approval in the app.
- **Assistant hub.** Tabs Чат (Chat, full screen) · Поручения (Tasks; `HomeService.ListSessions`: the week's sessions, their
  plans and changes, «Откатить всё поручение» (Revert the whole task)) · Журнал (Journal; every decided plan by actor agent / rule / human, with
  an untrusted-basis and a reverted-only filter, each with its revert and report).
- **Not yet.** Agent questions (`agent_questions`, `ask_human`): the kit's `QuestionCard` is ready and the queue's
  «Вопросы» (Questions) filter appears once there are any. The «История» (History) tab per record comes with each hub later.
- **Tests.** `web/src/modules/decisions/HomePage.test.tsx`, `queries.test.ts`, `web/src/modules/agents/
  AgentsHub.test.tsx`, `web/src/modules/chat/panel/AssistantPanel.test.tsx`, the kit's stories and tests
  (BulkBar, ContextChip, QuestionCard, RevertReport, Sparkline, ToolCallRow), `internal/home`
  (`TestBriefAndFeed` with `ListSessions`), `sdk/actions` (`TestSessionsTaintIsSticky`).

### 9.98 Klarna lump debits split by the orders they paid

Klarna collects several orders with one SEPA debit naming no shop (counterparty «Klarna Bank AB», purpose «Klarna»
or «Purchase at Klarna»); the owner's mailbox has a mail per order. `internal/mail/klarna.go` reads Klarna's order
mails without a model (`ParseKlarna`: «We got your full <shop> payment», «Full payment received for», «We received
your payment for», «Payment in progress for» / «Zahlung in Bearbeitung für», «Your payment information for» /
«Deine Zahlungsinformationen für»; shop, the payment just made — «Your payment of €12.34 was successful», not the
order's cumulative «Paid» — order reference and date, payment option and method, the account digits, original
currency) and serves them to finance as `mail/port.KlarnaMails` (owner only, with the receipt extracted from the
same mail; no new table). The Klarna rules are the `klarna` plugin's (`plugins/klarna`, roadmap X7), which
contributes finance's extension point `LumpDebitSplitter` (`internal/finance/klarna_run.go`); without it lump debits
stay whole. The splitter (pure) takes the owner's own lump debits on bank accounts
that no person, pairing or story decided, and the bank-paid payments (not «Klarna balance», account digits
fitting the IBAN, not a receipt already matched or paid otherwise, not equal to a Klarna booking naming its shop
within 10 days) whose mail day lies 5 days before to 10 after the debit — Klarna confirms a debit's orders on one
day, up to 8 days after the booking. The window grows from the debit's day; at each radius whole days of
payments are tried first, then the subset sum (≤ 40 payments, exact to the cent); two solutions are
`ambiguous`, none `no_exact_sum`, no payments `no_mails`, one order `single_order` (a receipt match, not a split).
The receipt matching job (`finance.match_receipts`, also the daily backfill) then plans `finance.klarna_split`
per matched debit (`klarna_run.go`, plan group `finance.klarna_split:<tx>`, origin `rule` through
`finance.JobPlanner`, with `NewProposal.Marks` mail taint): a part per order with the category the
categoriser's deterministic steps give «Purchase at <shop>» (else the merchant's usual category, else
shopping.other), the shop as the owner's private split label (§9.47) and the order's receipt linked to the
debit as a manual match that teaches no aliases. It never applies itself; a plan that waits, was applied,
rejected or reverted is not made again (expired or failed ones are). The spouse sees nothing of it until the
owner approved it, then the parts' categories and amounts only. `finance_review` lists the lump debits
(`klarna_debits`: the orders found, or the reason and the payments around it).

### 9.99 Bookings hidden from the other member (Hide from …, «Скрыть от …»)

The owner of a booking of a shared account hides it from the other member: one booking from its drawer
(«Скрыть от {name}» (Hide from {name}), undone by «Показать снова» (Show again)), or everything paid to its payee («Скрывать всё от «…»» (Always hide from «…»),
a hiding rule of their own). Code: `internal/finance/hide.go`, migration
`20270203180000_finance_hidden_bookings.sql`, RPCs `TransactionService.{SetTransactionHidden, ListHideRules,
CreateHideRule, DeleteHideRule}`, web `modules/money/drawers/TxHide.tsx`, `HideRulesCard.tsx` (in «Категории и
правила» (Categories and rules)).

- **At the data level.** A hidden booking is a *private* booking on a household account
  (`transactions.visibility = 'private'`, `hidden_by` = user | rule, `hidden_rule_id`; a CHECK keeps a marked
  booking private). The standard RLS predicate then hides it from the other member in every reader at once:
  REST, RPC, search, the assistant and MCP tools, exports, every module reading finance's ports and every job
  in their scope. Its derived rows go private in the same transaction, as when an account is unshared: splits,
  the owner's pairs, stories (the whole story), links and rejections, the debit watchdog's alert, unlocks,
  derived names and the other modules' rows (`finance.Derived`: search chunks, tasks, cases, tax). Rows the
  other member owns (their pair or link between two shared bookings) are dropped by their own runs, which the
  household `finance.account_updated` event (payload `change: hidden`, account only) queues; the same event
  refreshes their lists and every follower module. Sharing the account again keeps hidden bookings private;
  the co-owner guard keeps `hidden_by`/`hidden_rule_id` owner-only.
- **Who and what.** Only the booking's owner, only on a shared account that is not a cash wallet (a wallet's
  balance is the sum of its entries). Private accounts are not affected.
- **Rules** (`finance_hide_rules`): merchant / counterparty / IBAN, equals or contains, always private (no
  approval of the other member, nothing in their decisions, invisible to them). A new booking of a shared account
  that matches is stored private by the ingest (in the owner's scope), so it is never visible, not even in
  the import's event. Existing bookings are hidden when the rule is made; a rule is not applied again later,
  so «Показать снова» (Show again) sticks. Removing a rule shows what it hid. A rule from a booking takes its merchant,
  else its counterparty IBAN, else its name; a payment intermediary alone (PayPal, Klarna, …) is refused.
- **Balance.** The bank's balance stays as it is for both. Where the other member's figures are checked
  against it, hidden bookings count as an undisclosed private amount: `finance_undisclosed_days` holds only
  their sum and count per account, day and currency (household-visible, kept by a trigger in the owner's
  scope, dropped while the account is private). Their reconciliation (`bookingsBetween`) and their net worth
  history walked back from the reported balance (`port.Undisclosed`) add it, so neither shows a false
  difference. The feed guard runs in the owner's scope and sees everything anyway.
- **Totals.** «Household» lists and totals are what both see, so a hidden booking leaves the owner's
  household view too; «mine» and «all» are unchanged. Other modules see it as the owner's private booking
  (`port.Outflow.Shared = false`, `Hidden = true`); settle still counts it as joint money.
- **Not done.** No MCP plan tool for hiding yet (the plan/apply action kind would be a module of its own).
- **Tests.** `internal/finance/hide_test.go` (every reader in the spouse's scope, rules on old and new
  bookings, re-sharing, reconciliation, derived rows), `server/e2e_hidden_test.go` (REST, RPC,
  search and both members' MCP tokens), web `views/TransactionsView.test.tsx`, `MoneyPage.test.tsx`,
  `hideMessages.test.ts`.
