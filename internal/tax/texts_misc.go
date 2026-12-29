package tax

import (
	"maps"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts of the misc checks R135–R137 (rules_misc.go) and R104's §35a variant; German tax
// terms stay German in both languages (§9.8). Every text ends with what to do.

func init() {
	maps.Copy(findingTexts, miscTexts)
	maps.Copy(workRuleVariants, miscRuleVariants)
}

var miscTexts = map[string]texts{
	"R135.household": {
		i18n.RU: text{"Переезд {date}: {payee} {amount_eur} — услуга по §35a?",
			"Платёж {paid_on} ({amount_eur}) в пределах трёх месяцев от переезда похож на Umzugs-/Reinigungsdienst. Работа по счёту — haushaltsnahe Dienstleistung (§35a Abs. 2 EStG, BMF Anlage 1: Umzugsdienstleistungen für Privatpersonen): {rate} % Arbeitskosten, всего не больше {cap_eur} в год — здесь до {credit_eur}, если весь счёт — работа. Нужны счёт с отдельной строкой Arbeitskosten и безналичная оплата (§35a Abs. 5). Что сделать: есть ли счёт с долей работы? Если да — в реестре покупок отметьте строку как «35a haushaltsnah» и введите Arbeitskosten; если это товар — отметьте «не налоговое»."},
		i18n.EN: text{"Move on {date}: {payee} {amount_eur} — a §35a service?",
			"The payment on {paid_on} ({amount_eur}) within three months of the move looks like a removal or cleaning service. Its labour is a haushaltsnahe Dienstleistung (§35a Abs. 2 EStG, BMF Anlage 1: Umzugsdienstleistungen für Privatpersonen): {rate} % of the Arbeitskosten, at most {cap_eur} a year in all — here up to {credit_eur} if the whole invoice were labour. It needs an invoice showing the Arbeitskosten and a non-cash payment (§35a Abs. 5). What to do: is there an invoice with a labour part? If so, mark the line «35a haushaltsnah» in the purchase register and enter the Arbeitskosten; if it was goods, mark it «not tax-relevant»."},
	},
	"R135.craft": {
		i18n.RU: text{"Переезд {date}: {payee} {amount_eur} — Handwerkerleistung?",
			"Платёж {paid_on} ({amount_eur}) около переезда похож на Montage/Handwerker (сборка мебели, кухни, лампы, мелкий ремонт). Работа по счёту — Handwerkerleistung (§35a Abs. 3 EStG): {rate} % Arbeitskosten, не больше {cap_eur} в год — здесь до {credit_eur}. Материал и сама мебель не учитываются, только работа; нужны счёт с Arbeitskosten и безналичная оплата. Что сделать: есть ли счёт с долей работы? Если да — отметьте строку как «35a Handwerker» и введите Arbeitskosten; иначе — «не налоговое»."},
		i18n.EN: text{"Move on {date}: {payee} {amount_eur} — a Handwerkerleistung?",
			"The payment on {paid_on} ({amount_eur}) near the move looks like assembly or handyman work (furniture, kitchen, lamps, small repairs). Its labour is a Handwerkerleistung (§35a Abs. 3 EStG): {rate} % of the Arbeitskosten, at most {cap_eur} a year — here up to {credit_eur}. Only the labour counts, not the furniture or material; it needs an invoice showing the Arbeitskosten and a non-cash payment. What to do: is there an invoice with a labour part? If so, mark the line «35a Handwerker» and enter the Arbeitskosten; otherwise «not tax-relevant»."},
	},
	"R135.unclear": {
		i18n.RU: text{"Переезд {date}: {payee} {amount_eur} без получателя — что это было?",
			"Платёж {paid_on} через PayPal/Klarna без понятного получателя, в пределах трёх месяцев от переезда. Если это были грузчики, сборка мебели, уборка или Entrümpelung, работа по счёту даёт {rate} % Arbeitskosten (§35a Abs. 2: до 4.000 €, Abs. 3 Handwerker: до 1.200 € в год). Что сделать: найдите счёт к платежу; если это услуга с долей работы — отметьте строку как §35a и введите Arbeitskosten, иначе — «не налоговое»."},
		i18n.EN: text{"Move on {date}: {payee} {amount_eur} without a payee — what was it?",
			"A PayPal/Klarna payment on {paid_on} without a clear payee, within three months of the move. If it was movers, furniture assembly, cleaning or an Entrümpelung, the invoice's labour gives {rate} % of the Arbeitskosten (§35a Abs. 2: up to €4,000, Abs. 3 Handwerker: up to €1,200 a year). What to do: find the invoice for the payment; if it was a service with a labour part, mark the line §35a and enter the Arbeitskosten, otherwise «not tax-relevant»."},
	},
	"R104.no_office": {
		i18n.RU: text{"{person}: переезд {date} — не Werbungskosten, а §35a",
			"В календаре за год нет ни одного дня в офисе: переезд не сокращает дорогу на работу, поэтому как beruflich veranlasster Umzug (R 9.9 LStR) он вряд ли пройдёт. Работа перевозчика ({removal_eur}) — haushaltsnahe Dienstleistung (§35a Abs. 2 EStG): 20 % Arbeitskosten, здесь до {credit_eur}. Что сделать: отклоните Umzug в «Поездках», а счёт перевозчика отметьте в реестре покупок как «35a haushaltsnah» с Arbeitskosten. Если переезд всё же из-за работы (новое место, офис позже) — примите Umzug как обычно."},
		i18n.EN: text{"{person}: move on {date} — not Werbungskosten but §35a",
			"The calendar counts no office day this year: the move shortens no commute, so it hardly passes as a beruflich veranlasster Umzug (R 9.9 LStR). The movers' labour ({removal_eur}) is a haushaltsnahe Dienstleistung (§35a Abs. 2 EStG): 20 % of the Arbeitskosten, here up to {credit_eur}. What to do: dismiss the move in Trips and mark the removal invoice «35a haushaltsnah» with its Arbeitskosten in the purchase register. If the move was for work after all (new workplace, office days later), accept it as usual."},
	},
	"R136": {
		i18n.RU: text{"{person}: убытки по акциям могут зачесть {harvest_eur} прибыли {year}",
			"В {year} реализовано {gains_eur} прибыли по акциям (Aktientopf), а нереализованные убытки по акциям — {losses_eur} ({positions}). Продажа до {deadline} (расчёт T+2 в этом году) зачла бы до {harvest_eur}: налог меньше примерно на {effect_eur} (Abgeltungsteuer 25 % + Soli 5,5 %, KiSt {church} %). Убытки по акциям гасят только прибыль по акциям (§20 Abs. 6 Satz 4 EStG); убыток у другого немецкого банка нужно перенести Verlustbescheinigung до 15.12. (§43a Abs. 3). Это инвестиционное решение, не налоговое: налог откладывается (новая цена покупки ниже), комиссии и спред — ваши. Wash-sale-правила в Германии нет, но продажа должна быть настоящей: обратная покупка по заранее оговорённой цене не признаётся. Ограничение §20 Abs. 6 Satz 4 проверяет BVerfG (2 BvL 3/21): держите Bescheide открытыми — Einspruch с Ruhen des Verfahrens (§363 Abs. 2 AO) или Vorläufigkeitsvermerk (см. R096). Что сделать: решите сами, продавать ли; приложение ничего не продаёт."},
		i18n.EN: text{"{person}: share losses could offset {harvest_eur} of {year} gains",
			"{year} has {gains_eur} of realised share gains (Aktientopf) while the shares held show {losses_eur} of unrealised losses ({positions}). A sale by {deadline} (settling T+2 within the year) would offset up to {harvest_eur}: about {effect_eur} less tax (Abgeltungsteuer 25 % + Soli 5.5 %, KiSt {church} %). Share losses offset only share gains (§20 Abs. 6 Satz 4 EStG); a loss at another German bank needs its Verlustbescheinigung by 15 December (§43a Abs. 3). This is an investment decision, not a tax one: the tax is deferred (the new cost basis is lower), fees and spreads are yours. Germany has no wash-sale rule, but the sale must be real: a buy-back at a price agreed in advance is not recognised. The §20 Abs. 6 Satz 4 restriction is before the BVerfG (2 BvL 3/21): keep the Bescheide open — an Einspruch with Ruhen des Verfahrens (§363 Abs. 2 AO) or a Vorläufigkeitsvermerk (see R096). What to do: decide yourself whether to sell; the app sells nothing."},
	},
	"R136.joint": {
		i18n.RU: text{"Совместная декларация: убытки по акциям могут зачесть {harvest_eur} прибыли {year}",
			"При Zusammenveranlagung Finanzamt зачитывает убытки по акциям одного супруга против прибыли по акциям другого (§26b EStG; Aktientopf, §20 Abs. 6 Satz 4 EStG), Sparer-Pauschbetrag общий — 2 000 € (§20 Abs. 9 Satz 2). В {year} реализовано {gains_eur} прибыли по акциям (за вычетом уже реализованных убытков), нереализованные убытки по акциям — {losses_eur} ({positions}). Продажа до {deadline} (расчёт T+2 в этом году) зачла бы до {harvest_eur}: налог меньше примерно на {effect_eur} (Abgeltungsteuer 25 % + Soli 5,5 %, KiSt {church} %). Банк сам зачитывает между супругами только при общем Freistellungsauftrag (§43a Abs. 3 Satz 2 EStG); иначе — в декларации (Anlage KAP, §32d Abs. 4), а убыток у другого немецкого банка требует Verlustbescheinigung до 15.12. Это инвестиционное решение, не налоговое: налог откладывается, комиссии и спред — ваши. Wash-sale-правила в Германии нет, но продажа должна быть настоящей: обратная покупка по заранее оговорённой цене не признаётся. Ограничение §20 Abs. 6 Satz 4 проверяет BVerfG (2 BvL 3/21) — держите Bescheide открытыми (см. R096). Что сделать: решите сами, продавать ли; приложение ничего не продаёт."},
		i18n.EN: text{"Joint return: share losses could offset {harvest_eur} of {year} gains",
			"Assessed jointly, the Finanzamt sets one spouse's share losses against the other's share gains (§26b EStG; Aktientopf, §20 Abs. 6 Satz 4 EStG) and the Sparer-Pauschbetrag of €2,000 is shared (§20 Abs. 9 Satz 2). {year} has {gains_eur} of realised share gains (net of share losses already realised) while the shares held show {losses_eur} of unrealised losses ({positions}). A sale by {deadline} (settling T+2 within the year) would offset up to {harvest_eur}: about {effect_eur} less tax (Abgeltungsteuer 25 % + Soli 5.5 %, KiSt {church} %). A bank offsets across the spouses itself only under a joint Freistellungsauftrag (§43a Abs. 3 Satz 2 EStG); otherwise the return does it (Anlage KAP, §32d Abs. 4), and a loss at another German bank needs its Verlustbescheinigung by 15 December. This is an investment decision, not a tax one: the tax is deferred, fees and spreads are yours. Germany has no wash-sale rule, but the sale must be real: a buy-back at a price agreed in advance is not recognised. The §20 Abs. 6 Satz 4 restriction is before the BVerfG (2 BvL 3/21): keep the Bescheide open (see R096). What to do: decide yourself whether to sell; the app sells nothing."},
	},
	"R137.material": {
		i18n.RU: text{"{person}: Fünftelregelung для RSU {employer} {months} — около {saving_eur}",
			"RSU {months} на {extra_eur} обложены как обычная зарплата: с 2025 года работодатель не применяет Fünftelregelung в Lohnsteuerabzug, её применяет только Finanzamt по декларации. Как Arbeitslohn für mehrere Jahre (§34 Abs. 2 Nr. 4 EStG) засчитывается каждый транш, у которого от гранта до Vest больше 12 месяцев через два календарных года: {r137_basis}.{r137_others} По тарифу {year}: налог на zvE {zve_eur} — {normal_eur}, с §34 Abs. 1 (остаток {rest_eur} + пятая часть → {fifth_eur}) — {reduced_eur}; экономия около {saving_eur} вместе с Soli и KiSt. Что сделать: проверьте по Grant Agreement даты грантов этих траншей; если до Vest больше 12 месяцев — укажите сумму подходящих траншей ({extra_eur}) в Anlage N как «Arbeitslohn für mehrere Jahre» (в Lohnsteuerbescheinigung сумма остаётся в строке 3)."},
		i18n.EN: text{"{person}: Fünftelregelung for {employer} RSUs {months} — about {saving_eur}",
			"RSUs {months} worth {extra_eur} were taxed as ordinary wage: since 2025 the employer no longer applies the Fünftelregelung in the Lohnsteuerabzug, only the Finanzamt does, in the return. Each tranche with more than 12 months from grant to vest across two calendar years counts as Arbeitslohn für mehrere Jahre (§34 Abs. 2 Nr. 4 EStG): {r137_basis}.{r137_others} With the {year} tariff: tax on a zvE of {zve_eur} is {normal_eur}; with §34 Abs. 1 (remaining {rest_eur} plus a fifth → {fifth_eur}) it is {reduced_eur} — about {saving_eur} less with Soli and KiSt. What to do: check these tranches' grant dates in the grant agreement; if more than 12 months lie before the vest, enter the qualifying tranches ({extra_eur}) in Anlage N as «Arbeitslohn für mehrere Jahre» (the Lohnsteuerbescheinigung keeps it in line 3)."},
	},
	"R137.small": {
		i18n.RU: text{"{person}: Fünftelregelung для RSU {employer} {months} — эффект мал ({saving_eur})",
			"RSU {months} на {extra_eur}: {r137_basis}.{r137_others} По тарифу {year} §34 Abs. 1 снижает налог с {normal_eur} до {reduced_eur} — около {saving_eur} с Soli и KiSt. Условие §34 Abs. 2 Nr. 4: больше 12 месяцев от гранта до Vest через два календарных года. Что сделать: можно заявить {extra_eur} в Anlage N («Arbeitslohn für mehrere Jahre»), если условие выполнено; выигрыш небольшой."},
		i18n.EN: text{"{person}: Fünftelregelung for {employer} RSUs {months} — small effect ({saving_eur})",
			"RSUs {months} worth {extra_eur}: {r137_basis}.{r137_others} With the {year} tariff §34 Abs. 1 lowers the tax from {normal_eur} to {reduced_eur} — about {saving_eur} with Soli and KiSt. §34 Abs. 2 Nr. 4 requires more than 12 months from grant to vest spanning two calendar years. What to do: claim {extra_eur} in Anlage N («Arbeitslohn für mehrere Jahre») if that holds; the gain is small."},
	},
	"R137.linear": {
		i18n.RU: text{"{person}: Fünftelregelung для RSU {employer} — ≈0",
			"RSU {employer} в {year}: {all_months}, всего {total_eur}. Как многолетнюю оплату можно рассматривать {months} ({extra_eur}): {r137_basis}.{r137_others} Эффект ≈0, потому что zvE без них ({rest_eur}) уже в линейной зоне тарифа (42 % от {linear_eur}; выше — 45 %), и весь доход ({zve_eur}) остаётся в той же зоне: распределение на пять лет облагается той же ставкой (налог {normal_eur} против {reduced_eur}). Что сделать: ничего — заявлять §34 смысла нет, если zvE не станет заметно ниже (например, при большом убытке)."},
		i18n.EN: text{"{person}: Fünftelregelung for {employer} RSUs — ≈0",
			"{employer} RSUs in {year}: {all_months}, {total_eur} in all. As multi-year pay can count {months} ({extra_eur}): {r137_basis}.{r137_others} The effect is ≈0 because the zvE without them ({rest_eur}) already lies in a linear zone of the tariff (42 % from {linear_eur}; 45 % higher up) and the whole income ({zve_eur}) stays in that zone: spreading it over five years meets the same rate (tax {normal_eur} vs. {reduced_eur}). What to do: nothing — claiming §34 is pointless unless the zvE ends up much lower (a large loss, say)."},
	},
	"R137.regular": {
		i18n.RU: text{"{person}: RSU {employer} — не видно транша с vesting дольше 12 месяцев",
			"RSU {employer} в {year}: {months}, всего {total_eur}; Vest раньше: {prior_months}. {r137_none} §34 Abs. 2 Nr. 4 EStG требует больше 12 месяцев от гранта до Vest через два календарных года (каждый транш отдельно). Если бы самый крупный транш ({extra_eur}) подходил, §34 Abs. 1 сэкономил бы около {saving_eur} (налог {normal_eur} → {reduced_eur}). Что сделать: проверьте даты грантов по Grant Agreement; заявляйте §34 только для транша, у которого от гранта до Vest больше 12 месяцев."},
		i18n.EN: text{"{person}: {employer} RSUs — no tranche over 12 months evident",
			"{employer} RSUs in {year}: {months}, {total_eur} in all; earlier vests: {prior_months}. {r137_none} §34 Abs. 2 Nr. 4 EStG needs more than 12 months from grant to vest across two calendar years (each tranche on its own). Had the largest tranche ({extra_eur}) qualified, §34 Abs. 1 would save about {saving_eur} (tax {normal_eur} → {reduced_eur}). What to do: check the grant dates in the grant agreement; claim §34 only for a tranche with more than 12 months from grant to vest."},
	},
}

func init() {
	paramPhrases["r137_basis"] = map[string]phrase{
		FuenftelGrant: {i18n.RU: "срок от гранта до Vest известен и больше 12 месяцев",
			i18n.EN: "its vesting period from the grant is known and exceeds 12 months"},
		FuenftelEmployment: {i18n.RU: "допущение — грант в начале работы у {employer} ({since_month}, первая зарплатная ведомость в данных), значит до Vest больше 12 месяцев; дата гранта неизвестна: транш более позднего (refresh) гранта подходит, только если от его гранта до Vest тоже больше 12 месяцев, проверьте (ровно 12 месяцев не достаточно). Транши одного гранта, выплачиваемые в разные годы, §34 не исключают",
			i18n.EN: "assumed — a grant at the start of the {employer} employment ({since_month}, the first payslip in the data), so more than 12 months lie before the vest; the grant date is unknown: a tranche of a later (refresh) grant qualifies only with more than 12 months from its own grant, check it (exactly 12 months is not enough). Tranches of one grant vesting in different years do not exclude §34"},
		FuenftelCliff: {i18n.RU: "допущение — это первый Vest {employer} в данных, поэтому он принят за cliff после года и более с гранта; дата гранта неизвестна, проверьте её (cliff ровно 12 месяцев не подходит)",
			i18n.EN: "assumed — it is the first {employer} vest in the data, so it is taken as the cliff after a year or more from the grant; the grant date is unknown, check it (a cliff of exactly 12 months is not enough)"},
		FuenftelMixed: {i18n.RU: "часть траншей — по известному сроку гранта, остальные — по допущению (дата гранта неизвестна, проверьте её)",
			i18n.EN: "some by their known vesting period, the others by assumption (their grant date is unknown, check it)"},
		"": {i18n.RU: "проверьте срок vesting по Grant Agreement", i18n.EN: "check the vesting period in the grant agreement"},
	}
	paramPhrases["r137_others"] = map[string]phrase{
		"some": {i18n.RU: " Транши {other_months} ({other_eur}) не учтены: без даты гранта больше 12 месяцев допускается только для первого Vest; транш того же гранта тоже подходит, если от гранта до Vest больше 12 месяцев.",
			i18n.EN: " The tranches {other_months} ({other_eur}) are left out: without a grant date only the first vest is assumed to have more than 12 months behind it; a tranche of the same grant qualifies too if more than 12 months lie between grant and vest."},
		"early": {i18n.RU: " Транши {other_months} ({other_eur}) не учтены: они в пределах 12 месяцев от начала работы ({since_month}), грант не может быть раньше (если работа началась раньше первой ведомости в данных — проверьте).",
			i18n.EN: " The tranches {other_months} ({other_eur}) are left out: they vested within 12 months of the employment's start ({since_month}), and no grant lies before it (if the employment began before the first payslip in the data, check)."},
		"grant": {i18n.RU: " Транши {other_months} ({other_eur}) не учтены: от их гранта до Vest не больше 12 месяцев.",
			i18n.EN: " The tranches {other_months} ({other_eur}) are left out: no more than 12 months lie between their grant and vest."},
		"none": {i18n.RU: "", i18n.EN: ""},
		"":     {i18n.RU: "", i18n.EN: ""},
	}
	paramPhrases["r137_none"] = map[string]phrase{
		"early": {i18n.RU: "Все транши — в пределах 12 месяцев от начала работы ({since_month}, первая ведомость в данных): грант не может быть раньше (если работа началась раньше — проверьте).",
			i18n.EN: "Every tranche vested within 12 months of the employment's start ({since_month}, the first payslip in the data): no grant lies before it (if the employment began earlier, check)."},
		"grant": {i18n.RU: "От гранта до Vest ни у одного транша не больше 12 месяцев.",
			i18n.EN: "No tranche has more than 12 months between its grant and vest."},
		"prior": {i18n.RU: "Даты грантов неизвестны, а Vest у {employer} были и раньше, поэтому ни один транш не принят за cliff; транш подходит, если от его гранта до Vest больше 12 месяцев.",
			i18n.EN: "The grant dates are unknown and {employer} shares vested before, so none of these is taken as a cliff; a tranche qualifies if more than 12 months lie between its grant and vest."},
		"": {i18n.RU: "Даты грантов неизвестны.", i18n.EN: "The grant dates are unknown."},
	}
}
