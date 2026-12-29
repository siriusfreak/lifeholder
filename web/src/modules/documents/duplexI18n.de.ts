import type { LocaleMessages } from '../../i18n/messages.ts'
import type { duplexMessages } from './duplexI18n.ts'

// German of duplexMessages (duplexI18n.ts), loaded when German is first used.
export default {
  'card.title': 'Sieht nach einem doppelseitigen Scan aus: Vorder- und Rückseiten',
  'card.files': '„{fronts}“ — Vorderseiten, „{backs}“ — Rückseiten · Blätter: {n}',
  'card.order': 'Reihenfolge der Rückseiten: {order}',
  'order.reversed': 'umgekehrt',
  'order.same': 'gleich',
  'card.flip': 'Reihenfolge der Rückseiten umkehren',
  'card.drops': 'Leere Rückseiten werden entfernt: {n}',
  'card.noDrops': 'Keine leeren Rückseiten',
  'card.pages': 'Das Dokument wird {n} Seiten haben',
  'conf.high': 'Die Reihenfolge ist klar',
  'conf.medium': 'Die Reihenfolge stimmt wahrscheinlich',
  'conf.low': 'Prüfen Sie die Reihenfolge: wenige Anhaltspunkte',
  'card.accept': 'Vorder- und Rückseiten zusammenführen',
  'card.dismiss': 'Kein Paar',
  'card.merging': 'Wird zusammengeführt…',
  'card.failed': 'Hat nicht geklappt: {reason}',
  'card.front': 'Vorderseite {n}',
  'card.back': 'Rückseite {n}',
  'card.toggleDrop': 'Rückseite {n} entfernen oder behalten',
  'card.rotate': 'Rückseite {n} um 180° drehen',
  'card.dropped': 'entfernt',
  'card.thumbsLoading': 'Seiten werden geladen…',
  'card.thumbsFailed': 'Die Seiten haben sich nicht geöffnet; zusammenführen geht trotzdem.',
  'card.privacy':
    'Hat das Seitenmodell den Scan bereinigt (leere Seiten, Briefe), hat es die Seiten gesehen, wie sie sind — Dateien werden nicht maskiert.',
  'list.title': 'Doppelseitige Scans',
  'manual.open': 'Als doppelseitigen Scan zusammenführen',
  'manual.hint':
    'Dieses Dokument enthält die Vorderseiten; wählen Sie den Scan mit den Rückseiten. Die Seitenzahlen müssen übereinstimmen.',
  'manual.choose': 'Scan mit den Rückseiten…',
  'manual.none': 'Keine passenden Scans',
  'manual.isBacks': 'Dieses Dokument enthält die Rückseiten',
  'manual.go': 'Vorschau zeigen',
  'manual.close': 'Abbrechen',
  'lineage.title': 'Aus zwei Scans entstanden',
  'lineage.text':
    'Vorder- und Rückseiten wurden zusammengeführt. Die ursprünglichen Scans bleiben erhalten.',
  'lineage.undo': 'Wieder trennen',
  'lineage.undoConfirm':
    'Wieder trennen? Dieses Dokument wird gelöscht, und beide ursprünglichen Scans werden wieder normale Dokumente.',
  'lineage.hasParts': 'Machen Sie zuerst die Aufteilung dieses Dokuments in Briefe rückgängig.',
  'detect.go': 'Das Paar finden (Rückseiten)',
  'detect.queued': 'Das Paar wird gesucht… ein Vorschlag erscheint hier.',
  'profile.title': 'Doppelseitige Scans',
  'profile.intro':
    'Ein Scanner ohne Duplex: zuerst die Vorderseiten, dann der umgedrehte Stapel — die Rückseiten. Lifeholder findet solche Paare und bietet an, sie zusammenzuführen.',
  'profile.enabled': 'Nach Paaren suchen',
  'profile.pattern':
    'Dateiname des Scanners (regulärer Ausdruck, die erste Gruppe ist die Uhrzeit)',
  'profile.layout': 'Zeitformat im Dateinamen',
  'profile.layoutHint':
    'Wie der Scanner das Datum 2. Januar 2006, 15:04:05 schreibt. Zum Beispiel 20060102150405 für „scan_20261123143005.pdf“.',
  'profile.window': 'Abstand zwischen den Durchgängen, Sekunden',
  'profile.prior': 'Die Rückseiten kommen meist',
  'profile.auto': 'Automatisch zusammenführen',
  'profile.autoSoon': 'Noch nicht verfügbar: Sie führen jedes Paar selbst zusammen.',
  'profile.stats':
    'Wie vorgeschlagen zusammengeführt: {accepted}, mit der anderen Reihenfolge: {flipped}',
  'profile.save': 'Speichern',
  'profile.saved': 'Gespeichert',
  'profile.failed': 'Nicht gespeichert: {reason}',
} satisfies LocaleMessages<typeof duplexMessages>
