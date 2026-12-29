import { defineMessages } from '../i18n/messages.ts'

// Shell strings of privacy mode and the per-member navigation settings («Мой экран»).
export const calmMessages = defineMessages({
  en: {
    'privacy.hide': 'Hide amounts',
    'privacy.show': 'Show amounts',
    'privacy.shortcut': 'Alt+Shift+H',
    'privacy.badge': 'Amounts hidden',
    'prefs.title': 'My screen',
    'prefs.intro':
      'Just for you: your spouse keeps their own. Hidden sections leave the menu but still open by link and through ⌘K search.',
    'prefs.modules': 'Sections in the menu',
    'prefs.show': 'Show “{name}” in the menu',
    'prefs.pin': 'Pin “{name}” to favourites',
    'prefs.locked': 'Always shown',
    'prefs.privacy': 'Hide amounts on this device',
    'prefs.privacyHint':
      'For screen sharing: amounts become •••. Quick: Alt+Shift+H (⌥⇧H on a Mac).',
  },
  // Every locale in the main bundle: the shell shows these before any page loads.
  eager: import.meta.glob('./calmMessages.[a-z][a-z].ts', { eager: true, import: 'default' }),
})
