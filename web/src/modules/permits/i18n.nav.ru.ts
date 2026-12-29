import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Документы и ВНЖ',
  'nav.tab': 'Личные документы',
} satisfies LocaleMessages<typeof messages>
