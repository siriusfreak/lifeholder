# lifeholder

lifeholder is a self-hosted data platform for your own household. It collects the paperwork of
everyday life in one place: mail, scanned letters, bank and broker accounts, payslips, parcels,
subscriptions and contracts. It makes all of it searchable, hands it to an AI agent that answers
questions and proposes changes for you to approve, and prepares the German income tax return from
the evidence it has gathered.

It is one Go binary with an embedded React web app, backed by PostgreSQL (with pgvector) and an
S3-compatible object store. You run it yourself, for yourself: there is no hosted service, and the
software sends no telemetry to its authors.

> **Status: early public release.** This is the first public cut of a system that has been in
> daily use for a while. Germany is the only finished country pack (tax rules, letters, deadlines,
> bank formats, in `packs/de`); a Netherlands pack is a draft (`packs/nl`). Integrations are
> plugins (`plugins/`) built on an SDK (`sdk/`) that is experimental and may still change (v0).
> A household can have several members, but the tax module reads it as one or two people (two as a
> married couple filing jointly). Expect rough edges, breaking changes and German terminology in
> places. Read the [disclaimer](#disclaimer) before relying on anything it computes.

## What it does

**Sources**

- **Mail.** Gmail accounts linked with OAuth. Incremental sync, MIME parsing, and classification of
  receipts, orders, invoices, offers and newsletters. Data is extracted from receipts and invoices.
  Gmail labels change only through logged actions that can be undone.
- **Documents and scans.** Uploads and a watched Google Drive folder (a network scanner's target).
  PDFs and images are parsed in sandboxed worker processes and read by the LLM. Also: e-invoices
  (ZUGFeRD, XRechnung, UBL), GiroCode/EPC QR codes, duplex-scan merging, versions, and
  private or shared visibility per document.
- **Banks.** PSD2 account access through [Enable Banking](https://enablebanking.com), and statement
  files (CAMT.053, MT940, common bank CSV exports). A categorisation pipeline runs hard rules,
  merchant normalisation, your rules, nearest-neighbour matching and LLM batches, in that order,
  with a review queue. Transfers between your own accounts are paired, and receipts from mail are
  matched to bookings.
- **Brokers.** Interactive Brokers Flex queries, Trade Republic CSV exports and broker PDFs. Positions,
  lots and a German capital-gains tax ledger.
- **Payslips.** DATEV payslips and the annual wage tax certificate, parsed deterministically, with an
  LLM fallback. Payouts are matched to salary credits.
- **Calendar.** Google Calendar sync. Workdays are classified (office, home office, trip, vacation,
  sick) for the tax rules.
- **Parcels.** Orders and parcels from shop and carrier mails. DHL/Deutsche Post through the official
  DHL API, GLS through its Track & Trace API, other carriers through 17TRACK or mail.

**Money and contracts**

- Budgets, a cash-flow forecast, net worth over time, and a month and year review.
- Subscriptions and recurring payments, detected from bookings and mail: price changes, missing or
  double charges, cancellation deadlines and cancellation letters.
- A fee audit, euro reference rates (ECB), money owed to you, cash wallets, and the price history of
  items you buy repeatedly (from receipt line items).
- A running balance between household members, with a monthly settle-up proposal.

**Household administration**

- Tasks and deadlines, from rules, documents and modules. Cases that group documents, mails,
  bookings and notes about one matter.
- Dunning letters, rent and tenancy letters, utility contracts and meter readings, health insurance,
  the statutory pension, identity documents and residence permits, a home inventory, a retention
  schedule for paper originals, an emergency binder, share bundles with expiry, and a full export
  in open formats.

**German income tax**

- Tax years, persons and items with evidence links. A rules catalogue that raises findings.
  Deterministic tariff maths with per-year parameters. A filling sheet per form (Anlage).
- Registers for purchases (work equipment), insurances, trips, support payments (Unterhalt),
  the home office, ancillary costs and care. A check of the tax assessment (Steuerbescheid).
- The LLM classifies and explains. It never produces a final form value.

**Search and the agent**

- Hybrid search over everything you can see: pgvector embeddings plus PostgreSQL full-text search,
  merged with reciprocal rank fusion.
- A chat agent whose tools are bound to your permissions. It reads with read tools and changes data
  in three steps: it makes a plan, shows you a preview, and applies the plan only after you approve
  it. Every applied change can be reverted.
- A rules engine over domain events, scheduled agent runs, and an MCP server for external MCP clients.
- Identifiers (IBANs, card, tax and ID numbers) are masked before a prompt leaves the server unless
  the task needs them, and each member sees a log of their LLM calls.
- Push notifications (ntfy or a webhook), a weekly digest, calendar feeds (ICS), the health of
  every source, a change history with undo, and comment threads on records.

The web app is available in English, Russian and German (the German translation is still being completed).

## Architecture in brief

- **Modular monolith.** One process. About fifty modules under `internal/<module>`, each with its own
  service, ports, adapters, API and jobs. `server` is the only place that wires them
  together, and an architecture test enforces the import boundaries.
- **Privacy by construction.** Every user-data row has an owner and a visibility (`private` or
  `household`). PostgreSQL row-level security enforces it for every request and job. The app
  connects through separate database roles for migrations, normal traffic and system fan-out
  (`deploy/db-init.sql`).
- **Deterministic money, LLM for language.** Amounts are decimals and tax maths is table-driven Go
  code. Models classify, extract and explain. Values that matter need your confirmation.
- **Reactive.** A transactional outbox feeds a rules engine and River background jobs (queued in
  PostgreSQL). Server-sent events update the UI.
- **Contracts.** OpenAPI per module, moving to protobuf/Connect. The agent tools are generated from
  the proto definitions. Generated code is committed.
- **Secrets.** OAuth refresh tokens and bank sessions are sealed with AES-GCM. The app encrypts every
  blob (envelope encryption) before it reaches the object store.
- **Operations.** JSON logs, Prometheus metrics on a separate port, optional OpenTelemetry traces,
  and `/healthz` and `/readyz` endpoints.

Details: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Quick start

The way to try lifeholder is the demo profile of the compose file: a throwaway database and the app
with a synthetic household. No real account is connected, no LLM key is needed and no real data is
used. You need Docker with Compose v2:

```bash
git clone https://github.com/siriusfreak/lifeholder.git
cd lifeholder
docker compose --profile demo up --build
```

Then open `http://localhost:8088` (`localhost`, not `127.0.0.1`) and pick a member on the sign-in
page; there is no password. What you get:

- Anna and Boris Beispiel (`DEMO_MEMBERS=1` or `3` before `docker compose` for one member, or for
  a third, Clara), with bank accounts and bookings from 1 January of the tax year until today,
  receipts matched to bookings, PDF letters with deadlines, subscriptions, an electricity contract,
  tasks, a broker account with an ETF savings plan, and last year's tax return with its evidence.
- A banner on every page saying it is the demo. "Switch member" goes back to the member list.
- A scripted model in place of an LLM: documents are read from their own text, bookings are
  categorised by keywords, the assistant answers with a fixed note. The server works through the
  seeded documents and bookings in the first minute or two.
- Everything on tmpfs: `docker compose --profile demo down` throws it away, the next `up` starts
  over.

Demo mode signs anyone who reaches the port in as any member, so keep it on localhost. Details,
and how to run the demo without compose: [docs/self-hosting.md](docs/self-hosting.md#the-demo).

To run it for real, with your own identity provider, mail, banks and LLM key, follow
[docs/self-hosting.md](docs/self-hosting.md). To work on the code, see
[docs/development.md](docs/development.md) (`make run-dev`).

## Documentation

- [Self-hosting](docs/self-hosting.md): requirements, database, storage, sign-in, Google and Enable
  Banking setup, embeddings, reverse proxy, backups, upgrades.
- [Configuration](docs/configuration.md): every environment variable.
- [Development](docs/development.md): tools, layout, tests, code generation, migrations.
- [Architecture](docs/ARCHITECTURE.md): design and decisions, module by module.
- [Contributing](CONTRIBUTING.md), [Security policy](SECURITY.md), [Code of conduct](CODE_OF_CONDUCT.md).

## Disclaimer

- **Not advice.** lifeholder is self-help software for organising your own household. Nothing it
  shows is tax, legal or financial advice. The tax module, the tenancy, dunning, pension and
  insurance checks, deadlines and every computed amount can be wrong or out of date. Verify
  results against official sources (the tax office, the statute, your documents) or a qualified
  professional before you act on them or file anything.
- **Your own tax affairs only.** In Germany, business-like help with other people's tax affairs
  (geschäftsmäßige Hilfeleistung in Steuersachen) is reserved to authorised persons (§§ 2, 5
  StBerG). Unpaid help (§6 Abs. 1 Nr. 2 StBerG) is allowed without a qualified person providing or
  guiding it only for relatives within the meaning of §15 AO (§6 Abs. 2 StBerG). Use lifeholder for
  your own household. Do not use it to prepare returns for third parties or offer it to them as a
  service.
- **No warranty.** The software is provided "as is", without warranty of any kind (see
  [LICENSE](LICENSE)). You are responsible for your installation, your backups and the security of
  your data.
- **No affiliation.** lifeholder is not affiliated with, endorsed by or sponsored by any bank,
  broker, payment provider, shop, carrier, employer, software vendor or public authority named in
  the code or the documentation. Their names and trademarks belong to their owners and are used
  only to describe interoperability.
- **Your data and your LLM provider.** lifeholder sends text from your mail, documents, bookings
  and other records to the LLM provider you configure, and search text to the embedding service
  you configure. Their terms and data-processing agreements apply. Identifiers such as IBANs and
  tax numbers are masked unless a task needs them, but the rest of the text is sent as it is:
  choose providers you trust with this data. Likewise, Google, your bank's access provider and
  the carrier APIs process what they receive under their own terms.

## License

[MIT](LICENSE). Third-party notices: [NOTICE](NOTICE).
