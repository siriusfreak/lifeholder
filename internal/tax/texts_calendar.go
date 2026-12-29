package tax

import "github.com/siriusfreak/lifeholder/sdk/i18n"

// Finding texts of R134, calendar completeness (§9.8: German tax terms stay German).

func init() {
	findingTexts["R134.payslip"] = texts{
		i18n.RU: text{"{person}: {missing} дн. отпуска не отмечены в календаре",
			"По расчётному листку за {month} взято {taken} дн. отпуска (Url.Tg.gen.), а в календаре до этого месяца отмечено " +
				"{marked}. В календаре {home} дн. homeoffice и {office} дн. в офисе: неотмеченный отпуск, скорее всего, считается " +
				"днями дома, и Homeoffice-Tagespauschale завышена примерно на {risk_eur} (§4 Abs. 5 S. 1 Nr. 6c EStG). " +
				"Больничных отмечено {sick}. Что сделать: отметьте дни отпуска и болезни в обзоре рабочих дней " +
				"или импортируйте их из календаря отсутствий вашей HR-системы; через MCP инструмент plan_workdays предлагает записи «Urlaub» для подтверждения, " +
				"или отметьте их в календаре приложения."},
		i18n.EN: text{"{person}: {missing} vacation days not marked in the calendar",
			"The {month} payslip shows {taken} vacation days taken (Url.Tg.gen.), the calendar marks {marked} up to that month. " +
				"The calendar has {home} home-office and {office} office days: unmarked leave most likely counts as days at home, " +
				"overstating the Homeoffice-Tagespauschale by about {risk_eur} (§4 Abs. 5 S. 1 Nr. 6c EStG). Sick days marked: " +
				"{sick}. What to do: mark the vacation and sick days in the workday review or import them " +
				"from your HR system's absence calendar; over MCP the plan_workdays tool proposes «Urlaub» entries to approve, or mark them in the app's calendar."},
	}
	findingTexts["R134.payslip_capped"] = texts{
		i18n.RU: text{"{person}: {missing} дн. отпуска не отмечены в календаре",
			"По расчётному листку за {month} взято {taken} дн. отпуска (Url.Tg.gen.), а в календаре до этого месяца отмечено " +
				"{marked}. В календаре {home} дн. homeoffice и {office} дн. в офисе: неотмеченный отпуск, скорее всего, считается " +
				"днями дома. На сумму Homeoffice-Tagespauschale это не влияет — дней и без них больше лимита в 210, — но " +
				"Finanzamt может усомниться во всём подсчёте дней (§4 Abs. 5 S. 1 Nr. 6c EStG). Больничных отмечено {sick}. " +
				"Что сделать: отметьте дни отпуска и болезни в обзоре рабочих дней или импортируйте их из календаря отсутствий вашей HR-системы; через MCP " +
				"инструмент plan_workdays предлагает записи «Urlaub» для подтверждения, или отметьте их в календаре приложения."},
		i18n.EN: text{"{person}: {missing} vacation days not marked in the calendar",
			"The {month} payslip shows {taken} vacation days taken (Url.Tg.gen.), the calendar marks {marked} up to that month. " +
				"The calendar has {home} home-office and {office} office days: unmarked leave most likely counts as days at home. " +
				"The Homeoffice-Tagespauschale itself does not change — the days stay above the 210-day cap without them — but " +
				"the Finanzamt may question the whole day count (§4 Abs. 5 S. 1 Nr. 6c EStG). Sick days marked: {sick}. What to " +
				"do: mark the vacation and sick days in the workday review or import them from your HR system's absence calendar; over MCP the plan_workdays " +
				"tool proposes «Urlaub» entries to approve, or mark them in the app's calendar."},
	}
	findingTexts["R134.few_marked"] = texts{
		i18n.RU: text{"{person}: в календаре почти нет отпуска и больничных",
			"{home} дн. homeoffice и {office} дн. в офисе, но отпуска отмечено {vacation} дн. и больничных {sick} — меньше " +
				"законного минимума отпуска за этот период (около {expected} дн., §3 BUrlG). Скорее всего, отпуск и болезнь " +
				"посчитаны как дни дома, и Homeoffice-Tagespauschale завышена. В расчётных листках счётчик отпуска не найден. " +
				"Что сделать: отметьте дни отпуска и болезни в обзоре рабочих дней или импортируйте " +
				"их из календаря отсутствий вашей HR-системы; сверьтесь с отделом кадров или со счётчиком отпуска в листке."},
		i18n.EN: text{"{person}: hardly any vacation or sick days in the calendar",
			"{home} home-office and {office} office days, but only {vacation} vacation and {sick} sick days marked — below the " +
				"statutory minimum leave for the period (about {expected} days, §3 BUrlG). Leave and illness most likely count as " +
				"days at home, overstating the Homeoffice-Tagespauschale. No vacation counter was found on the payslips. What to " +
				"do: mark the vacation and sick days in the workday review or import them from your HR system's absence calendar; check " +
				"with HR or the payslip's leave counter."},
	}
}
