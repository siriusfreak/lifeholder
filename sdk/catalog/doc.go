// Package catalog is the data-catalogue loader of ADR 0004 §3: lists and simple dated tables a
// pack contributes as embedded YAML (packs/<id>/data/<kind>/*.yaml), decoded into a Go type that
// the consuming core module declares, validated when the pack is enabled (a broken file stops the
// start, naming the file and the entry) and in the pack's own tests, versioned per file.
//
// A file is an envelope (Header: catalog, schema, version, an optional source for every entry
// without its own) around entries. Every entry embeds Entry: a key, an optional validity
// (valid_from, valid_to), the law's status (proposal, provisional, final) and a Source (label, URL,
// verified, checked). status is independent of verified: "provisional" is the law's state,
// "verified" is our checking (a verified source needs a URL and the day it was checked).
//
//	# packs/nl/data/contract_rules/consumer.yaml
//	catalog: contract_rules     # the kind, declared by the consuming module
//	schema: 1                   # the kind's schema version this binary reads
//	version: 2026-12-24         # bump on any edit
//	entries:
//	  - key: consumer.default
//	    valid_from: 2011-12-01
//	    status: final
//	    source: {label: "art. 6:236 sub j BW", url: "https://wetten.overheid.nl/", verified: false, checked: 2026-12-24}
//
// A consuming module declares its kind (Kind) and registers it (Declare) in its package; a pack
// hands its data folder to the pack registry (pack.Registrar.Catalogs), which loads every file
// with the kinds declared in the binary (Load). A file whose kind no linked module declares stops
// the start too: a catalogue nobody reads is a mistake, not data.
//
// Users may override the entries of kinds that people already customise (merchants, institutions,
// senders, keyword rules; Kind.Overridable), never legal tables: catalog_overrides holds one
// add, patch or hide per member, catalogue and key (Override, Apply, Store).
//
// Tax parameter families are not catalogues: they stay typed Go in each pack's tax package.
//
// Stability: experimental
package catalog
