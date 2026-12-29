package tax

import (
	"maps"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts of the häusliches Arbeitszimmer (R120–R122, rules_arbeitszimmer.go), merged into
// findingTexts. Every text ends with what to do. German tax terms stay German in both languages.

func init() {
	maps.Copy(findingTexts, azTexts)
	maps.Copy(workRuleVariants, azRuleVariants)
}

var azTexts = map[string]texts{
	"R120": {
		i18n.RU: text{"{person}: возможно, выгоднее häusliches Arbeitszimmer",
			"В календаре {home_days} дней работы из дома ({share_pct} % рабочих дней). Если у вас отдельная комната только для работы и она — Mittelpunkt всей вашей работы, можно вычесть вместо Tagespauschale ({tages_eur}) фактические расходы на комнату или Jahrespauschale {pauschale_eur} (§4 Abs. 5 Nr. 6b EStG). Что сделать: откройте «Налоги → Arbeitszimmer», укажите площадь комнаты и квартиры и ответьте на вопросы."},
		i18n.EN: text{"{person}: a häusliches Arbeitszimmer may be worth more",
			"The calendar shows {home_days} days worked from home ({share_pct} % of working days). If you have a separate room used only for work and it is the Mittelpunkt of all your work, you can deduct the room's actual costs or the Jahrespauschale of {pauschale_eur} instead of the Tagespauschale ({tages_eur}) (§4 Abs. 5 Nr. 6b EStG). What to do: open Tax → Arbeitszimmer, enter the room's and the flat's m² and answer the questions."},
	},
	"R120.actual_only": {
		i18n.RU: text{"{person}: Arbeitszimmer — только если фактические расходы выше {pauschale_eur}",
			"В календаре {home_days} дней из дома: Tagespauschale уже даёт максимум {tages_eur}, столько же, сколько Jahrespauschale. Выгода будет, только если доля аренды, отопления, электричества и т. п. для комнаты больше. Что сделать: если у вас отдельная рабочая комната, откройте «Налоги → Arbeitszimmer» и сравните."},
		i18n.EN: text{"{person}: an Arbeitszimmer helps only if its actual costs exceed {pauschale_eur}",
			"The calendar shows {home_days} days at home: the Tagespauschale already reaches its maximum of {tages_eur}, the same as the Jahrespauschale. Only a higher room share of rent, heating, power and the like would add more. What to do: if you have a separate work room, open Tax → Arbeitszimmer and compare."},
	},
	"R121.incomplete": {
		i18n.RU: text{"{person}: заполните данные Arbeitszimmer",
			"Комната учитывается, только если указаны периоды с площадью и подтверждено: комната отдельная (не проходная, не рабочий угол), используется для работы почти полностью (личное < 10 %) и это Mittelpunkt всей работы (BMF 15.08.2023 Rn. 3, 4, 12). До этого считается Tagespauschale. Что сделать: в «Налоги → Arbeitszimmer» ответьте на вопросы."},
		i18n.EN: text{"{person}: complete your Arbeitszimmer data",
			"The room counts only with periods and their m² and once you confirm: a separate room (not a passage room or a work corner), used almost only for work (private use < 10 %), the Mittelpunkt of all your work (BMF 15.08.2023 Rn. 3, 4, 12). Until then the Tagespauschale counts. What to do: answer the questions in Tax → Arbeitszimmer."},
	},
	"R121.not_qualified": {
		i18n.RU: text{"{person}: Arbeitszimmer не подходит — считается Tagespauschale",
			"По вашим ответам комната не отвечает условиям §4 Abs. 5 Nr. 6b EStG (отдельная, почти только для работы, Mittelpunkt). Расходы на комнату и Jahrespauschale не вычитаются; за дни работы из дома остаётся Tagespauschale 6 € (до 210 дней). Что сделать: ничего, если ответы верны; иначе исправьте их в «Налоги → Arbeitszimmer»."},
		i18n.EN: text{"{person}: the Arbeitszimmer does not qualify — the Tagespauschale counts",
			"By your answers the room does not meet §4 Abs. 5 Nr. 6b EStG (separate, almost only for work, the Mittelpunkt). Room costs and the Jahrespauschale are not deductible; the €6 Tagespauschale (up to 210 days) remains for days worked at home. What to do: nothing if the answers are right; otherwise correct them in Tax → Arbeitszimmer."},
	},
	"R121.evidence": {
		i18n.RU: text{"{person}: календарь не подтверждает Mittelpunkt",
			"Вы отметили, что дома и в офисе делаете одну и ту же работу. Тогда Mittelpunkt дома, только если дома проходит больше половины рабочего времени (BMF Rn. 14), а в календаре за эти месяцы {home_days} дней дома и {away_days} в офисе и в поездках ({share_pct} % дома). Что сделать: проверьте разметку дней в календаре или ответ про Mittelpunkt; Finanzamt может запросить подтверждение."},
		i18n.EN: text{"{person}: the calendar does not back the Mittelpunkt",
			"You said you do the same work at home and at the office. Then the Mittelpunkt is at home only when more than half of the working time is spent there (BMF Rn. 14), but these months show {home_days} days at home and {away_days} at the office or travelling ({share_pct} % at home). What to do: check the workday marks in the calendar or the Mittelpunkt answer; the Finanzamt may ask for proof."},
	},
	"R122.actual": {
		i18n.RU: text{"{person}: Arbeitszimmer — фактические расходы {amount_eur}",
			"За {months} мес. доля расходов на комнату {actual_room_eur} (вместе с Tagespauschale за остальные месяцы {actual_eur}) больше Jahrespauschale {pauschale_room_eur} (вместе с Tagespauschale {pauschale_eur}) и одной Tagespauschale ({tages_only_eur}). Итого {total_eur}, из них Tagespauschale за {tages_days} дн. вне этих месяцев {tages_eur}. Что сделать: в ELSTER впишите {amount_eur} в Anlage N, Kz {kz} (Zeile 57 в 2025), сохраните чеки и договор аренды; дни homeoffice этих месяцев в Zeilen 58–59 не указывайте."},
		i18n.EN: text{"{person}: Arbeitszimmer — actual costs of {amount_eur}",
			"For {months} months the room's share of the costs, {actual_room_eur} ({actual_eur} with the Tagespauschale of the other months), beats the Jahrespauschale of {pauschale_room_eur} ({pauschale_eur} with the Tagespauschale) and the Tagespauschale alone ({tages_only_eur}). In total {total_eur}, of which {tages_eur} Tagespauschale for {tages_days} days outside those months. What to do: enter {amount_eur} in Anlage N, Kz {kz} (Zeile 57 in 2025) in ELSTER, keep the receipts and the lease; leave the home-office days of those months out of Zeilen 58–59."},
	},
	"R122.pauschale": {
		i18n.RU: text{"{person}: Arbeitszimmer — Jahrespauschale {amount_eur}",
			"Jahrespauschale за {months} мес. (1/12 за каждый месяц, §4 Abs. 5 Nr. 6b S. 4 EStG) выгоднее фактических расходов на комнату {actual_room_eur} ({actual_eur} с Tagespauschale) и одной Tagespauschale ({tages_only_eur}). Итого {total_eur}, из них Tagespauschale за {tages_days} дн. вне этих месяцев {tages_eur}. Что сделать: в ELSTER впишите {amount_eur} в Anlage N, Kz {kz} (Zeile 57 в 2025); дни homeoffice этих месяцев в Zeilen 58–59 не указывайте."},
		i18n.EN: text{"{person}: Arbeitszimmer — Jahrespauschale of {amount_eur}",
			"The Jahrespauschale for {months} months (a twelfth per month, §4 Abs. 5 Nr. 6b S. 4 EStG) beats the room's actual costs of {actual_room_eur} ({actual_eur} with the Tagespauschale) and the Tagespauschale alone ({tages_only_eur}). In total {total_eur}, of which {tages_eur} Tagespauschale for {tages_days} days outside those months. What to do: enter {amount_eur} in Anlage N, Kz {kz} (Zeile 57 in 2025) in ELSTER; leave the home-office days of those months out of Zeilen 58–59."},
	},
	"R122.tagespauschale": {
		i18n.RU: text{"{person}: Tagespauschale выгоднее Arbeitszimmer",
			"Tagespauschale ({tages_only_eur}) не меньше варианта с Jahrespauschale {pauschale_room_eur} ({pauschale_eur} вместе с Tagespauschale за остальные месяцы) и варианта с фактическими расходами на комнату {actual_room_eur} ({actual_eur} вместе с Tagespauschale), поэтому учитывается она: оба вычета за один период нельзя (§4 Abs. 5 Nr. 6c S. 3 EStG). Что сделать: ничего; если расходы найдены не все, добавьте их в «Налоги → Arbeitszimmer»."},
		i18n.EN: text{"{person}: the Tagespauschale beats the Arbeitszimmer",
			"The Tagespauschale ({tages_only_eur}) is at least the option with the Jahrespauschale of {pauschale_room_eur} ({pauschale_eur} with the Tagespauschale of the other months) and the one with the room's actual costs of {actual_room_eur} ({actual_eur} with the Tagespauschale), so it counts: both for the same period are not allowed (§4 Abs. 5 Nr. 6c S. 3 EStG). What to do: nothing; if costs are missing, add them in Tax → Arbeitszimmer."},
	},
}
