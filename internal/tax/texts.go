package tax

import (
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts in the user's locale (ARCHITECTURE.md §9.8). German tax terms stay German in both
// languages. Placeholders {name} come from the finding's params; *_eur params are formatted as
// money and "deadline" as a date in the locale.

// Locale is a UI language.
type Locale string

const (
	LocaleRU Locale = "ru"
	LocaleEN Locale = "en"
	LocaleDE Locale = "de"
)

// ParseLocale defaults to English (the users.locale default): a stored "ru" gives Russian, a
// German locale ("de", "de-AT") German (the texts' overlay, locales/de.yaml), any other English.
func ParseLocale(s string) Locale {
	if s == string(LocaleRU) {
		return LocaleRU
	}
	if l, err := i18n.Parse(s); err == nil && l.Language() == i18n.DE {
		return LocaleDE
	}
	return LocaleEN
}

type text struct{ Title, Detail string }

type texts = i18n.Variants[text]

var findingTexts = map[string]texts{
	"R001.voluntary": {
		i18n.RU: text{"Antragsveranlagung до {deadline}", "Обязанности подавать декларацию нет: её можно подать добровольно до {deadline}. Ожидаемый возврат показан как эффект."},
		i18n.EN: text{"Antragsveranlagung until {deadline}", "Filing is not mandatory; a voluntary return can be filed until {deadline}. The expected refund is shown as the effect."},
	},
	"R001.obliged": {
		i18n.RU: text{"Декларация обязательна — срок {deadline}", "Steuerklassen {classes} обязывают подать декларацию (§46 EStG). Срок подачи: {deadline}."},
		i18n.EN: text{"Filing required — due {deadline}", "Tax classes {classes} make a return mandatory (§46 EStG). Due: {deadline}."},
	},
	"R001.overdue": {
		i18n.RU: text{"Срок подачи прошёл ({deadline})", "Steuerklassen {classes} обязывают подать декларацию, срок {deadline} прошёл. Подайте как можно скорее, чтобы избежать Verspätungszuschlag."},
		i18n.EN: text{"Filing deadline passed ({deadline})", "Tax classes {classes} make a return mandatory and {deadline} has passed. File as soon as possible to avoid a Verspätungszuschlag."},
	},
	"R002.missing": {
		i18n.RU: text{"{person}: нет данных о зарплате", "Нет ни Lohnsteuerbescheinigung, ни пейслипов — Anlage N не заполнить. Подключите DATEV-пейслипы или загрузите сертификат."},
		i18n.EN: text{"{person}: no wage data", "Neither a Lohnsteuerbescheinigung nor payslips are available, so Anlage N cannot be filled. Connect DATEV payslips or upload the certificate."},
	},
	"R002.document_only": {
		i18n.RU: text{"{person}: Lohnsteuerbescheinigung есть только как документ", "Скан сертификата найден, но цифры не разобраны модулем зарплаты. Проверьте распознавание."},
		i18n.EN: text{"{person}: Lohnsteuerbescheinigung only as a document", "A scan of the certificate exists but its figures were not parsed by payroll. Check the extraction."},
	},
	"R002.payslips": {
		i18n.RU: text{"{person}: LStB от {employer} ещё нет — посчитано по {n} листкам", "Lohnsteuerbescheinigung за год ещё не загружена; суммы взяты из расчётных листков (месяцы {months}), каждый месяц один раз. Сверьте с сертификатом (ELSTER Belegabruf), когда он появится."},
		i18n.EN: text{"{person}: no LStB from {employer} yet — computed from {n} payslips", "The Lohnsteuerbescheinigung is not uploaded yet; totals come from the payslips (months {months}), each month once. Cross-check with the certificate (ELSTER Belegabruf) once it arrives."},
	},
	"R002.partial": {
		i18n.RU: text{"{person}: {employer} — LStB за {cert_months}, ещё {n} мес. по листкам", "Lohnsteuerbescheinigung покрывает {cert_months}; за месяцы {months} сертификата нет, они посчитаны по расчётным листкам. Месяцы под сертификатом из листков не добавляются."},
		i18n.EN: text{"{person}: {employer} — LStB for {cert_months}, {n} more months from payslips", "The Lohnsteuerbescheinigung covers {cert_months}; months {months} have no certificate and come from the payslips. Payslips of certificate months are not added on top."},
	},
	"R002.mismatch": {
		i18n.RU: text{"{person}: листки {employer} расходятся с LStB на {diff_eur}", "Сумма Steuer-Brutto расчётных листков за период сертификата отличается от строки 3 на {diff_eur}. В расчёт идёт сертификат; проверьте, все ли листки загружены и верно ли распознаны."},
		i18n.EN: text{"{person}: {employer} payslips differ from the LStB by {diff_eur}", "The payslips' Steuer-Brutto over the certificate period differs from line 3 by {diff_eur}. The certificate counts; check that every payslip is uploaded and read correctly."},
	},
	"R002.nb_corrections": {
		i18n.RU: text{"{person}: листки {employer} пересчитаны задним числом ({diff_eur})", "Помесячные Steuer-Brutto листков отличаются от строки 3 на {diff_eur}, но накопленные с начала года итоги в листках с сертификатом совпадают: более поздние листки пересчитали прошлые месяцы (Nachberechnung). Делать ничего не нужно — в расчёт идёт сертификат."},
		i18n.EN: text{"{person}: {employer} payslips restated later ({diff_eur})", "The payslips' monthly Steuer-Brutto differs from line 3 by {diff_eur}, but their year-to-date totals match the certificate: later payslips restated earlier months (Nachberechnung). Nothing to do — the certificate counts."},
	},
	"R002.gap": {
		i18n.RU: text{"{person}: {employer} — {gap_eur} зарплаты не покрыто", "Накопленный с начала года Steuer-Brutto в листке за {month} на {gap_eur} больше, чем учтённые Lohnsteuerbescheinigungen и листки; разница видна до {before}. Скорее всего, не загружена зарплата до этого месяца — Lohnsteuerbescheinigung прошлого работодателя или пропущенный листок. Загрузите её (ELSTER Belegabruf); пока Anlage N и расчёт налога занижают зарплату."},
		i18n.EN: text{"{person}: {employer} — {gap_eur} of wages not covered", "The year-to-date Steuer-Brutto on the {month} payslip is {gap_eur} above the Lohnsteuerbescheinigungen and payslips counted; the shortfall shows before {before}. Most likely wages before that month are not uploaded — a previous employer's Lohnsteuerbescheinigung or a missing payslip. Upload it (ELSTER Belegabruf); until then Anlage N and the tax estimate understate the wage."},
	},
	"R002.review": {
		i18n.RU: text{"{person}: {n} док. от {employer} требуют проверки", "Значения выглядят неверно распознанными (например, Steuer-Brutto больше брутто или налог выше 45 %) и не учтены в расчёте. Исправьте или подтвердите их во вкладке «Зарплата» в Документах."},
		i18n.EN: text{"{person}: {n} documents from {employer} need review", "The values look misread (e.g. Steuer-Brutto above the gross, or tax above 45 %) and are left out. Fix or confirm them in the Payroll tab under Documents."},
	},
	"R005": {
		i18n.RU: text{"Позиция без доказательства: {item}", "Подтверждённая позиция на {amount_eur} не связана ни с документом, ни с платежом. Приложите счёт или выписку."},
		i18n.EN: text{"Item without evidence: {item}", "The confirmed item of {amount_eur} has no document or payment linked. Attach an invoice or a bank transaction."},
	},
	"R010": {
		i18n.RU: text{"{person}: Entfernungspauschale {amount_eur}", "{days} дней в офисе × {km} км по ставке года. Дни homeoffice сюда не входят."},
		i18n.EN: text{"{person}: Entfernungspauschale {amount_eur}", "{days} office days × {km} km at this year's rate. Home-office days are not counted here."},
	},
	"R010.transit": {
		i18n.RU: text{"{person}: проездные {transit_eur} вместо Entfernungspauschale", "Entfernungspauschale за {days} дн. × {km} км дала бы {pauschale_eur}, а проездные (Deutschlandticket, Abo BVG/VBB и т.п.) из банковских списаний за {months} мес. стоят {transit_eur}. По §9 Abs. 2 S. 2 EStG вместо Pauschale можно вычесть фактические расходы на общественный транспорт, если за год они выше; в расчёте {amount_eur} (уже за вычетом выплат работодателя, LStB строки 17–18). Учтён один проездной в месяц — только ваш. Дни в офисе не получают Homeoffice-Tagespauschale: с проездным лишний офисный день ничего не добавляет, а 6 € за день дома теряются — проверьте разметку дней. Что сделать: в Anlage N укажите расходы на öffentliche Verkehrsmittel и сохраните выписки или счета за проездной."},
		i18n.EN: text{"{person}: transit passes {transit_eur} instead of the Entfernungspauschale", "The Entfernungspauschale for {days} days × {km} km would be {pauschale_eur}, while the transit passes (Deutschlandticket, BVG/VBB Abo and the like) in the bank bookings cost {transit_eur} over {months} months. Under §9 Abs. 2 S. 2 EStG the actual public-transport costs replace the Pauschale when they are higher for the year; the estimate uses {amount_eur} (after employer payments, LStB lines 17–18). One pass a month is counted — yours only. Office days earn no Homeoffice-Tagespauschale: with a pass an extra office day adds nothing while a home day's €6 is lost, so check how the days are marked. What to do: enter the öffentliche Verkehrsmittel costs in Anlage N and keep the statements or pass invoices."},
	},
	"R010.pauschale": {
		i18n.RU: text{"{person}: Entfernungspauschale {amount_eur} (без проездных)", "{days} дней в офисе × {km} км по ставке года. Вы выбрали только Entfernungspauschale: проездные из банковских списаний ({transit_eur}) не заявляются, в Anlage N их нет. Чтобы заявить фактические расходы на общественный транспорт (§9 Abs. 2 S. 2 EStG), смените способ учёта дороги в параметрах года на «авто»."},
		i18n.EN: text{"{person}: Entfernungspauschale {amount_eur} (no passes)", "{days} office days × {km} km at this year's rate. You chose the Entfernungspauschale only: the transit passes in the bank bookings ({transit_eur}) are not claimed and are not on Anlage N. To claim the actual public-transport costs instead (§9 Abs. 2 S. 2 EStG), set the commute claim in the year settings back to automatic."},
	},
	"R010.capped_pauschale": {
		i18n.RU: text{"{person}: Entfernungspauschale ограничена {cap_eur}", "За {days} дн. в офисе в месяцы с проездным (общественный транспорт) Pauschale превышает годовой максимум {cap_eur} на {cut_eur} (§9 Abs. 1 S. 3 Nr. 4 S. 2 EStG): выше лимита — только поездки на своей машине. Pauschale за год {pauschale_eur}; вы выбрали только Pauschale, проездные не заявляются. В расчёте {amount_eur}. Что сделать: если в часть этих дней вы ездили на машине, укажите их в Anlage N отдельно — для них лимит не действует."},
		i18n.EN: text{"{person}: Entfernungspauschale capped at {cap_eur}", "For {days} office days in months with a transit pass the Pauschale exceeds the yearly cap of {cap_eur} by {cut_eur} (§9 Abs. 1 S. 3 Nr. 4 S. 2 EStG): only trips by your own car may go above it. Pauschale for the year {pauschale_eur}; you chose the Pauschale only, so the passes are not claimed. The estimate uses {amount_eur}. What to do: if you drove on some of these days, enter them separately in Anlage N — the cap does not apply to them."},
	},
	"R010.two_tickets": {
		i18n.RU: text{"{person}: два проездных в месяцы {months}", "В эти месяцы списано больше одного проездного. Вычесть можно только свой: учтён самый дорогой в каждом месяце ({counted_eur} за год), ещё {extra_eur} не учтены — скорее всего, это билет супруга или ребёнка. Что сделать: если второй билет тоже ваш (например, доплата за 1-й класс или другую зону для поездок на работу), добавьте его в weitere Werbungskosten с выпиской; билет супруга идёт в его Anlage N."},
		i18n.EN: text{"{person}: two transit passes in months {months}", "More than one pass was charged in these months. Only your own counts: the dearest pass of each month is used ({counted_eur} for the year), another {extra_eur} is left out — most likely a spouse's or child's ticket. What to do: if the second ticket is yours too (a first-class or extra-zone supplement for the commute), add it to the other Werbungskosten with the statement; a spouse's pass belongs on their Anlage N."},
	},
	"R010.capped": {
		i18n.RU: text{"{person}: Entfernungspauschale ограничена {cap_eur}", "За {days} дн. в офисе в месяцы с проездным (общественный транспорт) Pauschale превышает годовой максимум {cap_eur} на {cut_eur} (§9 Abs. 1 S. 3 Nr. 4 S. 2 EStG): выше лимита — только поездки на своей машине. Pauschale за год {pauschale_eur}, проездные {transit_eur}; фактические расходы на транспорт можно заявить и сверх лимита, если они выше (§9 Abs. 2 S. 2). В расчёте {amount_eur}. Что сделать: если в часть этих дней вы ездили на машине, укажите их в Anlage N отдельно — для них лимит не действует."},
		i18n.EN: text{"{person}: Entfernungspauschale capped at {cap_eur}", "For {days} office days in months with a transit pass the Pauschale exceeds the yearly cap of {cap_eur} by {cut_eur} (§9 Abs. 1 S. 3 Nr. 4 S. 2 EStG): only trips by your own car may go above it. Pauschale for the year {pauschale_eur}, passes {transit_eur}; actual public-transport costs count above the cap when higher (§9 Abs. 2 S. 2). The estimate uses {amount_eur}. What to do: if you drove on some of these days, enter them separately in Anlage N — the cap does not apply to them."},
	},
	"R010.car_only": {
		i18n.RU: text{"{person}: Pauschale выше {cap_eur} — только на машине", "Entfernungspauschale за год {pauschale_eur}; {over_eur} сверх годового максимума {cap_eur} приходятся на {days} дн. без проездного, и в расчёте они считаются поездками на своей (или служебной) машине — для неё лимита нет (§9 Abs. 1 S. 3 Nr. 4 S. 2 EStG). Что сделать: если вы ездили на велосипеде, пешком или в чужой машине, в Anlage N действует лимит {cap_eur}; на машине — укажите её в Anlage N и сохраните подтверждение (например, расходы на топливо или парковку)."},
		i18n.EN: text{"{person}: Pauschale above {cap_eur} — by car only", "The Entfernungspauschale for the year is {pauschale_eur}; {over_eur} above the yearly cap of {cap_eur} falls on {days} days without a transit pass, which the estimate takes as trips by your own (or a company) car, to which the cap does not apply (§9 Abs. 1 S. 3 Nr. 4 S. 2 EStG). What to do: if you went by bike, on foot or in someone else's car, the {cap_eur} cap applies in Anlage N; by car, say so in Anlage N and keep some proof (fuel or parking costs, say)."},
	},
	"R010.shared_pass": {
		i18n.RU: text{"{person}: чей проездной с общего счёта?", "Проездной списан с общего счёта, а работают оба. Один проездной вычитает только его владелец, поэтому в расчёте билет учитывается не больше чем у одного из вас: у вас — за месяцы {mine}; за {theirs} он оставлен для {other}, но расчёт {other} учтёт его, только если в том месяце у {other} есть дни в офисе и нет проездного со своего счёта (ваших данных он не видит), иначе билет не учтён ни у кого. Это выбор по правилу, а не по факту. Что сделать: при подаче укажите каждый билет в Anlage N его владельца (и только там); удобнее всего платить проездной со своего счёта."},
		i18n.EN: text{"{person}: whose is the household-account pass?", "A transit pass is paid from a household account and both of you work. Only its holder may deduct a pass, so the estimate counts each ticket for at most one of you: for you in months {mine}; in {theirs} it is left to {other}, whose estimate counts it only if {other} has office days and no pass on an own account that month (it cannot see your data), otherwise nobody's estimate counts it. That is a rule-based choice, not a fact. What to do: when filing, enter each pass on its holder's Anlage N (and only there); paying the pass from the holder's own account avoids the question."},
	},
	"R010.moved": {
		i18n.RU: text{"{person}: переезд в этом году ({dates}) — проверьте расстояние", "По договорам аренды адрес менялся {dates}. Entfernungspauschale считается по расстоянию от квартиры, где вы жили в день поездки, а в настройках календаря одно значение на весь год ({km} км). Что сделать: если расстояние до работы изменилось, посчитайте Pauschale отдельно для дней до и после переезда и укажите в Anlage N две строки с периодами, днями и расстоянием."},
		i18n.EN: text{"{person}: moved this year ({dates}) — check the distance", "The tenancies show a change of address on {dates}. The Entfernungspauschale uses the distance from the home you lived in on each commuting day, but the calendar settings hold one value for the whole year ({km} km). What to do: if the distance to work changed, compute the Pauschale separately for the days before and after the move and enter two rows in Anlage N, each with its period, days and distance."},
	},
	"R010.no_km": {
		i18n.RU: text{"{person}: укажите расстояние до работы", "В календаре {days} дней в офисе, но расстояние до первой Tätigkeitsstätte неизвестно. Укажите км в параметрах года."},
		i18n.EN: text{"{person}: enter the commuting distance", "The calendar shows {days} office days but the distance to the first place of work is unknown. Enter the km in the year settings."},
	},
	"R011": {
		i18n.RU: text{"{person}: Homeoffice {counted} дн. × 6 €", "Дни из календаря без поездки в офис: {counted} дн. = {amount_eur} (Anlage N, Kz 335). Дни офиса ({office_days}) идут в Entfernungspauschale."},
		i18n.EN: text{"{person}: home office {counted} days × €6", "Days from the calendar without a trip to the office: {counted} days = {amount_eur} (Anlage N, Kz 335). Office days ({office_days}) go to the Entfernungspauschale."},
	},
	"R011.arbeitszimmer": {
		i18n.RU: text{"{person}: Homeoffice {counted} дн. × 6 € ({days} дома, из них {az_days} в месяцы Arbeitszimmer)", "В календаре {days} дней homeoffice, из них {az_days} — в месяцы, за которые вычитается Arbeitszimmer: за эти месяцы Tagespauschale не положена (§4 Abs. 5 Nr. 6c S. 3 EStG). Остаётся {counted} дн. = {amount_eur} (Anlage N, Kz 335). Дни офиса ({office_days}) идут в Entfernungspauschale."},
		i18n.EN: text{"{person}: home office {counted} days × €6 ({days} at home, {az_days} of them in Arbeitszimmer months)", "The calendar shows {days} home-office days, {az_days} of them in months the Arbeitszimmer is deducted for: those months earn no Tagespauschale (§4 Abs. 5 Nr. 6c S. 3 EStG). That leaves {counted} days = {amount_eur} (Anlage N, Kz 335). Office days ({office_days}) go to the Entfernungspauschale."},
	},
	"R011.capped_arbeitszimmer": {
		i18n.RU: text{"{person}: Homeoffice ограничен 210 днями ({days} дома, из них {az_days} в месяцы Arbeitszimmer)", "В календаре {days} дней homeoffice, из них {az_days} — в месяцы Arbeitszimmer, за которые Tagespauschale не положена (§4 Abs. 5 Nr. 6c S. 3 EStG). Из остальных {free_days} засчитывается {counted} = {amount_eur} (Anlage N, Kz 335)."},
		i18n.EN: text{"{person}: home office capped at 210 days ({days} at home, {az_days} of them in Arbeitszimmer months)", "The calendar shows {days} home-office days, {az_days} of them in Arbeitszimmer months, which earn no Tagespauschale (§4 Abs. 5 Nr. 6c S. 3 EStG). Of the other {free_days}, {counted} count = {amount_eur} (Anlage N, Kz 335)."},
	},
	"R011.capped": {
		i18n.RU: text{"{person}: Homeoffice ограничен 210 днями", "В календаре {days} дней homeoffice, засчитывается {counted} = {amount_eur}."},
		i18n.EN: text{"{person}: home office capped at 210 days", "The calendar shows {days} home-office days; {counted} count = {amount_eur}."},
	},
	"R011.too_many": {
		i18n.RU: text{"{person}: {days} рабочих дней — проверьте календарь", "Офис и homeoffice вместе больше 230 дней. Отпуск или больничные, вероятно, размечены как рабочие."},
		i18n.EN: text{"{person}: {days} working days — check the calendar", "Office and home-office days add up to more than 230. Holidays or sick days are probably marked as working days."},
	},
	"R012.lump_sum": {
		i18n.RU: text{"{person}: действует Pauschbetrag {lump_eur}", "Фактические Werbungskosten {actual_eur} меньше Arbeitnehmer-Pauschbetrag — он применяется автоматически."},
		i18n.EN: text{"{person}: the {lump_eur} lump sum applies", "Actual Werbungskosten of {actual_eur} are below the Arbeitnehmer-Pauschbetrag, which applies automatically."},
	},
	"R012.itemised": {
		i18n.RU: text{"{person}: Werbungskosten {actual_eur} — выше Pauschbetrag", "Расходы по работе на {above_eur} больше Pauschbetrag {lump_eur}; заявляйте их по отдельности в Anlage N."},
		i18n.EN: text{"{person}: Werbungskosten {actual_eur} — above the lump sum", "Work expenses exceed the {lump_eur} lump sum by {above_eur}; claim them itemised in Anlage N."},
	},
	"R013": {
		i18n.RU: text{"{person}: покупки для работы ({count}) на {amount_eur}", "В «Покупках» найдены расходы для работы (Arbeitsmittel, Fortbildung, Gewerkschaft, Steuerberatung, телефон и интернет): сумма уже с долей рабочего использования и за год поставки. Проверьте их там. Не GWG (1-Jahres-AfA или амортизация): {over_gwg}, из них по годам: {assets}."},
		i18n.EN: text{"{person}: {count} work purchases, {amount_eur}", "Purchases lists work-related spending (Arbeitsmittel, Fortbildung, union fees, tax advice, phone and internet); the amounts already apply the work-use share and the delivery year. Review them there. Not GWG (1-year rule or depreciation): {over_gwg}, of which over several years: {assets}."},
	},
	"R013.steuerberatung_full": {
		i18n.RU: text{"{person}: Steuerberatung {total_eur} — целиком в Werbungskosten", "Налоговые программы (WISO, Taxfix, Smartsteuer), Lohnsteuerhilfeverein и Steuerberater за год стоят {total_eur} — не больше {limit_eur}. По BMF-Schreiben от 21.12.2007 такую сумму можно по своему выбору целиком отнести к Werbungskosten (Anlage N, прочие расходы). Расходы на Mantelbogen, Sonderausgaben и agB — частные; если хотите, укажите меньшую долю в «Покупках»."},
		i18n.EN: text{"{person}: tax advice {total_eur}, in full as Werbungskosten", "Tax software (WISO, Taxfix, Smartsteuer), a Lohnsteuerhilfeverein and a Steuerberater cost {total_eur} this year, no more than {limit_eur}. Under the BMF letter of 21 December 2007 that amount may go to Werbungskosten in full at your choice (Anlage N, other expenses). The part for the main form, Sonderausgaben and agB is private; set a lower share in Purchases if you prefer."},
	},
	"R013.steuerberatung_split": {
		i18n.RU: text{"{person}: Steuerberatung {total_eur} — предложено {share} %", "Налоговые расходы за год ({total_eur}) больше {limit_eur}, поэтому их нужно разделить: работа (Anlage N, Anlage V и т. п.) — Werbungskosten; Mantelbogen, Sonderausgaben и agB — частное, Anlage KAP — не вычитается (§20 Abs. 9 EStG). Для Lohnsteuerhilfeverein, программ и литературы финансовое ведомство не возражает против {share} % (BMF-Schreiben от 21.12.2007): в предложениях {amount_eur}. Если в счёте Steuerberater есть разбивка — укажите долю по нему в «Покупках»."},
		i18n.EN: text{"{person}: tax advice {total_eur}, {share} % suggested", "This year's tax advice costs ({total_eur}) exceed {limit_eur}, so they have to be split: the work part (Anlage N, Anlage V and the like) is Werbungskosten; the main form, Sonderausgaben and agB are private, and Anlage KAP is not deductible (§20 Abs. 9 EStG). For a Lohnsteuerhilfeverein, software and literature the tax office accepts {share} % (BMF letter of 21 December 2007): {amount_eur} in the suggestions. If the Steuerberater's invoice breaks the work down, set the share from it in Purchases."},
	},
	"R013.telekommunikation": {
		i18n.RU: text{"{person}: телефон и интернет — {amount_eur} без подтверждений", "Счета за связь и интернет ({count}) учтены по R 9.1 Abs. 5 LStR: 20 % счёта, но не больше 20 € в месяц на все договоры месяца вместе (за {months} мес. максимум {max_eur}); лимит срезал {cut_eur}. Так можно, если связь действительно нужна для работы. Если доля выше 20 % (по записям за 3 месяца), укажите её в «Покупках» — тогда нужен Einzelnachweis (таких строк: {itemised}). Служебный телефон работодателя (§3 Nr. 45 EStG) и возмещения работодателя (§3 Nr. 50 EStG) уменьшают сумму — отметьте такие счета как «возмещено»."},
		i18n.EN: text{"{person}: phone and internet, {amount_eur} without records", "The phone and internet bills ({count}) count under R 9.1 Abs. 5 LStR: 20 % of the bill, at most 20 € a month for all contracts of the month together (at most {max_eur} for {months} months); the cap took off {cut_eur}. This applies when the line is regularly needed for work. A higher share (from a three-month record) can be set in Purchases and needs an itemised record (lines with one: {itemised}). An employer's phone (§3 Nr. 45 EStG) or employer reimbursements (§3 Nr. 50 EStG) reduce the amount: mark such bills as reimbursed."},
	},
	"R013.telekommunikation_person": {
		i18n.RU: text{"{person}: общий счёт за связь — кто использует его для работы?", "Счета за телефон/интернет с общего счёта ({count}, {amount_eur}) учтены у {person} — владельца счёта. Паушал 20 % ≤ 20 € в месяц (R 9.1 Abs. 5 LStR) положен тому, кто пользуется линией для работы, и по одному договору — только одному из супругов. Если для работы ей пользуется {other}, перенесите строки на него/неё в «Покупках» (plan_tax_purchases, поле person)."},
		i18n.EN: text{"{person}: shared phone/internet bill, who uses it for work?", "Phone and internet bills from a shared account ({count}, {amount_eur}) count for {person}, the account holder. The flat 20 % ≤ 20 € a month (R 9.1 Abs. 5 LStR) belongs to whoever uses the line for work, and one contract counts for one spouse only. If {other} is the one who uses it for work, move the lines in Purchases (plan_tax_purchases, field person)."},
	},
	"R013.telekommunikation_no_wages": {
		i18n.RU: text{"{person}: счета за связь учтены у человека без зарплаты", "Счета за телефон/интернет с общего счёта ({count}, {amount_eur}) записаны на {person}, но у {person} нет дохода от работы — Werbungskosten пропадут. Если линией для работы пользуется {other}, перенесите строки на него/неё в «Покупках» (plan_tax_purchases, поле person) — 20 % ≤ 20 € в месяц (R 9.1 Abs. 5 LStR) пойдут в Anlage N, Kz 380."},
		i18n.EN: text{"{person}: phone bills count for a person without wages", "Phone and internet bills from a shared account ({count}, {amount_eur}) count for {person}, who has no wages: as Werbungskosten they are lost. If {other} uses the line for work, move the lines in Purchases (plan_tax_purchases, field person): 20 % ≤ 20 € a month (R 9.1 Abs. 5 LStR) then go into Anlage N, Kz 380."},
	},
	"R013.telekommunikation_subscription": {
		i18n.RU: text{"{person}: «{name}» уже в Werbungskosten — лимит 20 € общий", "Подписка «{name}» отмечена как Werbungskosten (R014) и считается там; её собственные счета в «Покупках» второй раз не учитываются. Но лимит {max_eur} в месяц — на все договоры вместе: если в «Покупках» есть другой договор за те же месяцы ({amount_eur}), вместе с подпиской они не должны превышать лимит. Оставьте один путь или уменьшите долю."},
		i18n.EN: text{"{person}: «{name}» already counts as Werbungskosten, the 20 € cap is shared", "The subscription «{name}» is marked as Werbungskosten (R014) and counts there; its own bills in Purchases do not count again. The {max_eur} a month cap covers all contracts together, though: another contract in Purchases for the same months ({amount_eur}) must stay within it together with the subscription. Keep one path or lower a share."},
	},
	"R013.telecom_reimbursed": {
		i18n.RU: text{"{person}: работодатель возместил связь/интернет — {amount_eur}", "Найдены поступления ({count}), похожие на возмещение расходов на телефон или интернет. Не облагаемый налогом Auslagenersatz (§3 Nr. 50 EStG, R 3.50 Abs. 2 LStR) уменьшает Werbungskosten (§3c EStG); паушально обложенный Internetzuschuss (§40 Abs. 2 S. 1 Nr. 5 EStG) — по R 40.2 Abs. 5 LStR. Предложено {claim_eur}: уменьшите долю или отметьте покрытые счета как «возмещено» в «Покупках»."},
		i18n.EN: text{"{person}: the employer reimbursed phone or internet, {amount_eur}", "Credits ({count}) look like reimbursements of phone or internet costs. A tax-free Auslagenersatz (§3 Nr. 50 EStG, R 3.50 Abs. 2 LStR) reduces the Werbungskosten (§3c EStG); a flat-taxed internet allowance (§40 Abs. 2 S. 1 Nr. 5 EStG) per R 40.2 Abs. 5 LStR. {claim_eur} is suggested: lower the share or mark the covered bills as reimbursed in Purchases."},
	},
	"R015": {
		i18n.RU: text{"{person}: амортизация {asset} — {amount_eur}", "AfA за год по Arbeitsmittel ({life} лет): {amount_eur}, остаток {rest_eur}. Позиция добавляется сама каждый год."},
		i18n.EN: text{"{person}: depreciation of {asset}, {amount_eur}", "This year's AfA of the Arbeitsmittel ({life} years): {amount_eur}, {rest_eur} left. The item is added every year by itself."},
	},
	"R016.below": {
		i18n.RU: text{"{person}: выгоднее Pauschbetrag (не хватает {gap_eur})", "Свои Werbungskosten {actual_eur} (дорога, homeoffice, подтверждённые покупки) меньше Pauschbetrag {lump_eur}. Предложено ещё {suggested_eur} — этого не хватит."},
		i18n.EN: text{"{person}: the lump sum is better ({gap_eur} short)", "Own Werbungskosten of {actual_eur} (commute, home office, confirmed purchases) are below the {lump_eur} Pauschbetrag. {suggested_eur} more is suggested, which is not enough."},
	},
	"R016.beats": {
		i18n.RU: text{"{person}: свои расходы выгоднее Pauschbetrag на {gain_eur}", "Werbungskosten {actual_eur} больше Pauschbetrag {lump_eur}: заявляйте их по отдельности в Anlage N."},
		i18n.EN: text{"{person}: itemising beats the lump sum by {gain_eur}", "Werbungskosten of {actual_eur} exceed the {lump_eur} Pauschbetrag: claim them itemised in Anlage N."},
	},
	"R016.beats_if_accepted": {
		i18n.RU: text{"{person}: если принять предложенное — выгоднее на {gain_if_eur}", "Сейчас {actual_eur} против Pauschbetrag {lump_eur}. С предложенными покупками на {suggested_eur} свои расходы станут выгоднее. Проверьте их в «Покупках»."},
		i18n.EN: text{"{person}: accepting the suggestions saves {gain_if_eur}", "Now {actual_eur} against the {lump_eur} Pauschbetrag. With the {suggested_eur} of suggested purchases, itemising pays off. Review them in Purchases."},
	},
	"R019.fx": {
		i18n.RU: text{"Покупка в валюте: {merchant} ({amount})", "Нет платежа в евро и курса на {date}. Укажите сумму в евро в «Покупках» — до этого позиция не учитывается."},
		i18n.EN: text{"Foreign-currency purchase: {merchant} ({amount})", "There is no EUR booking and no rate for {date}. Enter the EUR amount in Purchases; until then it does not count."},
	},
	"R019.estimated": {
		i18n.RU: text{"Цена — оценка: {line} ≈ {line_eur}", "В чеке или заказе {merchant} от {date} нет цены этой позиции, только сумма заказа ({total_eur}); часть без цен позиций ({split_eur}) поделена поровну на {items} поз. Поэтому {line_eur} — оценка, а не уплаченная цена, и вычет считается от оценки. Что сделать: возьмите цену позиции из счёта (Rechnung) и введите её в «Покупках» (поле суммы строки) — она сохранится при обновлениях."},
		i18n.EN: text{"Estimated price: {line} ≈ {line_eur}", "The receipt or order from {merchant} of {date} shows no price for this item, only the order total ({total_eur}); the part without item prices ({split_eur}) is split evenly over {items} item(s). So {line_eur} is an estimate, not the price paid, and the deduction rests on it. What to do: take the item's price from the invoice (Rechnung) and enter it in Purchases (the line's amount); later refreshes keep it."},
	},
	"R019.refunded_after_accept": {
		i18n.RU: text{"Возврат после принятия: {line}", "Покупка у {merchant} ({date}) возвращена после того, как строку приняли. Сумма позиции пересчитана по возврату; при полном возврате позиция снята с декларации."},
		i18n.EN: text{"Refunded after acceptance: {line}", "The purchase from {merchant} ({date}) was refunded after the line was accepted. The item now follows the refund; a full refund takes it out of the return."},
	},
	"R019.orphaned": {
		i18n.RU: text{"Источник покупки исчез: {merchant}", "Принятая покупка от {date} больше не связана ни с чеком, ни с платежом (письмо или привязка удалены). Позиция осталась — приложите доказательство или отклоните её."},
		i18n.EN: text{"Purchase lost its source: {merchant}", "The accepted purchase of {date} is no longer linked to a receipt or a payment (the mail or the match was removed). The item stays: attach evidence or reject it."},
	},
	"R019.unpaid": {
		i18n.RU: text{"Не оплачено: {merchant}", "Счёт от {date} ждёт оплаты — в налог он пойдёт в году оплаты."},
		i18n.EN: text{"Not paid: {merchant}", "The invoice of {date} is still awaiting payment; it counts in the year it is paid."},
	},
	"R019.possible_duplicate": {
		i18n.RU: text{"Возможный дубль: {merchant}", "Платёж от {date} похож на чек, который не привязан к нему. Привяжите чек в «Деньгах» — тогда это будет одна покупка."},
		i18n.EN: text{"Possible duplicate: {merchant}", "The payment of {date} looks like a receipt that is not linked to it. Link the receipt in Money and they become one purchase."},
	},
	"R019.accepted_duplicate": {
		i18n.RU: text{"Один платёж принят {count} раза: {merchant}", "Платёж от {date} на {amount_eur} есть в реестре несколько раз (счёт и чек, PDF и письмо, копия PayPal) и принят в каждой копии: {copies}. Оставьте одну — отклоните остальные (в чате: plan_tax_purchases с duplicate_of)."},
		i18n.EN: text{"One payment accepted {count} times: {merchant}", "The payment of {date} ({amount_eur}) is in the register more than once (invoice and receipt, a PDF and its mail, a PayPal copy) and every copy is accepted: {copies}. Keep one and reject the others (in chat: plan_tax_purchases with duplicate_of)."},
	},
	"R019.payment_mismatch": {
		i18n.RU: text{"Платёж не совпадает с чеком: {merchant}", "Сумма платежей отличается от суммы чека ({amount_eur}) — частичная поставка, подарочная карта или общий платёж. Учитывается сумма чека; проверьте."},
		i18n.EN: text{"Payment differs from the receipt: {merchant}", "The payments differ from the receipt total ({amount_eur}): a partial shipment, a gift card or a combined charge. The receipt total counts; check it."},
	},
	"R019.year_boundary": {
		i18n.RU: text{"Год поставки: {line}", "Оплачено в {paid_year}, поставлено в {tax_year}: Arbeitsmittel учитывается в году поставки ({tax_year})."},
		i18n.EN: text{"Delivery year: {line}", "Paid in {paid_year}, delivered in {tax_year}: Arbeitsmittel count in the delivery year ({tax_year})."},
	},
	"R019.duplicate_item": {
		i18n.RU: text{"Платёж учтён дважды: {item}", "Этот платёж уже есть в общей декларации. Ваша личная позиция на {amount_eur} не считается — удалите её или приложите чек к общей."},
		i18n.EN: text{"Payment counted twice: {item}", "This payment is already in the joint return. Your private item of {amount_eur} is not counted: remove it or attach the receipt to the shared one."},
	},
	"R018": {
		i18n.RU: text{"Возврат за покупку {year} года: {merchant}", "Деньги за «{line}» вернули в этом году. По §11 EStG возврат уменьшает этот год: предложена корректировка −{amount_eur}."},
		i18n.EN: text{"Refund of a {year} purchase: {merchant}", "The money for “{line}” came back this year. Under §11 EStG the refund reduces this year: a correction of −{amount_eur} is suggested."},
	},
	"R014.vorsorge": {
		i18n.RU: text{"{person}: страховка {name} — {amount_eur} в Vorsorgeaufwand", "Подписка {name} отмечена для налогов: {count} списаний, {paid_eur}. Взносы на Haftpflicht-, Unfall-, BU- и Risikolebensversicherung — sonstige Vorsorgeaufwendungen (Anlage Vorsorgeaufwand); лимит часто уже исчерпан Kranken- und Pflegeversicherung."},
		i18n.EN: text{"{person}: insurance {name}, {amount_eur} as Vorsorgeaufwand", "The subscription {name} is marked for tax: {count} charges, {paid_eur}. Liability, accident, disability and term life premiums are sonstige Vorsorgeaufwendungen (Anlage Vorsorgeaufwand); the cap is often used up by health and care insurance already."},
	},
	"R014.vorsorge_estimated": {
		i18n.RU: text{"{person}: страховка {name} — около {amount_eur} в Vorsorgeaufwand", "Списаний не найдено, сумма оценена по подписке. Проверьте по Beitragsbescheinigung страховщика (Anlage Vorsorgeaufwand)."},
		i18n.EN: text{"{person}: insurance {name}, about {amount_eur} as Vorsorgeaufwand", "No charges were found; the amount is estimated from the subscription. Check it against the insurer's Beitragsbescheinigung (Anlage Vorsorgeaufwand)."},
	},
	"R014.werbungskosten": {
		i18n.RU: text{"{person}: {name} — {share} % рабочего использования, {amount_eur}", "Телефон и интернет: доля рабочего использования {share} % от {paid_eur} ({count} списаний) идёт в Werbungskosten (Anlage N). Без подробного учёта Finanzamt обычно признаёт 20 %, максимум 20 € в месяц."},
		i18n.EN: text{"{person}: {name}, {share} % work use, {amount_eur}", "Phone and internet: the {share} % work-use share of {paid_eur} ({count} charges) goes to the Werbungskosten (Anlage N). Without detailed records the Finanzamt usually accepts 20 %, at most €20 a month."},
	},
	"R014.werbungskosten_estimated": {
		i18n.RU: text{"{person}: {name} — около {amount_eur} в Werbungskosten", "Списаний не найдено, сумма оценена по подписке ({share} % рабочего использования). Приложите счета (Anlage N)."},
		i18n.EN: text{"{person}: {name}, about {amount_eur} as Werbungskosten", "No charges were found; the amount is estimated from the subscription ({share} % work use). Keep the invoices (Anlage N)."},
	},
	"R014.needs_itemised_record": {
		i18n.RU: text{"{person}: {name} — {share} % рабочего использования нужно подтвердить", "Без учёта Finanzamt признаёт 20 % счёта, не больше 20 € в месяц. Для {share} % ({amount_eur}) нужна запись разговоров и трафика за 3 месяца (Einzelverbindungsnachweis), иначе остаётся только 20 %."},
		i18n.EN: text{"{person}: {name}, {share} % work use needs a record", "Without records the Finanzamt accepts 20 % of the bill, at most €20 a month. For {share} % ({amount_eur}) keep an itemised record of 3 representative months, otherwise only the 20 % counts."},
	},
	"R033": {
		i18n.RU: text{"Riester: {name} — Anlage AV", "Данные Riester-договора ({insurer}) передаёт провайдер (eDaten). Отметьте Anlage AV в декларации: Finanzamt сам сравнит вычет с Zulage (Günstigerprüfung). Здесь эффект не оценивается."},
		i18n.EN: text{"Riester: {name}, Anlage AV", "The provider ({insurer}) transmits the Riester data electronically. Tick Anlage AV in the return: the Finanzamt compares the deduction with the Zulage itself. The effect is not estimated here."},
	},
	"R036": {
		i18n.RU: text{"{name}: {amount_eur} в Vorsorgeaufwand (Kz {kz})", "Взносы {paid_eur} за год; к вычету {amount_eur}, в листе — Kz {kz}. Прочие страховки входят в Höchstbetrag {cap_eur} вместе с базовой KV/PV ({basis_eur}) — эффект показан честно, с учётом лимита."},
		i18n.EN: text{"{name}: {amount_eur} as Vorsorgeaufwand (Kz {kz})", "Premiums of {paid_eur} in the year; {amount_eur} deductible, on the sheet at Kz {kz}. Other insurance shares the {cap_eur} Höchstbetrag with basic health and care cover ({basis_eur}); the effect shown takes the cap into account."},
	},
	"R036.suggested": {
		i18n.RU: text{"{name}: {amount_eur} можно указать в Vorsorgeaufwand (Kz {kz})", "Взносы {paid_eur} за год; к вычету {amount_eur}. Пока это только предложение: в листе Kz {kz} сумма появится после подтверждения строки. Прочие страховки входят в Höchstbetrag {cap_eur} вместе с базовой KV/PV ({basis_eur}) — эффект показан с учётом лимита. Что сделать: подтвердите предложенную строку или отклоните её."},
		i18n.EN: text{"{name}: {amount_eur} can go in as Vorsorgeaufwand (Kz {kz})", "Premiums of {paid_eur} in the year; {amount_eur} deductible. It is only a suggestion so far: the amount appears on the sheet at Kz {kz} once the item is confirmed. Other insurance shares the {cap_eur} Höchstbetrag with basic health and care cover ({basis_eur}); the effect shown takes the cap into account. What to do: confirm the suggested item or decline it."},
	},
	"R036.absorbed": {
		i18n.RU: text{"{name}: взнос не меняет налог", "Höchstbetrag {cap_eur} уже исчерпан базовой KV/PV {basis_eur}: {amount_eur} указано в листе (Kz {kz}), но налог от этого не уменьшается."},
		i18n.EN: text{"{name}: the premium does not change the tax", "The {cap_eur} Höchstbetrag is already used up by basic health and care insurance ({basis_eur}): {amount_eur} is on the sheet (Kz {kz}) but does not lower the tax."},
	},
	"R036.absorbed_suggested": {
		i18n.RU: text{"{name}: взнос не меняет налог", "Höchstbetrag {cap_eur} уже исчерпан базовой KV/PV {basis_eur}, поэтому {amount_eur} налог не уменьшат. Строка пока не подтверждена, и в листе (Kz {kz}) этой суммы нет. Что сделать: подтвердите строку, если хотите указать страховку для полноты (эффект 0 €), или отклоните её."},
		i18n.EN: text{"{name}: the premium does not change the tax", "The {cap_eur} Höchstbetrag is already used up by basic health and care insurance ({basis_eur}), so {amount_eur} does not lower the tax. The item is not confirmed, so the sheet (Kz {kz}) does not hold it. What to do: confirm the item to declare the policy for completeness (effect €0), or decline it."},
	},
	"R036.altersvorsorge": {
		i18n.RU: text{"{name}: {amount_eur} в Altersvorsorgeaufwand (Kz {kz})", "Взносы в Basisrente (Rürup) {paid_eur} за год; к вычету {amount_eur}, в листе — Kz {kz}. Это Altersvorsorgeaufwand (§10 Abs. 3 EStG), а не прочие страховки: свой лимит {av_cap_eur} на человека вместе с пенсионными взносами (RV) работника и работодателя, доля работодателя вычитается. Эффект показан с учётом этого лимита."},
		i18n.EN: text{"{name}: {amount_eur} as Altersvorsorgeaufwand (Kz {kz})", "Basisrente (Rürup) premiums of {paid_eur} in the year; {amount_eur} deductible, on the sheet at Kz {kz}. This is Altersvorsorgeaufwand (§10 Abs. 3 EStG), not other insurance: its own {av_cap_eur} cap per person, shared with the employee's and employer's pension contributions, less the employer's share. The effect shown takes that cap into account."},
	},
	"R036.altersvorsorge_suggested": {
		i18n.RU: text{"{name}: {amount_eur} можно указать в Altersvorsorgeaufwand (Kz {kz})", "Взносы в Basisrente (Rürup) {paid_eur} за год; к вычету {amount_eur}. Пока это только предложение: в листе Kz {kz} сумма появится после подтверждения строки. Это Altersvorsorgeaufwand (§10 Abs. 3 EStG), а не прочие страховки: свой лимит {av_cap_eur} на человека вместе с пенсионными взносами (RV) работника и работодателя, доля работодателя вычитается. Что сделать: подтвердите предложенную строку или отклоните её."},
		i18n.EN: text{"{name}: {amount_eur} can go in as Altersvorsorgeaufwand (Kz {kz})", "Basisrente (Rürup) premiums of {paid_eur} in the year; {amount_eur} deductible. It is only a suggestion so far: the amount appears on the sheet at Kz {kz} once the item is confirmed. This is Altersvorsorgeaufwand (§10 Abs. 3 EStG), not other insurance: its own {av_cap_eur} cap per person, shared with the employee's and employer's pension contributions, less the employer's share. What to do: confirm the suggested item or decline it."},
	},
	"R036.basis": {
		i18n.RU: text{"{name}: базовая KV/PV {amount_eur} (Kz {kz})", "Basisabsicherung вычитается полностью, сверх Höchstbetrag. Взносы {paid_eur}, за вычетом не облагаемой налогом доплаты работодателя (LStB Nr. 24) и возвратов."},
		i18n.EN: text{"{name}: basic health/care cover {amount_eur} (Kz {kz})", "Basic cover is deductible in full, beyond the Höchstbetrag. Premiums of {paid_eur}, less the tax-free employer subsidy (LStB line 24) and refunds."},
	},
	"R036.werbungskosten": {
		i18n.RU: text{"{name}: {amount_eur} в Werbungskosten", "Рабочая часть страховки ({paid_eur} за год) — Werbungskosten в Anlage N (Kz {kz}), а не Vorsorgeaufwand."},
		i18n.EN: text{"{name}: {amount_eur} as Werbungskosten", "The work part of this insurance ({paid_eur} in the year) is a Werbungskosten item in Anlage N (Kz {kz}), not Vorsorgeaufwand."},
	},
	"R037.absorbed": {
		i18n.RU: text{"Лимит {cap_eur} уже закрыт базовой KV/PV", "Höchstbetrag {cap_eur} исчерпан базовой KV/PV {basis_eur}, поэтому прочие Vorsorgeaufwendungen ({other_eur}) налог не уменьшают: Arbeitslosenversicherung из Lohnsteuerbescheinigung {av_eur} (Kz 370/470), Zusatz-KV/PV {zusatz_eur}, подтверждённые Haftpflicht, Unfall, BU, Risiko-LV {policies_eur} (Kz 501–504). Не подтверждено и в расчёт не вошло: {pending_eur}. Указывать их можно, эффект 0 €."},
		i18n.EN: text{"The {cap_eur} cap is already used by basic health insurance", "The Höchstbetrag of {cap_eur} is used up by basic health and care insurance ({basis_eur}), so the other Vorsorgeaufwendungen ({other_eur}) do not lower the tax: unemployment insurance from the Lohnsteuerbescheinigung {av_eur} (Kz 370/470), supplementary health and care cover {zusatz_eur}, confirmed liability, accident, disability and term life policies {policies_eur} (Kz 501–504). Not confirmed and not counted: {pending_eur}. They can be entered with an effect of €0."},
	},
	"R037.headroom": {
		i18n.RU: text{"Höchstbetrag: свободно {headroom_eur}", "Базовая KV/PV {basis_eur} из лимита {cap_eur}. Прочие Vorsorgeaufwendungen (сейчас {other_eur}: Arbeitslosenversicherung из Lohnsteuerbescheinigung {av_eur}, Zusatz-KV/PV {zusatz_eur}, подтверждённые страховки {policies_eur}) уменьшают налог в пределах {headroom_eur}. Не подтверждено и в расчёт не вошло: {pending_eur}."},
		i18n.EN: text{"Höchstbetrag: {headroom_eur} left", "Basic health and care cover of {basis_eur} against a {cap_eur} cap. Other Vorsorgeaufwendungen (now {other_eur}: unemployment insurance from the Lohnsteuerbescheinigung {av_eur}, supplementary health and care cover {zusatz_eur}, confirmed policies {policies_eur}) lower the tax up to {headroom_eur}. Not confirmed and not counted: {pending_eur}."},
	},
	"R038.unknown_type": {
		i18n.RU: text{"{insurer}: какая это страховка?", "Тип страховки «{name}» неизвестен, поэтому она не учтена. Выберите тип во вкладке «Страховки»."},
		i18n.EN: text{"{insurer}: what kind of insurance is this?", "The type of “{name}” is unknown, so it is not counted. Pick the type on the Insurances tab."},
	},
	"R038.kfz_split": {
		i18n.RU: text{"{name}: укажите долю Haftpflicht", "Вычитается только Kfz-Haftpflicht, не Kasko. Возьмите долю из счёта страховщика; оценка 60 % ({estimate_eur}) не учитывается, пока доля не указана."},
		i18n.EN: text{"{name}: enter the Haftpflicht share", "Only the car liability part is deductible, not the Kasko. Take the share from the insurer's invoice; the 60 % estimate ({estimate_eur}) does not count until the share is set."},
	},
	"R038.rechtsschutz_split": {
		i18n.RU: text{"{name}: укажите долю Arbeitsrecht", "Только доля Arbeitsrechtsschutz — Werbungskosten; частная часть не вычитается. Доля обычно указана в счёте страховщика."},
		i18n.EN: text{"{name}: enter the Arbeitsrecht share", "Only the employment-law share is a Werbungskosten item; the private part is not deductible. The insurer's invoice usually states the share."},
	},
	"R038.pkv_basis": {
		i18n.RU: text{"{name}: нужна Beitragsbescheinigung", "Вычитается только Basisabsicherung, не весь взнос. Приложите Beitragsbescheinigung страховщика или укажите долю базового покрытия."},
		i18n.EN: text{"{name}: the Beitragsbescheinigung is needed", "Only the basic cover is deductible, not the whole premium. Attach the insurer's Beitragsbescheinigung or enter the basic-cover share."},
	},
	"R038.contract_start": {
		i18n.RU: text{"{name}: когда начался договор?", "Kapital- и Rentenversicherung вычитаются только при начале договора и первом взносе до 01.01.2005. Укажите дату начала."},
		i18n.EN: text{"{name}: when did the contract start?", "Capital and pension policies count only when the contract and the first premium are before 1 Jan 2005. Enter the start date."},
	},
	"R038.gkv_voluntary": {
		i18n.RU: text{"{insurer}: KV не в Lohnsteuerbescheinigung", "Взносы в Krankenkasse ({paid_eur}) не видны в данных о зарплате. Если вы платите добровольно сами, выберите тип «добровольная GKV» — тогда они вычитаются как Basis."},
		i18n.EN: text{"{insurer}: KV is not on the Lohnsteuerbescheinigung", "The Krankenkasse premiums ({paid_eur}) do not appear in the wage data. If you pay voluntarily yourself, pick the type “voluntary GKV” so they count as Basis."},
	},
	"R038.policyholder": {
		i18n.RU: text{"{name}: кто Versicherungsnehmer?", "Строка заполняется на человека: укажите, кто застрахован и платит."},
		i18n.EN: text{"{name}: who is the Versicherungsnehmer?", "This line is per person: pick who holds and pays the policy."},
	},
	"R039.gkv_marked": {
		i18n.RU: text{"{name}: GKV уже в Lohnsteuerbescheinigung", "Подписка отмечена как Vorsorge, но взносы в gesetzliche Krankenkasse передаёт работодатель. Снимите отметку, иначе взносы будут учтены дважды."},
		i18n.EN: text{"{name}: statutory health insurance is on the LStB already", "The subscription is marked as Vorsorge, but the employer reports statutory health premiums. Remove the mark, or they count twice."},
	},
	"R039.marked_not_deductible": {
		i18n.RU: text{"{name}: эта страховка не вычитается", "Подписка отмечена как Vorsorge, но такой тип (Hausrat, Geräte, Reiserücktritt …) налог не уменьшает. Позиция не создана."},
		i18n.EN: text{"{name}: this insurance is not deductible", "The subscription is marked as Vorsorge, but this type (Hausrat, devices, travel cancellation …) does not lower the tax. No item was made."},
	},
	"R039.not_deductible": {
		i18n.RU: text{"Позиция «{item}» не вычитается", "Подтверждённая позиция на {amount_eur} относится к страховке {name}, которая не уменьшает налог. Отклоните её."},
		i18n.EN: text{"The item “{item}” is not deductible", "The confirmed item of {amount_eur} belongs to {name}, which does not lower the tax. Reject it."},
	},
	"R039.subsidy_missing": {
		i18n.RU: text{"{person}: нет доплаты работодателя к KV (LStB Nr. 24)", "В Lohnsteuerbescheinigung не найдены строки 24a–c, хотя KV/PV платится напрямую (PKV или добровольная GKV). Пока принято, что работодатель доплачивает половину ({estimate_eur}), — Basis не завышена. Загрузите Bescheinigung заново или проверьте строку 24."},
		i18n.EN: text{"{person}: no employer KV subsidy (LStB line 24)", "The Lohnsteuerbescheinigung shows no lines 24a–c although KV/PV is paid directly (PKV or voluntary GKV). For now the employer is assumed to pay half ({estimate_eur}), so the Basis is not overstated. Upload the certificate again or check line 24."},
	},
	"R039.private_bookings": {
		i18n.RU: text{"{name}: списания с личного счёта не учтены ({count})", "Страховка видна супругу, а списания ({count}, {paid_eur}) идут с вашего личного счёта, поэтому они только подтверждают оплату. Сделайте страховку личной, чтобы учесть их, или платите с общего счёта."},
		i18n.EN: text{"{name}: {count} debits from a private account not counted", "The policy is shared with your spouse, but {count} debits ({paid_eur}) come from your private account, so they only prove payment. Make the policy private to count them, or pay it from a shared account."},
	},
	"R039.mismatch": {
		i18n.RU: text{"{name}: Bescheinigung {certified_eur} ≠ списания {paid_eur}", "Сумма из Beitragsbescheinigung отличается от банковских списаний больше чем на 5 %. Используется Bescheinigung; проверьте пропущенные или чужие списания."},
		i18n.EN: text{"{name}: certificate {certified_eur} ≠ bookings {paid_eur}", "The Beitragsbescheinigung differs from the bank bookings by more than 5 %. The certificate is used; check for missing or unrelated bookings."},
	},
	"R039.dismissed_bookings": {
		i18n.RU: text{"{name}: скрыта, но есть списания {paid_eur}", "Страховка скрыта, хотя в этом году по ней были платежи. Если она вычитается, верните её."},
		i18n.EN: text{"{name}: dismissed but paid {paid_eur}", "The insurance is dismissed although it was paid this year. If it is deductible, restore it."},
	},
	"R020.over": {
		i18n.RU: text{"Freistellungsaufträge выше лимита", "Сумма Freistellungsaufträge {used_eur} больше Sparer-Pauschbetrag {limit_eur}. Уменьшите поручения у банков."},
		i18n.EN: text{"Freistellungsaufträge above the limit", "The Freistellungsaufträge add up to {used_eur}, more than the {limit_eur} Sparer-Pauschbetrag. Reduce the orders at the banks."},
	},
	"R020.unused": {
		i18n.RU: text{"{person}: Sparer-Pauschbetrag не использован", "Остаток {left_eur}, хотя налог удержан ({brokers}). Заявите доход в Anlage KAP — удержанное вернётся. На будущее перераспределите Freistellungsauftrag туда, где доход."},
		i18n.EN: text{"{person}: Sparer-Pauschbetrag unused", "{left_eur} unused while tax was withheld ({brokers}). Declare the income in Anlage KAP to get it back, and move the Freistellungsauftrag to where the income is."},
	},
	"R021": {
		i18n.RU: text{"{person}: Verlustbescheinigung у {loss_broker} до {deadline}", "Убыток по акциям {loss_eur} застрял у {loss_broker}. Запросите Verlustbescheinigung до {deadline}, чтобы зачесть его против прибыли у {gain_broker} в Anlage KAP."},
		i18n.EN: text{"{person}: Verlustbescheinigung from {loss_broker} by {deadline}", "A share loss of {loss_eur} sits at {loss_broker}. Request a Verlustbescheinigung by {deadline} to offset it against gains at {gain_broker} in Anlage KAP."},
	},
	"R021.late": {
		i18n.RU: text{"{person}: убыток у {loss_broker} перенесётся", "Срок {deadline} прошёл: убыток {loss_eur} остаётся у {loss_broker} и переносится на следующий год там же."},
		i18n.EN: text{"{person}: loss at {loss_broker} carries forward", "The {deadline} deadline has passed: the {loss_eur} loss stays at {loss_broker} and carries forward there."},
	},
	"R023": {
		i18n.RU: text{"{person}: иностранный брокер {broker}", "Налог не удерживался: доход {income_eur} и фонды {fund_eur} нужно заявить в Anlage KAP / KAP-INV (Vorabpauschale, Teilfreistellung)."},
		i18n.EN: text{"{person}: foreign broker {broker}", "No tax was withheld: income of {income_eur} and fund income of {fund_eur} go to Anlage KAP / KAP-INV (Vorabpauschale, Teilfreistellung)."},
	},
	"R024": {
		i18n.RU: text{"Günstigerprüfung выгодна", "Предельная ставка {rate} % ниже 25 %: отметьте Günstigerprüfung в Anlage KAP."},
		i18n.EN: text{"Günstigerprüfung pays off", "The marginal rate of {rate} % is below 25 %: tick Günstigerprüfung in Anlage KAP."},
	},
	"R030": {
		i18n.RU: text{"{person}: свободный лимит Rürup {room_eur}", "Höchstbetrag Altersvorsorge {cap_eur} минус взносы в GRV за год (доля работника и работодателя, {grv_eur}; ещё не прошедшие месяцы оценены по расчётным листкам до BBG RV) и Rürup — уже учтённый вместе с платежами постоянного поручения до 31.12.: осталось {room_eur}. Эффект — экономия налога на каждую 1 000 € взноса в Basisrente; весь лимит даёт около {full_effect_eur}. Что сделать: взнос должен быть списан со счёта до 31.12. (§11 Abs. 2 EStG)."},
		i18n.EN: text{"{person}: {room_eur} of Rürup room left", "The Altersvorsorge cap of {cap_eur} minus the year's GRV contributions (employee and employer share, {grv_eur}; months still to come estimated from the payslips up to the BBG RV) and Rürup already counted, with a standing order's payments still due by 31 Dec, leaves {room_eur}. The effect is the tax saved per €1,000 paid into a Basisrente; the whole room saves about {full_effect_eur}. What to do: the payment must leave the account by 31 Dec (§11 Abs. 2 EStG)."},
	},
	"R032": {
		i18n.RU: text{"Spende: {payee}", "Пожертвование {amount_eur} найдено в «Покупках». Подтвердите позицию для Anlage Sonderausgaben."},
		i18n.EN: text{"Donation: {payee}", "A donation of {amount_eur} was found in Purchases. Confirm the item for Anlage Sonderausgaben."},
	},
	"R032.needs_receipt": {
		i18n.RU: text{"Нужна Zuwendungsbestätigung: {payee}", "Пожертвование {amount_eur} больше 300 € — выписки недостаточно, приложите Zuwendungsbestätigung."},
		i18n.EN: text{"Zuwendungsbestätigung needed: {payee}", "The {amount_eur} donation is above €300 — a bank statement is not enough; attach the Zuwendungsbestätigung."},
	},
	"R025.missing_cost": {
		i18n.RU: text{"{person}: Anschaffungskosten fehlen — {isin}", "У {broker} проданы бумаги {isin} без известной цены покупки (например, после переноса депо). Прибыль или убыток не учтены — укажите стоимость покупки в «Инвестициях»."},
		i18n.EN: text{"{person}: Anschaffungskosten fehlen — {isin}", "Units of {isin} at {broker} were sold without a known purchase price (e.g. after a depot transfer). No gain or loss was counted; enter the acquisition cost in Investments."},
	},
	"R025.incomplete_cost": {
		i18n.RU: text{"{person}: неполные Anschaffungskosten — {isin}", "У {broker} для {isin} известна только часть стоимости покупки. Результат продажи может быть неверным — дополните лоты в «Инвестициях»."},
		i18n.EN: text{"{person}: incomplete Anschaffungskosten — {isin}", "Only part of the acquisition cost of {isin} at {broker} is known. The sale result may be wrong; complete the lots in Investments."},
	},
	"R025.altbestand": {
		i18n.RU: text{"{person}: Altbestand {isin} — прибыль не облагается", "У {broker} проданы акции {isin}, купленные до 2009 года: прибыль не облагается (§52 Abs. 28 EStG) и не учтена. Проверьте даты покупки в «Инвестициях»."},
		i18n.EN: text{"{person}: Altbestand {isin}, gain not taxable", "Shares of {isin} at {broker} bought before 2009 were sold: the gain is not taxable (§52 Abs. 28 EStG) and was left out. Check the purchase dates in Investments."},
	},
	"R025.fund_pre2018": {
		i18n.RU: text{"{person}: фонд {isin} куплен до 2018 года", "У {broker} проданы доли фонда {isin}, купленные до 2018: результат по §56 InvStG нужно посчитать вручную, он не учтён. Подробности — в «Инвестициях»."},
		i18n.EN: text{"{person}: fund {isin} bought before 2018", "Units of {isin} at {broker} bought before 2018 were sold: the result under §56 InvStG must be computed by hand and was left out. Details in Investments."},
	},
	"R025.lots_reduced": {
		i18n.RU: text{"{person}: лоты {isin} уменьшены", "Бумаги {isin} ушли из депо {broker} без продажи и забрали введённые вами лоты. Проверьте в «Инвестициях»."},
		i18n.EN: text{"{person}: lots of {isin} reduced", "Units of {isin} left the {broker} depot without a sale and took lots you had entered. Check in Investments."},
	},
	"R025.oversold": {
		i18n.RU: text{"{person}: продано больше, чем было — {isin}", "По {isin} у {broker} продаж больше, чем покупок в данных. Импортируйте недостающие операции в «Инвестициях», иначе результат неверен."},
		i18n.EN: text{"{person}: more sold than held — {isin}", "{broker} shows more units of {isin} sold than bought in the data. Import the missing transactions in Investments, otherwise the result is wrong."},
	},
	"R025.missing_price": {
		i18n.RU: text{"{person}: нет цен для Vorabpauschale — {isin}", "Для фонда {isin} у {broker} нет цен на начало или конец года: Vorabpauschale не посчитана. Добавьте цены в «Инвестициях»."},
		i18n.EN: text{"{person}: no prices for the Vorabpauschale — {isin}", "Fund {isin} at {broker} has no start or end-of-year price: the Vorabpauschale was not computed. Add the prices in Investments."},
	},
	"R025.unclassified_fund": {
		i18n.RU: text{"{person}: тип фонда {isin} неизвестен", "Для {isin} у {broker} не задан тип фонда — Teilfreistellung не применена. Укажите тип в «Инвестициях»."},
		i18n.EN: text{"{person}: fund type of {isin} unknown", "{isin} at {broker} has no fund type, so no Teilfreistellung was applied. Set the type in Investments."},
	},
	"R025.corporate_action": {
		i18n.RU: text{"{person}: корпоративное действие {isin}", "По {isin} у {broker} есть корпоративное действие, которое нужно проверить вручную в «Инвестициях»."},
		i18n.EN: text{"{person}: corporate action on {isin}", "{isin} at {broker} has a corporate action that needs a manual review in Investments."},
	},
	"R025.fx_missing": {
		i18n.RU: text{"{person}: нет курса валют — {broker}", "Для части операций у {broker} нет курса к евро — суммы неполные. Проверьте в «Инвестициях»."},
		i18n.EN: text{"{person}: exchange rate missing — {broker}", "Some transactions at {broker} have no EUR rate, so the totals are incomplete. Check in Investments."},
	},
	"R025.wht_reclaim": {
		i18n.RU: text{"{person}: вернуть Quellensteuer — {isin}", "С дивидендов {isin} у {broker} удержано больше иностранного налога, чем позволяет DBA. Излишек в Германии не зачитывается — его возвращают через налоговую страны источника. Сумма — в «Инвестициях»."},
		i18n.EN: text{"{person}: reclaim Quellensteuer — {isin}", "More foreign tax was withheld on {isin} dividends at {broker} than the treaty allows. The excess is not creditable in Germany; reclaim it from the source country. The amount is in Investments."},
	},
	"R025.vp_mismatch": {
		i18n.RU: text{"{person}: Vorabpauschale {isin} за {year} не сходится", "{broker} начислил Vorabpauschale по {isin} не так, как получается по пересчёту. Проверьте Jahressteuerbescheinigung и при ошибке исправьте в Anlage KAP. Подробности — в «Инвестициях»."},
		i18n.EN: text{"{person}: Vorabpauschale {isin} for {year} differs", "{broker} booked a Vorabpauschale for {isin} that differs from the recomputation. Check the Jahressteuerbescheinigung and correct it in Anlage KAP if wrong. Details in Investments."},
	},
	"R025.vp_not_reported": {
		i18n.RU: text{"{person}: нет Vorabpauschale {isin} за {year}", "{broker} не начислил Vorabpauschale по {isin}, хотя по пересчёту она есть. Её нужно заявить в Anlage KAP (или выяснить у брокера). Подробности — в «Инвестициях»."},
		i18n.EN: text{"{person}: no Vorabpauschale {isin} for {year}", "{broker} booked no Vorabpauschale for {isin}, yet the recomputation has one. Declare it in Anlage KAP (or ask the broker). Details in Investments."},
	},
	"R025.verlustbescheinigung": {
		i18n.RU: text{"{person}: Verlustbescheinigung у {broker} до {deadline}", "Убыток застрял у {broker}. Запросите Verlustbescheinigung до {deadline}, чтобы зачесть его в Anlage KAP. Подробности — в «Инвестициях»."},
		i18n.EN: text{"{person}: Verlustbescheinigung from {broker} by {deadline}", "A loss is stuck at {broker}. Request a Verlustbescheinigung by {deadline} to offset it in Anlage KAP. Details in Investments."},
	},
	"R025.fsa_over_allowance": {
		i18n.RU: text{"{person}: Freistellungsaufträge выше лимита", "Поручения Freistellungsauftrag у брокеров в сумме больше Sparer-Pauschbetrag. Уменьшите их — распределение видно в «Инвестициях»."},
		i18n.EN: text{"{person}: Freistellungsaufträge above the limit", "The Freistellungsaufträge at the brokers add up to more than the Sparer-Pauschbetrag. Reduce them; the split is shown in Investments."},
	},
	"R025.other": {
		i18n.RU: text{"{person}: данные {broker} неполные", "Модуль инвестиций сообщает: {code}. Проверьте в «Инвестициях»."},
		i18n.EN: text{"{person}: {broker} data incomplete", "Investments reports: {code}. Check in Investments."},
	},
	"R035": {
		i18n.RU: text{"{person}: bAV не используется", "Entgeltumwandlung до {cap_eur} в год без налога. Эффект — экономия подоходного налога на 1 000 € (плюс взносы в соцстрах)."},
		i18n.EN: text{"{person}: no bAV conversion", "Up to {cap_eur} a year can be converted tax-free. The effect is the income tax saved per €1,000 (social security comes on top)."},
	},
	"R040.cash": {
		i18n.RU: text{"§35a: оплата наличными — {payee}", "{amount_eur} оплачено наличными: §35a требует безналичной оплаты на счёт исполнителя, позиция не учитывается."},
		i18n.EN: text{"§35a: paid in cash — {payee}", "{amount_eur} was paid in cash: §35a requires a non-cash payment to the provider's account, so it does not count."},
	},
	"R040.needs_check": {
		i18n.RU: text{"§35a: проверьте оплату — {payee}", "{amount_eur} оплачено через Klarna/PayPal или без подтверждения платежа. §35a требует счёт и оплату на счёт исполнителя — приложите выписку; автоматически не принимается."},
		i18n.EN: text{"§35a: check the payment — {payee}", "{amount_eur} was paid through Klarna/PayPal or without proof of payment. §35a needs an invoice and a payment to the provider's account; attach the statement. Never accepted automatically."},
	},
	"R040.suggest": {
		i18n.RU: text{"§35a: {payee}", "Платёж {amount_eur} похож на haushaltsnahe Dienstleistung или Handwerkerleistung. Подтвердите и укажите долю работы из счёта."},
		i18n.EN: text{"§35a: {payee}", "The {amount_eur} payment looks like a household service or craftsman's work. Confirm it and enter the labour share from the invoice."},
	},
	"R040.no_invoice": {
		i18n.RU: text{"§35a без счёта: {item}", "Платёж есть, счёта нет. Приложите счёт с отдельно указанной стоимостью работ."},
		i18n.EN: text{"§35a without invoice: {item}", "There is a payment but no invoice. Attach an invoice that shows the labour cost separately."},
	},
	"R040.no_payment": {
		i18n.RU: text{"§35a без платежа: {item}", "Счёт есть, банковского платежа нет — без безналичной оплаты позиция не учитывается."},
		i18n.EN: text{"§35a without payment: {item}", "There is an invoice but no bank payment — without a non-cash payment the item does not count."},
	},
	"R040.no_evidence": {
		i18n.RU: text{"§35a без доказательств: {item}", "Нужны счёт и безналичный платёж исполнителю."},
		i18n.EN: text{"§35a without evidence: {item}", "An invoice and a non-cash payment to the provider are required."},
	},
	"R041": {
		i18n.RU: text{"Укажите долю работы: {item}", "Учитывается только стоимость работ (без материалов) из счёта на {amount_eur}. Эффект — максимум, если всё было работой."},
		i18n.EN: text{"Enter the labour share: {item}", "Only the labour cost (no materials) of the {amount_eur} invoice counts. The effect is the maximum if all of it were labour."},
	},
	"R042": {
		i18n.RU: text{"Nebenkostenabrechnung: {title}", "В расчёте коммунальных есть §35a-суммы (Hausmeister, Treppenreinigung, Winterdienst…). Квартиросъёмщик может их заявить. Добавьте позицию со ссылкой на документ."},
		i18n.EN: text{"Service-charge statement: {title}", "The statement contains §35a amounts (caretaker, cleaning, winter service…). Tenants can claim them. Add an item linked to the document."},
	},
	"R043": {
		i18n.RU: text{"§35a лимит превышен: {category}", "Сверх лимита {cap_eur} осталось {over_eur} расходов — перенесите оплату следующих работ на январь."},
		i18n.EN: text{"§35a cap exceeded: {category}", "{over_eur} of costs exceed the {cap_eur} cap — move payment for further work to January."},
	},
	"R070.joint": {
		i18n.RU: text{"Совместная оценка выгоднее", "Zusammenveranlagung: {joint_eur}, раздельная: {separate_eur} — разница {diff_eur}."},
		i18n.EN: text{"Joint assessment is cheaper", "Zusammenveranlagung: {joint_eur}, separate: {separate_eur} — a difference of {diff_eur}."},
	},
	"R070.separate": {
		i18n.RU: text{"Раздельная оценка выгоднее", "Einzelveranlagung: {separate_eur}, совместная: {joint_eur} — разница {diff_eur}. Проверьте Progressionsvorbehalt и разовые выплаты."},
		i18n.EN: text{"Separate assessment is cheaper", "Einzelveranlagung: {separate_eur}, joint: {joint_eur} — a difference of {diff_eur}. Check Progressionsvorbehalt and one-off payments."},
	},
	"R071.iii_v": {
		i18n.RU: text{"Steuerklassen III/V", "Годовой налог от класса не зависит, меняется только помесячный нетто. III/V обязывает подавать декларацию. Перед Elterngeld класс III нужен за 7 месяцев до Mutterschutz."},
		i18n.EN: text{"Tax classes III/V", "The annual tax does not depend on the class, only the monthly net does. III/V makes filing mandatory. Before Elterngeld, class III must be set 7 months before maternity leave."},
	},
	"R071.iii_v_backpay": {
		i18n.RU: text{"Steuerklassen III/V: ожидается доплата {backpay_eur}", "При III/V удержано меньше годового налога. Отложите сумму или перейдите на IV/IV с Faktor."},
		i18n.EN: text{"Tax classes III/V: back-payment of {backpay_eur} expected", "With III/V less than the annual tax was withheld. Set the amount aside or switch to IV/IV with Faktor."},
	},
	"R071.iv_iv_uneven": {
		i18n.RU: text{"IV/IV при неравных доходах ({share} %)", "Годовой налог тот же, но с Faktorverfahren или III/V помесячный нетто выше; возврат придёт позже меньше. Только cash-flow."},
		i18n.EN: text{"IV/IV with uneven incomes ({share} %)", "The annual tax stays the same, but the Faktorverfahren or III/V raise the monthly net; the later refund shrinks. Cash flow only."},
	},
}

// RenderFinding returns a finding's title and detail in loc.
func RenderFinding(f Finding, loc Locale) (title, detail string) {
	key := f.RuleID
	if f.Variant != "" {
		key += "." + f.Variant
	}
	t, ok := findingTexts[key]
	if !ok {
		return f.RuleID, ""
	}
	localized()
	tx := t.Pick(i18n.Locale(loc))
	return fill(tx.Title, f.Params, loc), fill(tx.Detail, f.Params, loc)
}

// phrase is one localized sentence part a finding names by key instead of carrying the words.
type phrase = i18n.Text

// paramPhrases are params whose value picks a localized phrase (it may hold other {placeholders},
// filled after it). A phrase param a stored finding lacks (texts newer than its evaluation) takes
// the "" entry when there is one.
var paramPhrases = map[string]map[string]phrase{}

func fill(s string, params map[string]string, loc Locale) string {
	localized()
	for k, opts := range paramPhrases {
		if !strings.Contains(s, "{"+k+"}") {
			continue
		}
		ph, ok := opts[params[k]]
		if !ok {
			continue
		}
		w := ph.Pick(i18n.Locale(loc))
		s = strings.ReplaceAll(s, "{"+k+"}", w)
	}
	for k, v := range params {
		s = strings.ReplaceAll(s, "{"+k+"}", formatParam(k, v, loc))
	}
	return s
}

func formatParam(k, v string, loc Locale) string {
	switch {
	case strings.HasSuffix(k, "_eur"):
		d, err := decimal.NewFromString(v)
		if err != nil {
			return v
		}
		return FormatEUR(d, loc)
	case k == "deadline" || k == "date":
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return v
		}
		return FormatDate(t, loc)
	case k == "category":
		return CategoryLabel(Category(v))
	}
	return v
}

