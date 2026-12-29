# ADR 0009: Locales, translations and full-text search languages

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0002 (vocabularies), 0004 (pack languages), 0011 (rehearsal of table rewrites)

## Context

From the first public release English is the default and reference language and Russian is maintained. Locales are
still a closed pair in several layers:

- `users.locale … CHECK (locale IN ('ru','en'))` (`migrations/20261120000100_platform_households_users.sql:18`),
  `identity.Locale` (`internal/identity/service.go:33-41`), the proto `Locale` enum, share and export language enums,
  LLM schema language enums (`internal/documents/extract.go:74`, `internal/mail/classify.go:60`: `de|ru|en|other`).
- About 124 binary `locale == "en" ? EN : RU` branches and `texts{ru, en}` structs on the server (the tax catalogue
  alone has 238 keys, `internal/tax/texts.go`).
- The web builds its dictionaries with `defineMessages` (`web/src/i18n/messages.ts:1-21`), all eager. The app renders
  with the browser-detected locale at boot (`web/src/app/main.tsx:22-23`, `detectLocale`) and the provider adopts the
  user's server-side locale afterwards (`web/src/i18n/I18nProvider.tsx:45`, `adoptUserLocale`). There are 22 binary
  `ru-RU`/`en-GB` branches and 19 decimal-comma branches.
- Full-text search pins its languages inline: the generated `tsv` column of `chunks` uses `CASE lang WHEN 'de' THEN
  'german' …` (`migrations/20261120080000_search_chunks.sql`), documents use `documents_lang_config` and a query that
  ORs german, russian and english (`20261121020000_documents_search.sql:49-93`), Go has `index.FTSConfig`
  (`internal/platform/index/text.go:215-233`), and query expansion knows exactly de, en and ru
  (`internal/search/expand.go:58-65`). `chunks` rows carry embeddings, so rewriting the table is expensive.
- German legal terms are kept German in every UI language today (`internal/agent/prompt.go:73-74`).

## Decision

### 1. Locales are BCP 47 strings in a registry

- A locale is a BCP 47 tag (`en`, `ru`, `de`, `nl`, optionally `nl-BE`). The supported set is the set of compiled
  catalogues with at least a configurable coverage (default 80 %), optionally narrowed by `LIFEHOLDER_LOCALES`.
- Fallback chain: the user's locale → its language → the household's `locale_default` → `en`. Never the key, never a
  hard-coded `ru`.
- Two axes: the UI language is per user; the **legal vocabulary belongs to the pack** (`Manifest.LegalTerms`,
  ADR 0004). "A pack's legal terms stay in the pack's language in every UI locale"; each pack ships a glossary that
  explains each term per locale, used for tooltips and in prompts.
- **A third axis: content languages.** These are the languages the household's records are written in. A German
  household with Russian-speaking members receives German, English and Russian mail, whatever each member's UI
  language is.
  - **Setting.** `households.content_languages text[]` defaults to the pack's `Languages` ∪ the members' locales ∪
    `en`, and members may edit it. Existing households are filled once with today's fixed set `de, en, ru`, so an
    upgrade never narrows search.
  - **What it drives.** Full-text search configurations and query expansion (§5), the language enums of LLM
    extraction schemas (§3), and the core per-language catalogues (forward headers, recogniser labels; ADR 0004 §3).
  - **Why a setting.** Deriving it from the UI locale alone would drop Russian search for a member who uses the
    English UI.
- **Documents for third parties use the pack's legal language.** These are letters to a landlord, a cancellation
  notice, an objection, a dunning reply, and the emergency binder's "first steps" for officials. The recipient reads
  the country's language, so the text is rendered in `Manifest.LegalTerms`. The explanation next to it stays in the
  user's locale. Today's code already does this, but "German" is hard-coded:
  - `internal/rent/letters.go:11`: "always German; the explanation in the reader's locale";
  - `internal/subscriptions/letter.go:15`: "the company reads German";
  - `internal/dunning/reply.go:9`;
  - the binder's extra German (`internal/emergency/binder.go:18`).

  The pack's legal language replaces the literal, so NL letters are Dutch.

