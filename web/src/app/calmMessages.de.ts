import type { LocaleMessages } from '../i18n/messages.ts'
import type { calmMessages } from './calmMessages.ts'

// German of calmMessages (calmMessages.ts), in the main bundle.
export default {
  'privacy.hide': 'Beträge ausblenden',
  'privacy.show': 'Beträge anzeigen',
  'privacy.shortcut': 'Alt+Umschalt+H',
  'privacy.badge': 'Beträge ausgeblendet',
  'prefs.title': 'Meine Ansicht',
  'prefs.intro':
    'Nur für Sie: Ihr Partner behält seine eigene. Ausgeblendete Bereiche verschwinden aus dem Menü, öffnen sich aber weiter per Link und über die ⌘K-Suche.',
  'prefs.modules': 'Bereiche im Menü',
  'prefs.show': '„{name}“ im Menü zeigen',
  'prefs.pin': '„{name}“ an die Favoriten heften',
  'prefs.locked': 'Immer sichtbar',
  'prefs.privacy': 'Beträge auf diesem Gerät ausblenden',
  'prefs.privacyHint':
    'Für die Bildschirmfreigabe: Beträge werden zu •••. Schnell: Alt+Umschalt+H (⌥⇧H auf dem Mac).',
} satisfies LocaleMessages<typeof calmMessages>
