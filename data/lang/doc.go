// Package lang holds the core's per-language catalogues (ADR 0004 §3): data that belongs to a
// language, not to a country, in <tag>/<area>/*.yaml (or <tag>/<kind>.yaml) with the catalogue
// format of internal/platform/catalog, one folder per language code. The catalogues are active for
// a household whose content languages name the language (ADR 0009 §1): a German household with
// Russian-speaking members reads Russian mail headers and keeps the Russian redaction words without
// a "Russian pack"; a reader without a household (a scope-free parser) uses every language here.
//
// The consuming module declares the kinds and loads its files; this package only embeds them, one
// variable per area.
package lang
