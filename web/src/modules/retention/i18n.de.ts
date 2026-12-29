import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts), loaded when German is first used.
export default {
  'page.title': 'Aufbewahren bis: Papiere und der Aktenvernichter',
  'page.lead':
    'Welche Papieroriginale jetzt vernichtet werden dürfen, welche nie und bis wann der Rest aufzubewahren ist. Die Regel folgt dem Dokumenttyp und den Verknüpfungen; jede nennt das Gesetz. Zum Vernichten werden nur Papiere mit einer digitalen Kopie und einem erfassten Aufbewahrungsort angeboten; die digitale Kopie bleibt.',
  loading: 'Wird geladen…',
  error: 'Konnte nicht geladen werden: {reason}',
  retry: 'Erneut versuchen',
  failed: 'Fehlgeschlagen: {reason}',
  'kpi.label': 'Papieroriginale',
  'kpi.shredded': 'Vernichtet',
  'col.document': 'Dokument',
  'col.rule': 'Regel',
  'col.until': 'Aufbewahren',
  'col.where': 'Wo',
  'col.shredded': 'Wann und wer',
  'kpi.may': 'Darf vernichtet werden',
  'kpi.never': 'Nie vernichten',
  'kpi.keep': 'Aufbewahren',
  'may.title': 'Darf jetzt vernichtet werden',
  'may.empty': 'Gerade ist nichts zu vernichten.',
  'may.shred': 'Vernichtet',
  'may.confirm':
    'Ist das Papier „{title}“ vernichtet? Sein Aufbewahrungsort wird geleert, die digitale Kopie bleibt.',
  'may.yes': 'Ja, vernichtet',
  'never.title': 'Nie vernichten',
  'never.empty': 'Noch keine solchen Dokumente.',
  'never.noPaper': 'kein Papier erfasst',
  'keep.title': 'Aufbewahren',
  'keep.empty': 'Keine Papiere mit einem Aufbewahrungsdatum.',
  'keep.until': 'bis {date}',
  'keep.untilLatest': 'spätestens bis {date}',
  'shredded.title': 'Vernichtet',
  'shredded.by': '{date} · {name}',
  'shredded.byMe': '{date} · Sie',
  'shredded.undo': 'Rückgängig',
  'item.shared': 'geteilt',
  'item.year': '{year}',
  'notes.noRule':
    'Papiere ohne Regel: {count}: kein Aufbewahrungsdatum bekannt, Ihre Entscheidung.',
  'notes.noCopy':
    'Papiere ohne digitale Kopie: {count}: werden nie zum Vernichten angeboten (laden Sie zuerst einen Scan hoch).',
  'notes.noPaper':
    'Dokumente mit Aufbewahrungsregel, aber ohne erfassten Ort des Papiers: {count}. Sie stehen weder unter „Darf vernichtet werden“ noch unter „Aufbewahren“. Rein digitale Dokumente (aus der Post oder Portalen) brauchen keinen Ort; bewahren Sie das Papieroriginal auf, notieren Sie auf der Seite des Dokuments unter „Papieroriginal“, wo es liegt.',
  'may.emptyNoPaper': 'Unter den Papieren mit erfasstem Ort ist gerade nichts zu vernichten.',
  'keep.emptyNoPaper': 'Keine Papiere mit Aufbewahrungsdatum und erfasstem Ort.',
  'rules.title': 'Regeln und Gesetze',
  'rule.never_permit': 'Pass, Aufenthaltstitel, Einbürgerungsunterlagen, Führerschein',
  'rule.never_civil': 'Urkunden, Schul- und Arbeitszeugnisse, Testament, Grundbuch',
  'rule.payslip': 'Gehaltsabrechnungen: bis zur Kontenklärung',
  'rule.lease': 'Mietvertrag und Kaution: 6 Monate nach Rückzahlung der Kaution',
  'rule.handwerker': 'Handwerkerrechnung: 2 Jahre nach Jahresende',
  'rule.tax_evidence': 'Steuerbelege und der Bescheid: bis zum Ende der Festsetzungsfrist',
  'rule.invoice': 'Sonstige Rechnungen: Verjährungsfrist von 3 Jahren',
  'rule.receipt': 'Kassenbons: 2 Jahre Gewährleistung',
  'cond.kontenklaerung':
    'wartet auf die Kontenklärung: Der Versicherungsverlauf deckt dieses Jahr noch nicht lückenlos ab',
  'cond.owner_pension': 'Der Eigentümer entscheidet (seine Rentendaten)',
  'cond.kaution_open': 'Die Kaution wurde noch nicht zurückgezahlt',
  'cond.kaution_untracked':
    'keine Kaution dieses Vermieters unter „Was uns geschuldet wird“: Nichts zeigt, dass sie zurückkam',
  'cond.bescheid_missing': 'noch kein Bescheid für {year} gefunden',
  'cond.vorbehalt': 'Der Bescheid steht unter dem Vorbehalt der Nachprüfung',
} satisfies LocaleMessages<typeof messages>
