import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Поручения',
  'tab.sessions': 'Поручения',
  'tab.journal': 'Журнал',
  'tab.system': 'Агенты',
  schedules:
    'Запуски по расписанию ничего не применяют сами: только планы, вопросы и сводка. Неутверждённый план живёт 7 дней, следующий запуск того же сценария заменяет его.',
} satisfies LocaleMessages<typeof messages>
