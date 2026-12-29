package pension

import (
	"fmt"
	"strings"
	"time"
)

// To-do texts in the owner's locale (§9.8); German terms stay German.

// infoTaskText: first says no letter is known yet; short says fewer than 60 contribution months are
// known, so the DRV (in its practice, not by §109) may not send a Renteninformation yet and the to-do
// asks for the Versicherungsverlauf instead.
func infoTaskText(loc, kind string, due time.Time, first, short bool) (title, notes string) {
	doc := "Renteninformation"
	if kind == KindAuskunft {
		doc = "Rentenauskunft"
	}
	if loc != "ru" {
		switch {
		case first && short:
			return "Pension: request your Versicherungsverlauf",
				"No DRV letter is known yet. §109 Abs. 1 SGB VI provides a Renteninformation every year from age 27; in " +
					"practice the DRV sends it only once about five years of contributions are on the account. Until then, " +
					"request your Versicherungsverlauf (free, any time, in the DRV online service or with form V0100) and " +
					"upload it, so lifeholder can check it against your payslips (§149 Abs. 4 SGB VI: you have to help clear " +
					"your account). If you already have a Renteninformation, upload it."
		case first:
			return "Pension: add your " + doc,
				"From age 27 the DRV sends a Renteninformation every year (§109 Abs. 1 SGB VI). Upload the letter (or " +
					"download it from the DRV online service) so lifeholder can track your Entgeltpunkte and check the " +
					"Versicherungsverlauf. A copy can be requested at any time on deutsche-rentenversicherung.de."
		}
		return fmt.Sprintf("Pension: the %s due since %s has not arrived", doc, due.Format("02.01.2006")),
			"The DRV sends a Renteninformation every year from age 27; from 55 every third one is a Rentenauskunft " +
				"(§109 Abs. 1 SGB VI). Upload the new letter, or request it in the DRV online service if it did not come."
	}
	switch {
	case first && short:
		return "Пенсия: запросите Versicherungsverlauf",
			"Писем DRV пока нет. По §109 Abs. 1 SGB VI Renteninformation положена ежегодно с 27 лет; на практике DRV " +
				"присылает её, когда на счёте около пяти лет взносов. До этого запросите Versicherungsverlauf (бесплатно, " +
				"в любой момент, в онлайн-сервисе DRV или формой V0100) и загрузите его, чтобы lifeholder сверил его с " +
				"расчётными листками (§149 Abs. 4 SGB VI: застрахованный обязан участвовать в Kontenklärung). Если " +
				"Renteninformation у вас уже есть — загрузите её."
	case first:
		return "Пенсия: загрузите " + doc,
			"С 27 лет Deutsche Rentenversicherung ежегодно присылает Renteninformation (§109 Abs. 1 SGB VI). Загрузите " +
				"письмо (или скачайте его в онлайн-сервисе DRV), чтобы lifeholder отслеживал Entgeltpunkte и проверял " +
				"Versicherungsverlauf. Запросить копию можно в любой момент на deutsche-rentenversicherung.de."
	}
	return fmt.Sprintf("Пенсия: %s, ожидавшаяся с %s, не пришла", doc, due.Format("02.01.2006")),
		"DRV присылает Renteninformation ежегодно с 27 лет; с 55 лет каждая третья заменяется Rentenauskunft " +
			"(§109 Abs. 1 SGB VI). Загрузите новое письмо или запросите его в онлайн-сервисе DRV, если оно не пришло."
}

func kontenTaskText(loc string, fs []Finding) (title, notes string) {
	var lines []string
	for _, f := range fs {
		lines = append(lines, "• "+findingLine(loc, f))
	}
	if loc != "ru" {
		return fmt.Sprintf("Pension: Kontenklärung — %d item(s) to clarify", len(fs)),
			strings.Join(lines, "\n") + "\n\nYou are obliged to check the Versicherungsverlauf for completeness " +
				"(§149 Abs. 4 SGB VI). Apply for a Kontenklärung with form V0100 or in the DRV online service and attach " +
				"proof (Arbeitsvertrag, Lohnsteuerbescheinigung, foreign insurance records)."
	}
	return fmt.Sprintf("Пенсия: Kontenklärung — %d пункт(а) к уточнению", len(fs)),
		strings.Join(lines, "\n") + "\n\nЗастрахованный обязан проверить Versicherungsverlauf на полноту (§149 Abs. 4 SGB VI). " +
			"Подайте Antrag auf Kontenklärung (форма V0100) или через онлайн-сервис DRV и приложите подтверждения " +
			"(Arbeitsvertrag, Lohnsteuerbescheinigung, документы о страховании за границей)."
}

func findingLine(loc string, f Finding) string {
	span := func() string {
		if f.From == nil || f.To == nil {
			return ""
		}
		return f.From.Format("01/2006") + "–" + f.To.Format("01/2006")
	}
	en := loc != "ru"
	switch f.Kind {
	case FindingVerlaufGap:
		if en {
			return fmt.Sprintf("gap in the Versicherungsverlauf %s (%d months)", span(), f.Months)
		}
		return fmt.Sprintf("пробел в Versicherungsverlauf %s (%d мес.)", span(), f.Months)
	case FindingPayrollMissing:
		if en {
			return fmt.Sprintf("payslips show RV contributions %s, the Verlauf has none (%d months)", span(), f.Months)
		}
		return fmt.Sprintf("в расчётных листках есть взносы RV за %s, в Verlauf нет (%d мес.)", span(), f.Months)
	case FindingContribution:
		if en {
			return fmt.Sprintf("%d: DRV shows %s € employee contributions, the Lohnsteuerbescheinigung %s €", f.Year,
				f.DRV.StringFixed(2), f.Payroll.StringFixed(2))
		}
		return fmt.Sprintf("%d: у DRV взносы работника %s €, в Lohnsteuerbescheinigung %s €", f.Year, f.DRV.StringFixed(2),
			f.Payroll.StringFixed(2))
	case FindingForeign:
		if en {
			return fmt.Sprintf("periods in %s may count (%s) — report them", f.Country, regimeText(en, f.Regime))
		}
		return fmt.Sprintf("периоды в %s могут засчитываться (%s) — сообщите о них", f.Country, regimeText(en, f.Regime))
	}
	return f.Kind
}

func regimeText(en bool, r Regime) string {
	switch r {
	case RegimeEU:
		if en {
			return "EU coordination, Regulation (EC) 883/2004"
		}
		return "координация ЕС, VO (EG) 883/2004"
	case RegimeUK:
		if en {
			return "EU–UK Trade and Cooperation Agreement"
		}
		return "соглашение ЕС–Великобритания (TCA)"
	}
	if en {
		return "Sozialversicherungsabkommen"
	}
	return "Sozialversicherungsabkommen"
}
