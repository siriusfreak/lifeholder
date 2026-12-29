# Plugin `enablebanking`: Enable Banking

[Enable Banking](https://enablebanking.com) is a PSD2 account-information aggregator. The plugin is its API client and
finance's bank provider: `plugins/enablebanking` (manifest [`lifeholder.unit.yaml`](../../plugins/enablebanking/lifeholder.unit.yaml)),
linked into the official image by `cmd/lifeholder/units.gen.go`. Setup of an application:
[self-hosting.md](../self-hosting.md#enable-banking-bank-accounts).

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `finance` |
| Provides | `finance.BankLink` (contribution, `sdk/ports/finance`) |
| Activation | `when_configured`: without `ENABLEBANKING_APP_ID` it is `not_configured` and bank linking is off |
| Configuration | `ENABLEBANKING_APP_ID` (required), `ENABLEBANKING_KEY_PATH` (secret file, required with the id), `ENABLEBANKING_BASE_URL` (default `https://api.enablebanking.com`): [configuration.md](../configuration.md#banks-finance) |
| Egress | `api.enablebanking.com` |
| Countries | every country Enable Banking serves; the bank list defaults to the household's country |
| Tables, ledger, tools, jobs | none: the bank connections, link attempts, accounts, the sync jobs and the `bank` health source are finance's |
| Redirect | `/api/bank/callback`, served by finance (ADR 0001 §9: every deployer registered it) |

## How it fits

- Build reads the application key, builds the client on the host's HTTP client (which dials only the egress) and
  contributes `finance.BankLink{Provider: "enablebanking"}`. finance's Bind hands it to `finance.Module.UseBankLinks`.
- The client signs an RS256 application token (kid = application id, one hour, cached), sends the PSU headers on calls
  the person triggers, follows continuation keys (at most 100 pages) and answers non-2xx with
  `finance.BankProviderError` (status and error code only, never the body). A gone consent wraps
  `finance.ErrBankConsentGone`; a 429 is a `jobs.RateLimitError`.
- finance maps the codes to its use-case errors (not linked in the Control Panel, wrong credentials, unknown bank),
  normalises IBANs and names as its statement importers do, and keeps the session ids sealed.

## Not yet

- The vocabulary values `enablebanking` of `bank_connections.provider`, `accounts.source` and `transactions.source`
  are still registered by finance, whose tables write the provider literally: a second bank provider needs finance's
  connections to carry the provider (then the values move here).
- The accounts page and the bank picker are still the money module's (`web/src/modules/money`); they show bank linking
  as "not configured" while the plugin is absent.

## Web

`web/` is the plugin's Settings card (Settings → Connections): the caller's bank logins with their consents, renewal,
revoking, and the picker to link another. The build copies it to `web/src/plugins/enablebanking` (`make web-plugins`,
[plugin guide](../units/plugin-guide.md) §8). It shows only while the plugin is enabled, so an installation without
`ENABLEBANKING_APP_ID` has no bank card in Settings (before wave 7 it showed one that said "not configured"; the
accounts page still does). The linking, its texts and the accounts page are money's, which the card reaches only
through `web/src/modules/money/pluginApi.ts`. `npx vitest run src/plugins/enablebanking` in `web/`.

## Tests

`go test ./plugins/enablebanking/...`: the client against an httptest Enable Banking (token, flow, errors, credentials,
keys) and `sdk/plugintest` (manifest against code, egress, configuration). `server`'s `TestEnableBankingPlugin`
composes it in the official build.
