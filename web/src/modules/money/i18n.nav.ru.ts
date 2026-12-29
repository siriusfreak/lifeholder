import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  // Titles of the plans this module's actions make (the decision queue, manifest decisionKinds).
  'decision.bulkEdit': 'Правка транзакций · записей: {n}',
  'decision.field.op': 'Что сделать',
  'decision.setCategory': 'Категория транзакций · записей: {n}',
  'decision.receiptResolve': 'Чек к транзакции · записей: {n}',
  'decision.klarnaSplit': 'Списание Klarna по заказам · записей: {n}',
  'decision.links': 'Связи и чеки · записей: {n}',
  'decision.merchantRule': 'Правило для мерчанта · записей: {n}',
  'decision.field.link': 'Связь',
  'decision.field.receipt': 'Чек',
  'decision.field.match': 'Условие',
  'decision.field.no_auto': 'Не угадывать',
  'tab.receipts': 'Чеки и счета',
  'tab.forecast': 'Прогноз',
  'nav.title': 'Деньги',
  'tab.transactions': 'Транзакции',
  'tab.review': 'На проверке',
  'tab.accounts': 'Счета',
  'tab.analysis': 'Анализ',
  'tab.rules': 'Категории и правила',
  'tab.views': 'Виды',
} satisfies LocaleMessages<typeof messages>
