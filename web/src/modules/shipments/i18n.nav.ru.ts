import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Гарантии',
  // A plan of shipments_plan_change on a decision card (kinds.ts, decisions/ParcelLead.tsx).
  'decision.change': 'Посылки',
  'decision.field.status': 'Статус',
  'decision.field.delivered_on': 'Получена',
  'decision.field.order': 'Заказ',
  expired: 'гарантия истекла',
} satisfies LocaleMessages<typeof messages>
