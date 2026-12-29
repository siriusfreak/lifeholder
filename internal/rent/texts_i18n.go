package rent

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

var texts = i18n.Register("rent", i18n.Messages{
	"step_task.notes": {i18n.EN: "The bank shows %s instead of %s per month. Record what it was in the rent history.", i18n.RU: "Банк показывает %s вместо %s в месяц. Отметьте причину в истории аренды."},
	"step_task.title": {i18n.EN: "Rent went up from %s (%s): what was it?", i18n.RU: "Аренда выросла с %s (%s): что это было?"},
}).WithOverlays(overlayFiles, "locales")
