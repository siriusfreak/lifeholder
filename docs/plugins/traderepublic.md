# Plugin `traderepublic`: Trade Republic

The reader of Trade Republic's «Transaktionsexport» (Profil → Kontoauszüge → Transaktionsexport): `plugins/traderepublic`
(manifest [`lifeholder.unit.yaml`](../../plugins/traderepublic/lifeholder.unit.yaml)), linked into the official image by
`server/wire_invest.go`.

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `invest` |
| Provides | `invest.BrokerSource` with a `Statement` reader (contribution, `sdk/ports/invest`) |
| Activation | always |
| Configuration, egress | none: the file is read in the process, nothing leaves the house |
| Vocabulary | `broker_accounts.broker: trade_republic`; `broker_imports.source`, `broker_events.source: tr_csv` |
| Tables, ledger, tools, jobs | none: the account, the upload routes (`/api/invest/imports/tr-csv` and its preview), the RPCs, the events and the ledger are invest's |

## How it fits

`Parse` finds the columns by header name (German and English aliases), reads comma or semicolon files with ISO or
German dates and either decimal convention, maps category and type to event kinds, skips rows that are no investment
event (card payments, crypto, other currencies) and orders the events oldest first. A row without an id gets one from
its content. invest stores the batch idempotently, previews it and books it into the account (created on the first
upload; Trade Republic withholds the German capital tax).

## Without it

`LIFEHOLDER_DISABLE=traderepublic`: the upload and its preview answer `not_configured`, `trade_republic` is unknown for a
new account; what was imported stays.

## Tests

`go test ./plugins/traderepublic/...`: the reader on a sample export and on variants, and `sdk/plugintest`. invest's
own tests read `internal/invest/testdata/tr_export.batch.json`, the batch this reader makes of
`plugins/traderepublic/testdata/tr_export.csv`, through a stand-in reader.
