package tax

import "github.com/siriusfreak/lifeholder/sdk/i18n"

// Texts of R095–R099 (rules_bescheid.go), merged into findingTexts by init. German tax terms stay
// German in both languages (§9.8); every detail ends with what to do.
var bescheidTexts = map[string]texts{
	"R095.row_worse": {
		i18n.RU: text{"Bescheid от {date}: {field} — {theirs_eur} вместо {ours_eur}",
			"Finanzamt учёл {theirs_eur}, а по нашему листу заполнения {ours_eur} (разница {diff_eur}) — это не в нашу пользу. Что сделать: проверьте Erläuterungen в Bescheid; если расходы подтверждены документами, подайте Einspruch в течение месяца после Bekanntgabe (§355 Abs. 1 AO) — черновик на вкладке «Bescheid»."},
		i18n.EN: text{"Bescheid of {date}: {field} — {theirs_eur} instead of {ours_eur}",
			"The Finanzamt used {theirs_eur}; our filing sheet has {ours_eur} (difference {diff_eur}), to our disadvantage. What to do: read the Erläuterungen; if the figure is backed by documents, file an Einspruch within one month of the Bekanntgabe (§355 Abs. 1 AO) — a draft is on the «Bescheid» tab."},
	},
	"R095.row_better": {
		i18n.RU: text{"Bescheid от {date}: {field} — {theirs_eur} вместо {ours_eur}",
			"Finanzamt учёл {theirs_eur}, а по нашему листу {ours_eur} (разница {diff_eur}) — в нашу пользу или без влияния на налог. Что сделать: ничего; проверьте, не изменились ли данные после подачи."},
		i18n.EN: text{"Bescheid of {date}: {field} — {theirs_eur} instead of {ours_eur}",
			"The Finanzamt used {theirs_eur}; our sheet has {ours_eur} (difference {diff_eur}), in our favour or without effect. What to do: nothing; check whether the data changed after filing."},
	},
	"R095.tax_higher": {
		i18n.RU: text{"Bescheid от {date}: налог на {diff_eur} выше расчёта",
			"Festsetzung (Einkommensteuer, Soli, Kirchensteuer): {theirs_eur}, наш расчёт по тем же данным: {ours_eur}. Что сделать: сравните строки Besteuerungsgrundlagen с листом заполнения; если Finanzamt не учёл заявленное, подайте Einspruch до конца срока (черновик на вкладке «Bescheid»). Расхождение может быть и из-за данных, добавленных после подачи."},
		i18n.EN: text{"Bescheid of {date}: tax {diff_eur} above our estimate",
			"Festsetzung (Einkommensteuer, Soli, Kirchensteuer): {theirs_eur}; our calculation on the same data: {ours_eur}. What to do: compare the Besteuerungsgrundlagen with the filing sheet; if the Finanzamt left out what was declared, file an Einspruch before the deadline (draft on the «Bescheid» tab). The gap may also come from data added after filing."},
	},
	"R095.tax_lower": {
		i18n.RU: text{"Bescheid от {date}: налог на {diff_eur} ниже расчёта",
			"Festsetzung {theirs_eur}, наш расчёт {ours_eur}. Что сделать: ничего не нужно; при Vorbehalt der Nachprüfung Finanzamt может ещё изменить Bescheid."},
		i18n.EN: text{"Bescheid of {date}: tax {diff_eur} below our estimate",
			"Festsetzung {theirs_eur}, our calculation {ours_eur}. What to do: nothing; under a Vorbehalt der Nachprüfung the Finanzamt may still change it."},
	},
	"R095.matches": {
		i18n.RU: text{"Bescheid от {date} совпадает с расчётом",
			"Festsetzung {theirs_eur}, наш расчёт {ours_eur}. Что сделать: ничего; Bescheid можно отметить как проверенный."},
		i18n.EN: text{"Bescheid of {date} matches our calculation",
			"Festsetzung {theirs_eur}, our calculation {ours_eur}. What to do: nothing; the Bescheid can be marked as checked."},
	},
	"R095.deviation_note": {
		i18n.RU: text{"Bescheid от {date}: Finanzamt отступил от декларации",
			"В Erläuterungen: «{text}». Цифры, которые мы смогли прочитать, с расчётом совпадают. Что сделать: прочитайте пояснение и решите, нужен ли Einspruch (один месяц после Bekanntgabe)."},
		i18n.EN: text{"Bescheid of {date}: the Finanzamt departed from the return",
			"The Erläuterungen say: «{text}». The figures we could read match our calculation. What to do: read the explanation and decide whether an Einspruch is needed (one month after the Bekanntgabe)."},
	},
	"R096.appeal_running": {
		i18n.RU: text{"Einspruchsfrist до {deadline}",
			"Bekanntgabe считается {date} (§122 Abs. 2 Nr. 1 AO: дата Bescheid + 4 дня с 2025 года, перенос с выходных и праздников); Einspruch возможен месяц (§355 Abs. 1 AO). Расхождений с расчётом нет. Что сделать: ничего, если вы согласны с Bescheid."},
		i18n.EN: text{"Einspruch possible until {deadline}",
			"The Bekanntgabe counts as {date} (§122 Abs. 2 Nr. 1 AO: notice date + 4 days since 2025, moved off weekends and holidays); an Einspruch is possible for one month (§355 Abs. 1 AO). No differences from our calculation. What to do: nothing if you agree."},
	},
	"R096.appeal_action": {
		i18n.RU: text{"Einspruch подать до {deadline}",
			"Bescheid расходится с декларацией. Bekanntgabe: {date} (§122 Abs. 2 Nr. 1 AO), срок Einspruch — один месяц (§355 Abs. 1 AO). Что сделать: проверьте расхождения, откройте черновик Einspruch на вкладке «Bescheid», подпишите (при совместной оценке — оба) и отправьте через ELSTER или письмом до срока."},
		i18n.EN: text{"File the Einspruch by {deadline}",
			"The Bescheid differs from the return. Bekanntgabe: {date} (§122 Abs. 2 Nr. 1 AO); the Einspruch period is one month (§355 Abs. 1 AO). What to do: check the differences, open the Einspruch draft on the «Bescheid» tab, sign (both spouses for a joint assessment) and send it via ELSTER or by letter before the deadline."},
	},
	"R096.provisional": {
		i18n.RU: text{"Bescheid частично vorläufig (§165 AO)",
			"Vorläufigkeitsvermerk: «{text}». По этим пунктам Bescheid изменится автоматически, если суд решит в пользу налогоплательщиков. Что сделать: Einspruch по этим пунктам не нужен."},
		i18n.EN: text{"Bescheid partly provisional (§165 AO)",
			"Vorläufigkeitsvermerk: «{text}». On these points the Bescheid will change by itself if the courts decide for taxpayers. What to do: no Einspruch is needed for them."},
	},
	"R096.review_reserve": {
		i18n.RU: text{"Bescheid под Vorbehalt der Nachprüfung (§164 AO)",
			"Пока оговорка действует, Bescheid можно изменить по заявлению (§164 Abs. 2 AO) и после срока Einspruch — но и Finanzamt может его изменить. Что сделать: забытые расходы можно заявить позже через Änderungsantrag."},
		i18n.EN: text{"Bescheid under Vorbehalt der Nachprüfung (§164 AO)",
			"While the reservation stands the Bescheid can be changed on application (§164 Abs. 2 AO) even after the Einspruch period — and the Finanzamt may change it too. What to do: forgotten expenses can still be claimed with an Änderungsantrag."},
	},
	"R097.refund_received": {
		i18n.RU: text{"Erstattung {amount_eur} получена",
			"Возврат по Bescheid поступил {date} ({paid_eur}). Что сделать: ничего."},
		i18n.EN: text{"Refund of {amount_eur} received",
			"The refund arrived on {date} ({paid_eur}). What to do: nothing."},
	},
	"R097.refund_differs": {
		i18n.RU: text{"Erstattung: пришло {paid_eur} вместо {amount_eur}",
			"Поступление от Finanzamt {date} отличается от суммы в Bescheid. Обычно это Aufrechnung с другими налоговыми долгами (§226 AO) — Finanzamt присылает Abrechnungsteil/письмо. Что сделать: найдите письмо об Aufrechnung; если его нет — спросите Finanzamt."},
		i18n.EN: text{"Refund: {paid_eur} arrived instead of {amount_eur}",
			"The Finanzamt credit of {date} differs from the Bescheid. Usually an Aufrechnung with other tax debts (§226 AO), explained in a letter. What to do: look for that letter; without one, ask the Finanzamt."},
	},
	"R097.refund_missing": {
		i18n.RU: text{"Erstattung {amount_eur} не поступила",
			"Bescheid от {date} обещает возврат, но поступления от Finanzamt на счетах не видно уже больше 30 дней после Bekanntgabe (§36 Abs. 4 Satz 2 EStG). Что сделать: проверьте IBAN в декларации и спросите Finanzamt (Kasse) о выплате."},
		i18n.EN: text{"Refund of {amount_eur} not received",
			"The Bescheid of {date} promises a refund, but no Finanzamt credit shows on the accounts more than 30 days after the Bekanntgabe (§36 Abs. 4 Satz 2 EStG). What to do: check the IBAN in the return and ask the Finanzamt's Kasse."},
	},
	"R097.backpay_due": {
		i18n.RU: text{"Nachzahlung {amount_eur} до {deadline}",
			"Abschlusszahlung по Bescheid платится в течение месяца после Bekanntgabe (§36 Abs. 4 Satz 1 EStG). Что сделать: переведите сумму на счёт Finanzamt со Steuernummer в назначении; при Einspruch можно просить Aussetzung der Vollziehung (§361 AO)."},
		i18n.EN: text{"Back-payment of {amount_eur} due {deadline}",
			"The Abschlusszahlung is due one month after the Bekanntgabe (§36 Abs. 4 Satz 1 EStG). What to do: transfer it to the Finanzamt with the Steuernummer as reference; with an Einspruch you may ask for Aussetzung der Vollziehung (§361 AO)."},
	},
	"R097.backpay_paid": {
		i18n.RU: text{"Nachzahlung {amount_eur} оплачена",
			"Платёж Finanzamt {date} ({paid_eur}) найден. Что сделать: ничего."},
		i18n.EN: text{"Back-payment of {amount_eur} paid",
			"The payment to the Finanzamt on {date} ({paid_eur}) was found. What to do: nothing."},
	},
	"R097.backpay_differs": {
		i18n.RU: text{"Nachzahlung: оплачено {paid_eur} вместо {amount_eur}",
			"Платёж Finanzamt {date} не равен сумме Bescheid. Что сделать: доплатите разницу или проверьте, не была ли часть зачтена (§226 AO)."},
		i18n.EN: text{"Back-payment: {paid_eur} paid instead of {amount_eur}",
			"The payment of {date} does not equal the Bescheid's amount. What to do: pay the difference or check whether part was offset (§226 AO)."},
	},
	"R097.backpay_missing": {
		i18n.RU: text{"Nachzahlung {amount_eur} не оплачена (срок {date})",
			"Платежа Finanzamt не видно. За каждый начатый месяц просрочки — Säumniszuschlag 1 % (§240 AO; эффект — оценка на сегодня). Что сделать: оплатите как можно скорее."},
		i18n.EN: text{"Back-payment of {amount_eur} unpaid (due {date})",
			"No payment to the Finanzamt shows. Each started month late costs a Säumniszuschlag of 1 % (§240 AO; the effect is today's estimate). What to do: pay as soon as possible."},
	},
	"R098.prepay_missing": {
		i18n.RU: text{"Vorauszahlung {amount_eur} за {date} не найдена",
			"По Vorauszahlungsbescheid платёж к {date} (§37 Abs. 1 EStG) на счетах не виден. Что сделать: оплатите; Säumniszuschlag — 1 % за начатый месяц после 3 дней Schonfrist (§240 AO)."},
		i18n.EN: text{"Prepayment of {amount_eur} for {date} not found",
			"The prepayment due {date} (§37 Abs. 1 EStG) does not show on the accounts. What to do: pay it; a Säumniszuschlag of 1 % per started month applies after the three-day Schonfrist (§240 AO)."},
	},
	"R098.prepay_differs": {
		i18n.RU: text{"Vorauszahlung за {date}: {paid_eur} вместо {amount_eur}",
			"Платёж Finanzamt отличается от суммы в Bescheid — возможно, действует старый Bescheid или SEPA-мандат. Что сделать: сверьте с последним Vorauszahlungsbescheid и доплатите разницу."},
		i18n.EN: text{"Prepayment for {date}: {paid_eur} instead of {amount_eur}",
			"The payment differs from the notice — perhaps an older notice or the SEPA mandate still applies. What to do: compare with the latest Vorauszahlungsbescheid and pay the difference."},
	},
	"R098.prepay_ok": {
		i18n.RU: text{"Vorauszahlungen оплачены ({n})",
			"Все наступившие Vorauszahlungen по этому Bescheid найдены в банке. Что сделать: ничего."},
		i18n.EN: text{"Prepayments paid ({n})",
			"Every prepayment due so far under this notice was found at the bank. What to do: nothing."},
	},
	"R098.reduce": {
		i18n.RU: text{"Vorauszahlungen выше ожидаемого налога на {over_eur}",
			"За год назначено {prepaid_eur} Vorauszahlungen, а по нашему расчёту сверх удержанного налога причитается {owed_eur}. Что сделать: подайте Antrag auf Herabsetzung der Vorauszahlungen (§37 Abs. 3 EStG) с расчётом; меньше 400 € в год Vorauszahlungen не назначаются (§37 Abs. 5 EStG). Это ликвидность, а не экономия налога: разница вернётся с Bescheid за этот год."},
		i18n.EN: text{"Prepayments exceed the expected tax by {over_eur}",
			"The year's prepayments are {prepaid_eur}; our calculation expects {owed_eur} on top of the withholding. What to do: file an Antrag auf Herabsetzung der Vorauszahlungen (§37 Abs. 3 EStG) with the calculation; below 400 € a year no prepayments are set (§37 Abs. 5 EStG). This is liquidity, not a tax saving: the difference comes back with the year's Bescheid."},
	},
	"R098.increase": {
		i18n.RU: text{"Ожидается доплата сверх Vorauszahlungen: {gap_eur}",
			"Vorauszahlungen {prepaid_eur}, а по расчёту сверх удержанного налога причитается {owed_eur}. Что сделать: отложите разницу или попросите Finanzamt повысить Vorauszahlungen, чтобы избежать большой Nachzahlung."},
		i18n.EN: text{"A back-payment beyond the prepayments is expected: {gap_eur}",
			"Prepayments {prepaid_eur}; our calculation expects {owed_eur} on top of the withholding. What to do: set the difference aside or ask the Finanzamt to raise the prepayments."},
	},
	"R099.backpay": {
		i18n.RU: text{"Steuerklassen {current}: ожидается Nachzahlung ≈ {backpay_eur}",
			"Симулятор: при {current} удерживается меньше годового налога (§39b EStG, приближение по тарифу §32a). Ближе всего к итоговому налогу {alt} (расчёт {alt_settlement_eur}). Что сделать: откладывайте ≈ {monthly_eur} в месяц или смените классы на {alt} (Faktorverfahren §39f EStG); декларация обязательна (§46 Abs. 2 Nr. 3a EStG). Годовой налог от классов не зависит."},
		i18n.EN: text{"Tax classes {current}: back-payment of ≈ {backpay_eur} expected",
			"Simulator: {current} withholds less than the annual tax (§39b EStG, approximated with the §32a tariff). Closest to the final tax is {alt} (settlement {alt_settlement_eur}). What to do: set aside ≈ {monthly_eur} a month or switch to {alt} (Faktorverfahren §39f EStG); filing is mandatory (§46 Abs. 2 Nr. 3a EStG). The annual tax does not depend on the classes."},
	},
	"R099.refund_large": {
		i18n.RU: text{"Steuerklassen {current}: возврат ≈ {refund_eur} — деньги ждут год",
			"Симулятор: при {current} удерживается больше годового налога. С {alt} нетто выше на ≈ {monthly_gain_eur} в месяц (расчёт {alt_settlement_eur}). Что сделать: при желании смените Steuerklassen в ELSTER («Antrag auf Steuerklassenwechsel bei Ehegatten»); годовой налог не меняется."},
		i18n.EN: text{"Tax classes {current}: refund of ≈ {refund_eur} — money waits a year",
			"Simulator: {current} withholds more than the annual tax. With {alt} the net pay is ≈ {monthly_gain_eur} a month higher (settlement {alt_settlement_eur}). What to do: optionally change the Steuerklassen in ELSTER («Antrag auf Steuerklassenwechsel bei Ehegatten»); the annual tax stays the same."},
	},
}
