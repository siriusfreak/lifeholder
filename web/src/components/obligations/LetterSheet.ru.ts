import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './LetterSheet.tsx'

// Russian of messages (LetterSheet.tsx), loaded when Russian is first used.
export default {
  title: 'Письмо',
  copy: 'Скопировать',
  copied: 'Скопировано',
  print: 'Печать',
  body: 'Текст письма',
} satisfies LocaleMessages<typeof messages>
