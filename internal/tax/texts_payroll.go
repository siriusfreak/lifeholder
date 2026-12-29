package tax

import "github.com/siriusfreak/lifeholder/sdk/i18n"

// Finding texts of the payroll plausibility checks R131 and R132 (§9.78; §9.8: German tax terms
// stay German), and the R037 variant they make unreliable. Every text ends with what to do.

func init() {
	for k, v := range map[string]texts{
		"R131.missing": {
			i18n.RU: text{"{person}: соцвзносы в листках {employer} неполные ({fields})",
				"Steuer-Brutto за {n} мес. ({months}) — {gross_eur}, это выше Beitragsbemessungsgrenze, но взносов работника " +
					"в листках не хватает: {amounts} (сумма по листкам / минимум при такой зарплате). В листках не найдены: {missing}. " +
					"Скорее всего, листки распознаны не полностью (Zusatzbeitrag, строка S месяца с RSU/бонусом, Gesamtbeitrag " +
					"freiwillig Versicherter) или загружены не все. Пока это не исправлено, база KV/PV по §10 Abs. 1 Nr. 3 EStG " +
					"занижена и эффекты {affected} ненадёжны. Что сделать: откройте эти листки во вкладке «Зарплата» и исправьте " +
					"взносы; при PKV или самостоятельной оплате кассы добавьте полис в «Страховки»."},
			i18n.EN: text{"{person}: social insurance on the {employer} payslips is incomplete ({fields})",
				"The Steuer-Brutto of {n} months ({months}) is {gross_eur}, above the Beitragsbemessungsgrenze, but employee " +
					"contributions are missing from the payslips: {amounts} (summed from the payslips / the minimum at this wage). " +
					"Not found on the payslips: {missing}. " +
					"Most likely the payslips were not read in full (Zusatzbeitrag, the S row of an RSU or bonus month, the Gesamtbeitrag " +
					"of a voluntary member) or some are missing. Until this is fixed the KV/PV Basis under §10 Abs. 1 Nr. 3 EStG is " +
					"understated and the effects of {affected} are unreliable. What to do: open these payslips on the Payroll tab and fix " +
					"the contributions; with a PKV or a Kasse you pay yourself, add the policy under Insurances."},
		},
		"R131.low": {
			i18n.RU: text{"{person}: соцвзносы в листках {employer} подозрительно малы ({fields})",
				"Steuer-Brutto за {n} мес. ({months}) — {gross_eur}, это выше Beitragsbemessungsgrenze, а взносы работника в " +
					"листках есть, но ниже минимума: {amounts}. Вероятно, часть строк (Zusatzbeitrag, строка S, Gesamtbeitrag " +
					"freiwillig Versicherter) не распознана. Пока это не исправлено, эффекты {affected} ненадёжны. Что сделать: " +
					"сверьте взносы листков с Lohnsteuerbescheinigung (строки 23a, 25–27) и исправьте их во вкладке «Зарплата»."},
			i18n.EN: text{"{person}: social insurance on the {employer} payslips looks too low ({fields})",
				"The Steuer-Brutto of {n} months ({months}) is {gross_eur}, above the Beitragsbemessungsgrenze, and the payslips " +
					"print employee contributions, but below the minimum: {amounts}. Some lines (Zusatzbeitrag, the S row, the " +
					"Gesamtbeitrag of a voluntary member) were probably not read. Until this is fixed the effects of {affected} are " +
					"unreliable. What to do: compare the payslips' contributions with the Lohnsteuerbescheinigung (lines 23a, 25–27) " +
					"and fix them on the Payroll tab."},
		},
		"R132.certificate": {
			i18n.RU: text{"{person}: нет листка {employer} за {slip_months} (LStB есть)",
				"Lohnsteuerbescheinigung {year} от {employer} за {cert_months} загружена, но расчётного листка (Gehaltsabrechnung) " +
					"{employer} за {slip_months} нет. Не хватает именно этого документа: листка {employer} за {slip_months}. " +
					"Отдельная LStB за часть года бывает при смене расчёта зарплаты (другой payroll-провайдер, переход " +
					"трудового договора) или от прошлого работодателя — листок за эти месяцы выдавал тот, кто тогда считал " +
					"зарплату. Lohnsteuer по сертификату {lst_eur}, по листкам этого периода {slips_lst_eur}: {open_eur} " +
					"сверить не с чем. Декларацию это не блокирует: в расчёт идёт сертификат, работодатель передал его в " +
					"налоговую электронно (§41b EStG), и вычитанные данные ELSTER (Belegabruf, eDaten) переносят его в Anlage N " +
					"сами. Что сделать: загрузите листок за {slip_months} (DATEV Arbeitnehmer online, архив прежнего " +
					"payroll-портала или запрос в HR) — или, если его не достать, закройте это замечание."},
			i18n.EN: text{"{person}: no {employer} payslip for {slip_months} (LStB present)",
				"The {year} Lohnsteuerbescheinigung from {employer} for {cert_months} is uploaded, but there is no payslip " +
					"(Gehaltsabrechnung) from {employer} for {slip_months}. The missing document is exactly that: the " +
					"{employer} payslip for {slip_months}. A separate LStB for part of the year comes with a payroll change " +
					"(another payroll provider, a transfer of the employment) or from a previous employer, so whoever ran " +
					"the payroll then issued that payslip. Lohnsteuer on the certificate {lst_eur}, on the period's payslips " +
					"{slips_lst_eur}: {open_eur} cannot be cross-checked. This does not block the return: the certificate " +
					"counts here, the employer transmitted it electronically (§41b EStG), and ELSTER's prefill (Belegabruf, " +
					"eDaten) carries it into Anlage N by itself. What to do: upload the {slip_months} payslip (DATEV " +
					"Arbeitnehmer online, the former payroll portal's archive, or ask HR); if you cannot get it, dismiss " +
					"this finding."},
		},
		"R132.months": {
			i18n.RU: text{"{person}: {employer} — нет данных за {months}",
				"Между {first} и {last} за {n} мес. ({months}) нет ни расчётного листка, ни Lohnsteuerbescheinigung: зарплата " +
					"и удержанная Lohnsteuer этих месяцев нигде не учтены, Anlage N и расчёт налога их не видят. Что сделать: " +
					"загрузите листки этих месяцев или Lohnsteuerbescheinigung за год (ELSTER Belegabruf)."},
			i18n.EN: text{"{person}: {employer} — no data for {months}",
				"Between {first} and {last}, {n} months ({months}) have neither a payslip nor a Lohnsteuerbescheinigung: their " +
					"wage and the Lohnsteuer withheld are counted nowhere, so Anlage N and the tax estimate miss them. What to do: " +
					"upload those months' payslips or the year's Lohnsteuerbescheinigung (ELSTER Belegabruf)."},
		},
		"R037.unreliable": {
			i18n.RU: text{"Höchstbetrag: база KV/PV {basis_eur} ненадёжна",
				"Базовая KV/PV {basis_eur} взята из расчётных листков с неполными взносами ({persons}, см. R131): вероятно, " +
					"она занижена, и свободный остаток лимита {cap_eur} и эффекты страховок (R036) показаны неверно. " +
					"Что сделать: исправьте взносы в листках или загрузите Lohnsteuerbescheinigung."},
			i18n.EN: text{"Höchstbetrag: the KV/PV Basis of {basis_eur} is unreliable",
				"The basic health and care cover of {basis_eur} comes from payslips with incomplete contributions ({persons}, see " +
					"R131): it is probably understated, so the headroom under the {cap_eur} cap and the policies' effects (R036) are " +
					"wrong. What to do: fix the payslips' contributions or upload the Lohnsteuerbescheinigung."},
		},
	} {
		findingTexts[k] = v
	}
}
