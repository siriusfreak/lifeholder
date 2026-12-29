package utilities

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

var texts = i18n.Register("utilities", i18n.Messages{
	"an_energy_supplier_s_price_increase": {i18n.RU: "Повышение цены поставщиком энергии даёт право расторгнуть договор без срока к дате повышения (§41 Abs. 5 EnWG; в Grundversorgung — §5 Abs. 4 StromGVV/GasGVV); уведомление должно прийти минимум за месяц.", i18n.EN: "An energy supplier's price increase lets you cancel without notice to the day it takes effect (§41 Abs. 5 EnWG; in the basic supply, Grundversorgung: §5 Abs. 4 StromGVV/GasGVV); the notice of the increase must come at least a month ahead."},
	"basic_supply_by_s_an_expensive":      {i18n.RU: "Grundversorgung у %s: дорогой тариф — сравнить и сменить", i18n.EN: "Basic supply by %s: an expensive tariff — compare and switch"},
	"basic_supply_prices_rise_from_s":     {i18n.RU: "С %s цены Grundversorgung повышаются. Grundversorgung можно расторгнуть в любой момент с уведомлением за 2 недели (§20 Abs. 1 StromGVV/GasGVV).", i18n.EN: "Basic supply prices rise from %s. The basic supply can be cancelled at any time with two weeks' notice (§20 Abs. 1 StromGVV/GasGVV)."},
	"bonus_of_s_from_s":                   {i18n.RU: "Бонус %s € от %s", i18n.EN: "Bonus of %s € from %s"},
	"cancellation_with_s":                 {i18n.RU: "Расторжение у %s", i18n.EN: "Cancellation with %s"},
	"confirmation_of_the_contract_with_s": {i18n.RU: "Подтверждение договора от %s", i18n.EN: "Confirmation of the contract with %s"},
	"final_bill_of_s_by_s":                {i18n.RU: "Schlussrechnung %s до %s", i18n.EN: "Final bill of %s by %s"},
	"final_bill_of_s_is_late":             {i18n.RU: "Schlussrechnung %s просрочена", i18n.EN: "Final bill of %s is late"},
	"meter_reading_on_s":                  {i18n.RU: "Показание счётчика на %s", i18n.EN: "Meter reading on %s"},
	"on_a_switch_the_new_supplier":        {i18n.RU: "При смене поставщика старый договор обычно расторгает новый поставщик. Проверьте, что пришло подтверждение окончания поставки.", i18n.EN: "On a switch the new supplier usually cancels the old contract. Check that the end of supply was confirmed."},
	"prices_rise_from_s_that_gives":       {i18n.RU: "С %s цены повышаются. Это даёт Sonderkündigungsrecht: договор можно расторгнуть без срока к дате повышения (§41 Abs. 5 EnWG).", i18n.EN: "Prices rise from %s. That gives a Sonderkündigungsrecht: the contract can be cancelled without notice to the day of the increase (§41 Abs. 5 EnWG)."},
	"read_the_meter_on_the_switch":        {i18n.RU: "Снимите показание в день смены (±3 дня) и сообщите его обоим поставщикам: по нему старый выставит Schlussrechnung, новый начнёт учёт. Сфотографируйте счётчик.", i18n.EN: "Read the meter on the switch day (±3 days) and send the reading to both suppliers: the old one bills up to it, the new one starts from it. Take a photo."},
	"reading_at_the_start_of_the":         {i18n.RU: "Показание на начало Grundversorgung (%s)", i18n.EN: "Reading at the start of the basic supply (%s)"},
	"refund_from_s":                       {i18n.RU: "Возврат от %s", i18n.EN: "Refund from %s"},
	"s_debited_s_after_the_supply":        {i18n.RU: "%s списал %s € после окончания поставки", i18n.EN: "%s debited %s € after the supply ended"},
	"s_raises_prices_from_s_special":      {i18n.RU: "%s повышает цены с %s: Sonderkündigung до %s", i18n.EN: "%s raises prices from %s: special cancellation by %s"},
	"send_the_reading_of_that_day":        {i18n.RU: "Сообщите показание на этот день обоим: старому поставщику для Schlussrechnung и Grundversorger.", i18n.EN: "Send the reading of that day to both: the old supplier for the final bill and the basic supplier."},
	"start_of_supply_by_s":                {i18n.RU: "Дата начала поставки %s", i18n.EN: "Start of supply by %s"},
	"substitute_supply_by_s_pick_a":       {i18n.RU: "Ersatzversorgung у %s: выбрать тариф", i18n.EN: "Substitute supply by %s: pick a tariff"},
	"supply_ended_on_s_the_final":         {i18n.RU: "Поставка закончилась %s. Schlussrechnung должна прийти в течение 6 недель (§40c Abs. 1 EnWG), то есть до %s. Сообщите поставщику показание счётчика на этот день, если ещё не сделали.", i18n.EN: "Supply ended on %s. The final bill is due within six weeks (§40c Abs. 1 EnWG), i.e. by %s. Send the supplier the meter reading of that day if you have not yet."},
	"switch_away_from_s_before_s":         {i18n.RU: "Сменить тариф %s до %s", i18n.EN: "Switch away from %s before %s"},
	"the_40c_abs_1_enwg_deadline":         {i18n.RU: "Срок §40c Abs. 1 EnWG истёк. Порядок: 1) письменное напоминание поставщику со сроком; 2) жалоба (Verbraucherbeschwerde) — поставщик обязан ответить в течение 4 недель (§111a EnWG); 3) без ответа или при отказе — Schlichtungsstelle Energie (§111b EnWG), бесплатно для потребителя.", i18n.EN: "The §40c Abs. 1 EnWG deadline has passed. In order: 1) a written reminder to the supplier with a deadline; 2) a complaint (Verbraucherbeschwerde): the supplier must answer within four weeks (§111a EnWG); 3) with no answer or a refusal, the Schlichtungsstelle Energie (§111b EnWG), free for consumers."},
	"the_basic_supply_can_be_cancelled":   {i18n.RU: " Grundversorgung можно расторгнуть в любой момент с уведомлением за 2 недели (§20 Abs. 1 StromGVV/GasGVV).", i18n.EN: " The basic supply can be cancelled at any time with two weeks' notice (§20 Abs. 1 StromGVV/GasGVV)."},
	"the_bonus_is_expected_by_s":          {i18n.RU: "Бонус ожидается до %s. Если он не пришёл, напишите поставщику: условия бонуса — в подтверждении договора.", i18n.EN: "The bonus is expected by %s. If it does not arrive, write to the supplier: the bonus terms are in the contract confirmation."},
	"the_bonus_of_s_is_expected":          {i18n.RU: "Бонус %s € ожидается до %s; после него тариф дороже. ", i18n.EN: "The bonus of %s € is expected by %s; after it the tariff is dearer. "},
	"the_bonus_of_s_is_not":               {i18n.RU: "Бонус %s € ещё не выплачен. ", i18n.EN: "The bonus of %s € is not paid yet. "},
	"the_bonus_was_paid_on_s":             {i18n.RU: "Бонус выплачен %s — дальше тариф дороже. ", i18n.EN: "The bonus was paid on %s — from now on the tariff is dearer. "},
	"the_debit_of_s_came_after":           {i18n.RU: "Списание от %s пришло после окончания поставки. Отзовите SEPA-мандат у поставщика и верните списание через банк: по SEPA Core это возможно в течение 8 недель (§675x BGB), до %s.", i18n.EN: "The debit of %s came after the supply ended. Revoke the SEPA mandate with the supplier and reclaim the debit from your bank: under SEPA Core within eight weeks (§675x BGB), by %s."},
	"the_minimum_term_ends_on_s":          {i18n.RU: "Минимальный срок договора заканчивается %s. %sПосле минимального срока договор продлевается с уведомлением за 1 месяц (§309 Nr. 9 BGB). Сравните тарифы; последний день для Kündigung к концу срока — %s.", i18n.EN: "The minimum term ends on %s. %sAfter the minimum term the contract runs on with one month's notice (§309 Nr. 9 BGB). Compare tariffs; the last day to give notice for the end of the term is %s."},
	"the_new_supplier_must_confirm_the":   {i18n.RU: "Новый поставщик должен подтвердить договор и дату начала поставки. Без подтверждения напишите ему или порталу сравнения; сохраните письмо.", i18n.EN: "The new supplier must confirm the contract and the start of supply. Without it, write to them or to the comparison portal; keep the letter."},
	"the_notice_of_s_came_too":            {i18n.RU: " Уведомление от %s пришло позже срока (за месяц, в Grundversorgung — за 6 недель; §41 Abs. 5 EnWG, §5 Abs. 2 StromGVV/GasGVV): повышению можно возразить (Widerspruch).", i18n.EN: " The notice of %s came too late (a month ahead, six weeks in the basic supply; §41 Abs. 5 EnWG, §5 Abs. 2 StromGVV/GasGVV): the increase can be objected to (Widerspruch)."},
	"the_refund_of_s_is_due":              {i18n.RU: "Guthaben %s € должно поступить в течение 2 недель после счёта (§40c Abs. 3 EnWG), до %s.", i18n.EN: "The refund of %s € is due within two weeks of the bill (§40c Abs. 3 EnWG), by %s."},
	"the_substitute_supply_ends_by_law":   {i18n.RU: "Ersatzversorgung по закону заканчивается не позже чем через 3 месяца (§38 Abs. 2 EnWG, до %s) и переходит в Grundversorgung. Выберите тариф и поставщика заранее.", i18n.EN: "The substitute supply ends by law after three months at the latest (§38 Abs. 2 EnWG, by %s) and becomes the basic supply. Pick a tariff and supplier in time."},
	"the_supplier_confirms_the_start_of":  {i18n.RU: "Поставщик сообщает дату начала поставки (Lieferbeginn), когда сетевой оператор её подтвердил.", i18n.EN: "The supplier confirms the start of supply (Lieferbeginn) once the grid operator has."},
	"there_is_no_reading_of_that":         {i18n.RU: " Показания на тот день нет; по соседним показаниям оно ≈ %s (интерполяция, ConsumptionBetween).", i18n.EN: " There is no reading of that day; from the neighbouring ones it is ≈ %s (interpolated)."},
	"without_a_reading_of_that_day":       {i18n.RU: " Если показания на тот день нет, внесите ближайшие показания до и после — значение на день смены интерполируется.", i18n.EN: " Without a reading of that day, enter the nearest readings before and after: the value on the day is interpolated."},
	"you_are_in_the_basic_supply":         {i18n.RU: "Вы в Grundversorgung: базовый тариф обычно заметно дороже специальных. Сравните тарифы и смените поставщика — Grundversorgung можно расторгнуть в любой момент с уведомлением за 2 недели (§20 Abs. 1 StromGVV/GasGVV).", i18n.EN: "You are in the basic supply (Grundversorgung): its tariff is usually much dearer than special ones. Compare tariffs and switch — the basic supply can be cancelled at any time with two weeks' notice (§20 Abs. 1 StromGVV/GasGVV)."},
	"final_bill_of_s":                     {i18n.RU: "Schlussrechnung %s", i18n.EN: "Final bill of %s"},
	"preisgarantie_of_s_ends_s":           {i18n.RU: "Preisgarantie %s заканчивается %s: сравнить тарифы", i18n.EN: "Preisgarantie of %s ends %s: compare tariffs"},
	"the_price_guarantee_usually_covers":  {i18n.RU: "Preisgarantie обычно покрывает только цену энергии: Netzentgelte, Umlagen и налоги могут меняться и во время неё. Проверьте цены с %s, сравните предложения и учтите срок расторжения. Повышение цен даёт Sonderkündigungsrecht (§41 Abs. 5 EnWG).", i18n.EN: "The price guarantee usually covers only the energy price: grid fees (Netzentgelte), levies and taxes can change anyway. Check the prices from %s, compare offers and mind the notice period. A price increase gives a Sonderkündigungsrecht (§41 Abs. 5 EnWG)."},
	"s_nachzahlung_of_about_s":            {i18n.RU: "%s: ожидается Nachzahlung ≈ %s €", i18n.EN: "%s: Nachzahlung of about %s € expected"},
	"from_the_meter_readings_nachzahlung": {i18n.RU: "По показаниям счётчика год обойдётся ≈ %s €, Abschläge покрывают %s €. Поднимите Abschlag до ≈ %s € в месяц или отложите деньги.", i18n.EN: "From the meter readings the year costs about %s €, the Abschläge cover %s €. Raise the Abschlag to about %s € a month or put money aside."},
	"s_guthaben_of_about_s":               {i18n.RU: "%s: ожидается Guthaben ≈ %s €", i18n.EN: "%s: Guthaben of about %s € expected"},
	"from_the_meter_readings_guthaben":    {i18n.RU: "По показаниям счётчика год обойдётся ≈ %s €, Abschläge составят %s €. Abschlag можно снизить до ≈ %s € в месяц.", i18n.EN: "From the meter readings the year costs about %s €, the Abschläge come to %s €. You may lower the Abschlag to about %s € a month."},
	"read_the_meters":                     {i18n.RU: "Снять показания счётчиков", i18n.EN: "Read the meters"},
	"take_a_photo_of_each_meter":          {i18n.RU: "Сфотографируйте счётчики в разделе «Счётчики» (/utilities): по показаниям видно, будет ли Nachzahlung.", i18n.EN: "Take a photo of each meter in «Meters» (/utilities): the readings keep the Nachzahlung forecast current."},
}).WithOverlays(overlayFiles, "locales")
