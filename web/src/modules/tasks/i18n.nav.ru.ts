import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  // Titles of the plans this module's actions make (the decision queue, manifest decisionKinds).
  'decision.create': 'Новые задачи · записей: {n}',
  'decision.update': 'Правка задач · записей: {n}',
  'decision.calendarEvent': 'Событие в календаре',
  'nav.title': 'Дела и сроки',
} satisfies LocaleMessages<typeof messages>
