import type { LocaleMessages } from '../../i18n/messages.ts'
import type { householdMessages } from './HouseholdSettings.tsx'

// German of householdMessages (HouseholdSettings.tsx), loaded when German is first used.
export default {
  'where.title': 'Wo der Haushalt lebt',
  'where.hint':
    'Land und Region bestimmen Feiertage und Fristen, die Zeitzone den Kalendertag, die Adresse die Ortszeile von Briefen. Die Module wechseln nach und nach zu diesen Einstellungen und folgen bis dahin der Konfiguration der Installation.',
  'where.ownerOnly': 'Nur der Eigentümer kann sie ändern.',
  'where.edit': 'Ändern',
  'where.save': 'Speichern',
  'where.cancel': 'Abbrechen',
  'where.saved': 'Gespeichert.',
  'field.country': 'Land',
  'field.region': 'Region',
  'field.regionHint':
    'Ein ISO-3166-2-Code wie DE-BY für Bayern; der Ländercode für ein Land ohne Regionen.',
  'field.regionInvalid': 'Eine Region von {country}: {country} oder {country}-…',
  'field.timezone': 'Zeitzone',
  'field.currency': 'Währung',
  'field.locale': 'Standardsprache',
  'field.localeHint': 'für Mitglieder, die keine eigene gewählt haben',
  'field.address': 'Adresse',
  'field.street': 'Straße und Hausnummer',
  'field.postalCode': 'Postleitzahl',
  'field.postalCodeInvalid': 'Nur Buchstaben, Ziffern, Leerzeichen und Bindestriche',
  'field.locality': 'Ort',
  'value.none': 'nicht gesetzt',
} satisfies LocaleMessages<typeof householdMessages>
