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

var texts = i18n.Register("de.regimes.rent", i18n.Messages{
	"above_the_kappungsgrenze":    {i18n.EN: "above the Kappungsgrenze", i18n.RU: "выше Kappungsgrenze"},
	"above_the_mietspiegel_value": {i18n.EN: "above the Mietspiegel value", i18n.RU: "выше значения Mietspiegel"},
	"more_than_the_index_allows":  {i18n.EN: "more than the index allows", i18n.RU: "больше, чем позволяет индекс"},
	"the_request_looks_void":      {i18n.EN: "the request looks void", i18n.RU: "требование, похоже, недействительно"},
	"reply_task.title":            {i18n.EN: "%s (%s): answer by %s", i18n.RU: "%s (%s): ответить до %s"},
	"reply_task.title_index":      {i18n.EN: "%s (%s): check the index change", i18n.RU: "%s (%s): проверить изменение по индексу"},
	"reply_task.notes":            {i18n.EN: "Requested %s from %s. Most you have to accept on the entered figures: %s.", i18n.RU: "Требуют %s с %s. Максимум, с которым нужно согласиться по введённым данным: %s."},
	"reply_task.found":            {i18n.EN: " Found: %s.", i18n.RU: " Найдено: %s."},
	"reply_task.letters":          {i18n.EN: " The answer letters (consent, partial consent, refusal) are on the Rent page.", i18n.RU: " Письма-ответы (согласие, частичное согласие, отказ) — на странице «Аренда»."},
	"start_rent_task.title":       {i18n.EN: "Mietpreisbremse (%s): Rüge by %s", i18n.RU: "Mietpreisbremse (%s): Rüge до %s"},
	"start_rent_task.notes":       {i18n.EN: "The start rent %s exceeds the §556d BGB cap %s by %s per month (on the Mietspiegel value you entered). A Rüge in text form within 30 months of the start recovers the excess from the start (§556g Abs. 2 BGB). The letter is on the Rent page; check the figures with a Mieterverein first.", i18n.RU: "Стартовая аренда %s превышает предел §556d BGB %s на %s в месяц (по введённому значению Mietspiegel). Rüge в текстовой форме в течение 30 месяцев с начала позволяет вернуть переплату с самого начала (§556g Abs. 2 BGB). Письмо — на странице «Аренда»; цифры лучше сначала проверить в Mieterverein."},
	"heat_task.title":             {i18n.EN: "Heizkosten: deduct %s (%s)", i18n.RU: "Heizkosten: вычесть %s (%s)"},
	"heat_task.notes":             {i18n.EN: "The heating and hot-water costs (%s) are not billed by consumption: §12 Abs. 1 HeizkostenV lets you cut your share by %s %%. Object in writing", i18n.RU: "Отопление и горячая вода (%s) рассчитаны не по потреблению: §12 Abs. 1 HeizkostenV позволяет сократить вашу долю на %s %%. Возразите письменно"},
	"heat_task.by":                {i18n.EN: " by %s (§556 Abs. 3 BGB)", i18n.RU: " до %s (§556 Abs. 3 BGB)"},
	"heat_task.letter":            {i18n.EN: "; the letter is on the Rent page.", i18n.RU: "; письмо — на странице «Аренда»."},
	"step_task.title":             {i18n.EN: "Rent went up from %s (%s): what was it?", i18n.RU: "Аренда выросла с %s (%s): что это было?"},
	"step_task.notes":             {i18n.EN: "The bank shows %s instead of %s per month. Record what it was (Mieterhöhung §558, Staffel, Index, Betriebskosten advance §560, modernisation §559) — a §558 increase needs your consent first; paying it without one may count as consent.", i18n.RU: "Банк показывает %s вместо %s в месяц. Отметьте причину (Mieterhöhung §558, Staffel, индекс, аванс Betriebskosten §560, модернизация §559) — для §558 нужно ваше согласие; оплата без него может считаться согласием."},
	"explain.reply_by":            {i18n.EN: "You have until %s to answer (§558b Abs. 2 BGB: the end of the second calendar month after the letter reached you). Without consent by then the landlord may sue for it within three further months (until %s).", i18n.RU: "Ответить нужно до %s (§558b Abs. 2 BGB: конец второго календарного месяца после получения письма). Без согласия арендодатель может подать иск в течение ещё трёх месяцев (до %s)."},
	"explain.consent":             {i18n.EN: "Consent binds you: the new rent is owed from %s. Partial consent is allowed; the landlord may sue only for the rest.", i18n.RU: "Согласие обязывает: новая аренда причитается с %s. Частичное согласие допустимо; оспорить арендодатель может только остаток."},
	"explain.reject":              {i18n.EN: "Keep paying the old rent. If the landlord sues, the court decides on the comparative rent; a Mieterverein can check the letter first.", i18n.RU: "Продолжайте платить прежнюю аренду. Если арендодатель подаст иск, суд решит по сравнительной аренде; письмо можно сначала проверить в Mieterverein."},
	"explain.notice":              {i18n.EN: "Instead you may give notice until %s, for the end of the month after next (§561 BGB); the increase then does not apply.", i18n.RU: "Вместо этого можно расторгнуть договор до %s — к концу следующего за ним месяца (§561 BGB); повышение тогда не действует."},
	"explain.sign":                {i18n.EN: "Every tenant named in the contract signs. Send it so that receipt can be proven (Einwurf-Einschreiben or by hand with a witness).", i18n.RU: "Подписывают все арендаторы из договора. Отправьте так, чтобы получение можно было доказать (Einwurf-Einschreiben или лично при свидетеле)."},
	"explain.ruege":               {i18n.EN: "The Rüge must be in text form (§556g Abs. 4 BGB). Sent within 30 months of the start, it recovers the excess from the start; later only from its receipt. The landlord may rely on a higher previous rent or the new-build/modernisation exceptions only if he told you before you signed (§556g Abs. 1a). The Mietspiegel value at the start decides — check it, ideally with a Mieterverein.", i18n.RU: "Rüge подаётся в текстовой форме (§556g Abs. 4 BGB). Если она отправлена в течение 30 месяцев с начала аренды, переплату можно вернуть с начала; позже — только с момента её получения. Сослаться на более высокую прежнюю аренду или исключения для новостроек/модернизации арендодатель может, лишь если сообщил о них до подписания договора (§556g Abs. 1a). Решает значение Mietspiegel на дату начала — проверьте его, лучше с Mieterverein."},
	"explain.objection":           {i18n.EN: "Objections must reach the landlord within twelve months of receiving the statement (§556 Abs. 3 Satz 5 BGB)", i18n.RU: "Возражения должны дойти до арендодателя в течение двенадцати месяцев после получения расчёта (§556 Abs. 3 Satz 5 BGB)"},
	"explain.objection_by":        {i18n.EN: " — here by %s", i18n.RU: " — здесь до %s"},
	"explain.objection_rest":      {i18n.EN: ". The heating cut you simply deduct from the back payment (or add to the credit). The comparison values are averages, not limits: a high position is a reason to inspect the receipts, not proof of an error.", i18n.RU: ". Сокращение по отоплению просто вычтите из доплаты (или прибавьте к возврату). Сравнительные значения — средние, а не пределы: высокая позиция — повод проверить документы, а не доказательство ошибки."},
}).WithOverlays(overlayFiles, "locales")
