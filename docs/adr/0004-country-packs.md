# ADR 0004: Country packs, catalogues, regimes and per-household selection

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0001 (units), 0002 (vocabularies), 0005 (region), 0006 (tax), 0007 (payroll), 0009 (locales)

## Context

German law and German data are spread across the code base. Whole modules make sense only in Germany (tax and its
seven satellites, payroll's DATEV parser, pension, health, the broadcasting levy check); generic modules embed German
logic (rent and dunning checks, consumer-contract notice periods, energy-switch rules, residence-permit readiness, the
contents-insurance check, the capital-income tax ledger in invest); and generic modules carry German data (bank CSV
profiles, merchant directories in four places, category trees with German tax tags, wordlists, task templates,
retention rules, prompts that say "a two-person household in Germany", `internal/agent/prompt.go:70,93`).

Households have no country, region, time zone, currency or locale
(`migrations/20261120000100_platform_households_users.sql:4-9`); the time zone is an installation-wide setting with a
German default (`cmd/lifeholder/app.go:181`) and literals elsewhere (`internal/calendar/holidays.go:6`,
`internal/pipelines/module.go:60`, `internal/agent/schedules.go:23`, `web/src/ui/kit/dates.ts:11`). Deadline
arithmetic implements Berlin's calendar only (ADR 0005).

The Netherlands is the next country. Its first user profile is an expat employee: box 1 wages and credits, box 3
savings and investments, fiscal-partner allocation, awareness of the 30 % ruling. NL differs structurally from DE
(three boxes, credits with phase-outs, no splitting, free allocation of shared items between fiscal partners,
deadline-only holidays, appeal terms that run from the date on the decision).

## Decision

### 1. What a pack is

A pack is a unit (ADR 0001) that bundles everything one country contributes: a legal calendar per region, data
catalogues, implementations of contribution points that core modules declare, and pack-owned modules.

```go
package pack // sdk/pack

type Pack interface {
	Manifest() Manifest
	Contribute(r *Registrar) error
}

type Manifest struct {
	ID        string         // "de", "nl": also the namespace of its values ("de:R010", "nl:zorgkosten")
	Country   string         // ISO 3166-1 alpha-2
	Version   string         // code version; catalogues carry their own data versions
	Regions   []Region       // ISO 3166-2 (DE-BE, DE-BY, ...); NL has one region, "NL"
	Defaults  Defaults       // region, time zone, currency, locale, address format, FTS language
	Languages []language.Tag // primary first: DE [de], NL [nl], BE [nl fr de]; drives wordlists, FTS, prompts
	LegalTerms language.Tag  // legal terms stay in this language in every UI locale (glossary explains them)
	Disclaimer i18n.Key      // shown on every page that gives legal or tax advice for this country (§10)
	Requires  []plugin.Requirement
}

type Registrar struct{ /* filled by the host */ }

func (r *Registrar) Region(code string, c region.Calendar, d region.DeadlineRules) // ADR 0005
func (r *Registrar) Catalogs(fsys fs.FS)                                            // data/**/*.yaml (§3)
func (r *Registrar) TaxSystem(s taxsys.System)                                     // ADR 0006
func (r *Registrar) Payroll(p payrollsys.Pack)                                     // ADR 0007
func (r *Registrar) CapitalTax(l investtax.Ledger)                                 // ADR 0006 §6
func (r *Registrar) Regime(key regimes.Key, impl any)                              // §5
func (r *Registrar) Recognizer(c llm.Class, rec llm.Recognizer)                    // ADR 0002 §5
func (r *Registrar) Prompts(f ...prompts.Fragment)                                  // per task and locale
func (r *Registrar) Module(d plugin.Def)                                            // pack-owned modules (§6)
```

Lookups always go through the household:

```go
// Get returns the contribution of the caller's household's pack. false is a normal state: the household's
// country has no enabled pack, or the pack does not implement T. Every consumer has a country-neutral default.
func Get[T any](ctx context.Context, r Resolver, sc scope.Scope) (T, bool)
```

Country-neutral defaults: weekends only as non-working days and no deemed-receipt rule; EU-wide consumer rules (14-day
withdrawal); no tax system ("tax is not available for your country"); the core category tree; English prompts without
a country fragment. That is what the `core` profile (no packs) runs on.

**As built in K4 (wave 2).** `internal/platform/pack` (the `sdk/pack` of the sketch until F7):

- `Pack` and `Manifest` as above, with `Region{Code, Name}` for the manifest's regions (sorted, the default region among
  them) and `Defaults{Region, TimeZone, Currency, Locale, AddressFormat, FTSLanguage}`; `Languages` and `LegalTerms` are
  canonical language codes, `Disclaimer` a text key (`tax.banner.short` for DE until K8 moves the text into the pack).
  `Requires` waits for the plugin manifest (F7). `Manifest.Check` validates; `pack.Register` (from the pack's `init`)
  panics on a bad manifest or a second pack with the same id. A pack's id is its country in lower case, so two packs
  never share a country.
- `Registrar` has `Region(code, calendar, rules)` for every manifest region, `Catalogs(fs.FS)` and the generic
  `Provide[T](r, v)`: one value per type, nil refused. The typed points (`TaxSystem`, `Payroll`, `CapitalTax`, `Regime`,
  `Recognizer`, `Prompts`, `Module`) are one-line wrappers over it that the work packages bringing those interfaces add
  (T6 `CapitalTax` first). Misuse is collected and stops `Enable`, naming the pack.
- `pack.Enable(ids, opts)` runs each pack's `Contribute` (a panic is an error), checks that every manifest region got a
  calendar, loads the default zone and every region's zone (`Manifest.Check`, which runs in the pack's `init`, checks
  names only: an initialiser may run before `time/tzdata`), loads every `*.yaml` of its catalogue folders with the
  declared kinds (§3), then registers the regions with
  the region port and enables exactly those countries there (`region.Enable`): `region.Default()` is the only enabled
  pack's default region, and a household of another country resolves to the neutral region. A failure enables nothing.
  The returned `Set` answers `IDs`, `Pack`, `ForCountry`, `Only`, `Defaults` (the only pack's, else neutral: UTC) and
  `Languages` (identity's `PackLanguages`).
- `Get[T](ctx, r, sc)` and `GetOr[T](..., neutral)` over a `pack.Resolver`; `Set.Household(country, logger)` is the
  resolver over the identity settings (a household without a country, or whose settings cannot be read, gets the only
  enabled pack; a country without an enabled pack gets none, logged once). A nil resolver answers `false`.
- `packs/de` is the German pack's skeleton: `pack.go` (manifest, `Contribute`: the data folder and the sixteen Länder),
  `lifeholder.unit.yaml` (kept equal to the Go manifest by `pack_test.go` until F7 generates it), `region/` (the German
  region of ADR 0005, moved from `internal/platform/region/de`), `data/` (a Go package embedding the catalogue folders;
  `holidays/DE-*.yaml`, the K1 JSON files as YAML, decoding to the same values). `internal/platform/region/de` stays as a
  deprecated alias for its importers (frist and calendar until K5, nine modules' region tests); its `init` registers the
  same regions, which `region.Register` accepts as identical.
- Import rules of §6 are `internal/archtest/packs_imports_test.go`; the alias is its only core exception.

**As built in K8 (wave 3).** Prompt fragments and the glossary are pack catalogues, not typed contributions:

- `internal/platform/prompts` declares the kinds `prompts` (`packs/<id>/data/prompts/<task>.yaml`: one file per task,
  entries keyed by slot with a text per locale code, or `enum.<field>` with a schema enum's values) and `glossary`
  (`packs/<id>/data/glossary.yaml`: the terms in the pack's legal language, each explained per locale). The pack's
  catalogue loader validates them at `Enable`; `prompts.Of(*pack.Enabled)` compiles a pack's book once and
  `prompts.Check(set)` refuses at the start (root request) two files of one task, two glossaries, a glossary in another
  language than `Manifest.LegalTerms`, and a fragment of a registered base that names a slot the base lacks or misses
  one of its locales (`prompts.CheckBook`; a file of a task no linked module registers is left alone).
- A module registers each LLM task's country-neutral base prompt (`prompts.Register(prompts.Base{Task, Text, Slots,
  Vars, Schema})`): its text per locale code with `{{slot}}` and `{{var}}` placeholders, the neutral text of every slot
  a pack may fill, and optionally the task's JSON schema whose descriptions name slots. `Base.Render(household, locale,
  vars)` fills them and names the version, the base's hash and, when the pack has fragments of the task, theirs
  (`3f2a9c1b+de.77ab01c2`); `Rendered.Context` carries it to `llm.Call.Prompt`.
- Lookups go through the household: `prompts.For(ctx, sc)` asks the resolver the root installs (`prompts.Use(
  prompts.NewResolver(packs, settings))`: the household's country and content languages from identity, its pack from
  the pack resolver). Without a resolver a household reads `prompts.Default()`: no country, no pack, the content
  languages every household had before it could set its own. The household sentence's country is rendered from the
  country code (`Household.Place`), never written in a prompt; `internal/archtest/prompts_country_test.go` checks
  that no core prompt literal names a country, a nationality or a statute.
- Recognisers are registered by pack id from the pack's `init` (`llm.RegisterPack`, ADR 0002 §5 as built), not through
  `Registrar.Recognizer`.
- The tax pages' disclaimer text (`Manifest.Disclaimer`) is still the web's: it needs an API to reach the web (deferred).

### 2. The acceptance gate: the second-country walk

An interface enters the core only when Germany (as implemented) and the Netherlands both fill it without stubs.
Austria and Belgium are used as a third-country sanity check. Every seam gets a verdict: **A** abstract in the core,
**D** core engine with pack data, **P** pack-owned code. A new pack interface is reviewed against this table, and the
table is extended in the same change.

| Seam | DE (today) | NL | Verdict |
|---|---|---|---|
| Holidays | Berlin list, twice (`internal/tasks/port/frist/frist.go:43-66`, `internal/calendar/holidays.go`) | national list; days that count for deadlines but are not days off | **A** region calendar with a holiday purpose (ADR 0005) |
| Deadline roll, month arithmetic | §193 BGB / §108 AO / §188 BGB | Algemene termijnenwet incl. the two-working-day minimum | **A** `DeadlineRules` |
| When a decision counts as served | §122 AO: +4 days from 2025 (`frist.go:95`) | the date on the decision | **A** `Served(issued, channel)`; AT/BE need the channel |
| Appeal terms | one month after notification (`frist.go:107`) | six weeks from the day after the date on the decision | **A** `Appeal(kind, issued, channel)` with pack appeal kinds |
| Time zone, currency, address | installation env, EUR | Europe/Amsterdam, EUR, `1234 AB` postcodes | **A** household settings |
| Tariff and credits | §32a zones, splitting, solidarity surcharge, church tax | three boxes, credits with phase-outs and a tax/premium split | **P** inside the pack's tax system |
| Who is assessed together | two members = married (`internal/tax/compute.go:293`) | fiscal partners, part-year choice, qualifying cohabitants | **A** tax units separate from the household (ADR 0006) |
| Variants of a return | joint vs separate (`compute.go:261-284`) | allocation vector of shared items | **A** variants with an opaque choice; semantics **P** |
| Deduction catalogue | 22 categories with form numbers | zorgkosten, giften, alimony, public-transport deduction, own home | **D** core stores `category`, `form_ref`; pack validates |
| Commute, home office | km-based; per-day lump sum | public-transport table; employer allowance checks | **P** tax; **A** the workday register |
| Capital income | KAP lines from the invest ledger | box 3 on 1 January balances; dividend-tax credit | **A** facts by date; **P** capital-tax ledger |
| Parameters per year | Go tables with source and "verified" | provisional, then final a year later (box 3 rates) | **A** parameter state + re-evaluation; values **P** |
| Filing worksheet | form numbers per Anlage | screens of the online return + "check the pre-filled data" | **A** worksheet with a free-text reference |
| Notices, prepayments | assessment notice, quarterly prepayments | (provisional) assessment, monthly instalments, possibly refunds | **A** notice register, signed instalments; **P** parsers |
| Payslips | DATEV layout, German columns | several payroll engines, combined wage tax | **A** resolver on generic figures; **P** parsers (ADR 0007) |
| Health insurance, pension | statutory insurers, pension points | yearly policy switch, state pension residence years | **P** pack-owned modules |
| Residence permits | AufenthG readiness, eAT parser | IND permits | **A** document expiry and trips abroad (home = household country); **P** readiness |
| Rent | comparative rent, Berlin caps (`internal/rent/params.go:19-190`) | points system, segment caps, service-charge deadline 1 July | **A** lease register; **P** `rent.Law` (§5) |
| Dunning | default interest, fee caps, court dunning | 14-day letter, statutory collection-cost scale | **A** claim and letter engine; **P** `dunning.Law` |
| Consumer contracts | §309 Nr. 9 BGB, telecom rules (`internal/subscriptions/terms.go:16-60`) | indefinite after the first term, one month notice | **D** contract-rule table + generic deadline computation |
| Energy contracts | dated legal table (`internal/utilities/legal.go:4-39`), MaLo ids | final bill in six weeks, EAN ids | **D** table + **P** meter-id validator |
| Retention | AO/BGB table (`internal/retention/rules.go:21-54`) | 5/12-year reassessment horizons | **D** rule table + pack predicates |
| Warranty, withdrawal | two years; EU 14 days | "reasonable lifespan"; EU 14 days | **D** EU default in core, warranty as pack data |
| Household levy | broadcasting levy double-payment check (`internal/tasks/rundfunk.go`) | none (AT has one) | **D** generic levies check over pack data |
| Bank formats | DK MT940 `:86:`, German CSV profiles | ING, ABN AMRO, Rabobank, bunq CSV; `/TRTP/` MT940 | **D** CSV profiles in YAML; MT940 dialects as small Go parsers |
| Merchants, institutions | four directories | Dutch chains and banks | **D** one merchant catalogue with per-consumer attributes |
| Wordlists, classifiers, prompts | German, English, Russian regexes; German prompt text | Dutch | **D** per pack and language |
| PII recognisers | tax id, social security number, ID card, +49 (`internal/platform/llm/redact.go:20-38`) | BSN (one number for tax and social security), +31 | **D/P** recognisers per existing class |
| Allowances (toeslagen) | — | new domain | **P** NL module (`nltoeslagen`) |

What the walk rejected: a generic tariff structure, a generic commute deduction, a generic "assessment type" enum
(NL allocates continuous shares, AT splits one credit, BE moves income with a quotient), a single pack language (BE has
three), a generic insurance-deductibility model. Two interface details exist only because of the third country:
`Languages()` is a list, and `Served` takes a delivery channel.

### 3. Data catalogues

Lists and simple dated tables are data: embedded YAML under `packs/<id>/data/<kind>/*.yaml`, decoded into a Go type the
*consuming* core module declares, validated at startup (a broken file stops the binary naming file and entry) and in
the pack's tests, versioned per file.

```yaml
# packs/nl/data/contract_rules/consumer.yaml
catalog: contract_rules     # schema id, declared by the subscriptions module
schema: 1
version: 2026-12-24         # bump on any edit; recorded on the findings and decisions that used it
entries:
  - key: consumer.default
    valid_from: 2011-12-01
    after_initial: indefinite
    max_notice_after_initial: {months: 1}
    status: final           # proposal | provisional | final
    source: {label: "art. 6:236 sub j BW", url: "https://wetten.overheid.nl/", verified: false, checked: 2026-12-24}
```

- `Source{Label, URL, Verified, Checked}` generalises the tax parameter source type (`internal/tax/params.go:21-33`).
  `status` is independent of `verified`: "provisional" is the law's state, "verified" is our checking.
- **Tax parameter families stay typed Go** inside each pack's tax package: the compute code reads them field by field
  and tests pin them. Everything else (holiday one-offs, merchants, CSV profiles, category trees, tax tags, wordlists,
  carrier senders, retention, contract rules, consumer law, task templates, case steps, levies, emergency steps,
  glossary, prompt fragments) is YAML or Markdown.
- **Language data is not country data.** Some wordlists and recognisers belong to a language, not a country: mail
  forward headers and month names (`internal/mail/forward.go:34-46,147-158`), and the Russian labels of the
  identity-document and tax-number recognisers (`internal/platform/llm/redact.go:444,528-532`). They live in core per-language catalogues `data/lang/<tag>/` and
  are active for the household's content languages (ADR 0009 §1). A German household with Russian-speaking members
  keeps them without a "Russian pack".
- As built in K8: `data/lang/<tag>/redact.yaml` (kind `redaction`) is the first core language catalogue, embedded by
  the Go package `github.com/siriusfreak/lifeholder/data/lang` and read by `internal/platform/llm` at its start; the Russian redaction words
  moved there from `redact.go`. Since F10b the SDK reads no file of the core: `data/lang` hands its redaction files to
  `sdk/llm` (`RegisterLanguages`) when it loads, and the mail module hands its month names of every language to the
  workday rule kit (`sdk/ports/mail/workday.UseMonthNames`).
- **Overrides** exist only for kinds users already customise (merchants, institutions, senders, keyword rules), never
  for legal tables. Finance's merchant user layer (`finance_merchants`) becomes the first client:

```sql
CREATE TABLE catalog_overrides (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    catalog      text NOT NULL CHECK (catalog ~ '^[a-z][a-z0-9_.]{1,60}$'),
    entry_key    text NOT NULL CHECK (length(entry_key) BETWEEN 1 AND 120),
    op           text NOT NULL CHECK (op IN ('add', 'patch', 'hide')),
    value        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(value) = 'object'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id, catalog, entry_key, owner_id)
);
SELECT lh_enable_rls('catalog_overrides');
```

- **One merchant catalogue** replaces the four directories (`internal/finance/merchant.go:29-130`,
  `receiptalias.go:31-60`, `internal/subscriptions/identity.go` with `detect.go:570-581`, `internal/prices/shop.go`).
  The reason prices kept its own list (`shop.go:9-15`) survives as attributes per consumer, not as copies:
  `{key, names, match, kind, category, attrs: {prices: {chain: true}, subscriptions: {category: telecom}}}`.

**As built in K4 (wave 2).** `internal/platform/catalog`:

- The envelope is `Header{Catalog, Schema, Version, Source}` (a file-level source for every entry without its own);
  every entry embeds `Entry{Key, ValidFrom, ValidTo, Status, Source}` inline. A consuming module declares
  `catalog.Kind[D, *D]{ID, Schema, RequireSource, UniqueKeys, Overridable, Check}` with its document type (`File[E, *E]`
  for a file without header fields of its own) and registers it with `catalog.Declare` from its package; the region port
  declares `holidays` (`region.HolidaysKind`, `RequireSource`, `UniqueKeys`).
- Decoding is strict YAML (`go.yaml.in/yaml/v3`, unknown fields and duplicate keys refused, one document per file;
  JSON reads the same). The common checks: kind and schema as declared, `version` a day, keys
  `[a-z0-9][a-z0-9_.-]{0,119}`, a key repeated only with validity ranges that do not overlap (`UniqueKeys`: never),
  `valid_from` ≤ `valid_to`, `status` one of the three, every source with a label and a verified one with a URL and a
  `checked` day. `Registry.Load(fsys, prefix)` reads a folder at any depth, finds each file's kind by its `catalog`
  field and reports every problem, each naming the file and the entry; a file of a kind no linked module declares, and a
  `.yml` or `.json` file, are errors too. `catalog.Docs(set, kind)` hands a consumer its typed documents.
- `region.Source` is `catalog.Source`, and the holiday catalogue is the first kind on the loader.
- `catalog_overrides` is `migrations/20270204090000_platform_catalog_overrides.sql` as above, plus the `updated_at`
  trigger and the app and backup grants. `catalog.Store` (`List`, `Put` replacing the member's own override of the key,
  `Delete`) refuses a catalogue whose kind is not `Overridable` (`ErrNotOverridable`); `catalog.Apply` merges the
  household's overrides, then the caller's private ones (each by its last change), with `add` (adds or replaces the
  key's entries), `patch` (a JSON merge patch under the files' field names) and `hide`; an override that does not decode
  is returned as skipped and changes nothing. Finance's merchant layer becomes its first client in K6. The store
  bounds a value's JSON to 8 KiB (`MaxOverrideValue`, final review of wave 2): every member's catalogue reads the
  household's overrides, and the column has no bound of its own.

**As built in K6 (wave 3): the finance side.** Seven tables of Go became the German pack's data,
`packs/de/data/finance/` and `packs/de/data/merchants/`, and the code reads them unchanged in behaviour: the
golden tests of finance, prices and subscriptions (`testdata/german_*.golden.json`, over every name of the former
tables) were recorded from the Go tables before they moved, and every answer and every parsed statement fixture is
the same, as is each consumer's own suite.

- **Kinds in the ports.** The kinds are declared in `internal/finance/port` (`merchants`, `bank_csv`,
  `mt940_dialects`, `finance_categories`, `booking_rules`) and `internal/subscriptions/port`
  (`subscription_rules`), not in the modules: a pack and its tests may import ports only (§6), so `packs/de`'s own
  catalogue validation decodes every file into its consumer's type (§9), and prices and subscriptions read the
  merchant catalogue through finance's port. A port checks what a file says on its own (shapes, the schema's closed
  lists, regular expressions compile); the module checks, when the catalogues are installed, what refers to its own
  data (category keys, account kinds, the named finish step of a statement profile, the subscription categories).
  The kinds of K7-K9 should follow the same rule, or `packs/de`'s tests cannot load their files.
- **One merchant catalogue** (`merchants/merchants.yaml`, 152 companies): an entry per company with a section per
  consumer, `finance` (category, upper-case match tokens), `receipts` (alias spellings; `group` keeps the key
  learnt aliases are stored under), `institution` (words, account kind, card issuer, SEPA creditor ids: the former
  `kinds.go` and `pairsignals.go`), `prices` (what a chain sells, patterns, the service names that mark a receipt
  line) and `subscriptions` (patterns, the stored brand key, exact names, phrases that are not the brand, platform
  name). Each consumer tries its entries in order; finance and institution go by the file's order, receipts, prices
  and subscriptions by `precedence` lists in the file, which keep the order each table had: the four orders disagree
  on unrelated companies (Audible before Amazon in subscriptions, the other way round in finance), and a text that
  names both would otherwise change its answer. The patterns of the four former tables are kept as they were, not
  unified: unifying them changes answers and is a reviewed data change of its own.
- **Statement profiles** (`finance/bank_csv.yaml`): the nine CSV layouts (DKB, DKB legacy, ING, N26, Sparkasse,
  Commerzbank, American Express with two separators and its XLSX twin, PayPal) as data: header signatures, columns
  by logical name, day layouts as `DD.MM.YYYY`, booked and pending statuses, rows to skip, the balance line of the
  preamble, and `finish`, a step in Go that the data names (`paypal`). **MT940** reads the statement lines of any
  bank; the DK dialect (`finance/mt940.yaml`: the `?NN` subfields of `:86:`, the SEPA keywords, `BLZ/Konto` in
  `:25:`) is data for the one small parser; without a dialect `:86:` is the purpose and `:25:` an IBAN.
- **Category tree and tax tags:** the tree (keys, parents, kinds, English and Russian names, with the stories
  run's three) stays the core's; `finance/categories.yaml` names each category in the pack's legal language (the
  German names) and gives the default tax tags; a pack may add a category with its kind and names. Without a pack
  the label is the English name and no category has a tag. The legacy tax tags themselves stay finance's values
  (F5: unprefixed is legacy German).
- **Booking rules** (`finance/booking_rules.yaml`): the DK business transaction codes (153/154 salary, 083 cash, 805
  fees), the keyword rules and the union-fee rule; **subscription rules** (`merchants/subscription_rules.yaml`):
  the category patterns, the tax hints (Vorsorge, Werbungskosten 20 %) and the statutory health insurers.
- **The installation's, not the household's.** Every reader of these tables (merchant normalisation, the
  importers, the hard rules, shop and brand lookups) is a function without a household, called from code outside
  the work package; one country per installation (owner decision 2). So each module holds the installation's
  catalogue (`finance.UseCatalogs`, `prices.UseCatalogs`, `subscriptions.UseCatalogs`: an atomic value the
  composition root installs right after `pack.Startup`, like `UseVocabulary`), and the household lookup through
  `pack.Get` comes with per-household selection (K11). A household whose country has no enabled pack reads the
  installation's catalogues, not the neutral ones, until then.
- **Country data, not language data.** What moved is country data: directories, bank layouts, codes, public
  bodies' wordings, unions, insurers, tax tags. The normalisation word lists that read texts in a language
  (legal forms, card-processor prefixes, «Ihr Einkauf bei», payment words, generic and noise words, umlaut
  folding) stay core until they become `data/lang/<tag>` catalogues; the payment processors and intermediaries
  (PayPal, Klarna, Stripe, …) stay core too, because stored keys name them (`via:paypal`).
- **Not done:** finance's merchant user layer (`finance_merchants`) is not yet a client of `catalog_overrides`
  and no K6 kind is `Overridable`: its readers sit outside the work package and moving the rows needs a
  migration (no K6 ledger block).

**As built in K7 (wave 3): documents, mail, tasks and the rest.**

- **Kinds**, each declared by its consuming module next to the code that reads it: `mail.senders`, `mail.freemail`,
  `mail.patterns` (`internal/mail/rules.go`); `documents.case_refs`, `documents.patterns` (`references.go`);
  `tasks.templates`, `tasks.appeals`, `tasks.prepayments`, `tasks.patterns` and `levies` (`internal/tasks`);
  `retention.rules`; `cases.steps`, `cases.links`; `emergency.steps`; `fees.patterns`, `fees.instalments`;
  `shipments.numbers`, `shipments.senders`, `shipments.labels`, `shipments.links`. The German files are
  `packs/de/data/{mail,documents,tasks,levies,retention,cases,emergency,fees,shipments}/`. Wordlists are the previous
  regular expressions, copied exactly; a pattern may name a shared fragment as `{{key}}`, and each reader checks the
  capturing groups it reads, so a data edit cannot shift a group. Legal tables (appeals, prepayments, levies,
  retention rules, emergency steps, links, instalment surcharges) require a source; every moved value ships
  `verified: false` with the day it was last checked.
- **Engine and data.** The engines stay core and take the law as data: the retention engine keeps its order and its
  conditions (Kontenklärung, deposit, notice, reservation), the case steps their due rules (days, months, limitation
  years, the region's appeal against a tax notice), the documents sync its appeal and prepayment to-dos, the template
  pack its recurrence. The core's own data is what is not a country's: the chores every household has (smoke alarms,
  descaling, bike service; a pack's template of the same key replaces one in place), the international freemail
  providers, the English and Russian recurrence words (the UI languages `action_required` is written in), the EUR
  thresholds of fee detection.
- **Binding.** The readers take no household (their call sites are pure functions in files other work packages own),
  so each module's `UseCatalogs(*catalog.Set) error` binds the installation's pack's set once at the start: the
  composition root's `bindCatalogs` after `pack.Startup` (serve, `verify`, the tests' `TestMain`), the only enabled
  pack's set, none without a pack or with several. This is one country per installation (owner decision 2), as
  `Me.packs`; stage C1 (K11) turns the binding into lookups through the household's pack. Unbound, every reader runs
  on its country-neutral default: no known senders, carrier formats, case references, appeal, prepayment or levy
  checks, retention rules, case steps or first steps; the SQL preselections of German letters return nothing without
  a query; a promotion goes to the LLM instead of being taken for a newsletter.
- **Language data** (`data/lang/<tag>/mail/`, package `github.com/siriusfreak/lifeholder/data/lang`): forward markers and subject prefixes,
  the forwarded block's header names, month names, and the freemail providers a language's speakers use (`ru`). It is
  core, embedded and loaded with the mail package (a broken file stops the binary). The scope-free readers use every
  language, as before; the loader keeps them per language, so a household's content languages can narrow them once the
  readers get the household. The named-date grammar of the payables and Klarna readers is the English and German one
  over those languages' month names.
- **Links** are a kind per consumer (`cases.links`: the statutes on gesetze-im-internet.de; `shipments.links`: the
  carriers' tracking pages with `{number}`), each entry's source the page; a step or a carrier names its link by key.
- **Levies** (§6): the broadcasting levy check is the household levy check over the pack's `levies`
  (`internal/tasks/levies.go`); a template names the levy it checks. The job kinds `tasks.rundfunk_check*`, the
  API's `rundfunk` field and the dedupe key `tpl.rundfunk_double:<year>` keep their names.
- **Pack tests.** K7's kinds are declared in the consuming modules, not in their ports: their checks read the
  modules' own lists (the patterns each reader uses, the case kinds, the binder languages, the carriers), and the
  ports were not K7's files. `packs/de`'s test binary may link ports but no module (§6), so its `TestMain` declares a
  stand-in for every kind no linked package declares (a kind declared in a port it imports, as K6's, decodes into its
  own type there): the envelope and the entries' common fields are validated there; each kind's own checks run in its
  module's tests, which read the pack's folder from disk (never by import), and in `cmd/lifeholder`, whose `TestMain`
  enables the pack with every kind linked. Moving these kinds into their ports, so that §9's typed decode also runs
  in the pack's own tests, is left for later.
- **Left for later:** German words in files K7 does not own (`internal/mail/{parse,klarna,purchases,dunning,
  subsignals_promo,workdays*}.go`, `internal/documents/versions.go`, the emergency binder's hard-coded emergency
  numbers in `binder.go`); the carrier ids stay the `shipments.carrier` column's values (X2); `mail.senders` is not
  overridable until a reader applies `catalog_overrides`; English-only core wordlists as a better neutral default for
  the deterministic readers (NL-0).

### 4. Selection: per installation first, per household always

**Household settings** (core ledger, expand; no data written by SQL, so the core migration contains no country
literal):

```sql
ALTER TABLE households
    ADD COLUMN country        char(2) CHECK (country ~ '^[A-Z]{2}$'),
    ADD COLUMN region         text    CHECK (region ~ '^[A-Z]{2}(-[A-Z0-9]{1,3})?$'),
    ADD COLUMN timezone       text    CHECK (length(timezone) BETWEEN 1 AND 64),
    ADD COLUMN currency       char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    ADD COLUMN locale_default text    CHECK (locale_default ~ '^[a-z]{2,3}(-[A-Z]{2})?$'),
    ADD COLUMN address        jsonb   NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(address) = 'object');
```

- At startup identity fills empty columns, once per household and logged. It enumerates households through the
  platform fan-out and writes each in the scope of one of its members (members may update their household under RLS,
  `migrations/20261120000100_platform_households_users.sql:36-37`), so no extra grant to the system role is needed.
  Values: `HOUSEHOLD_COUNTRY` and `HOUSEHOLD_REGION`
  if set, otherwise the default of the only enabled pack (for German installations: country `DE`, region `DE-BE`,
  which is what today's calendar implements); `HOUSEHOLD_TZ` if set, otherwise the pack's zone; the installation
  locale; the postcode from `SHIPMENTS_RECIPIENT_PLZ` (`app.go:485`) into `address`. Because the fill repeats on every
  start, a household created by an older release after a rollback is filled at the next upgrade.
- `NOT NULL` on `country` and `timezone` is a contract step one release later (ADR 0011). *As built (T10):*
  `20270204230300_identity_household_settings_contract.sql`, after the preflight found every household filled. Identity
  writes both when it creates a household: `Seed` the installation's country, zone and postal code (the first-run setup
  replaces them), `CreateHousehold` the installation's zone when none is given.
- A settings port in `identity/port` (`Settings(ctx, sc) (Household, error)`) is cached like the subject-to-scope
  cache (30 s, `app.go:260`) and invalidated by `identity.household_updated` (`internal/identity/module.go:42-45`).
  `UpdateHousehold` gains the fields for members with the owner role. `Me` gains `enabled_modules` and `packs`.
- `address` replaces the installation-wide letter place (`internal/subscriptions/letter.go:85-86`,
  `internal/rent/letters.go:74-75`, `internal/dunning/reply.go:63`) and the carrier recipient postcode.
- As built in K2 (`migrations/20270204000000_identity_household_settings.sql`, `internal/identity/settings.go`):
  - **Defaults.** `identity.LoadDefaults` reads `HOUSEHOLD_COUNTRY`, `HOUSEHOLD_REGION`, `HOUSEHOLD_TZ` and
    `SHIPMENTS_RECIPIENT_PLZ` over the built-in German defaults (`DE`, `DE-BE`, `Europe/Berlin`, `EUR`, `en`); before
    the pack registry they stand in for "the default of the only enabled pack". A region alone names its country;
    another country without a region is its own region (`NL`). The installation locale is the default UI language.
  - **Reads never see an empty setting.** A household whose columns are still empty (one created after the start, or
    without members) reads the defaults through the port and `GetMe`. The port is `port.Settings` with
    `Settings(ctx, sc) (port.Household, error)`. It is cached per household for 30 s and dropped by the writing
    process when it publishes `identity.household_updated` (payload `{settings: changed}`, next to
    `{history_start: …}`). `Service.EventHandler` drops it on the event too, for a dispatcher that wires it.
  - **The postcode goes in only at a household's first fill** (while its country is empty), so an address the owner
    cleared stays clear at the next start.
  - **A failed fill does not stop the start:** it is logged, the household reads the defaults the fill would have
    written, and the next start tries again. A write keeps a stored zone this binary's zone database cannot load (a
    newer release's could) unless the owner changes the zone.
  - **Owner role.** Only a member with the owner role changes these settings (`403 forbidden`; sending the current
    value is no change); `history_start` stays either member's. It is the service's rule, not a trigger: the
    `households_update` policy is unchanged. A changed country needs a region within it.
  - **`Me.enabled_modules`** are the modules the server was built with (`identity.BuiltUnits`, sorted) and
    **`Me.packs`** is `["de"]` until F4 and K4 replace them with the enabled set.

**Stage C2, per installation (R2 default).** `LIFEHOLDER_PACKS` lists the packs whose units are built and whose
ledgers run. Unset, it means the countries of the existing households (an existing German installation gets `de`), or
the country chosen in the first-run setup form on a fresh install (the compiled packs plus "no country pack"). A
household whose country has no enabled pack runs on the country-neutral defaults, and syshealth warns. Two enabled
packs at once require stage C1, or the explicit experimental flag `LIFEHOLDER_MULTI_COUNTRY=1`.

Two start-up cases need explicit rules:

- **The first upgrade.** Pack ledgers run before identity's Go fill (they run with the migrations), so on the first
  start of this release every `households.country` is still empty. Rule: **existing households with an empty
  country count as `DE`**. Every installation that existed before packs is German by construction. Without this rule
  an image that compiles `de` and `nl` could not decide which ledger to run.
- **A fresh install.** Packs are enabled only at startup. The setup form stores the household's country and restarts
  the process (the binary re-executes itself under the same arguments). The next start runs that pack's ledger and
  builds its units. Units are never added to a running component graph.

**As built in K4 (wave 2).** `pack.LoadConfig` reads `LIFEHOLDER_PACKS` (ids separated by commas or spaces, `none` alone
for no pack; a malformed value stops the start) and `LIFEHOLDER_MULTI_COUNTRY` (`1`/`0`). `pack.Select(cfg,
households, newHousehold)`: the listed packs (each must be compiled in, else the start stops listing the compiled
ones); otherwise the distinct countries of the households (`pack.HouseholdCountries`, through the system role, right
after the core migrations), an empty one counting as `DE` (`pack.LegacyCountry`); with no household yet, the country
the first household will get (`HOUSEHOLD_COUNTRY`, else identity's built-in default, until H5's setup form). A country
without a compiled pack enables nothing and is reported as unserved. Two packs without the flag stop the start, naming
both and the two ways out. `pack.Startup` does all of it and logs the choice (`packs enabled`, and a warning for
household countries without an enabled pack). Every entry point that builds modules calls it (K4's root requests to
F4: serve, `verify`, `seed-demo`) before it loads `HOUSEHOLD_TZ`, whose default becomes `Set.Defaults().TimeZone`; the
root fills `Me.packs` from `Set.ForCountry` of the household's country and identity's `PackLanguages` from
`Set.Languages`. The official image
compiles `de` only until NL-0 (owner decision 3: `de` and `nl` then), and the enabled set for every existing
installation is `de`.

**As built in H5b (wave 4, the first-run setup).** The marker is `households.setup`
(`20270204190000_identity_household_setup.sql`, expand): NULL asks nobody, `pending` waits for the choice, `pack`
and `none` are the owner's answer. Identity's seeding writes `pending` only on the first household it inserts into
an empty `households` table, and only when the composition root offers the setup (`identity.WithSetup`, `Offer`:
the operator set none of `LIFEHOLDER_PACKS`, `HOUSEHOLD_COUNTRY`, `HOUSEHOLD_REGION`, and the process is no demo);
so every household from before the setup, every household `lifeholder household create` writes and a restored
dump stay NULL and never see the form. `GetSetup` tells the web whether the caller's household is pending and
whether the caller chooses (the owner role; never an agent), and the compiled packs with their defaults;
`CompleteSetup` writes the chosen pack's country, region, zone and currency (with no pack: the country, zone and
currency the owner gives, the country as its own region) and `pack` or `none` in one transaction of the owner's
scope, once. A choice the next start could not run with is refused while other households exist (an operator's
`household create` before the owner chose): no country pack would turn their pack off, and a second pack needs
`LIFEHOLDER_MULTI_COUNTRY=1` (`SetupConfig.MultiCountry`). The next start reads it: the household's country chooses its pack as every start does (`Select`
from the households), and `none` (`identity.NoPackChosen`) stands for `LIFEHOLDER_PACKS=none` while that is unset,
so a German household can run without the German pack. When the next start enables other packs than the running
process, the service calls the root's restart hook (`SetupConfig.Restart`): the root drains and shuts down as on
SIGTERM, then re-executes its binary under the same arguments and environment. Without the hook the form says
that the operator restarts the server. The web (`web/src/app/SetupGate.tsx`) replaces the shell with the form for
the choosing owner only, and keeps the shell on every failure (an older server has no such call); after a restart
it waits until `GetMe.packs` names the chosen set after the server was down once, or 20 s later (the old process
answers while it drains, with the chosen set already when no running pack serves the chosen country), then reloads.
Data the first start wrote under the default pack (its ledger's tables) stays when the owner chooses another.

**Stage C1, per household (additive, because every lookup already takes a household).** A unit is enabled for a
household when it is built, its pack (if any) is the household's country pack, and its household gate (if any)
agrees. The gate sits at existing hooks:

| Layer | Hook | Behaviour |
|---|---|---|
| Connect RPC (Public) | `rpc.Config.Authorize` (`internal/platform/rpc/server.go:29-30,85`), unset today | a disabled unit's package answers `module_disabled` (404) |
| REST | `module.Set.Mount` (`internal/platform/module/module.go:232-247`) wraps each module's routes | same |
| Events | `events.Dispatcher` (`internal/platform/events/dispatch.go:53-64`) | skips handlers of units disabled for `Event.HouseholdID` |
| Jobs | River middleware next to `ScopeMiddleware` (`internal/platform/jobs/middleware.go:29`); fan-out (`jobs/fanout.go:32-44`) | cancels scoped jobs of disabled units; fan-out filters households |
| Agent tools | `agenttools.Tool.Build(scope)` (`internal/platform/agenttools/agenttools.go:22-28`) | the per-scope registry leaves disabled units' tools out |
| Pipelines | system rules (`internal/pipelines/seeds.go:30-33`) | seeded per household for enabled units only |
| Web | `GetMe.enabled_modules` | navigation and `ModuleGate` (ADR 0001 §10) |

The test of C1 is a **leak test**: a DE household and an NL household in one database; every RPC procedure, tool, job
kind and event handler of a DE unit is unreachable for the NL household.

### 5. Regimes: core registers, pack law

Where a core module is a register with country law inside, the law becomes a pack contribution that the module asks
for; a nil regime means "this pack does not cover it", and the register works without legal checks. The cut follows
files that already separate the law (`legal.go`, `params.go`, `letters.go`, `check.go`).

```go
package rent // internal/rent: the module declares its law interface; packs implement it
type Law interface {
	LeaseSchema() json.RawMessage                                                  // pack attributes on rent_leases.attrs
	CheckIncrease(l Lease, p IncreaseProposal, d region.DeadlineRules) []Finding   // DE §558/§557a/§557b; NL segment caps
	StatementDeadline(period Period) civil.Date                                    // DE §556 (3): +12 months; NL 1 July next year
	DepositRefund(end civil.Date, deductions bool) civil.Date                      // DE review period; NL 14/30 days
	Letters(locale i18n.Locale) []LetterTemplate
}

package dunning // internal/dunning
type Law interface {
	Stages() []Stage                                                // ordered ladder (DE reminder…enforcement; NL 14-dagenbrief…)
	Parse(text string) (Letter, bool)                               // wordlists and patterns (DE: parse.go)
	Check(c Claim, letters []Letter, d region.DeadlineRules) []Finding // limitation, default interest, cost caps
	Reply(kind ReplyKind, c Claim, locale i18n.Locale) (Letter, error)
}
```

The same shape applies to `subscriptions.ContractLaw` (notice periods, renewal, letters: `terms.go`, `cancellation.go`,
`letter.go`), `utilities.Law` (switch deadlines, final-bill terms, meter-id validation: `legal.go`, MaLo in
`switches_svc.go:42-44`), `permits.ResidenceLaw` (readiness, document parsers, "abroad" relative to the household
country: `readiness.go`, `parse.go:111-128`, `trips.go:30-63`) and `inventory.ContentsCheck`
(`inventory/hausrat.go:13-261`). `rent_leases.city IN ('berlin','other')` becomes the household region plus pack lease
attributes. In R2 each cut is mechanical (German code moves behind the interface unchanged); the interface may change
when its second implementation arrives in NL-2.

**As built in K9 (wave 3).** `internal/platform/regimes` is the contribution point:

- One package per regime holds the interface and the register values the law reads and returns (the module keeps type
  aliases, so the rest of its code is unchanged): `rentlaw.Law` (rent), `contractlaw.Law` (subscriptions and the
  purchases of shipments), `utilitylaw.Law` (utilities), `residencelaw.Law` (permits), `contents.Check` (inventory),
  `dunninglaw.Law` (dunning, K9b in wave 4).
  The interfaces live in the platform, not in `internal/<m>`, because a pack may import only the platform and the
  modules' ports (§6). A pack contributes each with `pack.Provide[T]`; `packs/de/regimes` is the German law, one
  package per regime, the code moved there unchanged (`git log --follow` shows the move), and `packs/de/pack.go`
  calls its `Contribute`.
- A module takes its regime as `regimes.Resolver[T]` in its `Deps` (`Law`, `Contents`, `RentLaw`); the root builds it
  with `regimes.FromPacks[T](host.Packs())`. A nil resolver, or none for the household, is the neutral law: the
  register stores, lists, matches and reminds as before and reports no legal finding, no statutory deadline and no
  letter. Per regime: rent keeps tenancies, history, requests and statements and gives no issue, deadline, to-do or
  letter; subscriptions computes a deadline from the terms as stated, without consumer caps, and writes no letter;
  purchases get the EU minimum (14 days withdrawal, two years warranty, one year presumption, `contractlaw.EU`, equal
  to the German terms); utilities plans switches without the statutory steps (final bill, refund, basic and
  substitute supply, price notice, debit after the end), writes normal contracts only and stores a meter-point id in
  the column's shape; permits counts days abroad without a limit, reads no document, proposes no trip, assesses no
  settlement or naturalisation and reminds of a passport's, ID card's or licence's renewal; inventory keeps the
  policy data without a finding, suggestion or to-do; receivables give a Kaution no expected day.
- **Dunning (K9b).** `dunninglaw.Law` has `Language`, `Classify`, `Parse`, `Evaluate` and `Reply`: the
  reading of a letter (the German wordlists and patterns), the checks of the claim (Verjährung, Verzug and
  interest, Mahngebühren, the RDG and RVG caps, the court's Notfrist under the household's deadline rules) and the
  reply letters, moved unchanged into `packs/de/regimes/dunning`. The law reads its own view of a letter
  (`dunninglaw.Letter`, with the day the register counts it by), of the payment and of the invoice; the register keeps
  its row, the matching, cases, statuses and to-dos, and its rule that a settled letter asks nothing of the owner.
  The stages, finding codes, severities and reply kinds are the stored and API vocabulary in `dunninglaw`. Without
  a law the register reads no letter from documents or mail (and, as nothing was read, removes none it read before),
  keeps the letters entered by hand with their links, payments, statuses and to-dos, takes the letter's pay-by day
  or two weeks after it as the deadline, and reports no finding, no limitation, no fee cap, no court deadline and no
  reply (the reply answers invalid input). The reply carries `Lang`, the law's legal language (German: `de`); the
  API does not return it yet, and the web's reply sheet still sets `lang="de"` itself.
- Deposit refund is `rentlaw.Law.DepositDue` (receivables), the warranty `contractlaw.Law.Sale` (shipments).
- `rent_leases.city`: a new tenancy's city is the law's `DefaultCity` for the household's region (DE-BE: `berlin`,
  else `other`, as the Berlin Verordnungen apply only there; a statement without a tenancy is judged for it too, in
  the view and in its objection letter) and is mirrored into the new `rent_leases.attrs` (jsonb) on every write; rows
  written before keep `{}` until they are next saved (no backfill in this expand step). The column stays
  authoritative while the previous release reads it, the CHECK goes in a contract step.
- The shape CHECKs (ADR 0002 §3): `rent_leases.rent_kind`, `rent_steps.kind`, `rent_requests.kind`,
  `permit_documents.kind`, `utility_contracts.supply_type` and `utility_meters.malo_id`
  (`20270204130000`-`20270204130200`). The write paths still accept exactly the legacy German keys (and, for supply
  types, only those the household's law names); another law's namespaced keys need a declaration that comes with
  NL-2.
- Letters to third parties (rent, cancellations) carry `Lang`, the law's legal language; the German law writes
  German. The letter place still defaults to Berlin inside the German letters (the household address, §4, is not
  read there yet).
- The statutes the permits page cites and Berlin's immigration office (its page and its 8-week renewal practice) are
  data: catalogue kind `permits.sources` (declared by `residencelaw`), `packs/de/data/legal/permits/sources.yaml` and
  `packs/de/data/regions/DE-BE/permits.yaml`; another Land's office is a file next to it.
- Russian passport handling (owner decision 14: an optional `ru` add-on, not the DE pack, not the core): the Cyrillic
  transliteration of names and a Russian passport's own words are `residencelaw/addon_ru.go`, registered through the
  seam `residencelaw.Script`; the German parser builds its patterns from the registered scripts. The add-on unit does
  not exist yet; moving it out is deleting that file and registering the same script from the unit.
- Not cut yet: the utilities degree-day table of the projection (an estimate, not law), the German texts of the
  utilities switch steps, the German names of the dunning stages in the module's to-dos and case titles
  (`internal/dunning/{texts.go,resolver.go}`, outside K9b's files), the reply's default place (Berlin),
  the German limitation (§§195, 199 BGB) of receivables' other kinds, and the remittance list and the Unterhalt case
  for parents abroad (tax, T8's), which owner decision 14 also gives the `ru` add-on.

### 6. Pack-owned modules

- **pension** and **health** become pack-owned German modules (module names kept; their code moves to `packs/de`
  once their consumers are nil-tolerant). Their EU coordination table (`internal/pension/countries.go:8-40`, `packs/de/pension/countries.go` since K12) moves to
  core data.
- **taxunterhalt** and **taxworkroom** are tagged German. Their logic is the tax core's (`internal/tax/unterhalt_*.go`,
  `arbeitszimmer_*.go`; the modules are thin RPC shells, `internal/taxunterhalt/module.go:12-17`) and moves with the
  German tax content (ADR 0006, phase B). Before tagging, the donations RPCs that `taxunterhalt` serves today move to
  the core tax service, because donations are not German-only.
- **The tax registers stay core, gated by jurisdiction.** `taxpurchases`, `taxinsurance`, `taxtrips` and `taxbescheid`
  are core registers (ADR 0006 §1), but their classification and deductibility are German today: the purchase
  categories, GWG depreciation, the Vorsorge insurance types and the travel allowances. Each therefore serves only the
  jurisdictions whose tax system declares that register in its catalogue (ADR 0006 §6). For any other household the
  register answers `tax.not_applicable`, and its jobs skip the household's years. Without this gate an NL household
  would see German purchase categories, and NL-0's exit criterion ("no German unit answers") could not hold.
- The **broadcasting levy** becomes a generic "household levy paid twice" check in tasks over pack `levies` data.
- New pack modules use the country prefix: `nltoeslagen`, `nlzorg`.
- Rules for imports: `packs/<p>/**` may import `sdk/**`, `internal/platform/**`, `internal/<m>/port` and, during R2,
  `internal/tax`, `internal/payroll`, `internal/invest` for the adapters; no core package imports `packs/**`; packs do
  not import each other.

**As built in K10 (wave 4).**

- **Pack modules.** pension, health, taxunterhalt, taxworkroom and taxextras declare `Pack() string` = `"de"` on their
  `Module` (and `PackID`); names, procedures and tables are unchanged, the code has not moved into `packs/de` yet (K12
  moves pension and health). `TestProfiles` derives the pack modules from the composed app: `core` leaves all five out
  (its composition is the golden minus their entries) and `de` (`LIFEHOLDER_PACKS=de`) keeps them. The profile is a test
  seam: a process with `LIFEHOLDER_PACKS=none` still builds them until the root drops a pack module whose pack is not
  enabled (a root request to F7: `planUnits` runs before `pack.Startup`).
- **Donations in the core.** `lifeholder.tax.v1.DonationService` (`ListTaxDonations`, `UpdateTaxDonation`, new
  `proto/lifeholder/tax/v1/donations.proto`), registered by `tax.Module`, answers the donation candidates of the
  Unterhalt register's view of the year. `UnterhaltService.UpdateTaxDonation` and `UnterhaltOverview.donations` stay,
  marked deprecated, for one release. The candidates are still found by the Unterhalt detection
  (`RefreshTaxUnterhalt` and its job), so a build without the German pack finds none.
- **The register gate.** `taxsys.Applies(sys, register, year)` (`internal/platform/taxsys/gate.go`): no system, or one
  without a catalogue, serves no register; otherwise the catalogue of the year (for no year or an unsupported one, the
  system's newest) decides. The answer is the extension reason `tax.not_applicable` (`taxsys.ReasonNotApplicable`,
  `failed_precondition`, params `register`, `jurisdiction`, `year`; pinned in `taxsys/testdata/errors.golden`), which
  also matches `taxsys.ErrNotApplicable`. The household's system is its region's country's (`tax.SystemFor`: only
  `DE`); the neutral region of an installation without packs has none. Each register's unit wraps its handler
  (`internal/<register>/rpc_gate.go`, the year from the request's `year` field) and the donations service checks
  itself, so every procedure of a household not served answers 400 `tax.not_applicable`. The registers' scoped jobs
  (purchases refresh, classify, backfill, member and FX; insurances and trips refresh; notices refresh) skip such a
  household; the fan-outs still run and their per-household jobs skip. A German household is served by every
  register, as before.
- **Not done in K10:** the registers' jobs still register with `tax` (the event handler and triggers of the core insert
  them, so moving them to the register units needs those inserters to tolerate an absent register first); the
  registers' agent tools are not gated per household (stage C1); forecast's prepayments do not go through
  `TaxSystem.Prepayments` (the forecast knows no printed instalments, only that a notice covers a year: the system needs
  a method for its statutory instalment days first, T8's `system.go`); calendar's workday classification is not a
  German contribution yet and the calendar still classifies with the installation's region (its service and module are
  not K10's; the contribution point is a regime of `internal/platform/regimes`).
- **K10b (wave 5).**
  - *A disabled register loses its jobs.* The registers' periodic fan-outs are their units': `taxpurchases` schedules
    `tax.purchases_nightly` and `tax.purchases_fx_all`, `taxbescheid` schedules `tax.notices_refresh_all` (the core's
    handler names them, `PurchaseRPC.PeriodicJobs`, `NoticeRPC.PeriodicJobs`, as it names its `RegisterGate`), so
    `LIFEHOLDER_DISABLE` takes them away with the unit; the composition golden attributes them to those units. The
    workers stay the core's: its event handler and triggers insert their jobs, and River refuses to insert a kind
    without a worker. `tax.Module.UseRegisters` (the root's bind of `tax`) marks the registers whose unit is not built;
    each worker of such a register ends every job without doing anything, fan-outs and German households included.
  - *Donations in the Unterhalt overview.* `UnterhaltOverview.donations` (the deprecated alias) is behind the
    donations register gate: a household whose tax system does not list the register sees none.
  - *Still open:* forecast's prepayments (a taxsys method for the statutory instalment days, then the forecast
    reading the household's system: neither `taxsys/system.go` nor the forecast's service is K10's); calendar's
    workday classification as a German regime with the household's region (the regime package, its German
    implementation in `packs/de/regimes` and the calendar's `Deps` are not K10's); the registers' agent tools per
    household (K11); the web's text for `tax.not_applicable` and its move off the deprecated donations alias (web
    files are not K10's); `packs/de/unit_gen.go`.

**As built in K12 (wave 6).**

- **The code moved.** `internal/pension` is `packs/de/pension` and `internal/health` is `packs/de/health`, with their
  `api/` and `port/` (`git mv`, import paths rewritten, no logic change); their web modules are
  `web/src/packs/de/{pension,health}`. Module ids, procedures, routes, tables, migrations (still in the core ledger),
  jobs and event kinds are unchanged, and so is the composition golden. Only the composition root imports them; the
  tax core reaches health's bonus payouts through the root's adapter (`health/port.BonusPayouts`), as before.
- **The import rules** (`internal/archtest/packs_imports_test.go`): a pack may also import the generated API code
  (`gen/**`), since a pack module serves its own services; `internal/health` left the list of core packages that still
  import a pack (health's Zusatzbeitrag table is the pack's own data now). The scans that walked `internal/` only (the
  server texts' coverage, River's unique states and own-args requeue) walk `packs/` too, and the payroll readers' check
  names the moved packages by path and fails when a reader loads no package.
- **The web registry** (`web/src/modules/registry.ts`) globs `../packs/*/*/index.ts` as well as `../packs/*/index.ts`:
  a pack's own modules are one folder down, its tax cards a `pack.ts`, not a manifest. The web boundary lint treats
  `web/src/packs/de` as one unit, so pension and health may import each other there but reach a core module only
  through its `packApi.ts`.
- **Not done in K12:** the EU coordination table (`packs/de/pension/countries.go`) is still the pension module's, not
  core data (a logic change); the tables stay in the core ledger until M3 adopts them into the DE ledger.

### 7. The German pack on disk (end of R2)

```
packs/de/
├── lifeholder.unit.yaml     id: de, kind: pack, country DE, regions DE-BW … DE-TH
├── pack.go                  Manifest, Contribute
├── region/                  German deadline law over data/holidays (was frist)
├── data/                    holidays/, finance/, merchants/, mail/, documents/, tasks/, retention/, cases/,
│                            emergency/, legal/{rent,dunning,utilities,health,pension}/, regions/DE-BE/, prompts/, glossary.yaml
├── tax/                     taxsys.System "DE" (adapter in R2; the content moves here in phase B)
├── payroll/                 DATEV parser (payrollsys)
├── invest/                  capital-tax ledger
├── regimes/                 rent, dunning, contracts, utilities, permits, inventory
├── pension/ health/         pack-owned modules
├── migrations/              goose_pack_de_version (+ versions.txt)
└── web/                     pension, health, the German tax cards (in fact `web/src/packs/de/`)
```

### 8. The Netherlands inside R2 as the acceptance test

A minimal NL pack (region, bank profiles, Dutch full-text search, partial `nl` locale, merchants, consumer-contract
rules, retention, task templates, redaction recogniser) is built during R2, as soon as the region port, the pack
registry and the first catalogues exist. A framework with one implementation is unproven; the second implementation
is the test.

**As built (NL-0, wave 5):** `packs/nl` ([docs/packs/nl.md](../packs/nl.md)) fills the region, finance (one CSV
layout), merchants, consumer contracts (a `contractlaw.Law` in Go, not a `contract_rules` table: the seam is a regime),
shipments by mail, tasks, retention, cases, emergency, fees, prompts, glossary and redaction seams with no change to a
core interface. Where the second country found the core too narrow, it is recorded as a gap rather than worked around:
the CSV engine (a sign column, `YYYYMMDD`, positional columns), the MT940 engine (keyword subfields `/TRTP/`), the
closed carrier list (PostNL), the retention engine's one period per rule (the twelve-year foreign term), the
emergency binder's fixed languages, and the holiday rules (no "if Sunday" form). The NL-R `evidence` and `also`
fields did not enter `catalog.Source`. The BSN is registered as both `social_security` and `tax_id`.

### 9. Testing a pack

A pack is merged only with these suites. All of them run in public CI on synthetic data:

| Suite | What it proves | Where |
|---|---|---|
| Catalogue validation | every `data/**/*.yaml` decodes into its consumer's type; keys are unique; `valid_from` ranges do not overlap; every `verified: true` source has a URL and a `checked` date | `packs/<id>` tests, plus the startup check |
| Region vectors | holidays per year and region; deadline cases from official examples with their citation (DE: the parity test of ADR 0005 §3; NL: the Atw two-working-day and gelijkstelling cases) | `packs/<id>/region` |
| Tax cases per year | ADR 0006 §10: at least one official or published example per supported year, plus the pack's own edge cases | `packs/<id>/tax/testdata/cases/<year>/` |
| Payroll fixtures | one synthetic slip and certificate per parser and engine; figures equal the expected values; `Summarize` parity | `packs/<id>/payroll/testdata` |
| Prompt snapshots | each prompt fragment per locale; schema enums rendered from the active languages | K8 harness |
| Redaction corpus | every recogniser: positives, near-misses, check-digit failures (BSN eleven-test, Steuer-ID) | `packs/<id>/redact_test.go` |
| Profile matrix | the pack alone (`core+<id>`) and with the official set boots; the gating and leak tests (ADR 0001 §6, §4 here) | `cmd/lifeholder` (later `server`) |
| Demo household | the pack's synthetic household seeds, and its `lifeholder verify` snapshot is stable | demo seed + `verify` golden |

A pack's tests never read real data. A value taken from a real document is replaced, not rounded, which is the lesson
of the R1 scrub.

### 10. Documentation and maintenance of a pack

- **Docs.** `docs/units/pack-guide.md` explains how to write a pack: manifest, regions, catalogues, regimes, tax and
  payroll systems, prompts and glossary, tests, the verification policy. Each pack has `docs/packs/<id>.md`: scope,
  coverage per module (filled / neutral default / not applicable), known gaps, maintainers, and the yearly calendar
  below. The catalogue schema reference is generated (`lhgen docs`, ADR 0001 §12).
- **Verification policy.** `verified: true` needs a source URL, a `checked` date and a reviewer other than the
  author (recorded in the pull request). Unverified values ship visibly flagged (ADR README). The Settings → Units
  card shows each pack's count of unverified values in use.
- **Yearly maintenance.** Each pack documents when its law changes, so that parameters for year Y+1 arrive before
  households need them:
  - DE: the BMF wage-tax programme flow chart and parameter letters, November and December.
  - NL: the Belastingplan on Prinsjesdag (third Tuesday of September), and the final box 3 rates early in year Y+2.

  The engine raises `core:PARAMS_MISSING` (info) from 1 December for a household whose pack has no parameters for the
  coming year.
- **Ownership.** Each pack lists maintainers in `CODEOWNERS` (`packs/<id>/`, `web/src/packs/<id>/`). A pack without
  an active maintainer for a year is marked "unmaintained" in its manifest and the UI.
- **Disclaimer.** `Manifest.Disclaimer` holds the country's text: for DE, the StBerG framing from the first public
  release's legal review; for NL, a liability note. It is shown on every advice surface of that pack.

## Consequences

- Adding a country is a pack directory: a region, catalogues and the contributions it can fill; everything else falls
  back to neutral defaults instead of German behaviour.
- Domain experts can edit catalogues (YAML with sources) without Go.
- The core keeps registers (leases, claims, contracts, meters, permits) that are useful without any law, which is
  what an NL household sees before NL-2.
- The household settings make German defaults explicit data instead of code, and they are the hook for per-household
  gating later.
- Two styles coexist on purpose: typed Go for tax parameters, YAML for everything else.

## Alternatives considered

- **Per-household gating from the start.** Gating six layers before a second country exists is speculative; C2 covers
  every known installation, and C1 stays additive because lookups already take the household.
- **One installation per country, no household country.** A household that moves loses history.
- **Moving rent and dunning wholesale into the German pack.** NL-2 needs exactly their registers with different law;
  moving them would force rebuilding the registers.
- **Abstracting pension and health now.** DE and NL share only "a statement document and a projection"; the walk rule
  forbids designing for a module that is not in the NL MVP.
- **YAML for everything, including tax parameters.** A schema per parameter family and the loss of compile-time checks
  on a few hundred call sites, for no user gain.
- **A Postgres schema per pack.** Query churn, and the RLS check scans only `public` (ADR 0003).
