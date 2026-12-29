import type { errorMessages } from './errors.ts'
import type { LocaleMessages } from './messages.ts'

// German of errorMessages (errors.ts), in the main bundle.
export default {
  'error.unauthenticated': 'Ihre Sitzung ist abgelaufen, bitte melden Sie sich erneut an',
  'error.forbidden': 'Zugriff verweigert',
  'error.not_a_member': 'dieses Konto gehört zu keinem Haushalt',
  'error.not_found': 'nicht gefunden (vielleicht gelöscht oder nicht geteilt)',
  'error.not_owner': 'nur der Eigentümer darf das ändern',
  'error.too_large': 'die Datei ist zu groß',
  'error.unsupported_type':
    'dieser Dateityp wird nicht unterstützt (PDF, JPEG, PNG, GIF, WebP, Text, CSV, XML)',
  'error.empty_file': 'die Datei ist leer',
  'error.bad_request': 'ungültige Anfrage',
  'error.invalid': 'bitte prüfen Sie Ihre Eingabe',
  'error.csrf': 'Anfrage vom Fälschungsschutz blockiert, bitte die Seite neu laden',
  'error.unsupported_media_type': 'nicht unterstütztes Anfrageformat',
  'error.method_not_allowed': 'Aktion nicht verfügbar',
  'error.conflict': 'inzwischen hat sich etwas geändert, bitte die Seite neu laden',
  'error.internal': 'Serverfehler, bitte später erneut versuchen',
  'error.bad_tracking_number': 'das sieht nicht nach einer Sendungsnummer aus',
  'error.unknown_carrier': 'der Paketdienst wurde nicht erkannt, bitte auswählen',
  'error.shared_by_other_member': 'ein anderes Haushaltsmitglied teilt dieses Konto bereits',
  'error.shared_by_spouse': 'ein anderes Haushaltsmitglied teilt dieses Konto bereits',
  'error.other_members_entries': 'andere Haushaltsmitglieder haben Einträge in dieser Kasse',
  'error.spouse_entries': 'andere Haushaltsmitglieder haben Einträge in dieser Kasse',
  'error.settle_needs_two_adults':
    'den Ausgleich gibt es nur für einen Haushalt mit genau zwei Erwachsenen',
  'error.network': 'der Server ist nicht erreichbar',
  'error.unknown': 'unbekannter Fehler ({status})',
} satisfies LocaleMessages<typeof errorMessages>
