import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Бюджет',
  // Titles of the plans this module's actions make (the decision queue, manifest decisionKinds).
  'decision.change': 'Бюджет · конвертов: {n}',
  'decision.field.amount': 'Лимит в период',
  'decision.field.rollover': 'Перенос остатка',
  'decision.rollover.on': 'включён',
  'decision.rollover.off': 'выключен',
} satisfies LocaleMessages<typeof messages>
