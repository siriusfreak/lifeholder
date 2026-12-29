import type { LocaleMessages } from '../../i18n/messages.ts'
import type { personsMessages } from './HouseholdPersons.tsx'

// German of personsMessages (HouseholdPersons.tsx), loaded when German is first used.
export default {
  'persons.title': 'Personen',
  'persons.hint':
    'Alle, um die es in den Einträgen des Haushalts geht: die Mitglieder und Personen ohne Login (Kinder). Die Steuerschätzung wird auf den Beziehungen zwischen ihnen aufbauen.',
  'persons.child': 'Kind',
  'persons.adult': 'Erwachsener',
  'rel.married': '{a} und {b}: verheiratet',
  'rel.registered_partner': '{a} und {b}: eingetragene Lebenspartner',
  'rel.cohabiting': '{a} und {b}: zusammenlebend, nicht verheiratet',
  'rel.parent_of': '{a} ist Elternteil von {b}',
  'rel.since': 'seit {date}',
  'confirm.title': 'Bestätigen Sie Ihren Familienstand',
  'confirm.text':
    'Die Steuerschätzung behandelt {a} und {b} als Ehepaar (Zusammenveranlagung), daher hat lifeholder Sie als verheiratet erfasst. Stimmt das?',
  'confirm.married': 'Ja, verheiratet',
  'confirm.partner': 'Eingetragene Lebenspartnerschaft',
  'confirm.cohabiting': 'Nein, nicht verheiratet',
  'confirm.cohabitingHint':
    'Vorerst behandelt die Steuerschätzung einen Haushalt aus zwei Personen noch als Ehepaar; die Beziehung zählt, sobald Steuereinheiten kommen.',
  'confirm.failed': 'Das hat nicht geklappt: {reason}',
  someone: 'jemand',
} satisfies LocaleMessages<typeof personsMessages>
