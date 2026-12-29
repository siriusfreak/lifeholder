import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './form.tsx'

// German of messages (form.tsx), loaded when German is first used.
export default {
  required: 'Bitte ausfüllen',
  invalid: 'Bitte den Wert prüfen',
  number: 'Bitte eine Zahl eingeben',
  money: 'Bitte einen Betrag eingeben, z. B. 12,50',
  date: 'Bitte ein Datum wählen',
  tooLong: 'Zu lang',
  failed: 'Das hat nicht geklappt: {reason}',
} satisfies LocaleMessages<typeof messages>
