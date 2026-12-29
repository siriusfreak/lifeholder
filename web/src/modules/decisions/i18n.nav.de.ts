import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Start',
  'hub.tab': 'Zu entscheiden',
} satisfies LocaleMessages<typeof messages>
