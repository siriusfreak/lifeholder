# ADR 0007: Payroll parsers per pack and generic payslip figures

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0002 (vocabularies), 0004 (packs), 0006 (tax facts), 0011 (rollback)

## Context

- The payroll module has a reusable **resolver** (copies, corrections, year-to-date chains, certificates covering
  months, salary matching: `internal/payroll/wages.go:107-1140`, `salary*.go`, `reparse.go`) and a German **parser**
  for DATEV payslips and the annual wage-tax certificate (`internal/payroll/parse.go:24-897`, parser version 7).
- The tables are German-shaped: `payslips` and `wage_certificates` have columns `lohnsteuer`, `soli`,
  `kirchensteuer`, `kv`, `pv`, `rv`, `av`, `bav`, `tax_class`, `faktor` and certificate lines as columns, and
  `parser IN ('datev','llm')` (`migrations/20261120100000_payroll_payslips.sql:7-91,35,70`).
- Code switches on the stored parser value: `ParserDATEV Parser = "datev"` (`internal/payroll/payroll.go:208`), used
  in `wages.go:271,859,989` and `reparse.go:150,207`. Rewriting the stored value would make the previous release
  misread every German payslip.
- `WageSummary` in the published port is a German wage-tax certificate (`internal/payroll/port/port.go:57-99`). Six
  consumers read German fields through it: health (`internal/health/service.go:91,172`), pension
  (`internal/pension/module.go:28-30`), permits (`internal/permits/module.go:29`), invest RSU
  (`internal/invest/rsu.go`, `equitybasis.go`), reports (`internal/reports/service.go:45-122`), forecast and budget
  (`internal/forecast/service.go:144`, `internal/budget/check.go:107`).
- The statutory health-insurance surcharge parameters exist three times (`internal/payroll/voluntary.go:13-30`,
  `internal/tax/params_payroll.go:33-56`, `internal/health/params.go:7-28`).
- The Netherlands has several payroll engines with different layouts, one combined wage tax, a wage-tax credit that
  only one payer may apply, holiday pay reserves and the 30 % ruling allowance.

## Decision

### 1. Interfaces

```go
package payrollsys // internal/platform/payrollsys in R2; published only when generic

type Pack interface {
	Jurisdiction() string
	Parsers() []Parser
	LLMSchemas(locale string) (payslip, certificate json.RawMessage) // today payroll/extract.go; i18n.Locale once ADR 0009 lands
	Plausible(p Payslip) []string                                     // today wages.go:44-90
	Summarize(year int, slips []Payslip, certs []Certificate) Figures // the line mapping of wages.go:653-946
	FigureSpecs() []FigureSpec                                        // labels, units, groups ("tax", "social", "pension", "other")
}

type Parser interface {
	ID() string                                       // vocabulary key of payslips.parser: "datev" (legacy), "nl:nmbrs"
	Version() int                                     // a bump re-parses (reparse.go)
	Detect(text, docType string) Kind                 // payslip | certificate | none (parse.go:26-62)
	ParsePayslip(text string) (Payslip, error)
	ParseCertificate(text string) (Certificate, error)
}

type Payslip struct {
	Employer             string
	Period               time.Time // first day of the month
	Currency, Kind       string    // Kind: regular | correction | supplement
	IssuedOn             *time.Time
	Gross, Net           decimal.Decimal
	TaxableGross         *decimal.Decimal
	WithheldTax          *decimal.Decimal // DE: Lohnsteuer + Soli + Kirchensteuer; NL: loonheffing; nil: none printed
	SocialContrib        *decimal.Decimal // DE: kv + pv + rv + av
	Payout, OneOff       *decimal.Decimal
	Equity               *decimal.Decimal // with EquityKind, EquitySold, EquityFree
	YTDTaxableGross      *decimal.Decimal
	VacationTaken        *decimal.Decimal
	Benefits             []Benefit
	Figures              map[string]decimal.Decimal // "de:lohnsteuer", "de:soli", "de:kv", … | "nl:zvw", "nl:ruling_allowance"
	Attrs                map[string]string          // "de:tax_class": "3", "de:faktor": "0.950" | "nl:lhk": "yes"
}

type Certificate struct { // Lohnsteuerbescheinigung, jaaropgaaf
	Employer, EmployerTaxNo string
	Year                    int
	PeriodFrom, PeriodTo    *time.Time
	Gross                   decimal.Decimal
	WithheldTax, SocialContrib *decimal.Decimal
	Figures                 map[string]decimal.Decimal // DE: the lines, "de:lstb.4" … "de:lstb.28"
	Attrs                   map[string]string
	// Currency, IssuedOn, Corrected
}

type Figures struct { // one person's year at one employer, as the pack sums it
	Gross, TaxableGross, WithheldTax, SocialContrib, Payout decimal.Decimal
	Values map[string]decimal.Decimal // the pack's totals: "de:lohnsteuer", "de:lstb.22a", "de:rv_employer_estimate"
}
```

