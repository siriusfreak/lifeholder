import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './InboxHeader.tsx'

// Russian of messages (InboxHeader.tsx), loaded when Russian is first used.
export default {
  lead: 'Письма, снимки с телефона и файлы, которые не удалось разобрать.',
} satisfies LocaleMessages<typeof messages>
