import type { LocaleMessages } from '../i18n/messages.ts'
import type { setupMessages } from './SetupForm.tsx'

// German of setupMessages (SetupForm.tsx), loaded with the form.
export default {
  'setup.title': 'Lifeholder einrichten',
  'setup.intro':
    'Wählen Sie das Land, in dem Ihr Haushalt lebt. Ein Länderpaket bringt die Steuern, Fristen, Feiertage, Briefe und Formulare dieses Landes mit. Die Wahl wird einmal getroffen; danach startet der Server damit neu.',
  'setup.packs': 'Land',
  'setup.pack': '{country} ({id})',
  'setup.packHint': '{timezone}, {currency}',
  'setup.running': 'läuft gerade',
  'setup.none': 'Kein Länderpaket',
  'setup.noneHint':
    'Einträge, Budgets und Dokumente ohne die Regeln eines Landes. Steuern und gesetzliche Fristen werden nicht berechnet.',
  'setup.country': 'Ländercode (ISO 3166-1, zum Beispiel FR)',
  'setup.timezone': 'Zeitzone (IANA, zum Beispiel Europe/Paris)',
  'setup.currency': 'Währung (ISO 4217)',
  'setup.submit': 'Weiter',
  'setup.restarting':
    'Der Server startet mit Ihrer Wahl neu. Diese Seite lädt sich von selbst neu.',
  'setup.slow': 'Der Neustart dauert länger als erwartet. Laden Sie die Seite gleich neu.',
  'setup.manual':
    'Gespeichert. Der Server übernimmt die Wahl beim nächsten Start: Bitten Sie die Person, die ihn betreibt, ihn neu zu starten, und laden Sie dann diese Seite neu.',
  'setup.reload': 'Neu laden',
  'setup.failed': 'Das hat nicht geklappt: {reason}',
} satisfies LocaleMessages<typeof setupMessages>
