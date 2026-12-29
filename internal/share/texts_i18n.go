package share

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

var texts = i18n.Register("share.member", i18n.Messages{
	"lifeholder_closed_the_link_s_on":   {i18n.EN: "Lifeholder closed the link «%s» on %s: someone typed a wrong PIN %d times. Make a new link with a new PIN if the recipient still needs the documents; see the access log under «Share».", i18n.RU: "Lifeholder закрыл ссылку «%s» %s: PIN ввели неверно %d раз. Если получателю ещё нужны документы, сделайте новую ссылку с новым PIN; журнал доступа — в разделе «Поделиться»."},
	"lifeholder_closed_the_link_s_on_2": {i18n.EN: "Lifeholder closed the link «%s» on %s. Opened %d times, %d downloads. Make a new link under «Share» if it is still needed.", i18n.RU: "Lifeholder закрыл ссылку «%s» %s. Открытий: %d, скачиваний: %d. Если ещё нужно — сделайте новую ссылку в разделе «Поделиться»."},
	"share_link_for_s_expired":          {i18n.EN: "Share link for «%s» expired", i18n.RU: "Ссылка для «%s» истекла"},
	"share_link_for_s_locked_after":     {i18n.EN: "Share link for «%s» locked after %d wrong PINs", i18n.RU: "Ссылка для «%s» заблокирована: %d неверных PIN"},
}).WithOverlays(overlayFiles, "locales")
