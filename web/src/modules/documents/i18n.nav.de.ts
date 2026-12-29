import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'decision.duplexMerge': 'Duplex-Scans zusammenführen · Dokumente: {n}',
  'decision.meta': 'Dokumente: Name, Art, Vorgänge · Dokumente: {n}',
  'decision.meta.field.title': 'Name',
  'decision.meta.field.type': 'Art',
  'decision.meta.field.case': 'Dokument im Vorgang',
  'decision.meta.in': 'im Vorgang',
  'decision.meta.out': 'nicht im Vorgang',
  'nav.title': 'Dokumente',
  'type.unknown': 'Nicht erkannt',
} satisfies LocaleMessages<typeof messages>
