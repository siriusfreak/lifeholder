# Bank export formats and 1 January values

Research notes of NL-R (2026-12-25) for NL-0 (bank CSV profiles in YAML, the `/TRTP/` MT940 dialect as a small Go
parser, ADR 0004 §2) and NL-1 (1 January values per account, ADR 0006 §5). Evidence legend: [README.md](README.md).
The CSV profile draft is `packs/nl/data/finance/csv_profiles.yaml`.

**Status: partly closed, `[V]` on purpose.** No bank publishes its retail CSV layout as a specification that could
be read here, and NL-R has no real export files (and must not use any). The layouts below come from the banks' own
corporate format descriptions where they exist and otherwise from open-source parsers and accounting-software help
pages. NL-0 must confirm each profile against a **synthetic** file built from the published layout or donated by a
volunteer with the data replaced, never against a real statement in the repository.

## 1. What each bank exports

| Bank | Formats for private customers | Notes | Evidence |
|---|---|---|---|
| ING | CSV (comma or semicolon), MT940 | The structured MT940 below is ING's corporate layout; whether Mijn ING (retail) uses the same `:86:` layout is not confirmed. | secondary |
| ABN AMRO | TXT/TAB, MT940, CAMT.053, PDF, XLS | TAB file without a header; up to 18 months back (research map). | secondary |
| Rabobank | CSV, CAMT.053; **MT940 ended on 15 November 2026** | Rabobank's own download page lists "MT940 (available until 15/11/2026)"; CAMT.053 replaces it; CSV goes back at most 15 months (accounting-software help, quoting Rabobank). | secondary (vendor) |
| ASN Bank (ex-SNS, RegioBank) | CAMT.053 (format description published), CSV | ASN and RegioBank publish a CAMT.053 description (<https://www.asnbank.nl/downloads/formaatbeschrijving-camt053.html>). | secondary |
| bunq | CSV | Not researched. `[V]` | — |

Consequence for NL-0: CAMT.053 is the one format every large Dutch bank offers, and lifeholder's CAMT reader is
generic ISO 20022; it should be the documented first choice. MT940 matters for ING and ABN AMRO and for history
files; Rabobank MT940 only for files downloaded before 15 November 2026.

## 2. CSV and TAB layouts

### ING (CSV)

Columns, in this order (Snelstart import tool for ING files, open source; ING business-banking guides quoted by
accounting tools; `secondary`):

`Datum`, `Naam / Omschrijving`, `Rekening`, `Tegenrekening`, `Code`, `Af Bij`, `Bedrag (EUR)`, `Mutatiesoort`,
`Mededelingen`

- Date `YYYYMMDD`; amount positive with a decimal comma; the sign is in `Af Bij` (`Af` = debit, `Bij` = credit).
- Newer exports reportedly add `Saldo na mutatie` and `Tag` and let the user pick comma or semicolon as the
  separator; neither is confirmed by a source read here. `[V]`
- `Code` is a two-letter ING transaction type (for example `GT` online banking, `BA` card payment, `IC` direct debit;
  background knowledge `[V]`).

### ABN AMRO (TXT/TAB)

Tab-separated, **no header row**, eight columns (open-source parser `abn-amro-statement-parser`, file `tsvparser.py`;
`secondary`):

`accountNumber`, `mutationcode` (currency, e.g. `EUR`), `transactiondate` (`YYYYMMDD`), `startsaldo`, `endsaldo`,
`valuedate` (`YYYYMMDD`), `amount` (signed, decimal comma), `description`

- The XLS export has the same columns with `valuedate` in fourth place.
- The description has two styles:
  - **slash-coded SEPA** (the `/TRTP/` dialect): `/TRTP/SEPA Incasso algemeen doorlopend/CSID/<creditor id>/NAME/<name>/MARF/<mandate>/REMI/<text>/IBAN/<iban>/BIC/<bic>/EREF/<end-to-end id>`;
  - **fixed-width text** in 32-character columns, e.g. `SEPA iDEAL` / `IBAN: ...  BIC: ...` / `Naam: ...` /
    `Omschrijving: ...` / `Kenmerk: ...`; card payments start with `BEA` (payment) or `GEA` (cash withdrawal)
    (background knowledge for BEA/GEA `[V]`).
- The same transaction can carry a different description depending on when it was downloaded (parser notes); a
  de-duplication key must not include the description.

### Rabobank (CSV)

Comma-separated, every field quoted, header row, date `YYYY-MM-DD` (a forum post on Rabobank exports, `secondary`).
Column list from background knowledge, **to confirm** `[V]`:

`IBAN/BBAN`, `Munt`, `BIC`, `Volgnr`, `Datum`, `Rentedatum`, `Bedrag`, `Saldo na trn`, `Tegenrekening IBAN/BBAN`,
`Naam tegenpartij`, `Naam uiteindelijke partij`, `Naam initiërende partij`, `BIC tegenpartij`, `Code`, `Batch ID`,
`Transactiereferentie`, `Machtigingskenmerk`, `Incassant ID`, `Betalingskenmerk`, `Omschrijving-1`,
`Omschrijving-2`, `Omschrijving-3`, `Reden retour`, `Oorspr bedrag`, `Oorspr munt`, `Koers`

- `Bedrag` signed with an explicit `+` or `-` and a decimal comma (background knowledge `[V]`).

## 3. MT940 `:86:` dialects

### ING structured MT940 (Version 4)

ING, "Format Description Structured MT940 & MT942 (Version 4) Strategic", v6.0 of 1 August 2023
(<https://assets.ing.com/m/4dac40a51dd3ec00/original/ING-Format-Description-Structured-MT940-MT942-1.pdf>, read
2026-12-25, `official` for ING's corporate channel):

- `:61:` value date `YYMMDD`, entry date `MMDD`, `C`/`D` mark, amount with a decimal comma.
- `:86:` up to 6 × 65 characters, only the first line starts with the tag; code words in a **fixed order**:
  `/RTRN/` return reason, `/CREF/` client reference, `/EREF/` end-to-end id, `/PREF/` batch id, `/IREF/` instruction
  id, `/MARF/` mandate reference, `/CSID/` creditor id, `/CNTP/` counterparty `<account>/<BIC>/<name>/<city>/`,
  `/REMI/` remittance `<code>/<issuer>/<text>/`, `/PURP/` purpose, `/ULTC/` and `/ULTD/` ultimate creditor and
  debtor, `/EXCH/` exchange rate, `/CHGS/` charges.
- Remittance: Dutch structured `/REMI/STRD/CUR/<payment reference>/`, ISO structured `/REMI/STRD/ISO/<reference>/`,
  unstructured `/REMI/USTD//<text>/`.
- Rules: a code word only when it has data; empty subfields leave a slash; subfields may contain slashes except in
  `CNTP` and the names of `ULTC`/`ULTD`; on lines 2-6 a leading `:` or `-` is replaced by a space; a trailing `+`
  marks truncated data; more than 390 characters are cut from the end; new code words may appear.
- Example in the document: `:86:/EREF/DOC2012NR033//CNTP/GB84NWBK56004538490927/NWBKGB2LXXX/<name>/London//REMI/USTD/Invoice nr.3424 ...`
  (a sample from the specification; NL-0 should write its own synthetic vector).

### ABN AMRO MT940: the `/TRTP/` dialect

The same slash-coded keys as the TAB description (`/TRTP/`, `/CSID/`, `/NAME/`, `/MARF/`, `/REMI/`, `/IBAN/`, `/BIC/`,
`/EREF/`), upper case in MT940 (parser README, `secondary`). `TRTP` carries the transaction type in words
(`SEPA OVERBOEKING`, `SEPA Incasso algemeen doorlopend`, `iDEAL`, ...). Order is not guaranteed. No official ABN AMRO
format description was read. `[V]`

### Rabobank MT940

Not researched beyond its end date (15 November 2026). `[V]` only if a user brings old files.

## 4. Annual statements and the 1 January value (box 3)

**Partly closed.** What the tax office expects:

- Box 3 uses the value on **1 January** of the tax year; foreign currency at the 1 January exchange rate; shares
  listed on Euronext Amsterdam at the closing value of the official price list, "on 1 January 2026 that is the
  closing value over 2025"; other assets at market value; cash at home on 1 January also counts (Belastingdienst,
  Fiscale informatie 2026, "Bezittingen en schulden box 3",
  <https://www.belastingdienst.nl/wps/wcm/connect/fisin/fisin2026/bezittingen_en_schulden_box_3_>, read 2026-12-25,
  `official`).
- The Belastingdienst pre-fills bank balances in the return from data the banks send (research map §1.9; the
  pre-filled values are visible only to the person in Mijn Belastingdienst).

What the banks state (`secondary`, vendor pages and search snippets, 2026-12-25):

| Institution | Document | 1 January value? | When |
|---|---|---|---|
| Rabobank | "Financieel Jaaroverzicht" (payment and savings accounts, credit cards, mortgage) | balances on **1 January and 31 December of the previous year**, plus interest | by post by 1 March |
| Rabobank | "Jaaroverzicht beleggingsportefeuille" | total value on 1 January of the previous year and on 31 December | — |
| ABN AMRO | "Financieel Jaaroverzicht" | balances for box 3 (book balance; interest booked a few days into January is not in it) | by 1 February |
| ING | "Jaaroverzicht" | not confirmed `[V]` | — |
| Brokers (DEGIRO, Saxo, IBKR, Meesman, ...) | annual or tax overviews | not researched `[V]` | — |

For the pack (ADR 0006 §5, NL-1 scope "1 January values per account"):

- The statement of year Y−1 gives the **31 December Y−1** balance, which is the 1 January Y value for bank accounts.
  For securities the tax office's own rule (closing value of 31 December) makes the two dates the same.
- The ABN AMRO note matters for reconciliation: a statement's book balance may differ from the transaction ledger's
  balance by interest credited after 1 January with value date 31 December. `[V]` how the pre-filled value treats it.
- An "annual statement" source should therefore carry `{account, date: Y-01-01, value, origin: statement}` and win
  over a balance computed from the ledger, as NL-1's scope already says.

## 5. Sources read

| Source | URL | Read | Evidence |
|---|---|---|---|
| ING structured MT940/MT942 v4, v6.0 2023 | <https://assets.ing.com/m/4dac40a51dd3ec00/original/ING-Format-Description-Structured-MT940-MT942-1.pdf> | 2026-12-25 | official (vendor) |
| abn-amro-statement-parser (tsvparser.py, README) | <https://github.com/denilsonsa/abn-amro-statement-parser> | 2026-12-25 | secondary |
| Snelstart import, ING module | <https://hackage-content.haskell.org/package/snelstart-import-1.1.0/docs/src/SnelstartImport.ING.html> | 2026-12-25 | secondary |
| Nmbrs accounting help, Rabobank export files | <https://support.accounting.nmbrs.com/en/bank/bank-export-formats/rabobank-export-files> | 2026-12-25 | secondary |
| Rabobank, Financieel jaaroverzicht ontvangen | <https://www.rabobank.nl/particulieren/service/financiele-overzichten/financieel-jaaroverzicht-ontvangen> | 2026-12-25 (snippet) | secondary (vendor) |
| ABN AMRO, Veelgestelde vragen Financieel Jaaroverzicht | <https://www.abnamro.nl/nl/prive/betalen/financieel-jaaroverzicht/veelgestelde-vragen.html> | 2026-12-25 (snippet) | secondary (vendor) |
| Fiscale informatie 2026, Bezittingen en schulden box 3 | <https://www.belastingdienst.nl/wps/wcm/connect/fisin/fisin2026/bezittingen_en_schulden_box_3_> | 2026-12-25 | official |
