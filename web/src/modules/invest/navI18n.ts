import { defineMessages } from '../../i18n/messages.ts'

// «Инвестиции» in the main bundle: the tab's name and how the decision queue titles the module's
// plans. The page's strings load with it (i18n.ts).
export const navMessages = defineMessages({
  en: {
    'nav.title': 'Investments',
    'decision.fundType': 'Fund type · records: {n}',
    'decision.field.kind': 'Security',
    'decision.field.fund_category': 'Fund type (InvStG)',
    'decision.field.confirmed': 'Confirmed',
    'decision.kind.etf': 'ETF',
    'decision.kind.fund': 'Fonds',
    'decision.category': '{name} ({pct} %)',
    'decision.category.aktienfonds': 'Aktienfonds',
    'decision.category.mischfonds': 'Mischfonds',
    'decision.category.immobilienfonds': 'Immobilienfonds',
    'decision.category.auslands_immobilienfonds': 'Auslands-Immobilienfonds',
    'decision.category.sonstiger_fonds': 'sonstiger Fonds',
    'decision.yes': 'yes',
    'decision.no': 'no',
    'decision.lead.label': 'What changes',
    'decision.lead.fundType':
      '{name}: Teilfreistellung {pct} % — this share of distributions, gains and the Vorabpauschale is tax-free',
    'decision.lead.confirmed':
      'The type is confirmed; the security no longer counts as unclassified.',
  },
  // Navigation and tab labels, in the main bundle in every locale; the rest loads on use.
  eager: import.meta.glob('./navI18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
  lazy: import.meta.glob('./navI18n.[a-z][a-z].ts', { import: 'default' }),
})
