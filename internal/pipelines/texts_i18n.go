package pipelines

import (
	"embed"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// texts is the unit's catalogue (ADR 0009 §2, sweep lhcodemod keys): the en and ru texts are
// edited here, other locales in locales/<locale>.yaml (key: text), which it loads when registered.
// A new text is a new key; go run ./cmd/lhcodemod keys moves new i18n.Text literals here.
//
//go:embed locales
var overlayFiles embed.FS

var texts = i18n.Register("pipelines", i18n.Messages{
	"a_basisrente_contribution_lowers_the_tax":   {i18n.RU: "Взнос в Basisrente уменьшает налог того года, в котором он списан со счёта (§11 Abs. 2 EStG): перевод должен уйти до 31.12. Свободный лимит Höchstbetrag Altersvorsorge после GRV: около ", i18n.EN: "A Basisrente contribution lowers the tax of the year it leaves the account (§11 Abs. 2 EStG): the transfer must go out by 31 Dec. Room left below the Altersvorsorge cap after GRV: about "},
	"a_debit_without_a_mandate_if":               {i18n.RU: "Списание без мандата: если вы его не разрешали, банк обязан вернуть деньги; сообщите банку не позже 13 месяцев со дня списания (§675u, §676b BGB).", i18n.EN: "A debit without a mandate: if you did not authorise it, the bank must refund it; tell the bank within 13 months of the debit (§675u, §676b BGB)."},
	"a_freibetrag_for_the_running_year":          {i18n.RU: "Freibetrag на текущий год можно получить до 30.11. Имеет смысл, если Werbungskosten сверх Arbeitnehmer-Pauschbetrag вместе с Sonderausgaben и außergewöhnliche Belastungen больше 600 € (§39a Abs. 2 EStG). Тем же бланком с 1.10. подаётся Freibetrag на следующий год.", i18n.EN: "A Freibetrag for the running year can be applied for until 30.11. Worth it when Werbungskosten above the Arbeitnehmer-Pauschbetrag plus Sonderausgaben and außergewöhnliche Belastungen exceed 600 € (§39a Abs. 2 EStG). The same form asks for next year's Freibetrag from 1 October."},
	"account_balance_differs_from_the_bookings":  {i18n.RU: "Баланс счёта расходится с проводками → задача", i18n.EN: "Account balance differs from the bookings → task"},
	"account_not_synced_for_long_task":           {i18n.RU: "Счёт давно не синхронизировался → задача", i18n.EN: "Account not synced for long → task"},
	"amount_above_usual":                         {i18n.RU: "сумма выше обычной", i18n.EN: "amount above usual"},
	"bank_account":                               {i18n.RU: "Банк: счёт «", i18n.EN: "Bank: account «"},
	"bank_consent_expiring_task_14_days":         {i18n.RU: "Согласие банка истекает → задача за 14 дней", i18n.EN: "Bank consent expiring → task 14 days ahead"},
	"bank_no_bookings_on":                        {i18n.RU: "Банк: по счёту «", i18n.EN: "Bank: no bookings on «"},
	"bank_the_balance_of":                        {i18n.RU: "Банк: баланс «", i18n.EN: "Bank: the balance of «"},
	"check_the_debit":                            {i18n.RU: "Проверить списание: ", i18n.EN: "Check the debit: "},
	"days":                                       {i18n.RU: " дн.)", i18n.EN: " days)"},
	"differs_from_the_bookings_by":               {i18n.RU: "» расходится с проводками на ", i18n.EN: "» differs from the bookings by "},
	"for_an_antragsveranlagung_no_obligation_to": {i18n.RU: "Для Antragsveranlagung (обязанности подавать не было) после 31.12. истекает Festsetzungsfrist (§169 Abs. 2 AO) и возврат за этот год уже не получить. Если обязанность подавать была (§46 Abs. 2 Nr. 1–7 EStG, §149 AO; например Steuerklasse III/V или Lohnersatzleistungen), Anlaufhemmung (§170 Abs. 2 Nr. 1 AO) сдвигает конец срока до трёх лет — но подать всё равно стоит сейчас. Если декларация уже подана, закройте задачу.", i18n.EN: "For an Antragsveranlagung (no obligation to file) the Festsetzungsfrist (§169 Abs. 2 AO) ends after 31.12. and a refund for that year is lost. If filing was obligatory (§46 Abs. 2 Nr. 1–7 EStG, §149 AO; e.g. Steuerklasse III/V or Lohnersatzleistungen), the Anlaufhemmung (§170 Abs. 2 Nr. 1 AO) moves the end by up to three years — still, file now. If the return was filed, close this task."},
	"has_not_synced_since":                       {i18n.RU: "» не обновляется с ", i18n.EN: "» has not synced since "},
	"in_tax_estimate_details_in_findings":        {i18n.RU: " € (оценка). Подробности — в находках R030/R130.", i18n.EN: " € in tax (estimate). Details in findings R030/R130."},
	"new_creditor":                               {i18n.RU: "новый получатель", i18n.EN: "new creditor"},
	"new_mandate":                                {i18n.RU: "новый мандат", i18n.EN: "new mandate"},
	"no_bookings_for_unusually_long_task":        {i18n.RU: "Нет проводок необычно долго → задача", i18n.EN: "No bookings for unusually long → task"},
	"no_successful_sync_for_more_than":           {i18n.RU: "Больше 72 часов нет успешной синхронизации, хотя согласие банка действует. Нажмите «Синхронизировать» у счёта; если не помогает — переподключите банк.", i18n.EN: "No successful sync for more than 72 hours although the bank consent is active. Press «Sync now» on the account; if that fails, link the bank again."},
	"parcel_at_pickup_point_task":                {i18n.RU: "Посылка в пункте выдачи → задача", i18n.EN: "Parcel at pickup point → task"},
	"pick_up_the_parcel":                         {i18n.RU: "Забрать посылку", i18n.EN: "Pick up the parcel"},
	"reconnect_the_bank_consent_expires":         {i18n.RU: "Переподключить банк: согласие истекает", i18n.EN: "Reconnect the bank: consent expires"},
	"refund_possible_until":                      {i18n.RU: ", вернуть можно до ", i18n.EN: ", refund possible until "},
	"sepa_direct_debit_under_a_mandate":          {i18n.RU: "SEPA-Lastschrift по мандату: банк вернёт деньги без объяснения причин в течение 8 недель со дня списания (§675x BGB). Если вы этот мандат не давали — до 13 месяцев (§675u, §676b BGB).", i18n.EN: "SEPA direct debit under a mandate: the bank refunds it without giving reasons within 8 weeks of the debit (§675x BGB). If you never gave this mandate, within 13 months (§675u, §676b BGB)."},
	"since":                                      {i18n.RU: "» нет проводок с ", i18n.EN: "» since "},
	"syncs_succeed_but_there_have_been":          {i18n.RU: "Синхронизация идёт, но проводок нет намного дольше обычного для этого счёта. Проверьте в банке, не пропали ли проводки.", i18n.EN: "Syncs succeed, but there have been no bookings for much longer than usual on this account. Check at the bank whether bookings are missing."},
	"tax_deadline":                               {i18n.RU: "Налоговый срок: ", i18n.EN: "Tax deadline: "},
	"tax_deadline_task":                          {i18n.RU: "Налоговый срок → задача", i18n.EN: "Tax deadline → task"},
	"the_bank_reports_a_different_balance":       {i18n.RU: "Банк сообщает другой баланс, чем дают загруженные проводки (две синхронизации подряд). Обычно банк не передал проводку или она загружена дважды. Сверьте выписку в банке; недостающую проводку можно загрузить файлом (CAMT/CSV), дубль — подтвердить в «Деньги → Проверка». Если разница понятна, нажмите «Принять баланс» у счёта.", i18n.EN: "The bank reports a different balance than the stored bookings add up to (two syncs in a row). Usually the bank left a booking out or one was stored twice. Compare with the bank's statement; upload a missing booking as a file (CAMT/CSV), confirm a duplicate in Money → Review. If the difference is understood, press «Accept balance» on the account."},
	"unusual_direct_debit_task":                  {i18n.RU: "Необычное списание (Lastschrift) → задача", i18n.EN: "Unusual direct debit → task"},
	"using_all_of_it_saves_about":                {i18n.RU: " €, экономия налога при полном использовании — около ", i18n.EN: " €; using all of it saves about "},
	// The tax.deadline_upcoming kinds in task titles (seeds.go taxDeadlineKinds).
	"tax_deadline_filing":           {i18n.RU: "Сдать налоговую декларацию (Abgabefrist, §149 AO) за", i18n.EN: "File the tax return (Abgabefrist, §149 AO) for"},
	"tax_deadline_advisor":          {i18n.RU: "Декларация через Steuerberater (§149 Abs. 3 AO) за", i18n.EN: "Tax return via Steuerberater (§149 Abs. 3 AO) for"},
	"tax_deadline_voluntary":        {i18n.RU: "Подать декларацию (Antragsveranlagung, §46 Abs. 2 Nr. 8 EStG) — последний срок за", i18n.EN: "File the return (Antragsveranlagung, §46 Abs. 2 Nr. 8 EStG) — last day for"},
	"tax_deadline_verlustbesch":     {i18n.RU: "Запросить Verlustbescheinigung (§43a Abs. 3 EStG) за", i18n.EN: "Request the Verlustbescheinigung (§43a Abs. 3 EStG) for"},
	"tax_deadline_lst_ermaessigung": {i18n.RU: "Antrag auf Lohnsteuer-Ermäßigung (§39a EStG) за", i18n.EN: "Antrag auf Lohnsteuer-Ermäßigung (§39a EStG) for"},
	"tax_deadline_vz_q1":            {i18n.RU: "Einkommensteuer-Vorauszahlung I/", i18n.EN: "Einkommensteuer-Vorauszahlung I/"},
	"tax_deadline_vz_q2":            {i18n.RU: "Einkommensteuer-Vorauszahlung II/", i18n.EN: "Einkommensteuer-Vorauszahlung II/"},
	"tax_deadline_vz_q3":            {i18n.RU: "Einkommensteuer-Vorauszahlung III/", i18n.EN: "Einkommensteuer-Vorauszahlung III/"},
	"tax_deadline_vz_q4":            {i18n.RU: "Einkommensteuer-Vorauszahlung IV/", i18n.EN: "Einkommensteuer-Vorauszahlung IV/"},
	"tax_deadline_basisrente":       {i18n.RU: "Оплатить взнос Basisrente (Rürup) до 31.12. за", i18n.EN: "Pay the Basisrente (Rürup) contribution by 31 Dec for"},
}).WithOverlays(overlayFiles, "locales")
