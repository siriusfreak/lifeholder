import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { healthMessages } from './i18n.ts'

// German of healthMessages (i18n.ts), loaded when German is first used.
export default {
  'health.ok': 'Abruf in Ordnung',
  'health.okHint':
    'Der Kontostand der Bank stimmt mit den gespeicherten Buchungen überein, und die Synchronisierung ist aktuell.',
  'health.drift': 'weicht um {amount} ab',
  'health.driftHint':
    'Die Bank meldet {reported}, die Buchungen ergeben {computed}. Wahrscheinlich hat die Bank eine Buchung ausgelassen, oder eine wurde doppelt gespeichert.',
  'health.stale': 'nicht synchronisiert seit {date}',
  'health.staleHint':
    'Seit mehr als 72 Stunden keine erfolgreiche Synchronisierung, obwohl die Bankzustimmung gilt.',
  'health.gap': 'keine Buchungen seit {date}',
  'health.gapHint': 'Seit {n} Tagen keine Buchungen — viel länger als üblich auf diesem Konto.',
  'health.duplicates': 'mögliche Dubletten: {n}',
  'health.duplicatesHint':
    'Prüfen Sie sie unter Prüfung: eine Buchung wurde vielleicht doppelt gespeichert.',
  'health.accept': 'Saldo übernehmen',
  'health.acceptHint':
    'Den Kontostand der Bank als richtig übernehmen: der Unterschied ist geklärt.',
  'health.failed': 'Das hat nicht geklappt: {reason}',
  'debit.title': 'Zu prüfende Lastschriften',
  'debit.hint':
    'Eine Lastschrift von einem neuen Gläubiger oder deutlich über dem üblichen Betrag. Mit Mandat erstattet die Bank sie binnen 8 Wochen (§675x BGB), ohne binnen 13 Monaten.',
  'debit.reason.new_creditor': 'neuer Gläubiger',
  'debit.reason.new_mandate': 'neues Mandat',
  'debit.reason.amount_jump': 'über dem üblichen (meist {median})',
  'debit.returnBy': 'Erstattung bis {date}',
  'debit.returnByHint': 'Der letzte Tag, an dem Sie die Bank um Erstattung bitten können.',
  'debit.overdue': 'Erstattungsfrist endete {date}',
  'debit.ok': 'Sieht gut aus',
  'debit.open': 'Buchung',
  'debit.shared': 'Gemeinschaftskonto',
} satisfies LocaleMessages<typeof healthMessages>
