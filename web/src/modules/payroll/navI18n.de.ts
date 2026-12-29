import type { LocaleMessages } from '../../i18n/messages.ts'
import type { navMessages } from './navI18n.ts'

// German of navMessages (navI18n.ts), in the main bundle.
export default {
  'nav.title': 'Einkommen',
} satisfies LocaleMessages<typeof navMessages>