### 2. Server catalogue

```go
package i18n // sdk/i18n

type Locale string                // BCP 47
type Text map[Locale]string       // en required

func (t Text) Pick(loc Locale) string // fallback chain of §1

type Bundle interface {
	For(loc Locale) Localizer
	FromContext(ctx context.Context) Localizer // the caller's locale
}

type Localizer interface {
	T(key string, args map[string]any) string
	Plural(key string, n int, args map[string]any) string // CLDR categories via golang.org/x/text (already a dependency)
	Money(d decimal.Decimal, currency string) string
	Date(t time.Time, style Style) string
	Locale() Locale
}
```

- Step 1: `texts{ru, en}` and `pick(locale, ru, en)` helpers are converted mechanically to `Text`; English and Russian
  stay in code.
- Step 2: new locales arrive only as overlay files per unit (`<unit>/locales/<locale>.yaml`), which translators edit
  without touching Go.
- A coverage test fails for a missing English key (and, while Russian is maintained, a missing Russian key) and
  reports the percentage for other locales.
- The 15-plus private German number parsers become one `money.Parse(s, locale)`.

### 3. Database and API

- `users.locale` becomes `CHECK (locale ~ '^[a-z]{2,3}(-[A-Z]{2})?$')`, validated in Go against the registry
  (expand-safe: it accepts every value the previous release wrote). `households.locale_default` comes from ADR 0004.
- `Me` gains `string locale_tag`; the `Locale` enum stays for `en` and `ru` and is deprecated. Share and export
  languages become strings validated against the registry.
- LLM language enums are rendered at prompt-build time from the household's content languages (§1); the task schema
  versions bump. The same applies to the other country-shaped enums in extraction schemas. Example:
  `document_extraction`'s `tax_relevance.category`, today German categories
  (`internal/documents/extract.go:99`), becomes the tax catalogue's categories for the household's jurisdiction,
  or only `none` without a tax system. The generated column `documents.tax_category`
  (`20261121020000_documents_search.sql:141-142`) is a string and keeps working.

### As built in I1 (§1-3)

- **Package.** `internal/platform/i18n` (the future `sdk/i18n`): `Locale` with `Parse` (canonical BCP 47, a
  language and an optional country) and `Chain(locales...)` (each locale, its language, then `en`); `Text` and
  the generic `Variants[T]` (a struct of texts per locale) with `Pick` and `PickChain`; keyed catalogues
  (`Messages`, registered as a `*Catalogue`, which implements `Bundle`; `Localizer` with `T`, `Plural` over the
  CLDR forms of `golang.org/x/text/feature/plural` as keys `<key>#one|few|many|other`, `Money`, `Date`, `Locale`);
  overlays `Catalogue.Overlay` and `LoadOverlays(fsys, dir)` for `<locale>.yaml` (step 2). `Money` and `Date`
  reproduce `tax.FormatEUR` and the en/ru date styles exactly. `WithLocale`/`ChainFrom` carry a caller's chain in
  a context.
- **Pick keeps the old answers.** An entry that is present answers even when empty, so `{ru, en}` answers `ru`
  for `"ru"` and `en` for every other value a users row can hold, as `pick(locale, ru, en)` did. Only a tag with a
  country (`ru-RU`, never stored) answers differently: its language.
- **Two kinds of catalogue.** *Interface* texts (`i18n.Register`) are what a member reads in their own locale;
  their coverage decides `Registry.Locales`: `en` always, every locale at or above the coverage (80 %,
  `LIFEHOLDER_LOCALE_COVERAGE`), narrowed by `LIFEHOLDER_LOCALES` (a narrowing locale without texts stops the
  start). *Document* texts (`i18n.RegisterDocument`: the share page, the export archive) are for a recipient and
  have languages of their own (`Catalogue.Languages`), so German there makes German no UI locale. Today the only
  interface catalogue is the locale names (`i18n.Name`), complete in `en` and `ru`: every build offers `en` and
  `ru`, and `ru` is a household language. The composition root applies `i18n.LoadConfig` to `i18n.Default()`
  (root request to F2); without it the defaults hold.
