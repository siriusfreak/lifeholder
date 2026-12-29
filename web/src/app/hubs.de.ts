import type { LocaleMessages } from '../i18n/messages.ts'
import type { hubMessages } from './hubs.ts'

// German of hubMessages (hubs.ts), in the main bundle.
export default {
  'hub.home': 'Start',
  'hub.inbox': 'Eingang',
  'hub.money': 'Geld',
  'hub.plan': 'Plan & Vermögen',
  'hub.obligations': 'Verpflichtungen',
  'hub.papers': 'Unterlagen & Vorgänge',
  'hub.assistant': 'Assistent',
  'hub.system': 'System',
  'group.review': 'Zu prüfen',
  'group.accounts': 'Konten',
  'group.analysis': 'Analyse',
  'group.work': 'Aufgaben & Fristen',
  'group.data': 'Export & Aufbewahrung',
} satisfies LocaleMessages<typeof hubMessages>
