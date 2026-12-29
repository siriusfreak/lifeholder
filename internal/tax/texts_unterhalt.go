package tax

import "github.com/siriusfreak/lifeholder/sdk/i18n"

// Finding texts of R085–R089 (§9.8: German tax terms stay German). Every text ends with what to do
// («Что сделать» / "What to do").

func init() {
	for k, v := range map[string]texts{
		"R085": {
			i18n.RU: text{"Переводы {label} за границу: может быть Unterhalt §33a",
				"{n} перевод(а) на {amount_eur} ({where}) в этом году. Если это родители, бабушки/дедушки или дети (ваши или супруга), " +
					"их можно вычесть как außergewöhnliche Belastung — до ~{potential_eur} при полной поддержке. Братья и сёстры не подходят. " +
					"Что сделать: в «Налоги → Unterhalt» укажите, кем приходится получатель, страну и год рождения, либо отклоните."},
			i18n.EN: text{"Transfers to {label} abroad: may be Unterhalt §33a",
				"{n} transfer(s) of {amount_eur} ({where}) this year. If this is a parent, grandparent or child (yours or your spouse's), " +
					"they are deductible as außergewöhnliche Belastung — up to ~{potential_eur} for full support. Siblings do not qualify. " +
					"What to do: in Tax → Unterhalt, say how the recipient is related, the country and the year of birth, or dismiss it."},
		},
		"R086": {
			i18n.RU: text{"Unterhalt {label}: можно вычесть {amount_eur}",
				"Переведено {paid_eur}; Höchstbetrag с учётом месяцев и Ländergruppe {lg}: {hoechst_eur}. Сумма видна только вам. " +
					"Что сделать: проверьте данные и нажмите «Перенести в общую декларацию» — супруг(а) увидит только сумму."},
			i18n.EN: text{"Unterhalt {label}: {amount_eur} deductible",
				"Transferred {paid_eur}; Höchstbetrag for the months and Ländergruppe {lg}: {hoechst_eur}. Only you see this. " +
					"What to do: check the figures and press \"Move into the joint return\" — your spouse will see the amount only."},
		},
		"R086.capped": {
			i18n.RU: text{"Unterhalt {label}: {amount_eur} после Opfergrenze",
				"Переведено {paid_eur}, Höchstbetrag {hoechst_eur}, но Opfergrenze ({opfer_pct} % вашего нетто-дохода = {opfer_eur}) " +
					"ограничивает сумму по всем получателям. Что сделать: если нетто-доход больше (возвраты налога, другие доходы), " +
					"укажите его в «Unterhalt», затем перенесите сумму в общую декларацию."},
			i18n.EN: text{"Unterhalt {label}: {amount_eur} after the Opfergrenze",
				"Transferred {paid_eur}, Höchstbetrag {hoechst_eur}, but the Opfergrenze ({opfer_pct} % of your net income = {opfer_eur}) " +
					"caps the sum over all recipients. What to do: if your net income is higher (tax refunds, other income), enter it " +
					"under Unterhalt, then move the amount into the joint return."},
		},
		"R086.accepted": {
			i18n.RU: text{"Unterhalt {label}: {amount_eur} в общей декларации",
				"Сумма перенесена в Anlage Unterhalt. Что сделать: держите Unterhaltserklärung и выписки наготове — Finanzamt запрашивает их по требованию."},
			i18n.EN: text{"Unterhalt {label}: {amount_eur} in the joint return",
				"The amount is in Anlage Unterhalt. What to do: keep the Unterhaltserklärung and the bank statements ready — the Finanzamt asks for them on request."},
		},
		"R086.changed": {
			i18n.RU: text{"Unterhalt {label}: сумма изменилась ({accepted_eur} → {amount_eur})",
				"После переноса появились новые переводы или данные. Что сделать: нажмите «Обновить в общей декларации»."},
			i18n.EN: text{"Unterhalt {label}: the amount changed ({accepted_eur} → {amount_eur})",
				"New transfers or facts arrived after the amount was moved. What to do: press \"Update in the joint return\"."},
		},
		"R086.pending": {
			i18n.RU: text{"Unterhalt {label}: не хватает данных",
				"Переведено {paid_eur}; при полной поддержке можно вычесть до {potential_eur}. Не хватает: {missing_ru}. " +
					"Что сделать: заполните это в «Налоги → Unterhalt»."},
			i18n.EN: text{"Unterhalt {label}: facts missing",
				"Transferred {paid_eur}; with full support up to {potential_eur} is deductible. Missing: {missing_en}. " +
					"What to do: fill this in under Tax → Unterhalt."},
		},
		"R086.cash": {
			i18n.RU: text{"Unterhalt {label}: {amount_eur} наличными/e-wallet не учитываются",
				"С VZ 2025 Unterhalt деньгами вычитается только при переводе на счёт получателя (§33a Abs. 1 S. 12 EStG); " +
					"переводы на телефон/e-mail без счёта тоже не считаются (BMF Rn. 19). Что сделать: переводите на банковский счёт получателя."},
			i18n.EN: text{"Unterhalt {label}: {amount_eur} in cash/e-wallet does not count",
				"From VZ 2025 money counts only when transferred to the recipient's account (§33a Abs. 1 S. 12 EStG); transfers to a " +
					"phone number or e-mail without an account do not count either (BMF Rn. 19). What to do: transfer to the recipient's bank account."},
		},
		"R086.blocked_relation": {
			i18n.RU: text{"Unterhalt {label}: получатель не unterhaltsberechtigt",
				"Вычет возможен только для родственников по прямой линии (родители, бабушки/дедушки, дети, внуки — ваши или супруга). " +
					"Братья, сёстры и другие не подходят. Что сделать: ничего; если родство указано неверно — исправьте."},
			i18n.EN: text{"Unterhalt {label}: recipient not unterhaltsberechtigt",
				"Only relatives in the direct line qualify (parents, grandparents, children, grandchildren — yours or your spouse's). " +
					"Siblings and others do not. What to do: nothing; correct the relation if it is wrong."},
		},
		"R086.blocked_kindergeld": {
			i18n.RU: text{"Unterhalt {label}: есть Kindergeld/Kinderfreibetrag",
				"За этого человека кто-то получает Kindergeld или Kinderfreibetrag — §33a тогда не применяется (§33a Abs. 1 S. 4). Что сделать: ничего."},
			i18n.EN: text{"Unterhalt {label}: Kindergeld/Kinderfreibetrag claimed",
				"Someone gets Kindergeld or a Kinderfreibetrag for this person, so §33a does not apply (§33a Abs. 1 S. 4). What to do: nothing."},
		},
		"R086.blocked_assets": {
			i18n.RU: text{"Unterhalt {label}: имущество больше 15 500 €",
				"Получатель с имуществом больше 15 500 € (R 33a.1 Abs. 2 EStR) не считается bedürftig. Что сделать: ничего; если оценка неверна — исправьте."},
			i18n.EN: text{"Unterhalt {label}: assets above €15,500",
				"A recipient with assets above €15,500 (R 33a.1 Abs. 2 EStR) is not in need. What to do: nothing; correct it if the value is wrong."},
		},
		"R086.blocked_erwerb": {
			i18n.RU: text{"Unterhalt {label}: Erwerbsobliegenheit",
				"Получатель за границей ещё не достиг Regelaltersgrenze и должен сам зарабатывать (BMF Rn. 10); безработица не причина. " +
					"Что сделать: если есть уважительная причина (инвалидность, болезнь, уход за ребёнком до 6 лет, учёба, уход за родственником) — укажите её."},
			i18n.EN: text{"Unterhalt {label}: Erwerbsobliegenheit",
				"The recipient abroad is below the Regelaltersgrenze and is expected to earn a living (BMF Rn. 10); unemployment is no reason. " +
					"What to do: if there is a good reason (disability, illness, caring for a child under 6, studies, caring for a relative), enter it."},
		},
		"R086.orphan": {
			i18n.RU: text{"Unterhalt {amount_eur} в общей декларации без получателя",
				"Сумма Unterhalt в общей декларации больше не относится ни к одному подтверждённому получателю (его отклонили, удалили или перенесли в другое хозяйство). " +
					"Что сделать: удалите позицию в «Налоги → Позиции» и перенесите актуальную сумму заново."},
			i18n.EN: text{"Unterhalt {amount_eur} in the joint return without a recipient",
				"An Unterhalt amount in the joint return no longer belongs to any confirmed recipient (dismissed, removed or moved to another household). " +
					"What to do: delete the item under Tax → Items and move the current amount in again."},
		},
		"R086.spouse": {
			i18n.RU: text{"Unterhalt: супруг(а) тоже перенёс(ла) сумму в декларацию",
				"Если вы оба поддерживаете одного и того же человека, Höchstbetrag действует один раз на человека (§33a Abs. 1 EStG). " +
					"Что сделать: в этом случае укажите переводы супруга этому человеку в поле «Сколько заплатили другие» (а супруг — ваши); если люди разные — ничего."},
			i18n.EN: text{"Unterhalt: your spouse moved an amount into the return too",
				"If you both support the same person, the Höchstbetrag applies once per person (§33a Abs. 1 EStG). " +
					"What to do: then enter your spouse's transfers to that person under \"What others paid\" (and your spouse enters yours); if the persons differ, nothing."},
		},
		"R087": {
			i18n.RU: text{"Unterhalt {label}: {n} документ(а) для Finanzamt",
				"Finanzamt может запросить: {missing_ru}. Что сделать: соберите документы и отметьте их в «Unterhalt» — задачи закроются."},
			i18n.EN: text{"Unterhalt {label}: {n} document(s) for the Finanzamt",
				"The Finanzamt may ask for: {missing_en}. What to do: collect them and tick them under Unterhalt — the to-dos close."},
		},
		"R088": {
			i18n.RU: text{"Spende: {payee} ({amount_eur})",
				"Пожертвование от {date} найдено в выписке. До 300 € вместо Zuwendungsbestätigung достаточно выписки (§50 Abs. 4 S. 1 Nr. 2 EStDV); " +
					"для gemeinnütziger Verein/Stiftung сохраните ещё и квитанцию организации о льготном статусе (там же, Satz 3). " +
					"Что сделать: подтвердите позицию для Anlage Sonderausgaben или отклоните, если это оплата услуги или взнос."},
			i18n.EN: text{"Donation: {payee} ({amount_eur})",
				"A donation on {date} was found on your statement. Up to €300 the bank statement replaces the Zuwendungsbestätigung " +
					"(§50 Abs. 4 S. 1 Nr. 2 EStDV); for a gemeinnütziger Verein or Stiftung also keep the charity's own receipt stating its tax-privileged " +
					"purpose (Satz 3). What to do: confirm the item for Anlage Sonderausgaben, or reject it if it paid for a service or a membership."},
		},
		"R088.large": {
			i18n.RU: text{"Spende: {payee} ({amount_eur})",
				"Пожертвование от {date} найдено в выписке. Больше 300 € — нужна Zuwendungsbestätigung. " +
					"Что сделать: подтвердите позицию и загрузите справку в «Документы»."},
			i18n.EN: text{"Donation: {payee} ({amount_eur})",
				"A donation on {date} was found on your statement. Above €300 a Zuwendungsbestätigung is needed. " +
					"What to do: confirm the item and upload the receipt to Documents."},
		},
		"R089": {
			i18n.RU: text{"Нужна Zuwendungsbestätigung: {payee} ({amount_eur})",
				"Пожертвование от {date} больше 300 € — выписки недостаточно (§50 Abs. 4 EStDV). " +
					"Что сделать: запросите Zuwendungsbestätigung у получателя и загрузите её в «Документы»."},
			i18n.EN: text{"Zuwendungsbestätigung needed: {payee} ({amount_eur})",
				"The donation on {date} is above €300 — a bank statement is not enough (§50 Abs. 4 EStDV). " +
					"What to do: ask the recipient for the Zuwendungsbestätigung and upload it to Documents."},
		},
	} {
		findingTexts[k] = v
	}
}
