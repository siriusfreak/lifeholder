package emergency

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

var texts = i18n.Register("emergency", i18n.Messages{
	"the_other_members_of_your_household": {i18n.EN: "the other members of your household", i18n.RU: "другим членам семьи"},
	// The to-dos of the dead-man switch (check.go, service.go): fmt verbs, the same arguments in
	// every locale.
	"warn_title": {i18n.EN: "Emergency binder opens to %s on %s", i18n.RU: "Папка на случай ЧП откроется (%s) %s"},
	"warn_notes": {i18n.EN: "You have not opened Lifeholder for a while; after %d days without you, the items you marked " +
		"for the emergency binder become visible to %s. If all is well, just open the app: the binder stays " +
		"closed. Mail and unmarked items are never shown.",
		i18n.RU: "Вы давно не открывали Lifeholder: через %d дн. без вас отмеченные для папки записи станут видны " +
			"(%s). Если всё в порядке, просто откройте приложение — папка останется закрытой. Почта и неотмеченные " +
			"записи не раскрываются никогда."},
	"released_title": {i18n.EN: "%s's emergency binder is open", i18n.RU: "%s: открыта папка на случай ЧП"},
	"released_notes": {i18n.EN: "%s has not opened Lifeholder for %d days, so the items they marked for the emergency binder " +
		"are now visible to you under «Emergency binder» (print it from there). Mail and items they did not " +
		"mark stay private. The binder closes again when %s opens the app.",
		i18n.RU: "%s не открывал(а) Lifeholder %d дн., поэтому отмеченные для папки записи теперь видны вам в " +
			"разделе «Папка ЧП» (оттуда её можно распечатать). Почта и неотмеченные записи остаются личными. Папка " +
			"закроется снова, когда %s откроет приложение."},
	"returned_title": {i18n.EN: "Your emergency binder was open to %s since %s", i18n.RU: "Папка на случай ЧП была открыта (%s) с %s"},
	"returned_notes": {i18n.EN: "The dead-man switch fired while you were away; your marked items were visible to %s. They are " +
		"private again now. Check the switch's period under «Emergency binder».",
		i18n.RU: "Пока вас не было, сработал таймер: отмеченные записи были видны (%s). Сейчас они снова личные. " +
			"Проверьте срок таймера в разделе «Папка ЧП»."},
	"review_title": {i18n.EN: "Review the emergency binder", i18n.RU: "Проверить папку на случай ЧП"},
	"review_notes": {i18n.EN: "Once a year: are the accounts, contracts, insurances and contacts still right, and is it clear where " +
		"the originals are kept? Press «Reviewed» under «Emergency binder». Never write passwords into it.",
		i18n.RU: "Раз в год: актуальны ли счета, договоры, страховки и контакты, понятно ли, где лежат оригиналы? " +
			"Нажмите «Проверено» в разделе «Папка ЧП». Пароли туда не записывайте."},
}).WithOverlays(overlayFiles, "locales")