Parser ids are vocabulary keys (ADR 0002). The German parser keeps the stored key `datev`, registered by the German
pack; new parsers use namespaced keys (`nl:nmbrs`). The core keeps `llm` and `manual`. `payrollsys.Validate` checks a
pack's declarations (ids, figure keys in its namespace, specs).

Optional amounts are pointers: "not printed" and "printed as zero" differ for the resolver and the checks (a one-off
of zero is not a bonus month). The ADR's first sketch had `OneOff, Equity decimal.Decimal`; the fields the resolver
reads besides (`IssuedOn`, the equity details, the year-to-date taxable gross, the vacation counter) are generic and
joined the struct, so a German reading converts to the generic shape and back without loss.

`Summarize` gets the sources the resolver chose: the counting certificates for the months they cover and the payslips
of the months no certificate covers, each payslip's `TaxableGross` as the resolver used it (printed, or derived from its
neighbours' year-to-date totals). The per-month data of the summary (the months grid, RV by month) and the bAV
subsidy check, which reads covered months too, stay with the resolver until the social-insurance checks get their pack
side.

### 2. Schema: expand, dual-write, contract

As built in migration `20270204030000_payroll_figures.sql` (core ledger: payslips is a core table):

```sql
ALTER TABLE payslips
    ADD COLUMN withheld_tax   numeric(15, 2),   -- the sum of three numeric(14,2) columns always fits
    ADD COLUMN social_contrib numeric(15, 2),
    ADD COLUMN figures        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(figures) = 'object'),
    ADD COLUMN attrs          jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(attrs) = 'object'),
    DROP CONSTRAINT payslips_parser_check,
    ADD CONSTRAINT payslips_parser_check CHECK (parser ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');
ALTER TABLE wage_certificates
    ADD COLUMN figures jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(figures) = 'object'),
    DROP CONSTRAINT wage_certificates_parser_check,
    ADD CONSTRAINT wage_certificates_parser_check CHECK (parser ~ '^([a-z]{2}:)?[a-z][a-z0-9_]{0,39}$');

-- payroll_payslip_de_figures(payslips): jsonb_strip_nulls(jsonb_build_object('de:lohnsteuer', lohnsteuer,
--   'de:soli', soli, 'de:kirchensteuer', kirchensteuer, 'de:kv', kv, 'de:pv', pv, 'de:rv', rv, 'de:av', av,
--   'de:bav', bav, 'de:bav_employer', bav_employer, 'de:ytd_lohnsteuer', ytd_lohnsteuer));
-- payroll_payslip_de_attrs: 'de:tax_class', 'de:faktor' as text; payroll_payslip_de_withheld_tax and
-- _social_contrib: the sums, NULL when none of the parts is printed;
-- payroll_certificate_de_figures(wage_certificates): every line column as 'de:lstb.<line>' (4 … 28; line 3 is gross).

-- backfill of every row (all are German); FORCE RLS lifted and the touch trigger off for the statement (ADR 0011).
-- Stored parser values are NOT changed.
ALTER TABLE payslips NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payslips DISABLE TRIGGER payslips_touch;
UPDATE payslips p SET figures = payroll_payslip_de_figures(p), attrs = payroll_payslip_de_attrs(p),
       withheld_tax = payroll_payslip_de_withheld_tax(p), social_contrib = payroll_payslip_de_social_contrib(p)
 WHERE p.figures = '{}' AND p.attrs = '{}' AND p.withheld_tax IS NULL AND p.social_contrib IS NULL;
ALTER TABLE payslips ENABLE TRIGGER payslips_touch;
ALTER TABLE payslips FORCE ROW LEVEL SECURITY;
-- the same for wage_certificates

-- triggers payslips_de_figures and wage_certificates_de_figures: a row written in the old shape (INSERT that sets
-- none of the new columns; UPDATE that changes a German column and none of the new ones) gets its figures from
-- the functions above.
```

