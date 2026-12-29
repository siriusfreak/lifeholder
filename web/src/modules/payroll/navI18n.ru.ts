import type { LocaleMessages } from '../../i18n/messages.ts'
import type { navMessages } from './navI18n.ts'

// Russian of navMessages (navI18n.ts), in the main bundle.
export default {
  'nav.title': 'Доходы',
} satisfies LocaleMessages<typeof navMessages>
