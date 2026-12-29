package tax

import "github.com/siriusfreak/lifeholder/sdk/i18n"

// Finding texts of the RSU cost basis check R133 (§9.8: German tax terms stay German). Every text
// ends with what to do («Что сделать» / "What to do").

func init() {
	for k, v := range map[string]texts{
		"R133.basis_mismatch": {
			i18n.RU: text{"{person}: Anschaffungskosten RSU {month} не совпадают со стоимостью при Vest",
				"Лот {name} ({shares} шт., {acquired}, {account}) стоит {lot_ps} за акцию, а по расчётному листку {employer} " +
					"акции {month} обложены по {ref_ps} за акцию (разница {diff} %, допуск {tolerance} %). Anschaffungskosten — это " +
					"стоимость, обложенная как зарплата, вместе со steuerfreie частью §3 Nr. 39 (§20 Abs. 4 EStG): с другой базой " +
					"прибыль при продаже в Anlage KAP посчитана неверно. Что сделать: сверьте Release Confirmation с расчётным листком " +
					"и исправьте стоимость лота в Investments → депо-трансфер (или повторите импорт EquatePlus)."},
			i18n.EN: text{"{person}: RSU {month} cost basis differs from the value at vest",
				"The lot of {name} ({shares} shares, {acquired}, {account}) costs {lot_ps} per share, but the {employer} payslip " +
					"taxed the {month} shares at {ref_ps} per share ({diff} % apart, tolerance {tolerance} %). The Anschaffungskosten " +
					"are the value taxed as wage, the tax-free §3 Nr. 39 part included (§20 Abs. 4 EStG): with another basis the " +
					"gain on a sale is wrong in Anlage KAP. What to do: compare the release confirmation with the payslip and correct " +
					"the lot's cost in Investments → depot transfer (or re-import the EquatePlus history)."},
		},
		"R133.taxable_only": {
			i18n.RU: text{"{person}: в стоимости RSU {month} нет steuerfreie части §3 Nr. 39",
				"Лоты {name} ({shares} шт., {account}) записаны на {lot_eur} — это только облагаемая часть ({taxable_eur}). " +
					"Расчётный листок {employer} показывает Aktienfreibetrag {free_eur} (§3 Nr. 39 EStG): он освобождён от налога на " +
					"зарплату, но входит в Anschaffungskosten, иначе при продаже прибыль завышена примерно на {missing_eur}. " +
					"Что сделать: поставьте стоимость лотов равной полной стоимости при Vest ({value_eur} за все акции {month})."},
			i18n.EN: text{"{person}: RSU {month} cost basis leaves out the §3 Nr. 39 part",
				"The lots of {name} ({shares} shares, {account}) are booked at {lot_eur}, the taxed part only ({taxable_eur}). " +
					"The {employer} payslip shows an Aktienfreibetrag of {free_eur} (§3 Nr. 39 EStG): free of wage tax, but part of " +
					"the Anschaffungskosten — otherwise a sale overstates the gain by about {missing_eur}. What to do: set the lots' " +
					"cost to the full value at vest ({value_eur} for all {month} shares)."},
		},
		"R133.sell_to_cover": {
			i18n.RU: text{"{person}: Sell-to-Cover RSU {month} — продажа не найдена",
				"Налог с акций {employer}{stc_security} за {month} ({value_eur}, удержано {withheld_eur}) похоже оплачен продажей " +
					"части акций при Vest: {stc_why}. {stc_shares} Но такой продажи в данных нет. Продажа у иностранного плана " +
					"или брокера (EquatePlus) идёт без Kapitalertragsteuer, её нужно задекларировать самостоятельно (§32d Abs. 3 " +
					"EStG, Anlage KAP, Zeilen ausländische Kapitalerträge): прибыль = выручка − стоимость при Vest, обычно близка к " +
					"нулю, но не всегда. Если план не продавал, а удержал часть акций (net settlement / share withholding), " +
					"продажи нет: получены только перечисленные акции, их Anschaffungskosten — стоимость при Vest. Что сделать: " +
					"импортируйте историю транзакций EquatePlus (CSV или Release Confirmation PDF) — продажа попадёт в Anlage KAP, " +
					"а удержание акций закроет вопрос; иначе сверьте Release Confirmation сами."},
			i18n.EN: text{"{person}: RSU {month} sell to cover — no sale found",
				"The tax on the {employer} shares{stc_security} of {month} ({value_eur}, {withheld_eur} withheld) looks paid by " +
					"selling part of the shares at vest: {stc_why}. {stc_shares} But no such sale is in the data. A sale at a " +
					"foreign plan or broker (EquatePlus) carries no Kapitalertragsteuer and must be declared (§32d Abs. 3 EStG, " +
					"Anlage KAP, foreign capital income lines): gain = proceeds − value at vest, usually close to zero but not " +
					"always. If the plan withheld shares instead of selling them (net settlement / share withholding), there is " +
					"no sale: only the delivered shares were acquired, at the value at vest. What to do: import the EquatePlus " +
					"transaction history (CSV or release confirmation PDF) — a sale reaches Anlage KAP and withheld shares close " +
					"the question; otherwise check the release confirmation yourself."},
		},
		"R133.transfer_value": {
			i18n.RU: text{"{person}: трансфер {name} записан по рыночной цене, а не по стоимости при Vest",
				"Трансфер {shares} шт. в {account} {date} получил стоимость {cost_eur} ({cost_ps} за акцию; рынок в день " +
					"трансфера {market_ps}). Для акций из RSU ({vests}) Anschaffungskosten — стоимость при Vest ({vest_ps} за " +
					"акцию), а не цена на день переноса: иначе прибыль или убыток при продаже в Anlage KAP неверны. Что сделать: " +
					"в Investments → депо-трансфер добавьте Anschaffungslots с датой и стоимостью каждого Vest (кнопка «из " +
					"расчётных листков»)."},
			i18n.EN: text{"{person}: transfer of {name} booked at market value, not the value at vest",
				"The transfer of {shares} shares into {account} on {date} got a cost of {cost_eur} ({cost_ps} per share; market on " +
					"the transfer day {market_ps}). For RSU shares ({vests}) the Anschaffungskosten are the value at vest ({vest_ps} " +
					"per share), not the price on the day they moved: otherwise the gain or loss of a sale is wrong in Anlage KAP. " +
					"What to do: in Investments → depot transfer add acquisition lots with each vest's date and value (button «from " +
					"payslips»)."},
		},
	} {
		findingTexts[k] = v
	}
	paramPhrases["stc_why"] = map[string]phrase{
		"payslip": {i18n.RU: "расчётный листок показывает Sell-to-Cover-зачёт около {sold_eur}",
			i18n.EN: "the payslip prints a sell-to-cover credit of about {sold_eur}"},
		"shares": {i18n.RU: "в депо пришло меньше акций, чем вестилось (разница около {sold_eur})",
			i18n.EN: "fewer shares reached the depots than vested (about {sold_eur} worth)"},
		"tax": {i18n.RU: "налог месяца ({withheld_eur}) больше денежной зарплаты, а выплата всё равно положительна",
			i18n.EN: "the month's tax ({withheld_eur}) exceeds its cash wage while money was still paid out"},
		"": {i18n.RU: "около {sold_eur}", i18n.EN: "about {sold_eur}"},
	}
	paramPhrases["stc_shares"] = map[string]phrase{
		"both": {i18n.RU: "Ожидалось около {shares_expected} шт. ({fmv_ps} за акцию при Vest), в депо пришло {shares_held}.",
			i18n.EN: "About {shares_expected} shares vested ({fmv_ps} per share at vest), {shares_held} reached the depots."},
		"expected": {i18n.RU: "Вестилось около {shares_expected} шт. ({fmv_ps} за акцию); записи о перечисленных акциях в депо нет.",
			i18n.EN: "About {shares_expected} shares vested ({fmv_ps} per share); no depot record of the delivered shares was found."},
		"held": {i18n.RU: "В депо {shares_held} шт.; сколько вестилось, неизвестно (нет подтверждения плана и цены при Vest).",
			i18n.EN: "{shares_held} shares are in the depots; how many vested is unknown (no plan confirmation or price at vest)."},
		"none": {i18n.RU: "Ни подтверждения плана, ни цены при Vest, ни записи в депо об этих акциях нет — количество неизвестно.",
			i18n.EN: "Neither the plan's confirmation, a price at vest nor a depot record of these shares is in the data — the share count is unknown."},
		"": {i18n.RU: "Ожидалось {shares_expected} шт., в депо {shares_held}.", i18n.EN: "{shares_expected} shares expected, {shares_held} in the depots."},
	}
	paramPhrases["stc_security"] = map[string]phrase{
		"known":   {i18n.RU: " ({name}, {isin})", i18n.EN: " ({name}, {isin})"},
		"unknown": {i18n.RU: "", i18n.EN: ""},
		"":        {i18n.RU: "", i18n.EN: ""},
	}
}
