import type { LocaleMessages } from '../i18n/messages.ts'
import type { dateInputMessages } from './DateInputs.tsx'

// Russian of dateInputMessages (DateInputs.tsx), in the main bundle.
export default {
  'ui.month': 'Месяц',
  'ui.year': 'Год',
  'ui.datePlaceholder': 'дд.мм.гггг',
} satisfies LocaleMessages<typeof dateInputMessages>
