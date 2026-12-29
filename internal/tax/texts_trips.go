package tax

import (
	"maps"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Finding texts of the trips register (R100–R104, rules_trips.go), merged into findingTexts. Every
// text ends with what to do. German tax terms stay German in both languages (§9.8).

func init() {
	maps.Copy(findingTexts, tripTexts)
	maps.Copy(workRuleVariants, tripRuleVariants)
}

var tripTexts = map[string]texts{
	"R100.review": {
		i18n.RU: text{"{person}: командировки — до {amount_eur} Werbungskosten",
			"Найдено {trips} поездок ({days} дн.) в календаре и чеках: Verpflegungsmehraufwand {meals_eur} (14 € за день > 8 ч и дни приезда/отъезда, 28 € за полные сутки, за границей — ставки BMF), Fahrt- и Übernachtungskosten {travel_eur} (билеты, отель, 0,30 €/км на своей машине). Что сделать: откройте «Поездки», проверьте даты, страну, предоставленное питание и чеки, отметьте поездки и примите их — суммы попадут в Anlage N (Kz 410, 470–474)."},
		i18n.EN: text{"{person}: business trips — up to {amount_eur} Werbungskosten",
			"{trips} trips ({days} days) found in the calendar and receipts: Verpflegungsmehraufwand {meals_eur} (€14 per day over 8 hours and per day of arrival/departure, €28 per full day, BMF rates abroad), Fahrt- and Übernachtungskosten {travel_eur} (tickets, hotel, €0.30/km by own car). What to do: open Trips, check dates, country, meals provided and receipts, mark the trips and accept them — the amounts go into Anlage N (Kz 410, 470–474)."},
	},
	"R100.private": {
		i18n.RU: text{"{person}: Reisekosten {amount_eur} учтены только у вас",
			"{trips} принятых поездок дают {amount_eur}, но сумма приватная: в общей декларации её нет. Что сделать: в «Поездках» включите «В общую декларацию» — супруг(а) увидит только строки Anlage N и суммы, не поездки и не чеки."},
		i18n.EN: text{"{person}: Reisekosten of {amount_eur} count only in your view",
			"{trips} accepted trips add up to {amount_eur}, but the amount is private and not in the joint return. What to do: in Trips switch on “Joint return” — your spouse sees only the Anlage N lines and amounts, never the trips or receipts."},
	},
	"R101.unknown": {
		i18n.RU: text{"{person}: не указано возмещение работодателя по {trips} поездкам",
			"Что работодатель возместил без налога (§3 Nr. 16 EStG: Reisekostenabrechnung, строка «Reisekosten/Spesen steuerfrei» в расчётном листке), вычитается из Werbungskosten (Anlage N Kz 420 и 490). Первая такая поездка — {date}. Что сделать: в «Поездках» введите возмещённые суммы или отметьте «возмещения не было» — иначе Finanzamt сократит вычет при проверке."},
		i18n.EN: text{"{person}: employer reimbursement missing for {trips} trips",
			"What the employer reimbursed tax-free (§3 Nr. 16 EStG: travel expense claim, the “Reisekosten/Spesen steuerfrei” line of the payslip) reduces the Werbungskosten (Anlage N Kz 420 and 490). The first such trip starts {date}. What to do: enter the reimbursed amounts in Trips, or mark “no reimbursement” — otherwise the Finanzamt cuts the deduction on review."},
	},
	"R101.credits": {
		i18n.RU: text{"{person}: {amount_eur} возмещения найдено на счёте",
			"После {trips} поездок пришли зачисления с «Reisekosten/Spesen» в назначении (или Reisekostenabrechnung в почте). Суммы равны Verpflegungspauschalen этих поездок — они засчитаны как возмещение питания (Kz 490). Что сделать: проверьте разбивку в «Поездках» и подтвердите суммы (или исключите зачисление, если оно не за эту поездку)."},
		i18n.EN: text{"{person}: {amount_eur} reimbursement found on the account",
			"After {trips} trips, credits with “Reisekosten/Spesen” in the text (or an expense statement in mail) arrived. The amounts equal the trips' Verpflegungspauschalen — they count as meal reimbursement (Kz 490). What to do: check the split in Trips and confirm the amounts (or exclude a credit that belongs to another trip)."},
	},
	"R101.credits_assumed": {
		i18n.RU: text{"{person}: {amount_eur} возмещения найдено на счёте — разбивка предположена",
			"После {trips} поездок пришли зачисления с «Reisekosten/Spesen» в назначении (или Reisekostenabrechnung в почте), известна только общая сумма. По {assumed} поездкам разбивка предположена: сначала проезд и отель (Kz 420), остаток — питание (Kz 490); если сумма равна Verpflegungspauschalen, она засчитана как питание. Что сделать: введите в «Поездках» суммы проезда/отеля и питания из Reisekostenabrechnung работодателя (или исключите зачисление, если оно не за эту поездку)."},
		i18n.EN: text{"{person}: {amount_eur} reimbursement found on the account — split assumed",
			"After {trips} trips, credits with “Reisekosten/Spesen” in the text (or an expense statement in mail) arrived; only the total is known. For {assumed} trips the split is assumed: travel and hotel first (Kz 420), the rest meals (Kz 490); a total equal to the Verpflegungspauschalen counts as meals. What to do: enter the travel/hotel and meal amounts of the employer's Reisekostenabrechnung in Trips (or exclude a credit that belongs to another trip)."},
	},
	"R102": {
		i18n.RU: text{"{person}: {days} дн. без Verpflegungspauschale — больше 3 месяцев на одном месте",
			"§9 Abs. 4a Satz 6 EStG: суточные положены только первые три месяца работы на одном месте (от трёх дней в неделю); перерыв от четырёх недель запускает срок заново. С {date} по {places} месту(ам) это {amount_eur}, они не учтены. Что сделать: если между поездками был перерыв ≥ 4 недель или место было другим, исправьте даты или место в «Поездках»."},
		i18n.EN: text{"{person}: {days} days without Verpflegungspauschale — over three months at one place",
			"§9 Abs. 4a Satz 6 EStG: meal allowances apply only for the first three months at the same place (three days a week or more); an interruption of four weeks restarts the period. From {date}, at {places} place(s), {amount_eur} is left out. What to do: if there was a break of four weeks or more, or the place differed, correct the dates or the place in Trips."},
	},
	"R103.review": {
		i18n.RU: text{"{person}: Bewerbungskosten — {count} откликов, {amount_eur}",
			"В вашей почте найдено {count} подтверждений отправленных откликов (и {interviews} приглашений на собеседование); принятые поездки на собеседования — {trips_eur}, они тоже здесь. Расходы на поиск работы — Werbungskosten даже без смены работы; без чеков Finanzamt обычно принимает {rate_eur} за онлайн-отклик (практика, не закон). Находка видна только вам. Что сделать: в «Поездках» → «Bewerbungskosten» проверьте число, добавьте свои расходы (фото, печать, курьер) и поездки на собеседования (как поездку «собеседование»), затем примите. В общую декларацию попадёт только сумма — и только если вы её туда перенесёте, с нейтральной подписью «Weitere Werbungskosten»."},
		i18n.EN: text{"{person}: Bewerbungskosten — {count} applications, {amount_eur}",
			"Your mailbox holds {count} confirmations of applications sent (and {interviews} interview invitations); accepted interview trips add {trips_eur} and belong here too. Job-search costs are Werbungskosten even without a new job; without receipts the Finanzamt commonly accepts {rate_eur} per online application (practice, not statute). Only you see this finding. What to do: in Trips → Bewerbungskosten check the count, add your own costs (photos, printing, postage) and interview trips (as an interview trip), then accept. Only the amount can reach the joint return — and only if you move it there, labelled neutrally “Weitere Werbungskosten”."},
	},
	"R103.private": {
		i18n.RU: text{"{person}: Bewerbungskosten {amount_eur} учтены только у вас",
			"Сумма принята, но приватна: в общей декларации её нет. Что сделать: если хотите, включите «В общую декларацию» — супруг(а) увидит строку «Weitere Werbungskosten» и сумму, без писем и без слова «Bewerbung»."},
		i18n.EN: text{"{person}: Bewerbungskosten of {amount_eur} count only in your view",
			"The amount is accepted but private and not in the joint return. What to do: if you want, switch on “Joint return” — your spouse sees a “Weitere Werbungskosten” line and the amount, no mails and no mention of applications."},
	},
	"R104.review": {
		i18n.RU: text{"{person}: переезд {date} к новой работе — Umzugskosten {amount_eur}",
			"Новая аренда началась рядом с первым месяцем зарплаты у нового работодателя: переезд из-за работы — Werbungskosten (R 9.9 LStR). Pauschale за прочие расходы на переезд (§10 BUKG): 964 € на переезжающего + 643 € на каждого члена семьи, переезжающего вместе (с 1.3.2024, BMF 28.12.2023); для {persons} чел. — {pauschale_eur}; плюс счета перевозчика {removal_eur}. Что сделать: в «Поездках» → «Umzug» подтвердите, что переезд связан с работой (новая работа, дорога короче ≥ 1 ч в день), проверьте дату, число людей и счета, затем примите — сумма пойдёт в Anlage N (Kz 380)."},
		i18n.EN: text{"{person}: move on {date} for a new job — Umzugskosten {amount_eur}",
			"A new rent started close to the first wages from a new employer: a move for work is Werbungskosten (R 9.9 LStR). The Pauschale for other moving costs (§10 BUKG): €964 for the person moving + €643 for each household member moving along (from 1 March 2024, BMF 28.12.2023); for {persons} persons {pauschale_eur}; plus removal invoices {removal_eur}. What to do: in Trips → Move confirm that the move was for work (new job, commute at least an hour a day shorter), check the date, persons and invoices, then accept — the amount goes into Anlage N (Kz 380)."},
	},
	"R104.private": {
		i18n.RU: text{"{person}: Umzugskosten {amount_eur} учтены только у вас",
			"Переезд {date} принят, но сумма приватна: в общей декларации её нет. Что сделать: включите «В общую декларацию», если она должна попасть в совместную декларацию."},
		i18n.EN: text{"{person}: Umzugskosten of {amount_eur} count only in your view",
			"The move on {date} is accepted but the amount is private and not in the joint return. What to do: switch on “Joint return” if it belongs in the joint return."},
	},
}
