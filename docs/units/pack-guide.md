# Writing a country pack

A **pack** is the unit that bundles what one country contributes to lifeholder: a legal calendar per region, data
catalogues, the law behind the core registers, and (later) a tax system, a payroll pack and pack-owned modules
(ADR 0004 §1). Everything a household of a country without a pack sees is the country-neutral default: weekends as
the only non-working days, the EU minimum for consumer contracts, no tax system, the core category tree, English
prompts without a country fragment. A pack replaces those defaults for its own country's households and changes
nothing for anyone else.

This guide follows the German pack (`packs/de`), the one that exists, and says where the Netherlands pack (NL-0)
will be the second implementation. The exact fields, interfaces and catalogue schemas are in the generated
[reference](reference/README.md); this guide explains how they fit together.

- Decisions: [ADR 0004](../adr/0004-country-packs.md) (packs), [ADR 0005](../adr/0005-region-port.md) (regions),
  [ADR 0006](../adr/0006-tax-system-seam.md) (tax), [ADR 0007](../adr/0007-payroll-pack.md) (payroll),
  [ADR 0002](../adr/0002-registries-for-closed-lists.md) (vocabularies and recognisers),
  [ADR 0009](../adr/0009-locales.md) (languages).
- A pack's own page: [docs/packs/de.md](../packs/de.md) is the model.
- Values and their checking: [verification policy](verification-policy.md).

## 1. Is it a pack?

A pack is for **country law and country data**. Before you add anything, place it on the scale of ADR 0004 §2:

| Verdict | Meaning | Where it lives |
|---|---|---|
| **A** abstract | Germany and the Netherlands both fill one interface without stubs | an interface in the core, implemented by each pack |
| **D** data | the core has the engine, the country has a table | a catalogue file in `packs/<id>/data/` |
| **P** pack code | the country's logic has no shared shape (a tariff, a parser) | Go code in `packs/<id>/` |

A new interface enters the core only when two countries fill it (ADR README, principle 2). If only your country
needs it, it is pack code behind an existing seam, or it waits.

Some data belongs to a **language**, not a country: mail forward headers, month names, the Russian labels of
identity documents. That is core language data in `data/lang/<tag>/`, active for every household whose content
languages include the tag (ADR 0004 §3, ADR 0009 §1), and never part of a pack.

## 2. The pack on disk

```
packs/<id>/
├── lifeholder.unit.yaml   the manifest (id, kind: pack, country, regions, defaults, languages)
├── pack.go                Manifest() and Contribute(), init() registers the pack
├── pack_test.go           the manifest test and the catalogue validation
├── region/                the legal calendar and deadline law of each region (ADR 0005)
├── data/                  embedded catalogue files: data.go (//go:embed) plus one folder per kind
├── regimes/               the law behind core registers: rent, contracts, utilities, permits, contents
├── redact.go              the country's PII recognisers (tax and social-security numbers, phone format)
└── (later) tax/, payroll/, invest/, migrations/, web/ and pack-owned modules
```

`<id>` is the country's ISO 3166-1 alpha-2 code in lower case (`de`, `nl`). It is the unit id, the namespace of the
pack's values (`de:R010`, `nl:zorgkosten`) and the prefix of new pack-owned modules (`nltoeslagen`). The German
modules that predate packs keep their names (`pension`, `health`, `taxunterhalt`, `taxworkroom`), so their API
paths, events and tool names stay stable (ADR 0001 §1).

**Imports** (`internal/archtest/packs_imports_test.go`): a pack may import `internal/platform/**`, the modules'
published `internal/<m>/port` packages and, during R2, `internal/tax`, `internal/payroll` and `internal/invest`
for its adapters. No core package imports `packs/**` (the composition root and the test seams excepted), and packs
never import each other.

## 3. The manifest

`pack.go` returns a `pack.Manifest` ([reference](reference/manifest.md)); `lifeholder.unit.yaml` says the same in
YAML, and the pack's test keeps the two equal until `lhgen unit` generates the Go side from the file (F7):