- **Users.** `users.locale` and `households.locale_default` are locales the registry offers (canonicalised,
  "must be ru or en" while those are the two). `Me.locale_tag` (10) is the user's locale when offered, else the
  first offered of its language, the household's `locale_default`, `en`; the deprecated enum `Me.locale` is the
  first of that chain that is `en` or `ru`. `UpdateMe` takes `locale_tag` (4); given with the enum, both must
  agree. A member seeded later starts in the household's `locale_default` (the members already there keep theirs).
- **Content languages.** `households.content_languages text[]`: NULL is the default, computed on read: the packs'
  languages (`identity.PackLanguages`, `de` for the German pack until K4), the members' languages (owner first),
  `en`. Existing households are filled once by the migration itself with `de, en, ru`: a start-up fill in Go
  cannot tell a household of the previous release from one created after the upgrade, which must get the
  default. Either member sets them (`UpdateHouseholdRequest.content_languages`, 8; 1-16 language codes without a
  country); setting the default one reads is no change. `Household.content_languages` (11) and
  `port.Household.ContentLanguages` carry them (never empty); a change, and a member's new language while the
  default applies, publishes `identity.household_updated {settings: changed}`.
- **Share and export.** `share_bundles.lang` and `export_runs.lang` have the shape of a locale; the language is a
  tag the share page's or the export archive's document catalogue covers (`de, en, ru` today), `lang_tag` next to
  the deprecated enums in both APIs, `de` (the legal language of the only pack) when none is given.
- **Step 1, the codemod.** `go run ./cmd/lhcodemod i18n [-n] [-diff] [-tags T] [packages]` turns pick helpers,
  `{ru, en}` struct types (into `Variants`/`Text` aliases, with `Pick` where the code chose between the fields)
  and `map[bool]string{...}[locale != "ru"]` into `Text` (sweep S1). `lhcodemod texts` writes the server texts
  inventory, pinned by `cmd/lhcodemod/testdata/server_texts.golden.json`; the rewrite leaves it byte-identical.
- **Coverage.** `internal/archtest/i18n_texts_test.go` checks every i18n literal of `internal/` and `cmd/`
  statically: `en` always, `ru` while maintained, plural forms a language lacks exempt, other locales reported.
- *Review note (final review of wave 3).* Step 2 is not reachable yet: no unit calls `LoadOverlays`, and step 1 left
  the server texts as `Text` literals (492 in the `lhcodemod texts` inventory after wave 3), which have no key an
  overlay file could name; the locale names are the only keyed interface catalogue. A new locale's server texts
  need those literals moved into keyed per-unit catalogues (a codemod sweep) and the root loading each unit's
  `locales/`; roadmap I4 says so.

### As built in K8 (§1, §3)

- **Glossary.** A pack's glossary is a catalogue (`packs/<id>/data/glossary.yaml`, kind `glossary`, ADR 0004 as built
  in K8): the terms in `Manifest.LegalTerms`' language, each explained per locale (en required). The German pack's has
  sixteen tax and contract terms in en and ru. Prompts keep legal terms in the pack's language through the pack's
  fragments (the German agent prompt's examples are glossary terms, checked by the agent's tests);
  `web/src/ui/kit/Term.tsx` renders a term with `lang` set to the legal language and its explanation as a tooltip. The
  glossary does not reach the web yet: Term takes the explanation as a prop until an API delivers the household
  pack's glossary.
