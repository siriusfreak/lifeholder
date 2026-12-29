# Plugin `amex`: American Express statements

The American Express «Aktivität» download as a statement format of finance: `plugins/amex` (manifest
[`lifeholder.unit.yaml`](../../plugins/amex/lifeholder.unit.yaml), layout
[`statement.yaml`](../../plugins/amex/statement.yaml)), linked into the official image by
`cmd/lifeholder/units.gen.go`.

| | |
|---|---|
| Kind, version | plugin, 1.0.0 (MIT) |
| Requires | `finance` |
| Provides | `finance.StatementFormat` (contribution, `sdk/ports/finance/statements`) |
| Activation | `always`; `LIFEHOLDER_DISABLE=amex` leaves the format out (such a file is then an unknown format) |
| Configuration, egress, tables, tools, jobs | none |

## How it fits

- The layout is data in the schema of the packs' statement profiles (catalogue kind `finance.bank_csv`; the fields are
  explained in `packs/de/data/finance/bank_csv.yaml`), moved unchanged from the German pack, where it was the entry
  `amex`: the German and the English header, «,» and «;», the XLSX twin, purchases listed positive, slash dates DD/MM
  in the German layout, the card's last digits as the account key (`amex:<digits>`, each supplementary card's too),
  the three-column download told by its file name.
- finance's CSV and spreadsheet readers parse it after the pack's profiles (`finance.UseStatementFormats`), create a
  card account and pair its settlements as before. No finish step.

## Tests

`go test ./plugins/amex/...`: `sdk/plugintest`, and the fixtures read with `statements.ReadStatement` (finance's
readers with only this format): the synthetic German download gives the statement digest finance's German catalogue
golden recorded while the layout was the pack's. finance's tests read the layout from this folder.
