import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts): its navigation and tab labels, in the main bundle.
export default {
  'nav.title': 'Aufträge',
  'tab.sessions': 'Aufträge',
  'tab.journal': 'Protokoll',
  'tab.system': 'Agenten',
  schedules:
    'Geplante Läufe wenden nie selbst etwas an: nur Pläne, Fragen und eine Zusammenfassung. Ein nicht genehmigter Plan lebt 7 Tage; der nächste Lauf desselben Szenarios ersetzt ihn.',
} satisfies LocaleMessages<typeof messages>
