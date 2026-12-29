import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './PlanHeader.tsx'

// Russian of messages (PlanHeader.tsx), loaded when Russian is first used.
export default {
  lead: 'Бюджет месяца, прогноз остатка и капитал семьи.',
} satisfies LocaleMessages<typeof messages>
