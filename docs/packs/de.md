# The German pack (`de`)

- Unit: `packs/de` (`lifeholder.unit.yaml`: id `de`, kind `pack`, version 0.1.0, country `DE`)
- Maintainers: see [§5](#5-maintainers); they are the `CODEOWNERS` of `packs/de/`, `web/src/packs/de/` and this page
- How a pack works: [pack guide](../units/pack-guide.md); every field and kind named here: [reference](../units/reference/README.md)
- State as of 2026-12-27 (R2 wave 4). Update this page with every change of coverage.

## 1. Scope

Households resident in Germany: the sixteen Länder with their holidays and deadline law; German bank and merchant
data; the German law of the core registers (rent, consumer contracts, utilities, residence permits, contents
insurance); German income tax for employees (Anlage N, Vorsorge, capital income, the common deductions), German
payslips (DATEV layout), the German statutory pension and health insurance; German prompts' country fragments, the
glossary of German legal terms, and the German identifiers for redaction.

Out of scope: tax advice (the pages are self-help for the own household's return, §6 Nr. 2 StBerG, the pack's
disclaimer `tax.banner.short`); business income, trade tax and VAT; filing (the worksheet is typed into ELSTER by
the household); Russian-specific features, which are an optional `ru` add-on, not this pack (owner decision 14).

Defaults for a German household: region `DE-BE` (owner decision 7: every household that existed before packs is
Berlin), time zone `Europe/Berlin`, currency `EUR`, locale `de`, address format `de`, full-text search `de`.
Languages `[de]`; legal terms stay German in every interface locale.

## 2. Coverage per module

**Filled**: the pack supplies the module's country part. **Core, German**: the German content still lives in the
core module and moves into the pack in a later work package; a household of another country gets it today only where
noted. **Neutral**: nothing country-specific; the module works the same everywhere.

| Module | Coverage | What, and where |
|---|---|---|
| region (deadlines, holidays) | Filled | 16 Länder, `packs/de/region`; holidays `data/holidays/DE-*.yaml`; §193 BGB, §108 AO, §188 BGB, §122 AO (+4 days from 2025), one-month appeals |
| finance | Filled | nine bank CSV layouts, the DK MT940 dialect, German category labels and default tax tags, DK transaction codes and keyword rules: `data/finance/` |
| merchants (finance, subscriptions) | Filled | one catalogue of German merchants and institutions, subscription rules: `data/merchants/` |
| subscriptions | Filled | consumer-contract law (§309 Nr. 9 BGB, telecom rules), cancellation letters: `regimes/contracts` |
| shipments | Filled | tracking numbers, senders, labels, carrier links: `data/shipments/`; purchase warranty: `regimes/contracts` |
| mail | Filled | known senders and deterministic signals: `data/mail/`; forward headers and month names are core language data (`data/lang/de`) |
| documents | Filled | case references and payment facts read from documents: `data/documents/` |
| tasks | Filled | task templates, appeal and prepayment to-dos, task patterns: `data/tasks/`; the broadcasting levy check: `data/levies/` |
| retention | Filled | AO/BGB retention rules: `data/retention/` |
| cases | Filled | case steps and links: `data/cases/` |
| emergency | Filled | first steps of the emergency binder: `data/emergency/` |
| fees | Filled | fee patterns and instalments: `data/fees/` |
| rent | Filled | comparative rent, Berlin caps, statement deadline, deposit refund, letters: `regimes/rent` |
| utilities | Filled | switch deadlines, final bill, basic supply, MaLo ids: `regimes/utilities` |
| permits | Filled | AufenthG readiness, eAT parsing, days abroad: `regimes/permits`; statutes `data/legal/permits/`; the immigration office of Berlin only (`data/regions/DE-BE/`) |
| inventory | Filled | the contents-insurance (Hausrat) check: `regimes/inventory` |
| receivables | Filled | the Kaution's expected day (through the rent law) |
| prompts | Filled | country fragments of the LLM prompts (`data/prompts/`, eight tasks) and the glossary of German legal terms (`data/glossary.yaml`) |
| redaction | Filled | Steuer-ID and Versicherungsnummer with check digits, German labels, the national phone format: `redact.go` |
| social insurance | Filled | the average Zusatzbeitrag per year (`data/social_insurance/`), read by payroll, tax and health |
| tax (core) | Core, German | the German income tax as `taxsys.System` "DE", an adapter in `internal/tax` (phase A); parameters for 2025 and 2026 in `internal/tax/params*.go`; cases in `internal/tax/testdata/cases/` |
| taxpurchases, taxinsurance, taxtrips, taxbescheid | Core, German | German classification (purchase categories, GWG, Vorsorge types, travel allowances, the Bescheid check); served only for jurisdictions whose catalogue declares them (K10) |
| taxunterhalt, taxworkroom, taxextras | Core, German | German-only, tagged as pack modules by K10; logic in `internal/tax` |
| pension, health | Filled | German-only modules (DRV points, statutory insurers), pack modules since K10: `pension/`, `health/` (code since K12), web `web/src/packs/de/{pension,health}`; tables still in the core ledger |
| payroll | Core, German | the DATEV payslip and certificate parser as the German `payrollsys.Pack` (`internal/payroll/pack_de.go`) |
| invest | Core, German | the capital-tax ledger (KAP figures, `internal/invest`), read by tax as `investtax.Ledger` |
| dunning | Core, German | the German dunning law is still in `internal/dunning`; K9b moves it to `packs/de/regimes/dunning` |
| calendar | Core, German | workday classification for German tax; K10 makes it a German contribution |
| web | Filled | the German tax cards (Bescheid check and Einspruch draft, Steuerklassen simulator, the small checks): `web/src/packs/de/tax`; the pension and health pages: `web/src/packs/de/{pension,health}` |
| everything else | Neutral | |

Legal values: of the sources in `packs/de/data`, 5 are `verified: true` (some of Berlin's holidays and the
Zusatzbeitrag averages) and 61 `verified: false`; the values wave 3 moved from code ship unverified. The tax
parameters carry their own sources, none verified. Unverified values are shown with a "to verify" mark ([verification
policy](../units/verification-policy.md)).

## 3. Known gaps

- **The pack is not whole yet.** Tax, payroll, capital tax, dunning and the German-only modules are core code with
  German content (§2); the pack owns them only after phase B of ADR 0006, K9b and K10 (ADR 0004 §7 shows the
  target layout).
- **Letters** to third parties are German (the legal language), but their place still defaults to Berlin inside the
  German letters; the household address is not read there yet.
- **The disclaimer's text** lives in the web (`tax.banner.short`), not in the pack; it needs an API to move.
- **Immigration offices:** only Berlin's (`data/regions/DE-BE/permits.yaml`); another Land's office is a file next to
  it.
- **Not cut yet:** the utilities degree-day table (an estimate, not law), the German texts of the utilities switch
  steps, the German limitation (§§195, 199 BGB) of receivables' other kinds.
- **Parents abroad:** the remittance list and the Unterhalt case for parents abroad belong to the `ru` add-on (owner
  decision 14), which does not exist yet.
- **Interface:** the German UI locale is wave 4's I4; legal terms are German in every locale anyway.
- **Tax years:** parameters for 2025 and 2026 only.

## 4. Yearly calendar

When German law and data change, and what to update before households need it. Dates are the usual ones; check
each year.

| When | What changes | Update |
|---|---|---|
| By 1 November | average Zusatzbeitrag of the statutory health insurance (§242a Abs. 2 SGB V, Bundesanzeiger) | `data/social_insurance/health_insurance.yaml`: new entry for Y+1, provisional from the BMG's press release, final from the announcement |
| October to November | social-insurance contribution bases (Sozialversicherungs-Rechengrößenverordnung) | payroll and tax parameters of Y+1 |
| November to December | the BMF's wage-tax programme flow chart (Programmablaufplan) and parameter letters; the year's tax act (Grundfreibetrag, tariff zones, lump sums) | a new year in `internal/tax/params*.go` (later `packs/de/tax`), with tax cases for Y+1; from 1 December the engine raises `core:PARAMS_MISSING` for a household without them |
| December | holidays of Y+1 and later: one-off holidays decided by a Land | `data/holidays/DE-<Land>.yaml` |
| 1 January and 1 July | the base rate of §247 BGB (default interest), published by the Bundesbank | the dunning law's interest (in `internal/dunning` until K9b) |
| On a change of the Staatsvertrag | the broadcasting levy | `data/levies/rundfunkbeitrag.yaml` |
| When the law changes | consumer-contract, tenancy (Mietpreisbremse and Berlin's Verordnungen), energy and residence law | the regime under `regimes/` and its data under `data/legal/` |
| After each change | the German tax golden and the tax cases | `internal/tax/testdata/` |

## 5. Maintainers

| Area | Maintainer |
|---|---|
| The pack as a whole, its data and regimes | the project maintainer (`CODEOWNERS`) |
| Tax and payroll values | the same; a second reviewer for every `verified: true` (verification policy) |

ADR 0004 §10 marks a pack without an active maintainer for a year "unmaintained" in its manifest and in the
interface; neither the manifest field nor the mark exists yet. To help maintain the pack, open a pull request against `packs/de/`; the checklist is in the
[pack guide](../units/pack-guide.md#13-checklist-for-a-pack-pull-request).
