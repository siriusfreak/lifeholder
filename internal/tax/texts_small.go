package tax

import (
	"strconv"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts of the small checks R110–R113 (§9.64; §9.8: German tax terms stay German) and the
// ELSTER notice to-do. Every text ends with what to do («Что сделать» / "What to do").

func init() {
	for k, v := range map[string]texts{
		"R110.none": {
			i18n.RU: text{"{person}: bAV без Arbeitgeberzuschuss ({employer})",
				"Entgeltumwandlung {conversion_eur} за год ({months} мес.), а строки с AG-Zuschuss в расчётных листках нет. " +
					"Для Direktversicherung, Pensionskasse и Pensionsfonds работодатель обязан доплачивать {rate} % от суммы, пока экономит на ней соцвзносы (§1a Abs. 1a BetrAVG; для Unterstützungskasse и Direktzusage обязанности нет): " +
					"здесь ожидается не меньше {due_eur}. Что сделать: проверьте годовую выписку Direktversicherung/Pensionskasse — " +
					"иногда Zuschuss идёт прямо страховщику; если его нет, спросите отдел кадров (Tarifvertrag может отличаться, §19 BetrAVG)."},
			i18n.EN: text{"{person}: bAV without an employer subsidy ({employer})",
				"Entgeltumwandlung of {conversion_eur} this year ({months} months), but no AG-Zuschuss line on the payslips. " +
					"For a Direktversicherung, Pensionskasse or Pensionsfonds the employer must add {rate} % while it saves social insurance on the conversion (§1a Abs. 1a BetrAVG; an Unterstützungskasse or Direktzusage carries no such duty): " +
					"at least {due_eur} is expected. What to do: check the Direktversicherung/Pensionskasse annual statement — " +
					"the subsidy is sometimes paid straight to the insurer; if there is none, ask HR (a Tarifvertrag may differ, §19 BetrAVG)."},
		},
		"R110.below": {
			i18n.RU: text{"{person}: Arbeitgeberzuschuss к bAV ниже 15 % ({employer})",
				"Entgeltumwandlung {conversion_eur}, работодатель доплатил {employer_eur} ({ratio} %). Если bAV идёт через Direktversicherung, " +
					"Pensionskasse или Pensionsfonds, по §1a Abs. 1a BetrAVG положено не меньше {due_eur} — не хватает {shortfall_eur} " +
					"(для Unterstützungskasse и Direktzusage обязанности нет). Что сделать: попросите отдел кадров пересчитать " +
					"Zuschuss или назвать Tarifvertrag, который это позволяет."},
			i18n.EN: text{"{person}: bAV employer subsidy below 15 % ({employer})",
				"Entgeltumwandlung {conversion_eur}, the employer added {employer_eur} ({ratio} %). If the bAV runs through a " +
					"Direktversicherung, Pensionskasse or Pensionsfonds, §1a Abs. 1a BetrAVG requires at least {due_eur}, so " +
					"{shortfall_eur} is missing (an Unterstützungskasse or Direktzusage carries no such duty). What to do: ask HR to correct the subsidy or to name the " +
					"Tarifvertrag that allows less."},
		},
		"R110.low": {
			i18n.RU: text{"{person}: bAV с доплатой {ratio} % — проверьте, выгодно ли",
				"Работодатель доплачивает {employer_eur} к {conversion_eur} ({ratio} %). Verbraucherzentrale: ниже ~{worth} % " +
					"Entgeltumwandlung редко окупается — на пенсии с выплат берутся налог и взносы, а gesetzliche Rente становится меньше. " +
					"Что сделать: запросите гарантированную выплату письменно и сравните с ETF-вложением той же суммы нетто."},
			i18n.EN: text{"{person}: bAV with {ratio} % from the employer — check it pays off",
				"The employer adds {employer_eur} to {conversion_eur} ({ratio} %). Verbraucherzentrale: below about {worth} % an " +
					"Entgeltumwandlung rarely pays off — the payouts are taxed and charged later and the gesetzliche Rente shrinks. " +
					"What to do: get the guaranteed benefit in writing and compare it with investing the same net amount."},
		},
		"R111.current": {
			i18n.RU: text{"Freibetrag §39a на {target}: около {amount_eur}",
				"По цифрам {base} года Lohnsteuer-Ermäßigung даёт Freibetrag около {amount_eur} ({split}); его разносят на " +
					"оставшиеся месяцы ({months}) — примерно +{net_eur} нетто в месяц. Antragsgrenze 600 € пройдена ({test_eur}). " +
					"С Freibetrag декларация становится обязательной (§46 Abs. 2 Nr. 4). Что сделать: подайте «Antrag auf " +
					"Lohnsteuer-Ermäßigung» в ELSTER до {deadline}."},
			i18n.EN: text{"§39a Freibetrag for {target}: about {amount_eur}",
				"On the {base} figures a Lohnsteuer-Ermäßigung gives a Freibetrag of about {amount_eur} ({split}), spread over the " +
					"remaining {months} month(s): roughly {net_eur} more net pay a month. The 600 € Antragsgrenze is passed ({test_eur}). " +
					"A Freibetrag makes the return mandatory (§46 Abs. 2 Nr. 4). What to do: file the «Antrag auf " +
					"Lohnsteuer-Ermäßigung» in ELSTER by {deadline}."},
		},
		"R111.next": {
			i18n.RU: text{"Freibetrag §39a на {target}: около {amount_eur}",
				"Если {target} будет похож на {base}, Lohnsteuer-Ermäßigung даёт Freibetrag около {amount_eur} ({split}) — " +
					"примерно +{net_eur} нетто в месяц с января. Подать можно с {date} до {deadline}; поданный в январе действует с 1 января. " +
					"Antragsgrenze 600 € пройдена ({test_eur}); с Freibetrag декларация обязательна (§46 Abs. 2 Nr. 4). " +
					"Что сделать: подайте «Antrag auf Lohnsteuer-Ermäßigung» в ELSTER до конца января."},
			i18n.EN: text{"§39a Freibetrag for {target}: about {amount_eur}",
				"If {target} looks like {base}, a Lohnsteuer-Ermäßigung gives a Freibetrag of about {amount_eur} ({split}): roughly " +
					"{net_eur} more net pay a month from January. It can be filed from {date} to {deadline}; one filed in January applies " +
					"from 1 January. The 600 € Antragsgrenze is passed ({test_eur}); a Freibetrag makes the return mandatory " +
					"(§46 Abs. 2 Nr. 4). What to do: file the «Antrag auf Lohnsteuer-Ermäßigung» in ELSTER by the end of January."},
		},
		"R111.below_limit": {
			i18n.RU: text{"Freibetrag §39a на {target}: ниже Antragsgrenze",
				"Расходы, которые учитывает §39a Abs. 2 Satz 4, — {test_eur}, не больше {limit_eur}: заявление на Freibetrag " +
					"примут только с остальными пунктами (Pauschbeträge, дети). Что сделать: ничего; вычеты придут возвратом по декларации."},
			i18n.EN: text{"§39a Freibetrag for {target}: below the Antragsgrenze",
				"The expenses §39a Abs. 2 Satz 4 counts add up to {test_eur}, not above {limit_eur}: an application is admissible only " +
					"with the other items (Pauschbeträge, children). What to do: nothing; the deductions come back as the refund."},
		},
		"R112.reallocate": {
			i18n.RU: text{"Freistellungsaufträge стоит перераспределить",
				"Банк удержал налог, хотя Sparer-Pauschbetrag {limit_eur} использован только на {used_eur}. Предложение по доходу " +
					"этого года ({kind}): {split}. Что сделать: измените Freistellungsauftrag в онлайн-банке; удержанное в этом " +
					"году вернётся через Anlage KAP. Иностранные брокеры (IBKR) Freistellungsauftrag не принимают."},
			i18n.EN: text{"Rearrange the Freistellungsaufträge",
				"A bank withheld tax although only {used_eur} of the {limit_eur} Sparer-Pauschbetrag was used. Split by this year's " +
					"income ({kind}): {split}. What to do: change the Freistellungsauftrag in online banking; this year's withholding " +
					"comes back through Anlage KAP. Foreign brokers (IBKR) take no Freistellungsauftrag."},
		},
		"R112.plan": {
			i18n.RU: text{"Freistellungsaufträge на {next}",
				"По доходу этого года Sparer-Pauschbetrag {limit_eur} ({kind}) лучше разделить так: {split}. Что сделать: " +
					"сверьте с поручениями в банках до 1 января; иностранные брокеры Freistellungsauftrag не принимают."},
			i18n.EN: text{"Freistellungsaufträge for {next}",
				"On this year's income the {limit_eur} Sparer-Pauschbetrag ({kind}) splits best as: {split}. What to do: compare " +
					"with the orders at the banks before 1 January; foreign brokers take no Freistellungsauftrag."},
		},
		"R113.wage": {
			i18n.RU: text{"{person}: удержан Kirchensteuer, хотя конфессия не указана",
				"Работодатель удержал Kirchensteuer {wage_eur}, а в настройках налогов у {person} нет конфессии. Работодатель " +
					"берёт признак из ELStAM, куда его передаёт Meldebehörde (§39e EStG). Расчёт сейчас считает эти {wage_eur} " +
					"возвратом — это верно, только если признак ошибочный. Что сделать: если вы член церкви, укажите конфессию " +
					"в настройках; если нет — проверьте запись в Bürgeramt (у экспатов её часто ставят при Anmeldung) и исправьте её; " +
					"после исправления Finanzamt вернёт удержанное в Bescheid."},
			i18n.EN: text{"{person}: Kirchensteuer withheld without a denomination",
				"The employer withheld {wage_eur} Kirchensteuer, but {person}'s tax settings name no denomination. The employer " +
					"reads it from ELStAM, which the Meldebehörde feeds (§39e EStG). The estimate now counts these {wage_eur} as a " +
					"refund — right only if the entry is wrong. What to do: if you are a member, set the denomination in the settings; " +
					"if not, check the record at the Bürgeramt (expats often get one at the Anmeldung) and have it corrected; " +
					"the Finanzamt then refunds it with the Bescheid."},
		},
		"R113.capital": {
			i18n.RU: text{"{person}: банк удержал Kirchensteuer с капитала",
				"С инвестиционного дохода удержано {capital_eur} Kirchensteuer, хотя конфессия не указана. Банк запрашивает " +
					"признак в BZSt. Что сделать: укажите конфессию, если она есть; иначе исправьте запись в Bürgeramt — " +
					"удержанное вернётся через Anlage KAP."},
			i18n.EN: text{"{person}: the bank withheld Kirchensteuer on capital income",
				"{capital_eur} Kirchensteuer was withheld on investment income although no denomination is set. Banks ask the BZSt " +
					"for it. What to do: set the denomination if you have one; otherwise have the Bürgeramt record corrected — " +
					"it comes back through Anlage KAP."},
		},
		"R113.not_withheld": {
			i18n.RU: text{"{person}: конфессия указана, но Kirchensteuer не удерживается",
				"В настройках налогов указана конфессия, а в зарплате Kirchensteuer нет. Если вы член церкви, Finanzamt " +
					"доначислит её в Bescheid. Что сделать: проверьте настройку; если вы вышли из церкви, она должна быть «нет»."},
			i18n.EN: text{"{person}: denomination set but no Kirchensteuer withheld",
				"The tax settings name a denomination, but the payroll withholds no Kirchensteuer. If you are a member, the Finanzamt " +
					"adds it in the Bescheid. What to do: check the setting; after leaving the church it should be «none»."},
		},
	} {
		findingTexts[k] = v
	}
}

// elsterTaskText is the ELSTER notice to-do in the owner's locale: title and notes. year may be
// 0 (the subject did not say).
func elsterTaskText(loc Locale, year int, bekanntgabe, deadline string) (title, notes string) {
	y := ""
	if year > 0 {
		y = " " + strconv.Itoa(year)
	}
	return say(loc, "elster_task.title", y), say(loc, "elster_task.notes", bekanntgabe, deadline)
}
