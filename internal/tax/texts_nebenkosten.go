package tax

import (
	"maps"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Texts of the Nebenkosten track (§9.34): findings R080–R084 (merged into findingTexts), the
// to-dos' titles and notes, and the Bescheinigung request (German letter + ru/en explanation).
// German legal terms stay German in both languages (§9.8). Every detail ends with «Что сделать» /
// «What to do».

func init() {
	maps.Copy(findingTexts, nebenkostenTexts)
	maps.Copy(workRuleVariants, nebenkostenRuleVariants)
	// R080's items are register-like: kept in step with the statement while suggested, pruned when
	// the statement no longer yields them.
	registerOrigins = append(registerOrigins, "rule:R080")
}

// nebenkostenRuleVariants lists the variants the rules produce (TestTextsComplete).
var nebenkostenRuleVariants = map[string][]string{
	"R080": {"", "vorauszahlung"},
	"R081": {"no_certificate"},
	"R082": {"late", "late_check"},
	"R083": {"", "nachzahlung"},
	"R084": {"item", "document"},
}

var nebenkostenTexts = map[string]texts{
	"R080": {
		i18n.RU: text{"§35a из Nebenkostenabrechnung {period}: {credit_eur}",
			"В расчёте указаны работы по §35a: haushaltsnahe Dienstleistungen {haushaltsnah_eur}, Handwerkerleistungen {handwerker_eur} (ваша доля, только работа). Квартиросъёмщик вправе их заявить (BFH VI R 24/20), расчёт — достаточное доказательство. Учтено в году расчёта (BMF 09.11.2016 Rn. 47/48). Что сделать: подтвердите предложенные позиции; если аренда платится с общего счёта, сделайте их общими."},
		i18n.EN: text{"§35a from the Nebenkostenabrechnung {period}: {credit_eur}",
			"The statement shows §35a work: haushaltsnahe Dienstleistungen {haushaltsnah_eur}, Handwerkerleistungen {handwerker_eur} (your share, labour only). Tenants may claim them (BFH VI R 24/20) and the statement is sufficient proof. Counted in the statement's year (BMF 09.11.2016 Rn. 47/48). What to do: confirm the suggested items; if the rent is paid from the joint account, make them household items."},
	},
	"R080.vorauszahlung": {
		i18n.RU: text{"§35a из Nebenkostenabrechnung {period}: {credit_eur}",
			"Работы по §35a: haushaltsnahe Dienstleistungen {haushaltsnah_eur}, Handwerkerleistungen {handwerker_eur} (доля этого года). Выбрано распределение по Vorauszahlungen: регулярные услуги — в годах периода по месяцам, разовые работы — в году расчёта (BMF 09.11.2016 Rn. 47/48; выбор единый для всех расчётов года). Что сделать: подтвердите позиции."},
		i18n.EN: text{"§35a from the Nebenkostenabrechnung {period}: {credit_eur}",
			"§35a work: haushaltsnahe Dienstleistungen {haushaltsnah_eur}, Handwerkerleistungen {handwerker_eur} (this year's part). Allocation by Vorauszahlungen: recurring services in the period's years by month, one-off work in the statement's year (BMF 09.11.2016 Rn. 47/48; one choice for all statements of a year). What to do: confirm the items."},
	},
	"R081.no_certificate": {
		i18n.RU: text{"Nebenkostenabrechnung {period}: нет доли работ по §35a",
			"В расчёте есть строки {lines} на {amount_eur}, но доля работ (Arbeitskosten) не указана, а оценивать её самому нельзя (BMF 09.11.2016 Rn. 40). Эффект — максимум, если всё было работой. Что сделать: запросите у арендодателя Bescheinigung nach §35a EStG — шаблон письма на вкладке «Nebenkosten»."},
		i18n.EN: text{"Nebenkostenabrechnung {period}: no §35a labour share",
			"The statement has {lines} lines worth {amount_eur}, but no labour share (Arbeitskosten), and you may not estimate it yourself (BMF 09.11.2016 Rn. 40). The effect is the maximum if all of it were labour. What to do: ask the landlord for a Bescheinigung nach §35a EStG; the letter template is on the Nebenkosten tab."},
	},
	"R082.late": {
		i18n.RU: text{"Nebenkostenabrechnung {period} пришла после срока — Nachzahlung {amount_eur} не обязательна",
			"Расчёт нужно было получить до {date} (§556 Abs. 3 BGB: 12 месяцев после конца периода). После срока Nachforderung арендодателя исключена, если он не докажет, что опоздал не по своей вине. Это не налог, поэтому сумма не входит в налоговый эффект. Что сделать: не платите доплату / потребуйте вернуть уже уплаченное, письменно сославшись на §556 Abs. 3 Satz 3 BGB."},
		i18n.EN: text{"Nebenkostenabrechnung {period} came after the deadline — the {amount_eur} Nachzahlung is not owed",
			"The statement had to reach you by {date} (§556 Abs. 3 BGB: 12 months after the period). After that the landlord's Nachforderung is excluded unless the delay was not their fault. This is rent, not tax, so it is not counted in the tax effect. What to do: do not pay it, or claim back what you paid, in writing, citing §556 Abs. 3 Satz 3 BGB."},
	},
	"R082.late_check": {
		i18n.RU: text{"Nebenkostenabrechnung {period}: возможно, пришла после срока",
			"Срок получения — {date} (§556 Abs. 3 BGB), а документ попал в lifeholder позже. Если расчёт действительно пришёл после срока, Nachzahlung {amount_eur} не обязательна. Что сделать: укажите дату получения на вкладке «Nebenkosten» (конверт, письмо, e-mail)."},
		i18n.EN: text{"Nebenkostenabrechnung {period}: may have come after the deadline",
			"It had to reach you by {date} (§556 Abs. 3 BGB) and reached lifeholder later. If it really arrived after the deadline, the {amount_eur} Nachzahlung is not owed. What to do: enter the date you received it on the Nebenkosten tab (envelope, letter, e-mail)."},
	},
	"R083": {
		i18n.RU: text{"Nebenkostenabrechnung {period}: возражения до {deadline}",
			"Einwendungen против расчёта — до {deadline} (§556 Abs. 3 Satz 5 BGB, 12 месяцев после получения; взята ранняя дата). Позже возражения, как правило, исключены. Что сделать: сверьте ключи распределения, площадь и строки с прошлым годом; при сомнениях запросите Belegeinsicht."},
		i18n.EN: text{"Nebenkostenabrechnung {period}: objections until {deadline}",
			"Einwendungen against the statement are due by {deadline} (§556 Abs. 3 Satz 5 BGB, 12 months after receipt; the earlier reading). Later objections are generally excluded. What to do: check the allocation keys, the area and the lines against last year; ask for Belegeinsicht if in doubt."},
	},
	"R083.nachzahlung": {
		i18n.RU: text{"Nebenkostenabrechnung {period}: доплата {amount_eur}, возражения до {deadline}",
			"Расчёт требует доплату {amount_eur}. Einwendungen — до {deadline} (§556 Abs. 3 Satz 5 BGB, 12 месяцев после получения; взята ранняя дата). Что сделать: перед оплатой сверьте ключи распределения и строки с прошлым годом; при сомнениях запросите Belegeinsicht и возразите письменно."},
		i18n.EN: text{"Nebenkostenabrechnung {period}: {amount_eur} to pay, objections until {deadline}",
			"The statement asks for {amount_eur}. Einwendungen are due by {deadline} (§556 Abs. 3 Satz 5 BGB, 12 months after receipt; the earlier reading). What to do: before paying, check the allocation keys and lines against last year; ask for Belegeinsicht and object in writing if in doubt."},
	},
	"R084.item": {
		i18n.RU: text{"§35a: оплачено наличными — не принимается: {item}",
			"По документу «{document}» оплата была наличными. §35a Abs. 5 Satz 3 EStG требует оплату на счёт исполнителя; наличные не принимаются, даже с квитанцией или если потом перевели (BMF 09.11.2016 Rn. 50). Что сделать: отклоните позицию; в следующий раз платите переводом или картой."},
		i18n.EN: text{"§35a: paid in cash — not accepted: {item}",
			"The document “{document}” says it was paid in cash. §35a Abs. 5 Satz 3 EStG requires payment to the provider's account; cash never counts, even with a receipt or a later transfer (BMF 09.11.2016 Rn. 50). What to do: reject the item; pay by transfer or card next time."},
	},
	"R084.document": {
		i18n.RU: text{"§35a: счёт оплачен наличными — не принимается: {document}",
			"Счёт за работы «{document}» оплачен наличными: по §35a Abs. 5 Satz 3 EStG он не учитывается (BMF 09.11.2016 Rn. 50). Что сделать: не добавляйте его в декларацию; если оплата на самом деле была переводом, приложите выписку."},
		i18n.EN: text{"§35a: invoice paid in cash — not accepted: {document}",
			"The craftsman's invoice “{document}” was paid in cash, so §35a Abs. 5 Satz 3 EStG does not apply (BMF 09.11.2016 Rn. 50). What to do: leave it out of the return; if it was really paid by transfer, attach the statement."},
	},
}

var nkTaskTexts = map[string]texts{
	"objection": {
		i18n.RU: text{"Nebenkostenabrechnung {period}: возражения до {deadline}",
			"§556 Abs. 3 BGB: Einwendungen против расчёта нужно отправить арендодателю до {deadline} (12 месяцев после получения). Проверьте ключи распределения и строки; после срока возражения, как правило, исключены."},
		i18n.EN: text{"Nebenkostenabrechnung {period}: objections until {deadline}",
			"§556 Abs. 3 BGB: send any Einwendungen to the landlord by {deadline} (12 months after receipt). Check the allocation keys and lines; later objections are generally excluded."},
	},
	"late": {
		i18n.RU: text{"Nebenkostenabrechnung {period} пришла поздно: Nachzahlung {amount_eur} не платить",
			"Срок §556 Abs. 3 BGB истёк {date}: Nachforderung исключена, если арендодатель не докажет, что не виноват. Откажитесь от доплаты письменно (или потребуйте вернуть уплаченное)."},
		i18n.EN: text{"Nebenkostenabrechnung {period} came late: do not pay the {amount_eur} Nachzahlung",
			"The §556 Abs. 3 BGB deadline was {date}: the Nachforderung is excluded unless the landlord shows the delay was not their fault. Refuse it in writing (or claim back what you paid)."},
	},
	"late_check": {
		i18n.RU: text{"Nebenkostenabrechnung {period}: проверить дату получения",
			"Срок §556 Abs. 3 BGB — {date}. Если расчёт пришёл позже, Nachzahlung {amount_eur} не обязательна. Укажите дату получения в «Налоги → Nebenkosten»."},
		i18n.EN: text{"Nebenkostenabrechnung {period}: check when it arrived",
			"The §556 Abs. 3 BGB deadline is {date}. If the statement came later, the {amount_eur} Nachzahlung is not owed. Enter the date in Tax → Nebenkosten."},
	},
	"certificate": {
		i18n.RU: text{"Запросить у арендодателя Bescheinigung §35a ({period})",
			"В Nebenkostenabrechnung нет доли работ по §35a, без неё вычет не дают (BMF 09.11.2016 Rn. 40). Шаблон письма — «Налоги → Nebenkosten»."},
		i18n.EN: text{"Ask the landlord for the §35a Bescheinigung ({period})",
			"The Nebenkostenabrechnung has no §35a labour share, without which there is no credit (BMF 09.11.2016 Rn. 40). The letter template is under Tax → Nebenkosten."},
	},
}

// nkTaskText renders a to-do's title and notes.
func nkTaskText(kind string, params map[string]string, loc Locale) (string, string) {
	t, ok := nkTaskTexts[kind]
	if !ok {
		return kind, ""
	}
	localized()
	tx := t.Pick(i18n.Locale(loc))
	return truncate(fill(tx.Title, params, loc), 200), fill(tx.Detail, params, loc)
}

// nkKindDE is the German name of a line kind for the letter.
var nkKindDE = map[string]string{
	"hausmeister": "Hausmeister", "reinigung": "Treppenhaus-/Gebäudereinigung", "gartenpflege": "Gartenpflege",
	"winterdienst": "Winterdienst", "schornsteinfeger": "Schornsteinfeger", "wartung": "Wartung",
	"rauchwarnmelder": "Rauchwarnmelder (Prüfung/Wartung)", "reparatur": "Reparaturen/Instandhaltung",
	"strassenreinigung": "Straßenreinigung/Winterdienst (Gehweg)", "other": "sonstige bescheinigte Leistungen",
}

// formatEURDE is «1.234,56 €», the letter's German money format.
func formatEURDE(d decimal.Decimal) string {
	s := FormatEUR(d, LocaleRU)
	return strings.ReplaceAll(strings.ReplaceAll(s, " €", " €"), " ", ".")
}

// nkLetter builds the Bescheinigung request for a statement (Anlage 2 of BMF 09.11.2016 is the
// model the landlord may use; BFH VI R 24/20 is the tenant's entitlement).
func nkLetter(st NKStatement, loc Locale) NKLetter {
	period := st.PeriodLabel()
	var found []string
	seen := map[string]decimal.Decimal{}
	var order []string
	for _, l := range st.Lines {
		name := nkKindDE[l.Kind]
		if name == "" {
			name = strings.TrimSpace(l.Desc)
		}
		if _, ok := seen[name]; !ok {
			order = append(order, name)
		}
		seen[name] = seen[name].Add(l.Amount)
	}
	for _, n := range order {
		found = append(found, "– "+n+" ("+formatEURDE(seen[n])+")")
	}
	var b strings.Builder
	b.WriteString("Sehr geehrte Damen und Herren,\n\n")
	b.WriteString("zu Ihrer Betriebskostenabrechnung für den Abrechnungszeitraum " + period +
		" bitte ich um eine Bescheinigung über die darin enthaltenen Aufwendungen für haushaltsnahe Dienstleistungen " +
		"und Handwerkerleistungen nach § 35a EStG (Muster: Anlage 2 zum BMF-Schreiben vom 9. November 2016, BStBl I S. 1213).\n\n")
	b.WriteString("Bitte weisen Sie für meine Wohnung gesondert aus:\n" +
		"1. die Aufwendungen für haushaltsnahe Dienstleistungen (§ 35a Abs. 2 EStG), z. B. Hausmeister, Treppenhausreinigung, Gartenpflege, Winterdienst,\n" +
		"2. die Aufwendungen für Handwerkerleistungen (§ 35a Abs. 3 EStG), z. B. Wartung, Schornsteinfeger, Reparaturen,\n" +
		"3. jeweils den darin enthaltenen Anteil der Arbeits- und Fahrtkosten (ohne Material) und meinen Anteil daran,\n" +
		"4. dass die Beträge unbar gezahlt wurden.\n\n")
	if len(found) > 0 {
		b.WriteString("Die Abrechnung enthält unter anderem folgende Positionen:\n" + strings.Join(found, "\n") + "\n\n")
	}
	b.WriteString("Nach dem Urteil des Bundesfinanzhofs vom 20. April 2023 (VI R 24/20) können Mieter die Steuerermäßigung " +
		"für diese vom Vermieter beauftragten Leistungen in Anspruch nehmen. Eine Schätzung des Arbeitskostenanteils durch " +
		"mich ist nicht zulässig (BMF-Schreiben vom 9. November 2016, Rn. 40); ich bin daher auf Ihre Angaben angewiesen.\n\n")
	b.WriteString("Für Ihre Mühe bedanke ich mich im Voraus.\n\nMit freundlichen Grüßen\n")
	expl := say(loc, "nk_letter.explanation", period)
	return NKLetter{Subject: "Bitte um Bescheinigung nach § 35a EStG – Betriebskostenabrechnung " + period,
		Body: b.String(), Explanation: expl}
}
