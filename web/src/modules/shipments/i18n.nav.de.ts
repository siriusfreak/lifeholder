import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Garantien',
  'decision.change': 'Pakete',
  'decision.field.status': 'Status',
  'decision.field.delivered_on': 'Erhalten',
  'decision.field.order': 'Bestellung',
  expired: 'Garantie abgelaufen',
} satisfies LocaleMessages<typeof messages>
