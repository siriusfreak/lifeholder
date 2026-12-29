# Contributing to lifeholder

Thanks for taking the time. lifeholder is a young project with a small set of maintainers, so a
short conversation before a large change saves everybody time.

## Ways to help

- **Report a bug.** Open an issue with the bug template: what you did, what you expected, what
  happened, the version (the build shown in the system status, or the commit), and logs with
  personal data removed.
- **Propose a feature.** Open an issue with the feature template first. Say what problem in your
  household it solves. Features that only make sense for one person's setup are better kept as a
  local change.
- **Report a security problem privately.** Do not open a public issue; see [SECURITY.md](SECURITY.md).
- **Send a pull request.** Small fixes are welcome directly. For a new module, a new integration, a
  schema change or a new dependency, open an issue first so the design can be agreed before you
  write it.

Country-specific rules (tax law, tenancy law, deadlines) need a source: cite the statute, the
official form or guidance in the code comment or the pull request.

## Licensing of contributions

lifeholder is MIT-licensed ([LICENSE](LICENSE)). By sending a contribution you agree that it is
licensed under the same terms (inbound = outbound). You must have the right to submit it: your
own work, or third-party code under an MIT-compatible licence that you name in the pull request
(and in [NOTICE](NOTICE) when it is bundled or ported). There is no CLA and no DCO sign-off; plain
commits are fine.

Do not submit code generated from, or copied out of, projects under GPL, AGPL or source-available
licences.

## Personal data

This software processes very private data, and its repository must contain none.

- Fixtures, tests, screenshots, examples, comments and commit messages use **invented** data:
  Muster/Example names, official example IBANs such as `DE89370400440532013000`, `example.com`
  addresses, fictitious streets and postcodes (`Musterstraße 1, 12345 Musterstadt`).
- Never paste a real mail, bank statement, payslip, tax notice or letter, not even with the names
  changed. Amounts, dates and reference numbers identify people too. Write the fixture from
  scratch with the same structure instead.
- Logs and screenshots in issues: remove names, addresses, account numbers, amounts and tokens
  first.

## Development setup

[docs/development.md](docs/development.md) covers the tools, the repository layout, code
generation, the test database and the local run. In short:

```bash
make test-db-up                 # PostgreSQL 18 + pgvector and MinIO in Docker, once
make test-db                    # Go tests with the database tests enabled
make web-test                   # web unit tests and the component stories
make lint                       # go vet, Biome, TypeScript
make gen-check                  # generated code is up to date
make run-dev                    # local app: Go server on :8080, Vite on :5173
```

## What a pull request needs

- **Tests.** Go: stdlib `testing`, table tests, `httptest` fakes for every external API, DB tests
  against the real PostgreSQL (`dbtest`), including the isolation check for user data. Web: Vitest
  and Testing Library, elements found by role, label or test id.
- **Green checks.** `make test-db`, `make web-test`, `make lint` and `make gen-check` pass; CI runs
  them on every pull request.
- **Generated code committed.** If you change `api/*.yaml` or `proto/`, run `make gen` and commit the
  output in the same commit.
- **Migrations by the rules.** New goose files go above the newest version in
  `migrations/versions.txt`, and merged migrations are never edited
  ([migrations/README.md](migrations/README.md), [docs/development.md](docs/development.md#migrations)).
- **Module boundaries.** Cross-module access only through `internal/<module>/port` interfaces; the
  architecture test enforces it.
- **Languages.** New UI text needs its English message; English is the reference and a missing key
  reads in English. Russian and German messages are welcome; if you do not write them, say so in the
  pull request and a maintainer fills them in.
- **Privacy.** New user-data tables have `owner_id`, `household_id`, `visibility` and row-level
  security. No secret or personal value in logs, metrics or traces.
- **Docs.** New environment variables go into [docs/configuration.md](docs/configuration.md) and
  `configs/env/platform.env.example`; behaviour that operators need to know goes into
  [docs/self-hosting.md](docs/self-hosting.md).

## Commit messages

`<area>: <lower-case summary>`, where the area is the module or part of the repository
(`finance`, `tax`, `web`, `docs`, `migrations`, ...):

```
shipments: retry the DHL poll after a 429 at the time the API names
```

The body says why the change is needed and what it does. One logical change per commit. Details:
[docs/development.md](docs/development.md#commit-messages).

## Review

Maintainers review for correctness, privacy (row-level security and visibility), module
boundaries, tests and the cost of keeping the change working. Expect questions; a pull request
may be closed if it does not fit the project's direction, and that is no judgement on your work.

## Code of conduct

Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).
