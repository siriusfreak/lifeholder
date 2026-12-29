import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Nicht gelesen',
  'hub.tab': 'Nicht gelesen',
  private: 'Dateien hier sieht niemand sonst, bis Sie sie teilen.',
} satisfies LocaleMessages<typeof messages>
