import type { LocaleMessages } from '../../i18n/messages.ts'
import type { navMessages } from './navI18n.ts'

// Russian of navMessages (navI18n.ts), loaded when Russian is first used.
export default {
  'decision.kind.etf': 'ETF',
  'decision.kind.fund': 'Fonds',
  'decision.category.aktienfonds': 'Aktienfonds',
  'decision.category.mischfonds': 'Mischfonds',
  'decision.category.immobilienfonds': 'Immobilienfonds',
  'decision.category.auslands_immobilienfonds': 'Auslands-Immobilienfonds',
  'decision.category.sonstiger_fonds': 'sonstiger Fonds',
  'decision.lead.label': 'Что изменится',
  'decision.lead.fundType':
    '{name}: Teilfreistellung {pct} % — эта доля дивидендов, прибыли и Vorabpauschale не облагается налогом',
  'decision.lead.confirmed':
    'Тип будет подтверждён, бумага больше не считается неклассифицированной.',
} satisfies LocaleMessages<typeof navMessages>
