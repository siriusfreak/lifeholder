import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Budget',
  'decision.change': 'Budget · Umschläge: {n}',
  'decision.field.amount': 'Limit pro Zeitraum',
  'decision.field.rollover': 'Übertrag',
  'decision.rollover.on': 'an',
  'decision.rollover.off': 'aus',
} satisfies LocaleMessages<typeof messages>