```yaml
id: de
kind: pack
version: 0.1.0
title: {en: Germany, de: Deutschland, ru: Германия}
licence: MIT
country: DE
regions:
  - {code: DE-BB, name: Brandenburg}
  - {code: DE-BE, name: Berlin}
  # ... one line per ISO 3166-2 region, sorted by code
defaults: {region: DE-BE, timezone: Europe/Berlin, currency: EUR, locale: de, address_format: de, fts_language: de}
languages: [de]
legal_terms: de
disclaimer: tax.banner.short
catalogs: data/
```

- **Regions.** ISO 3166-2 codes, sorted. A country without legal regions has one region, its own code (`NL`).
  `defaults.region` must be one of them.
- **Defaults** are what a household of the country starts with when it has no settings of its own: region, IANA
  time zone, ISO 4217 currency, the interface locale, the address layout and the full-text search language.
- **Languages** are the country's languages, primary first. They drive wordlists, full-text search and prompts. A
  list, because Belgium has three.
- **Legal terms** stay in this language in every interface locale; the glossary (§7) explains them.
- **Disclaimer** is the text key shown on every page that gives legal or tax advice for the country (ADR 0004 §10).

`Manifest.Check` validates the manifest, and `pack.Register` (called from the pack's `init`) panics on a bad
manifest or a second pack with the same id. A pack's id is its country in lower case, so two packs never share a
country.

## 4. Registering and contributing

```go
// A sketch of NL-0's pack.go, after packs/de/pack.go.
package nl

import (
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/packs/nl/data"
	"github.com/siriusfreak/lifeholder/packs/nl/regimes/contracts"
	nlregion "github.com/siriusfreak/lifeholder/packs/nl/region"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

type Pack struct{}

func init() { pack.Register(Pack{}) }

func (Pack) Manifest() pack.Manifest { return pack.Manifest{ID: "nl", Country: "NL" /* ... */} }

func (Pack) Contribute(r *pack.Registrar) error {
	r.Catalogs(data.FS)                    // every *.yaml under data/, validated before the pack is enabled
	r.Region("NL", nlregion.Calendar{}, nlregion.Rules{})
	pack.Provide[contractlaw.Law](r, contracts.Law{}) // a regime (§6)
	return nil
}
```

The binary links the pack with a blank import that `lhbuild` writes from the build profile (`packs: [de, nl]` in
`lifeholder.units.yaml` → `_ "github.com/siriusfreak/lifeholder/packs/de"` in `cmd/lifeholder/units.gen.go`, ADR 0001 §8). `Contribute` runs once, when the pack is enabled at the start, and
every mistake (a manifest region without a calendar, a contribution made twice, a nil value) stops the start
naming the pack. The registrar's calls are listed in the [contract reference](reference/contract.md#packregistrar).

**When a pack is enabled** (ADR 0004 §4, as built in K4): `LIFEHOLDER_PACKS` lists the packs explicitly (`none`
for none). Unset, the start enables the packs of the countries of the existing households, an empty country
counting as `DE` (every installation before packs was German), or, on a fresh database, the country the first
household will get. A country without a compiled pack enables nothing and is reported. Two packs at once need
`LIFEHOLDER_MULTI_COUNTRY=1` (experimental) until households select their pack themselves.

**Lookups always go through the household.** A core module never asks "is the German pack on"; it asks for the
household's pack's contribution: `pack.Get[T](ctx, resolver, scope)`, or `regimes.FromPacks[T]` for a regime.
`false` is a normal answer (another country, no pack, a pack that does not provide `T`), and every consumer has a
neutral default for it.

## 5. Regions: calendar and deadline law

Each manifest region gets a `region.Calendar` and `region.DeadlineRules` (ADR 0005), both in the pack's `region/`
package:

- **Calendar:** holidays with a purpose (a day off for work, a day that counts for deadlines). The days are data:
  `data/holidays/<REGION>.yaml`, catalogue kind `holidays`, one file per region, every entry with a source (the
  kind requires one). Movable feasts are computed in Go; one-off holidays are dated entries.
- **Deadline rules:** how a deadline that falls on a weekend or a holiday rolls (DE §193 BGB, §108 AO), month
  arithmetic (§188 BGB), when a notice counts as served (`Served(issued, channel)`; DE §122 AO, +4 days from 2025)
  and appeal terms by appeal kind (`Appeal(kind, issued, channel)`).

Region vectors are tests: holidays per year and region, and deadline cases from official examples with their
citation (`packs/de/region/de_test.go`, and the parity test that pinned the move of the old Berlin code). A
household without a region of an enabled pack runs on the neutral region (weekends only, no deemed receipt).

## 6. Regimes: the law behind core registers

Rent, consumer contracts, utilities, residence permits and the contents-insurance check are **core registers**
(they store, list, match and remind without any law) with **pack law** behind an interface
(`internal/platform/regimes/*`, ADR 0004 §5). A pack provides each it covers:

| Regime | Interface | What the law decides |
|---|---|---|
| rent | `rentlaw.Law` | increase checks, statement deadlines, deposit refund, letters to the landlord |
| contracts | `contractlaw.Law` | notice periods, renewal caps, cancellation letters, the warranty of purchases |
| utilities | `utilitylaw.Law` | switch deadlines, final-bill terms, meter-point id validation |
| permits | `residencelaw.Law` | residence-title readiness, document parsing, days abroad |
| inventory | `contents.Check` | the contents-insurance check |

The current list, with each interface's methods and who provides and reads it, is the
[pack contribution points](reference/extension-points.md#from-packs). The German law is `packs/de/regimes/<regime>`,
contributed by `packs/de/regimes.Contribute`. What each register does without a law is listed in ADR 0004 §5
("As built in K9"); a new law must keep the register's neutral behaviour for households of other countries.

Letters to third parties are written in the law's **legal language** (`Lang`), whatever the member's interface
locale: a German landlord gets a German letter.

A regime's interface may change when its second implementation arrives (NL-2). Until then a cut is mechanical:
German code moves behind the interface unchanged, `git log --follow` shows the move.

## 7. Data catalogues

Lists and simple dated tables are YAML under `packs/<id>/data/<kind>/*.yaml` (ADR 0004 §3). The module that
consumes a kind declares its Go type and registers it (`catalog.Declare`); the pack's loader decodes every file
with the kind its `catalog` field names and validates it when the pack is enabled. A broken file stops the start
naming the file and the entry.

```yaml
# packs/de/data/levies/rundfunkbeitrag.yaml, shortened
catalog: levies          # the kind, declared by its consuming module (tasks)
schema: 1                # the kind's schema version this file is written in
version: 2026-12-26      # the file's data version: bump it on every edit
entries:
  - key: rundfunkbeitrag
    category: housing.broadcast
    names: [rundfunk, beitragsservice, ard zdf, "ard, zdf"]
    window_days: 400     # the kind's own fields follow the common ones
    overlap_days: 31
    task_key: tpl.rundfunk_double
    title:
      en: 'Rundfunkbeitrag may be paid twice for the flat'
    source: {label: '§ 2 Abs. 1 Rundfunkbeitragsstaatsvertrag', url: 'https://www.rundfunkbeitrag.de/', verified: false, checked: 2026-11-21}
```

- **Every kind and its fields** are in the [catalogue reference](reference/catalogues.md): the envelope
  (`catalog`, `schema`, `version`, `source`), the entry fields every kind shares (`key`, `valid_from`, `valid_to`,
  `status`, `source`) and each kind's own fields with their meaning. Which kinds require a source on every entry,
  which refuse a repeated key, and which members may override, is in the table at its top.
- **Keys** are stable across versions (`[a-z0-9][a-z0-9_.-]{0,119}`). A key appears once, or several times with
  validity ranges that do not overlap: that is a dated table (a rate per year).
- **`status`** is the law's state (a proposal, provisional, final); **`verified`** is our checking. They are
  independent: a final law can be unverified, and a provisional value can be verified against its provisional
  source. See the [verification policy](verification-policy.md).
- **Links** (`source.url`, statutes, offices) must be absolute `https` URLs: the web renders them as they are.
- **The data folder** is a Go package that embeds the files (`packs/de/data/data.go`) and blank-imports the
  packages that declare kinds no other import brings in (prompts and glossary). A file of a kind no linked module
  declares is refused.
- **Tax parameters are not catalogues.** They stay typed Go in the pack's tax package, read field by field and
  pinned by the tax cases (ADR 0004 §3, ADR 0006 §10). Everything else is YAML or Markdown.

A kind's schema changes like an API: a new optional field is compatible; a renamed or retyped field is a new
`schema` number, and the consuming module reads both until every pack has moved.

### Prompts and the glossary

The core's LLM prompts name no country (`internal/archtest/prompts_country_test.go`). A module registers each
task's neutral base prompt with named slots; a pack fills the slots it needs in `data/prompts/<task>.yaml`, one
text per locale code, and `data/glossary.yaml` explains the pack's legal terms (in `legal_terms`' language) per
interface locale (ADR 0004 §1, "As built in K8"). The start refuses a fragment of a slot the base lacks, a missing
locale and a second file of one task. A German household's prompt is therefore exactly the prompt it had before
packs (the agent's prompt snapshot pins it).

### Recognisers

Country identifiers (a tax number with its check digit, a social security number, the national phone format) are
recognisers that the pack registers from its `init` with `llm.RegisterPack(id, lexicon, recognisers...)`
(`packs/de/redact.go`). They mask the households of the pack's country, and every request whose household the
redaction layer cannot tell. The redaction corpus (`packs/de/redact_test.go`) has positives, near-misses and
check-digit failures for each.

## 8. Vocabularies: the pack's own keys

Some columns hold open value sets (ADR 0002 §3): a booking's tax tag, a subscription's category, a case kind. In
a **namespaced** set a pack writes `<id>:<key>` (`nl:zorgkosten`); an unprefixed key is the owning module's (a core
value, or a legacy German one stored before packs). The sets, their shapes, owners and current keys are in the
[vocabulary reference](reference/vocabulary.md). A key in another pack's namespace is refused at the start.

## 9. Tax system, payroll, capital tax

These are the largest contributions and the ones still moving into packs during R2:

- **Tax system** (`taxsys.System`, ADR 0006): one jurisdiction's income tax (years with parameters, evaluation,
  estimates, deadlines, prepayments, value validation) plus its catalogue (registers, item categories, settings).
  The German system is still an adapter inside `internal/tax` (phase A, `internal/tax/system_de.go`); its content
  moves to `packs/de/tax` in phase B. NL-1 writes the second one directly in its pack. Tax units (who is assessed
  together) are read from data, never from the number of members (T8).