- **Extraction enums.** `document_extraction.v3` renders `language` from the household's content languages plus
  `other`, and `tax_relevance.category` from the household's pack (`enum.tax_relevance.category` of the German pack's
  `document_extraction` fragments: v2's seven categories and `none`), only `none` without a pack; the answer's shape is
  v2's and the stored values (`documents.tax_category`) are unchanged. The tax system's own catalogue does not carry
  these document categories yet (T8). `mail_classification.v2` renders `language` the same way. A German household's
  instructions are R1's word for word; only the order of the language enum follows its content languages (de, en,
  ru).
- **Prompt texts** are keyed by locale codes in the bases and fragments, outside the interface catalogues and their
  overlays (§2): they are instructions to a model, not texts a member reads. A base's locale is picked along the
  caller's chain (en at last) and the fragments are read in the base's locale. Documents for third parties (letters in
  the pack's legal language) are K9's.

### 4. Web

- `en` is the eager reference dictionary of every module and defines the key type; other locales load lazily per
  module (`{ru: () => import('./i18n.ru.ts'), de: …}`), with missing keys falling back to `en` at runtime. A codemod
  splits every `i18n.ts`; `translate` accepts both shapes during the transition.
- The boot path stays: render with the detected locale, adopt the user's locale when `/me` arrives; the provider loads
  the active locale's chunks for the modules on screen before rendering them.
- `INTL_LOCALE` maps locales to `Intl` locales; the binary branches become `Intl.NumberFormat`/`DateTimeFormat` calls;
  plural categories come from `Intl.PluralRules`; `<html lang>` and the PWA manifest follow the locale.
- Only navigation and tab labels are eager, which keeps the bundle budget as languages are added.

### As built in I3 (§4)

- **Shape.** `defineMessages({ en, eager?, lazy? })` (`web/src/i18n/messages.ts`) next to the `{ru, en}` shape;
  `eager` and `lazy` are `import.meta.glob`s of the dictionary's locale files, `<file>.<locale>.ts` beside it
  (`./i18n.[a-z][a-z].ts` with `import: 'default'`), so a new locale is files only, no dictionary edit. A locale file
  is `export default { … } satisfies LocaleMessages<typeof messages>`: the type rejects a key English does not
  have; `i18n.test.ts` fails on a key Russian lacks, a key in both files, a placeholder that differs, a locale file
  no dictionary globs, and reports the coverage of other locales. Both shapes read the same: `.en`, `.ru` (what has
  loaded, over English, so code that indexes a dictionary by locale keeps working), `translate()`; a missing key
  reads English, never the key.
- **What is eager.** Every entry of the shell's dictionaries (`web/src/app`, `web/src/i18n`, the kit in `web/src/ui`;
  one eager file each), and of a module manifest's dictionary the keys its manifest and the module files it imports
  name (navigation and tab labels, decision titles and field labels), in `<file>.nav.<locale>.ts`. The rest is lazy.
  The codemod decides it from the manifests, so the shell never shows English while a page loads.
- **Loading.** `useT` suspends a component until its locale has loaded: it throws the load, because `use()` of even
  a settled promise stops a test's synchronous `act()` from flushing. A text read with `translate()` meanwhile
  reads English and the provider renders again when it arrives. A dictionary that arrives with a page's chunk
  starts loading the locale on screen at once; after the first render the rest of the locale preloads. A switch to
  a locale that has not loaded loads it first and then renders at once, so the old screen stays until the new
  texts are there (the last switch wins); with everything loaded, and always before the sweep, it is immediate, as
  before. A locale file that fails to load reads English and is tried again on the next switch.
