import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './PlanHeader.tsx'

// German of messages (PlanHeader.tsx), loaded when German is first used.
export default {
  lead: 'Das Budget des Monats, der künftige Kontostand und das Vermögen des Haushalts.',
} satisfies LocaleMessages<typeof messages>
