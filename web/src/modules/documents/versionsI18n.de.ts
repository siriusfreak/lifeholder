import type { LocaleMessages } from '../../i18n/messages.ts'
import type { versionMessages } from './versionsI18n.ts'

// German of versionMessages (versionsI18n.ts), loaded when German is first used.
export default {
  'ver.title': 'Versionen',
  'ver.none': 'Keine anderen Versionen.',
  'ver.current': 'aktuell',
  'ver.this': 'dieses Dokument',
  'ver.auto': 'automatisch gefunden',
  'ver.manual': 'von Hand verknüpft',
  'ver.newer': 'Es gibt eine neuere Version dieses Dokuments.',
  'ver.openNewer': 'Die aktuelle öffnen',
  'ver.link': 'Das ist eine neue Version von…',
  'ver.linkChoose': 'Frühere Version wählen',
  'ver.linkSave': 'Verknüpfen',
  'ver.unlink': 'Von der früheren Version lösen',
  'ver.failed': 'Fehlgeschlagen: {reason}',
  'orig.title': 'Papieroriginal',
  'orig.label': 'Wo das Original liegt',
  'orig.placeholder': 'z. B. «Ordner Versicherungen, Fach 3»',
  'orig.save': 'Speichern',
  'orig.saved': 'Gespeichert',
  'orig.none': 'Kein Ort angegeben.',
  'orig.keep.testament':
    'Ein handschriftliches Testament ist das unterschriebene handschriftliche Original selbst; eine Kopie ersetzt es nicht.',
  'orig.keep.will_notarial':
    'Ein notarielles Testament oder ein Erbvertrag wird amtlich verwahrt; bewahren Sie den Hinterlegungsschein und eine Kopie auf.',
  'orig.keep.residence': 'Pass und Aufenthaltstitel sind auf Verlangen im Original vorzuzeigen.',
  'orig.keep.civil_status':
    'Die Ausländerbehörde und die Einbürgerung verlangen Urkunden im Original.',
  'orig.keep.pension': 'Nachweise für die Klärung des Rentenkontos (Kontenklärung).',
  'orig.keep.signed_contract':
    'Nur das unterschriebene Original beweist die Erklärungen voll; ein Scan ist eine Kopie.',
} satisfies LocaleMessages<typeof versionMessages>
