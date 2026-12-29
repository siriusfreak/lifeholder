# Plugin `klarna`: Klarna lump debits

Klarna pays shops for its customer and later collects several orders with one SEPA debit that names no shop; the
owner's mailbox has a mail per order. The plugin knows Klarna's side of it and contributes it to finance's extension
point `finance.LumpDebitSplitter` (`sdk/ports/finance/lumpdebits`): `plugins/klarna` (manifest
[`lifeholder.unit.yaml`](../../plugins/klarna/lifeholder.unit.yaml)), linked into the official image by
`cmd/lifeholder/units.gen.go`. The behaviour is [ARCHITECTURE §9.98](../ARCHITECTURE.md#998-klarna-lump-debits-split-by-the-orders-they-paid).

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `finance` |
| Provides | `finance.LumpDebitSplitter` (contribution, `sdk/ports/finance/lumpdebits`) |
| Activation | `always`; `LIFEHOLDER_DISABLE=klarna` leaves lump debits whole |
| Configuration, egress | none |
| Tables, ledger, tools, jobs | none: the plan kind `finance.klarna_split`, the receipt matching job that plans it, the review (`finance_review`'s `klarna_debits`) and the split are finance's |

## How it fits

- **The plugin** says which of the owner's bank bookings are Klarna's lump debits («Klarna Bank AB» with «Klarna» or
  «Purchase at Klarna») and which name their shop, turns the owner's Klarna mails into the orders' bank payments (full
  payments and payments in progress, not the Klarna balance), and finds the orders a debit paid: their mail days 5
  days before to 10 after it, the nearest days first, whole days before any subset, the sum exact to the cent.
- **finance** reads the owner's bookings (preselected by the splitter's counterparty pattern) and the owner's Klarna
  mails (mail's reader `mail.KlarnaMails`, 25 days before the first debit to 10 after the last), hands them to the
  splitter, plans the split of each debit its orders pay exactly (`finance.klarna_split`, approved in the app, never
  applied by itself), lists the rest in the review and applies the split. One splitter at most.
- **mail** still parses Klarna's mails (`internal/mail/klarna.go`, `ParseKlarna`): its reader is the published port
  `mail.KlarnaMails` until mail signals carry it (roadmap X6).

## Tests

`go test ./plugins/klarna/...`: `sdk/plugintest` (manifest against code, the contribution, egress, tools), the
bookings, the mails' orders and the matching, moved unchanged with their fixtures from finance (the same results),
and finance's planning fixture replayed through the splitter. finance's own tests run the planning, review and action
against a stand-in splitter (`internal/finance/klarna_test.go`).
