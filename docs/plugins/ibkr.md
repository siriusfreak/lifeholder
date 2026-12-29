# Plugin `ibkr`: Interactive Brokers

The client of IBKR's [Flex Web Service](https://www.interactivebrokers.com/campus/ibkr-api-page/flex-web-service/)
and invest's statement feed: `plugins/ibkr` (manifest [`lifeholder.unit.yaml`](../../plugins/ibkr/lifeholder.unit.yaml)),
linked into the official image by `server/wire_invest.go`.

| | |
|---|---|
| Kind, version | plugin, 1.1.0 (MIT) |
| Requires | `invest` |
| Provides | `invest.BrokerSource` with a `Feed` and its `ReadFeed` (contribution, `sdk/ports/invest`) |
| Activation | always: the tokens are per member, entered in the app |
| Configuration | `IBKR_FLEX_URL` (alias `INVEST_IBKR_FLEX_URL`, default the Flex Web Service): [configuration.md](../configuration.md#brokers-invest) |
| Egress | `*.interactivebrokers.com` |
| Vocabulary | `broker_accounts.broker: ibkr`; `broker_imports.source`, `broker_events.source`, `instrument_prices.source: ibkr_flex` |
| Tables, ledger, tools, jobs | none: the Flex connections (`ibkr_connections`, a core table, ADR 0003 §2), the sync jobs `invest.ibkr_sync`, `invest.ibkr_daily`, `invest.ibkr_backfill` and their time `INVEST_IBKR_SYNC_TIME`, the accounts and events are invest's |

## How it fits

- Build checks the address (https, on the egress; a wrong one stops the start naming `IBKR_FLEX_URL`), builds the
  client on the host's HTTP client (which dials only the egress) and contributes
  `invest.BrokerSource{Broker: ibkr, Feed: client, ReadFeed: ReadStatements}`. invest's Bind hands it to
  `invest.Module.UseBrokerSources`.
- The client asks `SendRequest` for an explicit range (at most 365 days) and polls `GetStatement` until the statement
  is generated (about three minutes per run), at one request per 6 s (IBKR allows 1/s and 10/min). IBKR's error
  documents are `invest.FlexError` (call and code; the token and the reference code never appear in an error).
- `ReadStatements` (`flex.go`) reads the Activity Flex XML into its statements (`invest.FlexStatement`: one account's
  securities, events, price marks and open positions over the statement's period; EUR base only, a foreign row needs
  its rate to base).
- invest plans the ranges, merges a response's statements (`invest.MergeFlexStatements`: an event once per
  transaction id, one price per ISIN and day), stores the events and prices and reconciles the holdings with IBKR's
  open positions.

## Without it

`LIFEHOLDER_DISABLE=ibkr`: adding a connection, a sync and a backfill answer `not_configured`; the daily fan-out
queues nothing, a sync already queued ends without fetching and closes its run as failed. Connections, accounts,
events and prices stay; the stored keys show as vocabulary orphans in `system_status`.

## Web

`web/` is the plugin's Settings card (Settings → Connections, after the banks): the caller's Flex logins, adding,
changing and removing one, a sync and a backfill, and, until `traderepublic` brings a card of its own, the line on how
Trade Republic files get in. The build copies it to `web/src/plugins/ibkr` (`make web-plugins`, [plugin
guide](../units/plugin-guide.md) §8); the card shows while the plugin is enabled and reaches invest only through
`web/src/modules/invest/pluginApi.ts`. `npx vitest run src/plugins/ibkr` in `web/`.

## Tests

`go test ./plugins/ibkr/...`: the client against an httptest Flex Web Service (steps, pending, errors, pacing, ranges,
token safety), the reader on the Flex XML of `testdata/flex/` and `sdk/plugintest` (manifest against code, egress,
the old name, the tools golden). invest's tests import no plugin: they read the statements `ReadStatements` reads
from those files as JSON (`internal/invest/testdata/flex/*.json`); `TestCoreStandIns` keeps them equal, and
`go test ./plugins/ibkr -run TestCoreStandIns -update` rewrites them after a change.
