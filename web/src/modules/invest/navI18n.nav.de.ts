import type { LocaleMessages } from '../../i18n/messages.ts'
import type { navMessages } from './navI18n.ts'

// German of navMessages (navI18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Geldanlagen',
  'decision.fundType': 'Fondstyp · Einträge: {n}',
  'decision.field.kind': 'Wertpapier',
  'decision.field.fund_category': 'Fondstyp (InvStG)',
  'decision.field.confirmed': 'Bestätigt',
  'decision.category': '{name} ({pct} %)',
  'decision.yes': 'ja',
  'decision.no': 'nein',
} satisfies LocaleMessages<typeof navMessages>
