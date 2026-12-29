import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'decision.createRule': 'Neue Automatisierungsregel',
  'decision.field.name': 'Name',
  'decision.field.trigger': 'Wann (Ereignis)',
  'decision.field.condition': 'Bedingung',
  'decision.field.step1': 'Schritt 1',
  'decision.field.step2': 'Schritt 2',
  'decision.field.step3': 'Schritt 3',
  'decision.field.step4': 'Schritt 4',
  'decision.field.step5': 'Schritt 5',
  'nav.title': 'Automatisierung',
  'hub.tab': 'Automatisierung',
} satisfies LocaleMessages<typeof messages>
