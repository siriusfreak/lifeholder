import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  // Titles of the plans this module's actions make (the decision queue, manifest decisionKinds).
  'decision.change': 'Изменение подписок и договоров · записей: {n}',
  'nav.title': 'Подписки',
  'tabs.subs': 'Подписки',
  'tabs.contracts': 'Договоры',
  'decision.field.status': 'Статус',
  'decision.field.name': 'Название',
  'decision.field.op': 'Действие',
} satisfies LocaleMessages<typeof messages>