// FormatEUR formats money for loc: "1 234,50 €" (ru), "1.234,50 €" (de) or "€1,234.50" (en).
func FormatEUR(d decimal.Decimal, loc Locale) string {
	neg := d.IsNegative()
	s := d.Abs().StringFixed(2)
	intPart, frac, _ := strings.Cut(s, ".")
	sep, dot := ",", "."
	switch loc {
	case LocaleRU:
		sep, dot = "\u00a0", ","
	case LocaleDE:
		sep, dot = ".", ","
	}
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(r)
	}
	out := b.String() + dot + frac
	if loc == LocaleRU || loc == LocaleDE {
		out += "\u00a0€"
	} else {
		out = "€" + out
	}
	if neg {
		out = "−" + out
	}
	return out
}

// FormatDate formats a date for loc.
func FormatDate(t time.Time, loc Locale) string {
	if loc != LocaleRU && loc != LocaleDE {
		return t.Format("2 Jan 2006")
	}
	return t.Format("02.01.2006")
}

// CategoryLabel is the German name of an item category (tax terms stay German, §9.8).
func CategoryLabel(c Category) string {
	switch c {
	case CatArbeitsmittel:
		return "Arbeitsmittel"
	case CatFortbildung:
		return "Fortbildungskosten"
	case CatGewerkschaft:
		return "Gewerkschaftsbeiträge"
	case CatWKOther:
		return "Weitere Werbungskosten"
	case CatSpende:
		return "Spenden"
	case CatRuerup:
		return "Basisrente (Rürup)"
	case CatVersicherung:
		return "Weitere sonstige Vorsorgeaufwendungen"
	case CatPKVBasis:
		return "Private Krankenversicherung (Basisabsicherung)"
	case CatPPVBasis:
		return "Private Pflege-Pflichtversicherung"
	case CatGKVBasisSelf:
		return "Gesetzliche KV/PV (nicht in der LStB)"
	case CatKVRefund:
		return "Beitragsrückerstattungen KV/PV"
	case CatKVZusatz:
		return "Wahl- und Zusatzleistungen KV"
	case CatPflegeZusatz:
		return "Pflegezusatzversicherung"
	case CatBU:
		return "Berufsunfähigkeitsversicherung"
	case CatKapitalLVAlt:
		return "Kapitallebensversicherung (vor 2005)"
	case CatRenteAlt:
		return "Rentenversicherung ohne Kapitalwahlrecht (vor 2005)"
	case CatHaushaltsnah:
		return "Haushaltsnahe Dienstleistungen"
	case CatHandwerker:
		return "Handwerkerleistungen"
	case CatMinijob:
		return "Minijob im Haushalt"
	case CatUnterhalt:
		return "Unterhalt (§33a Abs. 1)"
	case CatKrankheit:
		return "Krankheitskosten"
	case CatPflege:
		return "Pflege-Pauschbetrag"
	}
	return string(c)
}

// Form returns the Anlage an item category belongs to.
func (c Category) Form() Form {
	switch {
	case c.Is35a():
		return FormHaushaltsnah
	case c == CatSpende:
		return FormSonder
	case c.IsVorsorge():
		return FormVorsorge
	case c == CatUnterhalt:
		return FormUnterhalt
	case c.IsAGB():
		return FormAGB
	}
	return FormN
}
