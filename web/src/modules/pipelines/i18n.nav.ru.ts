import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  // Titles of the plans this module's actions make (the decision queue, manifest decisionKinds).
  'decision.createRule': 'Новое правило автоматизации',
  'decision.field.name': 'Название',
  'decision.field.trigger': 'Когда (событие)',
  'decision.field.condition': 'Условие',
  'decision.field.step1': 'Шаг 1',
  'decision.field.step2': 'Шаг 2',
  'decision.field.step3': 'Шаг 3',
  'decision.field.step4': 'Шаг 4',
  'decision.field.step5': 'Шаг 5',
  'nav.title': 'Автоматизация',
  'hub.tab': 'Автоматизация',
} satisfies LocaleMessages<typeof messages>
