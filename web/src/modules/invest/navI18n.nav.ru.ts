import type { LocaleMessages } from '../../i18n/messages.ts'
import type { navMessages } from './navI18n.ts'

// Russian of navMessages (navI18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Инвестиции',
  'decision.fundType': 'Тип фонда · записей: {n}',
  'decision.field.kind': 'Вид бумаги',
  'decision.field.fund_category': 'Тип фонда (InvStG)',
  'decision.field.confirmed': 'Подтверждён',
  'decision.category': '{name} ({pct} %)',
  'decision.yes': 'да',
  'decision.no': 'нет',
} satisfies LocaleMessages<typeof navMessages>
