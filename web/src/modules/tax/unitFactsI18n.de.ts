import type { LocaleMessages } from '../../i18n/messages.ts'
import type { ufMessages } from './unitFactsI18n.ts'

// German of ufMessages (unitFactsI18n.ts), loaded when German is first used.
export default {
  'uf.title': 'Angaben der Partner · {year}',
  'uf.needed':
    'Für {year} braucht das Steuersystem die Summen jedes Mitglieds ({facts}). Jede Person entscheidet für sich. Geteilt werden nur Summen Ihrer privaten Konten, nie Kontonummern, Namen oder Buchungen; gemeinsame Konten zählen ohnehin.',
  'uf.notNeeded':
    'Das Steuersystem für {year} braucht keine privaten Angaben der Mitglieder: Was Sie hier wählen, teilt nichts. Ihre Wahl gilt, sobald ein Jahr sie braucht.',
  'uf.shares': 'teilt',
  'uf.notShared': 'teilt nicht',
  'uf.me': '{name} (Sie)',
  'uf.computed': 'Summen vom {date}',
  'uf.share': 'Meine Summen teilen',
  'uf.stop': 'Nicht mehr teilen',
  'uf.stopHint': 'Wer aufhört, löscht die geteilten Summen sofort.',
  'uf.error': 'Nicht gespeichert: {reason}',
} satisfies LocaleMessages<typeof ufMessages>
