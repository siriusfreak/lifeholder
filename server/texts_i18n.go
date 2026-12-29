package server

import (
	"embed"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// texts is the unit's catalogue (ADR 0009 §2, sweep lhcodemod keys): the en and ru texts are
// edited here, other locales in locales/<locale>.yaml (key: text), which it loads when registered.
// A new text is a new key; go run ./cmd/lhcodemod keys moves new i18n.Text literals here.
//
//go:embed locales
var overlayFiles embed.FS

var texts = i18n.Register("cmd.lifeholder", i18n.Messages{
	"emergency_binder_everything_i_see": {i18n.RU: "Папка на случай ЧП — всё, что я вижу", i18n.EN: "Emergency binder — everything I see"},
	"emergency_binder_mine_only":        {i18n.RU: "Папка на случай ЧП — только моё", i18n.EN: "Emergency binder — mine only"},
	"tax_filling_sheet":                 {i18n.RU: "Налоги %d: лист заполнения (Ausfüllhilfe)", i18n.EN: "Tax %d: filling sheet (Ausfüllhilfe)"},
}).WithOverlays(overlayFiles, "locales")
