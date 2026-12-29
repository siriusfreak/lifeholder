package nl

import (
	"embed"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// texts is the pack's catalogue (ADR 0009 §2): the en and ru texts are edited here, the other
// locales in locales/<locale>.yaml (key: text), which it loads when registered. A partial nl locale:
// the pack's own texts in Dutch; the interface is not offered in Dutch until its coverage reaches
// the minimum (i18n.DefaultMinCoverage).
//
//go:embed locales
var overlayFiles embed.FS

var texts = i18n.Register("nl", i18n.Messages{
	"nl.disclaimer": {
		i18n.EN: "lifeholder helps you keep your own household's records. It is not tax, legal or financial advice, and no adviser has checked what it shows. Dutch values marked “to verify” have not been checked by a second reviewer yet. Check the official sources (Belastingdienst, Rijksoverheid) before you act.",
		i18n.RU: "lifeholder помогает вести дела вашего собственного хозяйства. Это не налоговая, юридическая или финансовая консультация, и консультант показанное не проверял. Нидерландские значения с пометкой «проверить» ещё не проверены вторым рецензентом. Сверяйтесь с официальными источниками (Belastingdienst, Rijksoverheid), прежде чем действовать.",
	},
	"region.appeal.nl.bezwaar": {i18n.EN: "Objection (bezwaar)", i18n.RU: "Возражение (bezwaar)"},
}).WithOverlays(overlayFiles, "locales")

// Texts is the pack's catalogue.
func Texts() *i18n.Catalogue { return texts }