- **Intl.** `format.ts`: `INTL_LOCALE`, `intlLocale`, `pluralCategory` (cached `Intl.PluralRules`), `pluralForm`
  (the dictionaries' `.one/.few/.many`), `decimalMark` and `localizeDecimal`; the codemod's `intl` pass replaces the
  `ru-RU`/`en-GB`, plural and decimal-comma branches where the answer is the same for every string, and lists the
  rest (data fields per language such as `nameRu`/`nameEn`, the proto enums). `<html lang>` and the web app
  manifest (`web/public/manifest.<locale>.json`, `i18n/pwa.ts`) follow the locale on screen.
- **Codemod and sweep S3.** `scripts/codemods/web-i18n` (README there) parses with the web's TypeScript, changes only
  what it fully understands, is idempotent (`--check`), formats with biome and checks the files. It adds
  `import '../i18n/testing.ts'` to the unit test setup: the tests read every lazy locale file as its dictionary
  registers (Node's loader, synchronously), so they render Russian at once as before. On the tree of wave 3's
  start (`shell.ts` and `errors.ts` converted by I3 itself) it converts 91 dictionaries (127 locale files) and 28
  branches in 116 files. The main bundle is 390.4 KB gz before I3, 391.4 with its runtime and 314.7 after the sweep;
  the unit tests (1,779) and the story tests (171) pass unchanged on the swept tree, and the e2e specs give the
  results they give before I3.
- **Not yet.** `Locale` is still the closed union of `LOCALES` (`web/src/i18n/locales.ts`), because modules keep
  `Record<Locale, …>` maps: a new UI locale adds its tag there, its `lang.<tag>` label, its `INTL_LOCALE` entry and
  its manifest. A regional locale (`nl-BE`) needs a wider glob.

### As built in I4 (§2 step 2, §4, §6)

- **Keyed catalogues.** `lhcodemod keys [-n] [-sprintf] DIR...` moves a package's `i18n.Text` literals into one
  catalogue per unit, `texts_i18n.go` (`i18n.Register("<unit>", i18n.Messages{...})`, the unit is the directory
  below `internal/`, `packs/<id>/...` is `<id>....`, `.member` when the name is a document catalogue's), and every
  literal becomes `texts.Message("<key>")` (with `-sprintf`, a text formatted with the same arguments in every locale
  becomes `texts.Message("<key>").Sprintf(args...)`, `Text.Sprintf`). The key is the English text's first words; a
  text found twice in a package has one key. The en and ru texts stay in Go as they were, so the inventory reads the
  same strings (the golden's diff was a lost `count` and the eight `fmt.Sprintf` wrappers). Run over notify,
  pipelines, utilities, identity (the invite page), emergency, actions, share (its member notifications, unit
  `share.member`) and the rent regime: 111 messages. Left in place and reported: texts computed per locale
  (`l[0]`/`l[1]` tables, `x.ru`/`x.en`, a Sprintf with different arguments per locale), the composition root's
  three (F7's), the export archive's (its dates differ per locale), and tax: its 342 texts are keyed maps of
  `Variants` (findings, catalogue entries) in files T8 rewrites in the same wave; they move after T8 merges.
- **Overlays load with the catalogue.** `texts_i18n.go` embeds `locales/` and registers with
  `.WithOverlays(overlayFiles, "locales")`, which lays every `<locale>.yaml` over the catalogue in its initializer
  (a malformed file or an unknown key panics, as `Register` does). Loading in the composition root instead would
  come too late: package-level values (the invite page's map) read their messages at package init. The root
  therefore loads nothing; `configureLocales` already applies `LIFEHOLDER_LOCALES` and the coverage after init.
- **de is offered.** The locale names (`i18n` catalogue) are complete in de, and every keyed catalogue has a de
  overlay, so `Registry.Locales` is `en, de, ru` in every build: members may choose `de` (`users.locale`,
  `households.locale_default`). Existing households are unchanged (their members keep the locale they store). A German member reads
  German where a text is keyed, the web in German, and English where it is not (tax findings until their sweep).
  Review fixes: the per-locale tables of tax deadline kinds (notify, pipelines) and the dead-man switch's to-dos
  (emergency) are catalogue messages too, so a German to-do is not English with a German word in it; days read
  day first in de. utilities and the rent regime still answer `en` for every locale but `ru` (their to-do texts
  are per-locale branches, not messages), so their German overlays wait for those branches to move.
- **Gate.** `internal/archtest/i18n_overlays_test.go`: every overlay key is a message, keeps the English text's
  `{name}` placeholders, fmt verbs (in order unless indexed) and joining spaces, and de covers at least 95 % of
  each keyed catalogue (100 % at I4). The web reports de coverage in `i18n.test.ts` as for every non-Russian locale.
- **Web.** `de` is in `LOCALES`, `lang.de` (Deutsch), `INTL_LOCALE` (`de-DE`), `pwa.ts` with
  `web/public/manifest.de.json`, and the history's column names; `{ru, en}` dictionaries read English in de. The
  language switch sends `locale_tag` (with the enum beside it for en and ru) and adopts `Me.locale_tag` for a locale
  the enum cannot name. German locale files are `<file>.de.ts` beside every dictionary, translated from the English
  reference (machine translation by the WP's agent, "Sie" form, German legal terms as they are).

### As built in I4c (§2 step 2, §4, §6)

- **Web.** Every dictionary has a German locale file (`<file>.de.ts`, nav files `<file>.nav.de.ts` where Russian
  has one): 9,964 of the 9,966 strings (the two left are the test fixture `i18n/testdata/greeting.ts`). Machine
  translation from the English reference, "Sie" form, German legal terms as they are, „…“ quotes.
- **Tax.** The tax texts are the keyed catalogue `tax` without moving them: the en and ru texts stay in their keyed
  maps (`findingTexts` and the maps the rule files copy into it, `nkTaskTexts`, `paramPhrases`, the labels of
  `catalogueTexts`) and in `localTexts` (the to-dos and letter explanations that were per-locale branches). The
  catalogue is built from the maps the first time a text is rendered, after every `init` has filled them, and its
  overlay `internal/tax/locales/de.yaml` (`finding.<key>.title|detail`, `nk_task.…`, `phrase.<param>.<value>`,
  `label.<key>`, `text.<key>`; keys lower-cased) is laid back into the maps, a field at a time, so a text the
  overlay leaves out reads English. `tax.ParseLocale` gives `de` for a German locale; money and dates read
  day-first in German. The archtest gate reads `texts_i18n.go` files only, so the tax overlay has its own test
  with the same rules (`texts_catalogue_i18n_test.go`): 619 of 619 texts. Params a finding stores per language
  (`missing_ru`/`missing_en`, `changes_ru`/`changes_en`) read their English value in German.
- **utilities, rent.** The member's stored locale reaches them (no more "everything but ru is en"); their
  to-do and letter-explanation branches are catalogue messages with `Text.Sprintf`, with German overlays, and the
  neutral rent law got a catalogue (`rent`) of its own.
- **The German pack's data.** The glossary, task templates, appeals, prepayments, the Rundfunkbeitrag levy and the
  case steps carry `de` beside `en` and `ru` (the emergency steps already did); `internal/cases` reads any locale of
  its steps. The pack itself registers no keyed catalogue, so there is no `packs/de/locales/de.yaml`: its texts are
  the data catalogues and the rent regime's catalogue (`packs/de/regimes/rent/locales/de.yaml`).
- **Not yet.** The composition root's three literals (cmd/lifeholder) and the export archive's per-locale texts;
  agent prompts stay en/ru (they follow the content language); a German review of the machine translation
  (`docs/operations/i18n-de-review.md` is the sample) and the screenshot review. Texts that are still per-locale
  branches in Go (`locale != "ru"` and the like) read English in German: the to-dos, notices and hints of agent,
  budget, calendar, comments, documents, dunning, emergency, fees, finance, forecast, health, networth, payroll,
  pension, permits (whose `userLocale` still turns every locale but ru into en), receivables, reports, settle,
  shipments, subscriptions and tasks, and the German pack's regimes contracts, inventory and permits. They need the
  same move as utilities and rent (catalogue messages, `Text.Sprintf`, a de overlay).

### 5. Full-text search: one rewrite, then data

```sql
-- +goose StatementBegin
CREATE FUNCTION lh_fts_config(lang text) RETURNS regconfig LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT (CASE lang
        WHEN 'de' THEN 'german'  WHEN 'en' THEN 'english' WHEN 'ru' THEN 'russian' WHEN 'nl' THEN 'dutch'
        WHEN 'fr' THEN 'french'  WHEN 'es' THEN 'spanish' WHEN 'it' THEN 'italian' WHEN 'pt' THEN 'portuguese'
        WHEN 'da' THEN 'danish'  WHEN 'sv' THEN 'swedish' WHEN 'nb' THEN 'norwegian' WHEN 'fi' THEN 'finnish'
        WHEN 'hu' THEN 'hungarian' WHEN 'ro' THEN 'romanian' WHEN 'tr' THEN 'turkish' WHEN 'et' THEN 'estonian'
        WHEN 'ar' THEN 'arabic'  WHEN 'hy' THEN 'armenian' WHEN 'eu' THEN 'basque' WHEN 'ca' THEN 'catalan'
        WHEN 'el' THEN 'greek'   WHEN 'hi' THEN 'hindi'    WHEN 'id' THEN 'indonesian' WHEN 'ga' THEN 'irish'
        WHEN 'lt' THEN 'lithuanian' WHEN 'ne' THEN 'nepali' WHEN 'sr' THEN 'serbian' WHEN 'ta' THEN 'tamil'
        WHEN 'yi' THEN 'yiddish'
        ELSE 'simple' END)::regconfig
$$;
-- +goose StatementEnd
-- documents_lang_config becomes a wrapper (same outputs for de/ru/en, so stored tsvectors stay valid);
-- documents_query(groups text[], configs regconfig[]) is called with the household's languages; the 1-argument
-- version stays and calls it with german, russian, english.
-- chunks.tsv is re-created over lh_fts_config(lang): one table rewrite, timed in the rehearsal (ADR 0011).
ALTER TABLE chunks DROP CONSTRAINT chunks_lang_check,
    ADD CONSTRAINT chunks_lang_check CHECK (lang ~ '^([a-z]{2,3}|simple)$');
```

- Every built-in Snowball configuration is mapped up front, so a future language changes no column. A test compares
  the mapping with `SELECT cfgname FROM pg_ts_config` of the test database (Postgres 18) and fails on a configuration
  without a code. Because the function is `IMMUTABLE`, a mapping, once used, must never change (stored values would
  not be recomputed); adding a new code is safe, because no row can carry it before the CHECK and the registry allow
  it.
- **Query expansion** (`internal/search/expand.go`) changes shape. Today it asks the LLM for keywords in exactly
  `de`, `en`, `ru`: a fixed struct, a schema that requires all three, and an instruction that says "a household's
  personal archive in Germany" (`expand.go:25-30,58-75`).
  - It becomes `map[lang][]string` over the household's content languages.
  - The schema is rendered from those languages.
  - The instruction text comes from the prompt registry (ADR 0004 §1).
  - The cache key includes the language set, so a changed setting never serves stale keywords.
- If the timed rewrite of `chunks` is too slow for the deployment's maintenance window, the fallback replaces the
  generated column by a plain column maintained by a trigger, plus a resumable per-member backfill job; lexical search
  misses not-yet-filled rows for the duration.
- Go: `index.FTSConfig` and `GuessLang` read the same table (generated from one source) and the packs' stop words.
  Lexical search ORs the configurations of the household's content languages. `GuessLang` needs a test corpus for
  close pairs: Dutch and German, and Russian and Ukrainian.

**As built (I2, wave 1).**

- Migrations `20270204070000_search_fts_config.sql` (the functions above, plus `estonian`, which Postgres 18 added)
  and `20270204070100_search_chunks_tsv.sql` (chunks). Function bodies on the way of a generated column name
  `public.*`: `pg_restore` computes those columns with an empty `search_path`. For every language stored so far the
  vectors are the same, byte for byte, so the rewrite changes no value and the fallback needs none recomputed.
- The path is the session setting `lifeholder.chunks_tsv` of the migrating connection: `trigger` (the default, see
  the decision below) or `rewrite`, e.g. `MIGRATE_DATABASE_URL=…&options=-c%20lifeholder.chunks_tsv%3Drewrite`. The rewrite rebuilds every
  index of `chunks`, the HNSW index included, which is what costs; its duration is recorded in the rehearsal.
- The fallback keeps the stored vectors: `ALTER COLUMN tsv DROP EXPRESSION` changes the catalogue only, and the trigger
  computes `tsv` on every insert and on every update of `lang`, `header`, `content` or `tsv`. So nothing is missing
  after it and lexical search has no gap. The backfill stays as the plain column's safety net: the search module's
  start fills rows without a vector per member, batch by batch (resumable), in the background; a startup backfill
  (ADR 0011 §2) rather than a River job kind, so the composition is unchanged.
- One language table in Go (`internal/platform/index/lang.go`) carries the code, configuration, English name and, for
  the guessed languages, letters and function words; `TestLanguagesMatchPostgres` holds it to `lh_fts_config` and
  `pg_ts_config`. A language without a configuration (Ukrainian) is guessed but stored as `simple`, so mapping it
  later is safe. Its corpus is `internal/platform/index/testdata/guesslang`; German, English and Russian samples keep
  the answers of R1: German, English and Russian are *settled* (they decide among themselves as in R1), and a language
  guessed later (Dutch, Ukrainian) takes a text only with more evidence than every other language of its script, so a
  tie ("OP", "EN" or "van" in a German booking) keeps R1's answer. Its function words leave out words of the other
  guessed languages (German "worden"; Russian «та» and the «з» of «з/п»).
- The content languages reach search through a `search.Languages` port (identity's settings once I1's field exists;
  without it German, English and Russian). The instruction text is rendered from the languages and names no country,
  except for the default set `de, en, ru` (every existing household's), which keeps R1's text word for word, "in
  Germany" included, until K8 moves it to the prompt registry with the pack's fragment. The search API still lists
  `de`, `en`, `ru` keywords only. The
  documents list calls `documents_query(groups, configs)` with the default languages until its service has the port.

- **Decision (wave-1 integration): the trigger path is the default.** The demo dumps have no passages (their seed
  queues the index jobs and nothing runs them), so the integrator indexed a 3-member demo household (666 passages,
  1 MB, no embeddings): its rewrite took 30 ms, about 0.05 ms per passage without an HNSW index. On I2's synthetic
  table with embeddings the rewrite took 32 s at 50,000 passages (509 MB, 0.64 ms per passage) and 2 min 47 s at
  200,000 (2 GB) on a local SSD. A large installation's chunks table may hold about 200,000 embeddings: 2-3
  minutes on a local SSD and several times that on network storage, inside the startup allowance (15 minutes) in which migrations
  run, holding an exclusive lock, and repeated from the start if the pod is killed half way. The trigger path
  changes the catalogue only (0.1 s at 50,000 passages, 0.27 s at 200,000) and keeps every vector, so it is the
  default for every installation; `rewrite` stays available through the session setting. Both shapes stay
  possible, so a later migration of `chunks.tsv` handles the plain column and the generated one.

### 6. Coverage gates

`en` complete everywhere; `ru` complete for the core and the German pack while maintained; `de` complete for the core
and the German pack by the end of R2 (machine translation plus review); `nl` complete for the core shell and the NL
pack at NL-1, a report rather than a failure before that.

## Consequences

- A new UI language is files; a new search language is a registry entry; neither needs a schema change after the one
  rewrite.
- Partial locales are useful immediately (the NL pack's own pages) and fall back to English elsewhere.
- Two dictionary shapes coexist during the web codemod.

## Alternatives considered

- **Extending the proto `Locale` enum per language.** Every language would need a proto change.
- **Another `CASE` branch per language.** Each branch rewrites `chunks` with its embeddings.
- **Full translation before enabling a locale.** Dutch would wait months for no benefit.
- **Fetching `/me` before the first render to pick the locale.** Slower first paint; today's adopt-later path works.
