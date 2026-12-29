import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  // Titles of the plans this module's actions make (the decision queue, manifest decisionKinds).
  'decision.mailLabel': 'Ярлыки писем в Gmail · писем: {n}',
  'decision.mailArchive': 'Архив писем в Gmail · писем: {n}',
  'nav.title': 'Почта',
  'hub.mail': 'Почта',
  'hub.decisions': 'Решения',
} satisfies LocaleMessages<typeof messages>