- **Expand release:** the German parser writes both the old columns and `figures`/`attrs`/`withheld_tax`/
  `social_contrib`, from the values as the columns hold them (amounts at cents), so they equal what the SQL functions
  compute from the row; the owner's fix and every re-parse write them too. The previous release ignores the new
  columns and keeps reading the old ones, so a rollback is safe; the rows it writes after a rollback (and plain
  INSERTs of the German columns, such as the demo seeder's certificates) get their figures from the triggers, so the
  figures equal the columns on every row whoever wrote it.
- **Readers move one per change:** reports, forecast and budget to the generic fields; invest RSU to the generic
  equity fields; health, pension and the permits readiness check (German pack code) to German figures through German
  accessors (`de.Lohnsteuer(ws)`), so they never branch per country. Until then the module reads the German columns;
  its wage summary already takes its totals from `Summarize` through German accessors over `Figures`.
- **Contract (later release, a rollback boundary):** the German parser stops writing the old columns, and the
  triggers and functions go with them. The columns stay nullable (`wage_certificates.lohnsteuer` loses its NOT NULL
  there); dropping them is a separate cleanup once no reader is left. No compatibility view: it would be the schema's
  first view and would need `security_invoker` to keep RLS semantics.
- **Contract as built (T10).** `20270204230400_payroll_figures_contract.sql` drops the two triggers and the seven
  functions and makes `wage_certificates.lohnsteuer` nullable, after the preflight (`20270204230100`) found every row's
  figures equal to its columns. `upsertPayslip`, `upsertCertificate` and `fixPayslip` write `figures`, `attrs` and the
  totals only; `payslipColumns` and `certificateColumns` read the German values from `figures`/`attrs`, so the Go types
  and every reader are unchanged. The old columns keep what older rows had; `figures_parity.sql` compares only rows
  that still have one.
- Every rehearsal of these steps compares, row by row, the old columns with the figures.

### 3. One home for German social-insurance parameters

The three copies of the health-insurance surcharge parameters become one German pack catalogue entry, read by
payroll, tax and health.

As built (T5): the average Zusatzbeitrag (§242a SGB V) is the entry `kv.zusatz_average` of
`packs/de/data/social_insurance/health_insurance.yaml`, a dated table in the catalogue shape of ADR 0004 §3 (one
entry per calendar year with `valid_from`, `valid_to`, `rate`, `status` and `source`), decoded and validated
when its package loads. Payroll's split of a joint KV/PV line takes the year's value from 2025 on, the first year
of the PV rate it pairs it with (an earlier payslip keeps 2025's split, as before; a year after the table takes its
latest), the tax payroll parameters take it for the years their base rates hold (2025, 2026; the tax golden is
unchanged), and health's year table takes it for each of its rows. The general KV and PV rates and the
contribution ceilings stay where they are; they are not the surcharge. The readers are German code that moves into
the pack (health and the tax system, ADR 0004 §6-7; payroll's German pack, §1 here); until it does, they import
the catalogue's package directly, and the pack registry's loader (K4) takes the file over.

### 4. The published port stays unpublished until it is generic

`WageSummary` gains generic fields (gross, taxable gross, withheld tax, social contributions, payout, months covered)
and `Figures`. Only after every consumer reads those is `payroll/port` published in the SDK (ADR 0001 §8); a plugin
depending on today's shape would freeze German fields into the public API.

As built (T5):

- `WageSummary.TaxableGross`, `GrossPay` (gross before the pension deferral), `WithheldTax`, `SocialContrib` (what
  the employee bore), `PensionDeferral`, `Payout`, `MonthsCovered()` and `Figures` (the pack's `Summarize`
  totals); `KVContribution` gains `TaxableGross` and the payslip's `Figures`. The pack fills the generic amounts
  with its country's meaning: for DE, taxes include the church tax of lines 13 and 14, the social contributions
  leave out a Firmenzahler's tax-free subsidy of lines 24a and 24c, the deferral is the Entgeltumwandlung, so
  `GrossPay = WithheldTax + SocialContrib + PensionDeferral + net`. These are summary-level meanings and differ on
  purpose from the document-level `Payslip.WithheldTax`/`Certificate.SocialContrib` of §1 (lines 4 to 7; 23a, 23b,
  25 to 27, as printed).
- German accessors in `internal/payroll/port/de` read the figures by key (`de.RV(w)`, `de.KV(c)`,
  `de.KVEmployerFree(w)`); another pack's values read zero there.
- Moved: reports (generic amounts), health, pension and the permits readiness check (German accessors). Forecast,
  budget and invest's RSU/ESPP lots already read only generic fields (`SalaryMatch`, `EquityVest`); their docs say
  so. An archtest rule (`internal/archtest/payroll_readers_test.go`) keeps the moved modules off the German fields.
  Still on them: the tax module through `cmd/lifeholder/adapters_tax.go`, and payroll's own API views.

### 5. The Netherlands (NL-1b)

Parser profiles for two or three payroll engines `[V]` and the annual statement (jaaropgaaf), an NL LLM schema,
checks for the wage-tax credit applied at two payers, the 8 % holiday allowance, tax-free travel and home-office
allowances against the workday register, and the 30 %/27 % ruling allowance with its five-year term.

## Consequences

- A country's payroll is a parser set plus figure specs; the resolver, re-parse and matching logic are shared.
- German consumers keep exact values; generic consumers stop depending on German field names.
- Payslip storage is temporarily duplicated (columns and figures) for German rows.

## Alternatives considered

- **Rewriting `datev` to a namespaced id in the expand step.** Breaks the previous release, which branches on the
  literal (`wages.go:271`, `reparse.go:150,207`).
- **Tables per country.** Every consumer would branch per table.
- **An entity-attribute-value table.** Loses types and makes the year-to-date chain queries slow.
- **Dropping the German columns at once.** No rollback, and a large rewrite for no gain in R3.
