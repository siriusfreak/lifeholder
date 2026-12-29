// Package data embeds the German pack's data catalogues (ADR 0004 §3, §7): one folder per area,
// YAML files whose catalog field names the kind a core module declares. The pack hands FS to the
// registry (pack.Registrar.Catalogs), which validates every file when the pack is enabled;
// packs/de/region reads the holidays from it.
//
// A new folder joins the embed pattern below when its first file arrives (K6: finance/,
// merchants/; K7: mail/, documents/, tasks/, levies/, retention/, cases/, emergency/, fees/,
// shipments/; K8: prompts/ and glossary.yaml; K9: legal/, regions/). The kinds of finance/ and
// merchants/ are declared in finance/port and subscriptions/port, prompts and glossary in
// internal/platform/prompts (imported below, so that the pack's own tests load those files),
// permits.sources in internal/platform/regimes/residencelaw (linked through packs/de/regimes); the
// others by the core module that reads them (mail.*, documents.*, tasks.*, levies,
// retention.rules, cases.*, emergency.steps, fees.*, shipments.*). The composition root binds them
// to the enabled pack's set.
package data

import (
	"embed"

	_ "github.com/siriusfreak/lifeholder/internal/platform/prompts" // the kinds prompts and glossary
)

// FS holds the catalogues, by folder: holidays/DE-BE.yaml, mail/senders.yaml,
// prompts/agent.system.yaml, legal/permits/sources.yaml (the statutes the permits page cites),
// regions/DE-BE/permits.yaml (Berlin's immigration office), ..., glossary.yaml.
//
//go:embed holidays finance merchants mail documents tasks levies retention cases emergency fees shipments prompts glossary.yaml legal regions
var FS embed.FS