- **Payroll** (`payrollsys.Pack`, ADR 0007): the layout parsers of the country's payroll engines, the LLM fallback
  schemas, plausibility codes and the yearly summary into generic figures. Germany's is `internal/payroll/pack_de.go`
  today; a pack's parser ids are namespaced (`nl:nmbrs`).
- **Capital tax** (`investtax.Ledger`, ADR 0006 §5): the country's capital-income figures from the invest ledger.
  Germany's lives in `internal/invest` today.
- **Tax registers** (`taxpurchases`, `taxinsurance`, `taxtrips`, `taxbescheid`) serve only the jurisdictions whose
  catalogue declares them; any other household gets `tax.not_applicable` (K10).

Each of these comes with its own test suite: tax cases per supported year, at least one official or published
example each (`packs/<id>/tax/testdata/cases/<year>/`, ADR 0006 §10), and one synthetic payslip and certificate per
parser (`packs/<id>/payroll/testdata`).

## 10. Pack-owned modules, migrations and web

- A module that makes sense only in one country is **pack-owned**: its module type implements
  `interface{ Pack() string }` and is built only when its pack is enabled (ADR 0001 §5, ADR 0004 §6). New ones
  carry the country prefix (`nltoeslagen`). It is a unit like any other: see the [plugin guide](plugin-guide.md)
  for its contract, RPC, tools and data duties.
