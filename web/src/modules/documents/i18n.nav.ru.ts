import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  // Titles of the plans this module's actions make (the decision queue, manifest decisionKinds).
  'decision.duplexMerge': 'Склейка двусторонних сканов · документов: {n}',
  'decision.meta': 'Документы: название, тип, дела · документов: {n}',
  'decision.meta.field.title': 'Название',
  'decision.meta.field.type': 'Тип',
  'decision.meta.field.case': 'Документ в деле',
  'decision.meta.in': 'в деле',
  'decision.meta.out': 'не в деле',
  'nav.title': 'Документы',
  'type.unknown': 'Не распознан',
} satisfies LocaleMessages<typeof messages>
