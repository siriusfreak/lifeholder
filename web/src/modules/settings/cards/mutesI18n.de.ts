import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { mutesMessages } from './mutesI18n.ts'

// German of mutesMessages (mutesI18n.ts), loaded when German is first used.
export default {
  'mutes.title': 'Ruhiger',
  'mutes.intro':
    'Benachrichtigungen zu einer Ursache (etwa einer fehlgeschlagenen Lastschrift) kommen als eine Nachricht. Stummgeschaltete Arten werden nicht mehr gesendet — die Aufgaben bleiben in den Listen, der Zusammenfassung und dem Kalender.',
  'mutes.none': 'Nichts ist stummgeschaltet.',
  'mutes.suggest':
    'Sie haben die letzten {n} davon verworfen, ohne sie zu erledigen — nicht mehr senden?',
  'mutes.mute': 'Stummschalten',
  'mutes.decline': 'Behalten',
  'mutes.unmute': 'Wieder senden',
  'mutes.forget': 'Die Wahl vergessen',
  'mutes.muted': 'stummgeschaltet',
  'mutes.declined': 'behalten',
  'mutes.example': 'z. B. {label}',
  'mutes.confirm': '„{kind}“ nicht mehr senden?',
  'mutes.cancel': 'Abbrechen',
  'mutes.done': 'Fertig: „{kind}“ ist stummgeschaltet.',
  'kind.task': 'Neue Aufgaben',
  'kind.task.user': 'Von Ihrem Partner hinzugefügte Aufgaben',
  'kind.task.action': 'Aufgaben aus Regeln und Chat',
  'kind.taskOf': 'Aufgaben: {name}',
  'kind.tax.deadline_upcoming': 'Steuerfristen',
  'kind.finance.consent_expiring': 'Bankzustimmung läuft ab',
  'kind.subscription.cancellation_due': 'Letzter Tag zum Kündigen eines Abos',
  'kind.subscription.price_changed': 'Abo ist teurer geworden',
  'kind.subscription.charge_missing': 'Erwartete Abbuchung fehlt',
  'kind.subscription.charged_twice': 'Doppelt abgebucht',
  'log.merged': 'zusammengefasst',
  'log.muted': 'stummgeschaltet',
} satisfies LocaleMessages<typeof mutesMessages>
