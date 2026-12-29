import type { LocaleMessages } from '../i18n/messages.ts'
import type { calmMessages } from './calmMessages.ts'

// Russian of calmMessages (calmMessages.ts), in the main bundle.
export default {
  'privacy.hide': 'Скрыть суммы',
  'privacy.show': 'Показать суммы',
  'privacy.shortcut': '⌥⇧H',
  'privacy.badge': 'Суммы скрыты',
  'prefs.title': 'Мой экран',
  'prefs.intro':
    'Только для вас: супруг(а) видит своё. Скрытые разделы пропадают из меню, но открываются по ссылке и через поиск ⌘K.',
  'prefs.modules': 'Разделы в меню',
  'prefs.show': 'Показывать «{name}» в меню',
  'prefs.pin': 'Закрепить «{name}» в избранном',
  'prefs.locked': 'Всегда в меню',
  'prefs.privacy': 'Скрывать суммы на этом устройстве',
  'prefs.privacyHint': 'Для показа экрана: суммы заменяются на •••. Быстро: ⌥⇧H (Alt+Shift+H).',
} satisfies LocaleMessages<typeof calmMessages>
