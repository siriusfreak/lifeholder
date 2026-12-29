// Package i18n is the server side of ADR 0009: locales as BCP 47 strings, the locale registry with
// its fallback chain, texts in several languages (Text, Variants) and keyed catalogues (Bundle,
// Localizer) with CLDR plural rules, money and date formatting per locale.
//
// What lives here:
//
//   - Locale, Parse and Chain (locale.go): a locale is a BCP 47 tag of a language and an optional
//     region ("en", "ru", "nl-BE"). Chain builds the fallback chain of §1: each locale, then its
//     language, then the reference locale en. Never the key, never a hard-coded ru.
//   - Text and Variants (text.go): a text in several locales, en required while the coverage test
//     runs (archtest). Pick follows the fallback chain, so a text written as {ru, en} answers ru for
//     "ru" and en for every other locale, which is what the pick(locale, ru, en) helpers did before
//     the codemod `lhcodemod i18n` turned them into Text (step 1 of ADR 0009 §2).
//   - Messages, Bundle and Localizer (bundle.go): a unit's keyed catalogue, registered once at
//     package init. A key ends in #one, #few, ... for the CLDR plural forms (golang.org/x/text).
//     Overlays (step 2) add other locales from <unit>/locales/<locale>.yaml without touching Go.
//   - The registry (registry.go): every catalogue of the build, the installation's locales (the
//     ones whose interface catalogues reach a coverage, 80 % by default, narrowed by
//     LIFEHOLDER_LOCALES) and the languages of each document catalogue (texts for third parties:
//     the share page, the export archive).
//   - Number, money and date formats per locale (format.go).
//
// The registry knows two kinds of catalogue. Interface texts are what a member reads in their own
// locale; their coverage decides which locales a member may choose (users.locale,
// households.locale_default). Document texts are for a recipient (a landlord reading a share page)
// and have their own languages: that the share page exists in German makes German neither a UI
// language nor a requirement for one.
//
// Stability: experimental
package i18n
