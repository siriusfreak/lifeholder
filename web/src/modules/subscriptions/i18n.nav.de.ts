import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'decision.change': 'Abo- und Vertragsänderung · Einträge: {n}',
  'nav.title': 'Abos',
  'tabs.subs': 'Abos',
  'tabs.contracts': 'Verträge',
  'decision.field.status': 'Status',
  'decision.field.name': 'Name',
  'decision.field.op': 'Aktion',
} satisfies LocaleMessages<typeof messages>
