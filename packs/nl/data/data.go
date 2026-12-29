// Package data embeds the Dutch pack's data catalogues (ADR 0004 §3, §7): one folder per area, YAML
// files whose catalog field names the kind a core module or port declares. The pack hands FS to the
// registry (pack.Registrar.Catalogs), which validates every file when the pack is enabled;
// packs/nl/region reads the holidays from it.
//
// Drafts of NL-R that no kind reads yet (the NL-2 rent and dunning tables, the consumer-contract table
// the Go regime packs/nl/regimes/contracts implements, NL-R's CSV layouts now in finance/) are in
// packs/nl/drafts, outside this package: the loader refuses a file of a kind no linked
// module declares.
package data

import (
	"embed"

	_ "github.com/siriusfreak/lifeholder/internal/platform/prompts" // the kinds prompts and glossary
)

// FS holds the catalogues, by folder: holidays/NL.yaml, finance/bank_csv.yaml, retention/rules.yaml,
// tasks/templates.yaml, ..., glossary.yaml.
//
//go:embed holidays finance merchants retention tasks cases emergency fees shipments prompts glossary.yaml
var FS embed.FS
