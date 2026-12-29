import type { LocaleMessages } from '../i18n/messages.ts'
import type { dateInputMessages } from './DateInputs.tsx'

// German of dateInputMessages (DateInputs.tsx), in the main bundle.
export default {
  'ui.month': 'Monat',
  'ui.year': 'Jahr',
  'ui.datePlaceholder': 'tt.mm.jjjj',
} satisfies LocaleMessages<typeof dateInputMessages>