- **Migrations** of pack-owned tables go into the pack's own ledger `packs/<id>/migrations/` with its
  `versions.txt` (ADR 0003): table names carry the pack's prefix, user data calls `lh_enable_rls`, foreign keys
  point only to the anchor tables. The core never depends on a pack migration.
- **Web**: the pack's cards and pages are `web/src/packs/<id>/` (the German tax cards today). They may import a core
  module's `packApi.ts`, and nothing else of another module (the boundary lint).

## 11. Tests a pack must pass

All of them run in public CI on synthetic data (ADR 0004 §9). A value taken from a real document is replaced, not
rounded.

| Suite | Proves | Where |
|---|---|---|
| Manifest | the Go manifest equals `lifeholder.unit.yaml`, `Manifest.Check` passes | `packs/<id>/pack_test.go` |
| Catalogue validation | every file decodes into its consumer's type; keys unique; ranges do not overlap; every `verified: true` source has a URL and a `checked` day | `packs/<id>/pack_test.go` and the start |
| Region vectors | holidays per year and region; deadline cases with their citation | `packs/<id>/region` |
| Regimes | the pack contributes every regime it claims; each law's cases | `packs/<id>/regimes` |
| Redaction corpus | every recogniser: positives, near-misses, check-digit failures | `packs/<id>/redact_test.go` |
| Prompt snapshots | each fragment per locale, the rendered prompt | the K8 harness |
| Tax cases per year | official or published examples plus the pack's edge cases | `packs/<id>/tax/testdata/cases/<year>/` |
| Payroll fixtures | one synthetic slip and certificate per parser | `packs/<id>/payroll/testdata` |
| Profile matrix | `core+<id>` and the official set boot; gating and leak tests | `server` (`TestProfiles`) |
| Demo household | the pack's synthetic household seeds; its `lifeholder verify` snapshot is stable | demo seed + `verify` |

