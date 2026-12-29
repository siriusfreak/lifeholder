import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './LetterSheet.tsx'

// German of messages (LetterSheet.tsx), loaded when German is first used.
export default {
  title: 'Brief',
  copy: 'Kopieren',
  copied: 'Kopiert',
  print: 'Drucken',
  body: 'Brieftext',
} satisfies LocaleMessages<typeof messages>
