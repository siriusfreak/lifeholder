# Plugin `paypal`: PayPal statements

The PayPal «Aktivitäten» download as a statement format of finance: `plugins/paypal` (manifest
[`lifeholder.unit.yaml`](../../plugins/paypal/lifeholder.unit.yaml), layout
[`statement.yaml`](../../plugins/paypal/statement.yaml), finish step `finish.go`), linked into the official image by
`cmd/lifeholder/units.gen.go`.

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `finance` |
| Provides | `finance.StatementFormat` (contribution, `sdk/ports/finance/statements`) |
| Activation | `always`; `LIFEHOLDER_DISABLE=paypal` leaves the format out (such a file is then an unknown format) |
| Configuration, egress, tables, tools, jobs | none |

## How it fits

- The layout is data in the schema of the packs' statement profiles, moved unchanged from the German pack (entry
  `paypal`): the German CSV layout, the amount «Netto», completed rows only, no «Memo» rows. The statement is a wallet
  account, so finance's pairing links its funding lines with the bank's PayPal debits.
- The finish step was finance's step `paypal`; it is the plugin's Go code now, unchanged: the account key `paypal:`
  plus a digest of the wallet's own e-mail address (never the address), only the account currency's rows (the EUR
  conversion takes the name of its purchase), and only the booking's own columns in the stored raw row.

## Tests

`go test ./plugins/paypal/...`: `sdk/plugintest`, the fixture read with `statements.ReadStatement` to the statement
digest finance's German catalogue golden recorded before the move (that entry moved here), the rows, the stable key
and the data minimisation. finance's tests read the layout from this folder with a stand-in finish step.
