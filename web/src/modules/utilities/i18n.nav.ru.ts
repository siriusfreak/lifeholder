import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Коммуналка',
  // A plan of utilities_plan_reading on a decision card (kinds.ts, decisions/ReadingLead.tsx).
  'decision.reading': 'Показания счётчиков',
  'decision.field.value': 'Показание',
  'decision.field.reading_kind': 'Вид показания',
  'decision.field.source': 'Откуда',
  // Plans of utilities_plan_contract and utilities_plan_switch on a decision card (kinds.ts).
  'decision.contract': 'Договоры поставки',
  'decision.switch': 'Смена поставщика',
  'decision.field.meter': 'Счётчик',
  'decision.field.provider': 'Поставщик',
  'decision.field.supply_type': 'Вид поставки',
  'decision.field.supply_from': 'Поставка с',
  'decision.field.supply_to': 'Поставка по',
  'decision.field.confirmed_on': 'Подтверждён',
  'decision.field.contract_number': 'Номер договора',
  'decision.field.customer_number': 'Номер клиента',
  'decision.field.abschlag': 'Abschlag, €',
  'decision.field.bonus_amount': 'Бонус, €',
  'decision.field.bonus_due_on': 'Бонус ожидается',
  'decision.field.from_contract': 'Прежний договор',
  'decision.field.via_contract': 'Grundversorgung между ними',
  'decision.field.to_contract': 'Новый договор',
  'decision.field.expected_start': 'Ожидаемое начало',
  'decision.field.closed': 'Закрыта',
} satisfies LocaleMessages<typeof messages>
