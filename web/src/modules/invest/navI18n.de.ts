import type { LocaleMessages } from '../../i18n/messages.ts'
import type { navMessages } from './navI18n.ts'

// German of navMessages (navI18n.ts), loaded when German is first used.
export default {
  'decision.kind.etf': 'ETF',
  'decision.kind.fund': 'Fonds',
  'decision.category.aktienfonds': 'Aktienfonds',
  'decision.category.mischfonds': 'Mischfonds',
  'decision.category.immobilienfonds': 'Immobilienfonds',
  'decision.category.auslands_immobilienfonds': 'Auslands-Immobilienfonds',
  'decision.category.sonstiger_fonds': 'sonstiger Fonds',
  'decision.lead.label': 'Was sich ändert',
  'decision.lead.fundType':
    '{name}: Teilfreistellung {pct} % — dieser Anteil der Ausschüttungen, Gewinne und der Vorabpauschale ist steuerfrei',
  'decision.lead.confirmed':
    'Der Typ ist bestätigt; das Wertpapier gilt nicht mehr als unklassifiziert.',
} satisfies LocaleMessages<typeof navMessages>
