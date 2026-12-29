import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Не распознано',
  'hub.tab': 'Не распознано',
  private: 'Файлы отсюда не видны другим, пока вы ими не поделитесь.',
} satisfies LocaleMessages<typeof messages>
