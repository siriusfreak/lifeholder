package tax

import (
	"maps"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts of the medical track (R090–R094), merged into findingTexts. Each detail ends with
// what to do («Что сделать» / «What to do»).
var medicalTexts = map[string]texts{
	"R090.below": {
		i18n.RU: text{"Krankheitskosten {year}: до порога не хватает {gap_eur}",
			"Подтверждено {costs_eur}, ещё на проверке {pending_eur}. Zumutbare Belastung {zumutbar_eur} — ступенчато {rates} % от Gesamtbetrag der Einkünfte {gde_eur} (§33 Abs. 3 EStG, BFH VI R 75/14). Пока расходы ниже порога, они не уменьшают налог. Что сделать: соберите все счета врачей, аптек (с рецептом), стоматолога и оптики за год и подтвердите строки; если дорогое лечение (зубы, очки, импланты) можно перенести, оплатите его в том году, где уже есть расходы."},
		i18n.EN: text{"Krankheitskosten {year}: {gap_eur} short of the threshold",
			"Confirmed {costs_eur}, {pending_eur} still to review. The zumutbare Belastung is {zumutbar_eur} — stepwise {rates} % of the Gesamtbetrag der Einkünfte {gde_eur} (§33 Abs. 3 EStG, BFH VI R 75/14). Below it the costs do not reduce the tax. What to do: collect every doctor, pharmacy (with prescription), dentist and optician invoice of the year and confirm the lines; if expensive treatment (teeth, glasses, implants) can move, pay it in the year that already has costs."},
	},
	"R090.above": {
		i18n.RU: text{"Krankheitskosten {year}: вычет {deductible_eur} сверх порога",
			"Подтверждено {costs_eur} (с учётом возмещений), zumutbare Belastung {zumutbar_eur} ({rates} % ступенчато от {gde_eur}); к вычету идёт {deductible_eur}. Ещё на проверке {pending_eur}. Что сделать: внесите сумму в Anlage Außergewöhnliche Belastungen (порог ФА вычтет сам), сохраните счета и рецепты (§64 EStDV); если декларация совместная — перенесите итог в общую декларацию."},
		i18n.EN: text{"Krankheitskosten {year}: {deductible_eur} above the threshold",
			"Confirmed {costs_eur} (net of reimbursements), zumutbare Belastung {zumutbar_eur} ({rates} % stepwise of {gde_eur}); {deductible_eur} is deductible. Still to review: {pending_eur}. What to do: enter the amount in the Anlage Außergewöhnliche Belastungen (the Finanzamt subtracts the threshold), keep invoices and prescriptions (§64 EStDV); for a joint return move the total into it."},
	},
	"R090.above_if_accepted": {
		i18n.RU: text{"Krankheitskosten {year}: с непроверенными строками порог будет превышен",
			"Подтверждено {costs_eur}, на проверке {pending_eur}; вместе это выше zumutbare Belastung {zumutbar_eur} ({rates} % ступенчато от {gde_eur}). Эффект — оценка, если подтвердить все строки. Что сделать: проверьте предложенные строки (Krankheitskosten) и подтвердите те, что действительно лечение; лекарства — только по рецепту."},
		i18n.EN: text{"Krankheitskosten {year}: the pending lines would cross the threshold",
			"Confirmed {costs_eur}, {pending_eur} pending; together above the zumutbare Belastung {zumutbar_eur} ({rates} % stepwise of {gde_eur}). The effect assumes every line is confirmed. What to do: review the suggested Krankheitskosten lines and confirm those that are treatment; medicine only with a prescription."},
	},
	"R090.bunch": {
		i18n.RU: text{"Перенесите дорогое лечение в один год",
			"В {year} до порога не хватает {gap_eur}, а в {prev_year} лечение стоило {prev_eur}. Если бы эти расходы пришлись на один год, вычет дал бы около эффекта. Порог {zumutbar_eur} действует каждый год заново. Что сделать: планируйте дорогие процедуры (зубы, очки, имплантаты, курс терапии) так, чтобы оплаты попали в один календарный год — например, оплатить до 31.12 или целиком в следующем году (важна дата оплаты, §11 EStG)."},
		i18n.EN: text{"Bundle expensive treatment into one year",
			"{year} is {gap_eur} below the threshold, while treatment in {prev_year} cost {prev_eur}. In one year together they would have saved about the effect. The threshold of {zumutbar_eur} applies every year anew. What to do: plan expensive treatment (teeth, glasses, implants, a course of therapy) so the payments fall into one calendar year — pay before 31 Dec or all in the next year (the payment date counts, §11 EStG)."},
	},
	"R091": {
		i18n.RU: text{"Возмещения страховой: {n} на {amount_eur}",
			"От больничной кассы / PKV / Beihilfe пришли возмещения на {amount_eur}. Они уменьшают Krankheitskosten (H 33.1–33.4 EStH «Ersatz von dritter Seite»). Что сделать: подтвердите предложенные корректировки — или отклоните, если это не возмещение лечения (Krankengeld, возврат взносов, бонус)."},
		i18n.EN: text{"Insurer reimbursements: {n} for {amount_eur}",
			"Your Krankenkasse / PKV / Beihilfe reimbursed {amount_eur}. It reduces the Krankheitskosten (H 33.1–33.4 EStH «Ersatz von dritter Seite»). What to do: confirm the suggested adjustments — or reject one that reimbursed no treatment (Krankengeld, a contribution refund, a bonus)."},
	},
	"R092.not_shared": {
		i18n.RU: text{"{person}: Krankheitskosten {amount_eur} не в общей декларации",
			"Ваши подтверждённые медицинские расходы видны только вам. Супруг(а) видит декларацию без них. Что сделать: в разделе «Медицина» нажмите «Перенести в общую декларацию» — туда попадёт только итоговая сумма, без счетов и врачей."},
		i18n.EN: text{"{person}: Krankheitskosten {amount_eur} not in the joint return",
			"Your confirmed medical costs are visible to you only; your spouse sees the return without them. What to do: in «Medical» press «Move into the joint return» — only the total goes there, no invoices or doctors."},
	},
	"R092.stale": {
		i18n.RU: text{"{person}: итог в общей декларации устарел",
			"В общей декларации {shared_eur}, а подтверждено сейчас {amount_eur}. Что сделать: в разделе «Медицина» обновите итог (или уберите его)."},
		i18n.EN: text{"{person}: the total in the joint return is out of date",
			"The joint return holds {shared_eur}, confirmed now is {amount_eur}. What to do: update the total in «Medical» (or remove it)."},
	},
	"R093.confirmed": {
		i18n.RU: text{"Pflege-Pauschbetrag {amount_eur}: уход за {name} (PG {pg})",
			"Вы подтвердили уход без оплаты дома (§33b Abs. 6 EStG), ухаживающих: {carers}. Порог zumutbare Belastung не применяется. Что сделать: укажите в Anlage Außergewöhnliche Belastungen имя и Steuer-ID того, за кем ухаживаете; храните Pflegegrad-Bescheid."},
		i18n.EN: text{"Pflege-Pauschbetrag {amount_eur}: caring for {name} (PG {pg})",
			"You confirmed unpaid care at home (§33b Abs. 6 EStG), carers: {carers}. No zumutbare Belastung applies. What to do: enter the cared person's name and Steuer-ID in the Anlage Außergewöhnliche Belastungen; keep the Pflegegrad-Bescheid."},
	},
	"R093.pg1": {
		i18n.RU: text{"Pflegegrad 1: Pflege-Pauschbetrag нет",
			"Для ухода за {name} при Pflegegrad 1 паушальная сумма не положена (с 2021 только PG 2–5 или Merkzeichen H). Что сделать: фактические расходы на уход можно заявить как Krankheitskosten (§33) с чеками."},
		i18n.EN: text{"Pflegegrad 1: no Pflege-Pauschbetrag",
			"Caring for {name} at Pflegegrad 1 gives no lump sum (since 2021 only PG 2–5 or Merkzeichen H). What to do: actual care costs can be claimed as Krankheitskosten (§33) with receipts."},
	},
	"R093.candidate": {
		i18n.RU: text{"Найден документ о Pflegegrad: «{title}»",
			"Если вы лично и без оплаты ухаживаете за этим человеком дома, положен Pflege-Pauschbetrag: PG 2 — {pg2_eur}, PG 3 — {pg3_eur}, PG 4/5 или H — {pg45_eur} (§33b Abs. 6 EStG). Что сделать: подтвердите уход в разделе «Медицина» (Pflegegrad, сколько человек ухаживает) — или скройте подсказку."},
		i18n.EN: text{"A Pflegegrad document was found: «{title}»",
			"If you personally care for this person at home without pay, a Pflege-Pauschbetrag applies: PG 2 — {pg2_eur}, PG 3 — {pg3_eur}, PG 4/5 or H — {pg45_eur} (§33b Abs. 6 EStG). What to do: confirm the care in «Medical» (Pflegegrad, number of carers) — or dismiss the hint."},
	},
	"R094.within": {
		i18n.RU: text{"Бонус больничной кассы {amount_eur} за {programme_year}: на налог не влияет",
			"Бонус по §65a SGB V до {free_eur} на застрахованного в год не считается возвратом взносов (§10 Abs. 2b S. 2 EStG). Что сделать: ничего."},
		i18n.EN: text{"Krankenkasse bonus {amount_eur} for {programme_year}: no tax effect",
			"A §65a SGB V bonus up to {free_eur} per insured person and year is no contribution refund (§10 Abs. 2b S. 2 EStG). What to do: nothing."},
	},
	"R094.excess": {
		i18n.RU: text{"Бонус больничной кассы {amount_eur}: {excess_eur} уменьшают взносы",
			"Сверх {free_eur} бонус считается Beitragserstattung и уменьшает вычет базовых взносов KV (§10 Abs. 2b S. 2, 3 EStG). Что сделать: подтвердите предложенную корректировку; если сможете доказать, что бонус возместил ваши расходы на лечение, отклоните её и приложите подтверждение кассы."},
		i18n.EN: text{"Krankenkasse bonus {amount_eur}: {excess_eur} reduces the contributions",
			"Above {free_eur} the bonus is a Beitragserstattung and reduces the Basis-KV deduction (§10 Abs. 2b S. 2, 3 EStG). What to do: confirm the suggested adjustment; if you can prove the bonus reimbursed treatment you paid, reject it and keep the insurer's confirmation."},
	},
}

func init() { maps.Copy(findingTexts, medicalTexts) }