Run a pack's suites with `go test ./packs/<id>/...`; the catalogue reference is regenerated with
`go run ./cmd/lhgen docs` whenever a consuming module changes a kind.

## 12. Documentation and maintenance

Every pack has `docs/packs/<id>.md` ([the German one](../packs/de.md) is the model) with:

- **scope** and **coverage per module**: filled by the pack, neutral default, or not applicable;
- **known gaps**;
- **maintainers**, who are also its `CODEOWNERS` (`packs/<id>/`, `web/src/packs/<id>/`, `docs/packs/<id>.md`);
- **the yearly calendar**: when the country's law changes, so parameters for year Y+1 arrive before households need
  them (DE: the wage-tax flow chart and parameter letters in November and December; NL: the Belastingplan on
  Prinsjesdag, the final box 3 rates in year Y+2).

A pack without an active maintainer for a year is to be marked "unmaintained" in its manifest and in the
interface (ADR 0004 §10; not built yet: the manifest has no such field). From 1 December the engine raises `core:PARAMS_MISSING` for a household whose pack has no
parameters for the coming year.

## 13. Checklist for a pack pull request

- [ ] The change sits where §1's verdict puts it (interface, data or pack code); a new core interface has two
      implementations or waits.
- [ ] `lifeholder.unit.yaml` and `pack.go` agree; the version is bumped for code changes.
- [ ] Every edited catalogue file has a new `version`; new values ship `verified: false` unless a second reviewer
      signed them (named in the pull request, [verification policy](verification-policy.md)).
- [ ] No real personal data in data files or tests.
- [ ] The suites of §11 that the change touches pass; the German tax golden is unchanged unless the change says why.
- [ ] `go run ./cmd/lhgen docs` leaves the reference unchanged, or its diff is part of the pull request.
- [ ] `docs/packs/<id>.md` reflects new coverage and gaps.
