import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'decision.bulkEdit': 'Buchungen bearbeiten · Einträge: {n}',
  'decision.field.op': 'Was tun',
  'decision.setCategory': 'Kategorie der Buchung · Einträge: {n}',
  'decision.receiptResolve': 'Beleg zur Buchung · Einträge: {n}',
  'decision.klarnaSplit': 'Klarna-Lastschrift nach Bestellungen aufteilen · Einträge: {n}',
  'decision.links': 'Verknüpfungen und Belege · Einträge: {n}',
  'decision.merchantRule': 'Händlerregel · Einträge: {n}',
  'decision.field.link': 'Verknüpfung',
  'decision.field.receipt': 'Beleg',
  'decision.field.match': 'Bedingung',
  'decision.field.no_auto': 'Nie raten',
  'tab.receipts': 'Belege & Rechnungen',
  'tab.forecast': 'Prognose',
  'nav.title': 'Geld',
  'tab.transactions': 'Buchungen',
  'tab.review': 'Zu prüfen',
  'tab.accounts': 'Konten',
  'tab.analysis': 'Analyse',
  'tab.rules': 'Kategorien & Regeln',
  'tab.views': 'Ansichten',
} satisfies LocaleMessages<typeof messages>
