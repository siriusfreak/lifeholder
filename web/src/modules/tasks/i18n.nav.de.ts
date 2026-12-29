import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'decision.create': 'Neue Aufgaben · Einträge: {n}',
  'decision.update': 'Aufgaben bearbeiten · Einträge: {n}',
  'decision.calendarEvent': 'Kalendertermin',
  'nav.title': 'Aufgaben & Fristen',
} satisfies LocaleMessages<typeof messages>
