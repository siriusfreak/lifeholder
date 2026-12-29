# The Dutch pack (`nl`)

- Unit: `packs/nl` (`lifeholder.unit.yaml`: id `nl`, kind `pack`, version 0.1.0, country `NL`)
- Maintainers: see [§5](#5-maintainers)
- How a pack works: [pack guide](../units/pack-guide.md); every field and kind named here: [reference](../units/reference/README.md)
- Research behind every value: [docs/research/nl](../research/nl/README.md); NL-R's drafts that no kind reads yet:
  `packs/nl/drafts/`
- State as of 2026-12-28 (R2 wave 6, NL-0 finished: the proof pack of [roadmap §11](../roadmap.md#11-r3-the-netherlands)).
  Update this page with every change of coverage.

## 1. Scope

NL-0 proves that the pack seams of R2 carry a second country (ADR 0004 §2, §8): households resident in the
Netherlands get the Dutch deadline law and holidays, Dutch bank, merchant and fee data, the Dutch consumer-contract
law, Dutch task templates, case steps and emergency first steps, the prompt fragments and a glossary of Dutch terms,
and the BSN for redaction. The first Dutch profile, an expat employee with a fiscal partner, is NL-1's (tax) and
NL-1b's (payroll); household administration (allowances, health insurance, rent, dunning) is NL-2's.

Out of scope in NL-0: Dutch income tax (no tax system: every tax register answers `tax.not_applicable`, K10), Dutch
payslips, the NL-2 modules. Not advice: the pack's disclaimer `nl.disclaimer` (a liability note, in the pack's
text catalogue, `texts_i18n.go`) says so.

One country per installation (owner decision 2): the official image compiles `de` and `nl` and enables the country
of its households (owner decision 3). A German installation never enables `nl`; a Dutch household cannot be created
next to German ones without `LIFEHOLDER_MULTI_COUNTRY=1`.

Defaults for a Dutch household: region `NL` (the country is the one region), time zone `Europe/Amsterdam`, currency
`EUR`, locale `nl` (read as `en` until the Dutch interface reaches the coverage minimum), address format `nl`,
full-text search `nl` (Postgres `dutch`). Languages `[nl]`; legal terms stay Dutch in every interface locale.

## 2. Coverage per module

**Filled**: the pack supplies the module's country part. **Neutral**: the module runs on its country-neutral default
for a Dutch household. **Not applicable**: a German unit that answers nothing for a Dutch household.

| Module | Coverage | What, and where |
|---|---|---|
| region (deadlines, holidays) | Filled | `packs/nl/region`; holidays `data/holidays/NL.yaml`: the general holidays of art. 3 Atw, Good Friday, the days equated by decree 2026-2028 (Stcrt. 2025, 24713); art. 1, 2 and 4 Atw; `Served` = the date on the decision; `nl:bezwaar` six weeks from the day after (art. 6:7, 6:8 Awb) |
| finance | Filled | ING CSV (the sign in «Af Bij», `YYYYMMDD`, the labelled «Mededelingen»), ABN AMRO TAB (no header: columns by position, a bare account number made the ABNA IBAN, the `/TRTP/` and the labelled descriptions), Rabobank CSV (`data/finance/bank_csv.yaml`); ABN AMRO MT940 with `/TRTP/` in `:86:` (`data/finance/mt940.yaml`); CAMT.053 is core for every bank; Dutch category labels without tax tags, booking rules (Belastingdienst, toeslagen, SVB, salaris, huur, …); Enable Banking lists the household's country's banks. bunq: see §3 |
| merchants (finance, prices, subscriptions) | Filled | 48 Dutch chains, carriers of public transport, telecom, energy and health insurers, and the international services: `data/merchants/merchants.yaml` |
| subscriptions | Filled | the Wet van Dam (art. 6:236 sub j BW) and art. 7.2ab Telecommunicatiewet, the opzegging letter in Dutch, price-change hints: `regimes/contracts` |
| shipments | Filled, mail only | senders, Dutch tracking labels, the international carriers' formats and pages: `data/shipments/`; no carrier API |
| tasks | Filled | templates: health-insurance switch, filing by 1 May, WOZ objection, allowance check: `data/tasks/templates.yaml` |
| retention | Filled, minimal | `data/retention/rules.yaml`: identity and civil papers never, lease six months after the deposit, tax papers five years after the assessment (art. 16 AWR), invoices five years (art. 3:307 BW), receipts two years |
| cases | Filled | steps of accident, insurance claim, dispute, tax (the bezwaar from the latest aanslag) and move cases: `data/cases/` |
| emergency | Filled | first steps (hospital, death, accounts, emergency numbers): `data/emergency/steps.yaml` |
| fees | Filled | Dutch fee words: `data/fees/patterns.yaml` |
| prompts | Filled | the assistant's system prompt fragments (`data/prompts/agent.system.yaml`) and the glossary (`data/glossary.yaml`) |
| redaction | Filled | the BSN (eleven-test) as `social_security` and `tax_id`, Dutch labels of documents and phones, the national phone shape: `redact.go` |
| search | Filled | Dutch content language → Postgres `dutch` (core mapping, `sdk/index`) |
| mail, documents | Neutral | no Dutch senders, case references or payment facts yet |
| rent, dunning, utilities, permits, inventory | Neutral | no Dutch law yet (NL-2) |
| tax and the tax registers | Not applicable | `tax.not_applicable` until NL-1 |
| pension, health, taxunterhalt, taxworkroom, taxextras | Not applicable | German pack modules; not built in `core+nl` |
| web | Filled, minimal | «Система → Нидерланды» (`web/src/packs/nl`, shown while the server runs the pack): the household's country, region and zone, the disclaimer in the interface's language and in Dutch, what the pack covers and what not yet. No Dutch interface locale |

Legal values: every source in `packs/nl/data` is `verified: false` (owner decision 4: shown "to verify"); the pack's
test fails on a `verified: true`. A value becomes verified only with a reviewer other than its author (ADR 0004 §10,
[verification policy](../units/verification-policy.md)).

Tests: `packs/nl` (manifest = unit file, catalogue validation, enabling, selection, the redaction corpus),
`packs/nl/region` (the Atw vectors and the deadline days of 2025-2028), `packs/nl/regimes/contracts`, and in
`server` `TestNLCatalogues` (every catalogue through its consumer's full checks) and `TestNLProof` (the
`core+nl` profile end to end: ING, ABN AMRO TAB and Rabobank imports, the Dutch bank list, the bezwaar over Ascension and
an equated day, the Wet van Dam, Dutch search, `tax.not_applicable`); `internal/finance` `TestDutchStatements` (the
fixtures field by field, MT940 included); `web/src/packs/nl/NlPage.test.tsx`.

## 3. Known gaps

- **Bank formats.** bunq was not researched. ING's structured MT940 (`/CNTP/<account>/<BIC>/<name>/<city>/`,
  `/REMI/USTD//<text>/`) has compound fields the slash form does not split: such a file imports with `:86:` as the
  purpose. ABN AMRO's card lines (`BEA …`, `GEA …`) name no counterparty field: the merchant is read from the purpose.
  Every layout is `[V]` and its fixture synthetic (`packs/nl/testdata`); the column names of ING's newer exports
  (`Saldo na mutatie`, `Tag`) and the labels of «Mededelingen» are background knowledge.
- **PostNL** is not in the core's carrier list (`shipments.carrier`), so its mails and `3S` barcodes are not
  recognised.
- **Mail and documents:** no Dutch senders, no case references or payment facts read from Dutch letters, no appeal
  to-do from an aanslag (`tasks.appeals`); the case step reads the aanslag's date from the case.
- **Retention:** the twelve years for foreign assets or income (art. 16 (4) AWR) are not modelled: the engine has one
  period per rule.
- **Holidays:** King's Day on Saturday 26 April in years when the 27th is a Sunday, and 5 May as a day off in lustrum
  years, are not modelled (neither changes a working day or a deadline); the catalogue starts in 2014.
- **Interface:** the pack's own texts have `nl` (and `de`); the web has no `nl` locale (`web/src/i18n/locales.ts`). The
  web page carries a copy of the disclaimer (`web/src/packs/nl/i18n.ts`) until the manifest's disclaimer has an API
  (ADR 0004 §1, K8): an edit of `nl.disclaimer` is an edit of both.
- **Emergency binder:** the core's binder languages are ru, en and de; the Dutch texts are in the file but the binder
  does not print them yet.
- **Demo household:** `seed-demo` on an installation with `HOUSEHOLD_COUNTRY=NL` writes the Dutch demo household
  (`server/seed_demo_nl.go`): the first member's ING account (CSV) shared with the household, the second
  member's own ABN AMRO account (TAB), the provisional assessment in a tax case with its objection step, a gym
  contract of 2015 under the Wet van Dam, a to-do, and the task templates `aangifte_ib` and `zorgverzekering_switch`
  switched on. `TestSeedDemoNL` seeds it and boots the profile core+nl over it. A third member gets no records.

## 4. Yearly calendar

| When | What changes | Update |
|---|---|---|
| Third Tuesday of September (Prinsjesdag) | the Belastingplan: tax parameters of Y+1 | NL-1's `packs/nl/tax` |
| Around 12 November | health-insurance premiums of Y+1 | nothing in data; the `zorgverzekering_switch` template is due 15 December |
| Summer, for the next years | days equated with a holiday (art. 3 (3) Atw, a decree in the Staatscourant) | `data/holidays/NL.yaml`: one-off `on:` days with the decree as source; the last known day is 26 May 2028 |
| Early in Y+2 | final box 3 rates of year Y | NL-1 |
| 1 January and 1 July | statutory interest (art. 6:119 BW) | NL-2's dunning law |
| When the law changes | Wet van Dam, Telecommunicatiewet, rent law | `regimes/contracts`, NL-2's regimes |

## 5. Maintainers

| Area | Maintainer |
|---|---|
| The pack as a whole, its data and regimes | the project maintainer (`CODEOWNERS` of `packs/nl/`, `web/src/packs/nl/` and this page, once listed) |
| Legal values | the same; a second reviewer for every `verified: true` (verification policy) |
