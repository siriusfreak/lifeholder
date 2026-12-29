package notify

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

var texts = i18n.Register("notify", i18n.Messages{
	"an_agent_changed_something_open_lifeholder": {i18n.RU: "Агент что-то изменил — откройте Lifeholder", i18n.EN: "An agent changed something — open Lifeholder"},
	"and_d_more":                     {i18n.RU: "\n… и ещё %d", i18n.EN: "\n… and %d more"},
	"bank_consent_expires":           {i18n.RU: "Согласие банка истекает", i18n.EN: "Bank consent expires"},
	"bank_consent_expires_2":         {i18n.RU: "Согласие банка истекает: ", i18n.EN: "Bank consent expires: "},
	"charged_twice":                  {i18n.RU: "Двойное списание: ", i18n.EN: "Charged twice: "},
	"d_more_about_the_same":          {i18n.RU: "+ ещё %d по той же причине", i18n.EN: "+ %d more about the same"},
	"deadline":                       {i18n.RU: "Срок", i18n.EN: "Deadline"},
	"direct_debit_of_the_invoice":    {i18n.RU: "Списание по счёту: ", i18n.EN: "Direct debit of the invoice: "},
	"due":                            {i18n.RU: "Срок: ", i18n.EN: "Due: "},
	"expected_charge_missing":        {i18n.RU: "Нет ожидаемого списания: ", i18n.EN: "Expected charge missing: "},
	"in_d_days":                      {i18n.RU: "через %d дн.", i18n.EN: "in %d days"},
	"last_day_to_cancel":             {i18n.RU: "Последний день отмены: ", i18n.EN: "Last day to cancel: "},
	"lifeholder_household_deadlines": {i18n.RU: "Lifeholder — общие сроки", i18n.EN: "Lifeholder — household deadlines"},
	"lifeholder_my_deadlines":        {i18n.RU: "Lifeholder — мои сроки", i18n.EN: "Lifeholder — my deadlines"},
	"lifeholder_test":                {i18n.RU: "Lifeholder: проверка", i18n.EN: "Lifeholder: test"},
	"mute_this_kind":                 {i18n.RU: "Не присылать такие", i18n.EN: "Mute this kind"},
	"new_to_do":                      {i18n.RU: "Новая задача: ", i18n.EN: "New to-do: "},
	"nothing_due_this_week":          {i18n.RU: "На этой неделе сроков нет.", i18n.EN: "Nothing due this week."},
	"notifications_work":             {i18n.RU: "Уведомления работают.", i18n.EN: "Notifications work."},
	"pay_the_invoice":                {i18n.RU: "Оплатить счёт: ", i18n.EN: "Pay the invoice: "},
	"subscription_price_went_up":     {i18n.RU: "Подписка подорожала: ", i18n.EN: "Subscription price went up: "},
	"tax_deadline":                   {i18n.RU: "Налоговый срок", i18n.EN: "Tax deadline"},
	"the_assistant_added_a_to_do":    {i18n.RU: "Помощник добавил задачу", i18n.EN: "The assistant added a to-do"},
	"this_week_d_due_d_overdue":      {i18n.RU: "Неделя: сроков %d, просрочено %d", i18n.EN: "This week: %d due, %d overdue"},
	"today":                          {i18n.RU: "Сегодня: ", i18n.EN: "Today: "},
	"tomorrow":                       {i18n.RU: "завтра", i18n.EN: "tomorrow"},
	"you_have_a_new_reminder_open":   {i18n.RU: "Новое напоминание — откройте Lifeholder.", i18n.EN: "You have a new reminder — open Lifeholder."},
	// The tax deadline kinds (texts.go taxKinds).
	"tax_kind_filing":           {i18n.RU: "Сдать налоговую декларацию (Abgabefrist)", i18n.EN: "File the tax return (Abgabefrist)"},
	"tax_kind_advisor":          {i18n.RU: "Декларация через Steuerberater", i18n.EN: "Tax return via Steuerberater"},
	"tax_kind_voluntary":        {i18n.RU: "Antragsveranlagung — последний срок", i18n.EN: "Antragsveranlagung — last day"},
	"tax_kind_verlustbesch":     {i18n.RU: "Запросить Verlustbescheinigung", i18n.EN: "Request the Verlustbescheinigung"},
	"tax_kind_lst_ermaessigung": {i18n.RU: "Antrag auf Lohnsteuer-Ermäßigung (§39a)", i18n.EN: "Antrag auf Lohnsteuer-Ermäßigung (§39a)"},
	"tax_kind_vz_q1":            {i18n.RU: "Einkommensteuer-Vorauszahlung I", i18n.EN: "Einkommensteuer-Vorauszahlung I"},
	"tax_kind_vz_q2":            {i18n.RU: "Einkommensteuer-Vorauszahlung II", i18n.EN: "Einkommensteuer-Vorauszahlung II"},
	"tax_kind_vz_q3":            {i18n.RU: "Einkommensteuer-Vorauszahlung III", i18n.EN: "Einkommensteuer-Vorauszahlung III"},
	"tax_kind_vz_q4":            {i18n.RU: "Einkommensteuer-Vorauszahlung IV", i18n.EN: "Einkommensteuer-Vorauszahlung IV"},
	"tax_kind_basisrente":       {i18n.RU: "Взнос Basisrente (Rürup) до 31.12.", i18n.EN: "Basisrente (Rürup) payment by 31 Dec"},
}).WithOverlays(overlayFiles, "locales")
