# Plugin `equateplus`: EquatePlus

EquatePlus, the employee share plan platform (RSU and ESPP plans), as a broker of invest (owner decision 11: a public
plugin): `plugins/equateplus` (manifest [`lifeholder.unit.yaml`](../../plugins/equateplus/lifeholder.unit.yaml)), linked
into the official image by `server/wire_invest.go`.

| | |
|---|---|
| Kind, version | plugin, 1.1.0 (MIT) |
| Requires | `invest` |
| Provides | `invest.BrokerSource` with a `Plan` (`invest.PlanReader`) and `MatchVest` (`invest.VestMatcher`) (contribution, `sdk/ports/invest`) |
| Activation | always |
| Configuration, egress | none: nothing leaves the house (release and sale PDFs go to the household's LLM extractor, as broker PDFs do) |
| Vocabulary | `broker_accounts.broker: equateplus`; `broker_imports.source`, `broker_events.source: equateplus_csv` |
| Tables, ledger, tools, jobs | none |

## How it fits

The plugin reads EquatePlus's files and invest books what it reads. `Reader` (the source's `invest.PlanReader`):

| File | Reader | What invest books |
|---|---|---|
| Transaction history CSV («Transactions → Export», or the release-confirmation layout) | `history.go`, `ReadHistory` | vests, purchases, sales, sell-to-cover, withheld shares, transfers out, dividends (`invest.EquatePlusBatch`, ECB rates of their days) |
| «Allocations» download of a vest or a transfer | `allocations.go` | the vest matched with a payslip, or the transfer out (with a preview) |
| «Completed transactions» workbook | `orders.go`, `ReadOrders` | every order: vests as an allocations download would, transfers, sales |
| «Upcoming asset availability» | `schedule.go`, `ReadSchedule` | the schedule of future vests (replaced on every import) |
| Computershare «Confirmation of transfer» (the PDF's text layer) | `allocations.go`, `ReadConfirmation` | the transfer out, linked to the receiving depot |
| Release and sale confirmations as PDFs | `extraction.go`: the LLM task `equateplus_pdf.v1` (schema, instructions) and `ReadExtraction`, the check of its answer | vests and sales, recognised when the CSV booked them already |

`MatchVest` (`vest.go`, the source's `invest.VestMatcher`) matches an allocations vest with the owner's payslip vests:
at the ECB rate of the best day around each payslip month, the plan's tax against the payslip's sell-to-cover credit,
else the vest's value against the payslip's; it fits within 5 % (the value within 10 %) and refuses when the next
vest is less than 1 % worse. invest hands it neutral values (`invest.PayslipVest`: the days, the value, the credit,
ESPP or not) and keeps the vest day, the notes, the cost basis (the payslip's value) and the booking.

## Without it

`LIFEHOLDER_DISABLE=equateplus`: those imports answer `not_configured`, a PDF of the plan queued before fails as
`extraction_unavailable`, `equateplus` is unknown for a new account, and an unnamed PDF is no longer tried as a
transfer confirmation. What was booked stays, and so do the tax rules that read the vests.

## Not yet

- No generic upload RPC per format: the imports keep invest's routes and RPCs.
- The settings card is still invest's web module (no plugin settings slot yet).

## Tests

`go test ./plugins/equateplus/...`: the readers on invented files, the matcher, the schema against structured output,
and `sdk/plugintest` (manifest against code, the contribution, egress, the tools golden). invest's tests import no
plugin: they read the records `Reader` reads, as JSON (`internal/invest/testdata/eqp/*.json`), and match with a
stand-in. `TestCoreStandIns` and `TestVestStandIn` keep those files equal to what the plugin reads and answers;
`go test ./plugins/equateplus -run 'TestCoreStandIns|TestVestStandIn' -update` rewrites them after a change.
