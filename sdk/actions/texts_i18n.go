package actions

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

var texts = i18n.Register("platform.actions", i18n.Messages{
	"do_not_plan_it_the_person": {i18n.RU: "do not plan it; the person can change it in lifeholder, Система → Агенты → Автономия (System → Agents → Autonomy in the English UI)", i18n.EN: "do not plan it; the person can change it in lifeholder, System → Agents → Autonomy"},
}).WithOverlays(overlayFiles, "locales")
