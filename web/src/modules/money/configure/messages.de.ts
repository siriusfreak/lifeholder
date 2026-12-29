import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { configureMessages } from './messages.ts'

// German of configureMessages (messages.ts), loaded when German is first used.
export default {
  title: 'Geld anpassen',
  'tabs.label': 'Was anpassen',
  'tab.rules': 'Regeln',
  'tab.views': 'Ansichten',
  'tab.noauto': 'Keine automatischen Kategorien',
  'tab.report': 'Monatsrückblick',
  'views.hint':
    'Gespeicherte Filter für Buchungen und Dokumente. Angeheftete erscheinen auf der Startseite.',
  'views.none':
    'Noch keine gespeicherten Ansichten — speichern Sie einen Filter unter „Ansichten“.',
  'views.bookings': 'Buchungen',
  'views.documents': 'Dokumente',
  'views.shared': 'geteilt',
  'views.open': 'Öffnen',
  'views.pin': 'Anheften',
  'views.unpin': 'Lösen',
  'views.delete': 'Löschen',
  'views.deleteTitle': 'Die Ansicht „{name}“ löschen?',
  'views.deleteText': 'Die Buchungen und Dokumente bleiben; nur der Filter verschwindet.',
  'views.all': 'Alle Ansichten und Suche',
  'report.hint': 'Der Monatsrückblick steht unter „Analyse“.',
  'report.task':
    'Am 1. erinnern: eine Aufgabe „Monatsrückblick“ (im Januar auch der Jahresrückblick)',
  'report.saved': 'Gespeichert',
} satisfies LocaleMessages<typeof configureMessages>
