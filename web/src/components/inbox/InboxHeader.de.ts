import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './InboxHeader.tsx'

// German of messages (InboxHeader.tsx), loaded when German is first used.
export default {
  lead: 'Post, Fotos vom Handy und Dateien, die nicht gelesen werden konnten.',
} satisfies LocaleMessages<typeof messages>
