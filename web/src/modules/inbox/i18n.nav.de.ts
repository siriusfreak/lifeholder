import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'decision.mailLabel': 'Gmail-Labels · Nachrichten: {n}',
  'decision.mailArchive': 'In Gmail archivieren · Nachrichten: {n}',
  'nav.title': 'Post',
  'hub.mail': 'Post',
  'hub.decisions': 'Entscheidungen',
} satisfies LocaleMessages<typeof messages>
