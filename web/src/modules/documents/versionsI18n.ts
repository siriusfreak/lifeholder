import { defineMessages } from '../../i18n/messages.ts'

// Versions and the paper original in the document viewer (§9.44).
export const versionMessages = defineMessages({
  en: {
    'ver.title': 'Versions',
    'ver.none': 'No other versions.',
    'ver.current': 'current',
    'ver.this': 'this document',
    'ver.auto': 'found automatically',
    'ver.manual': 'linked by hand',
    'ver.newer': 'A newer version of this document exists.',
    'ver.openNewer': 'Open the current one',
    'ver.link': 'This is a new version of…',
    'ver.linkChoose': 'Choose the earlier version',
    'ver.linkSave': 'Link',
    'ver.unlink': 'Unlink from the earlier version',
    'ver.failed': 'Failed: {reason}',
    'orig.title': 'Paper original',
    'orig.label': 'Where the original is kept',
    'orig.placeholder': 'e.g. «Folder Versicherungen, section 3»',
    'orig.save': 'Save',
    'orig.saved': 'Saved',
    'orig.none': 'No place given.',
    'orig.keep.testament':
      'A handwritten will is the signed handwritten original itself; a copy does not replace it.',
    'orig.keep.will_notarial':
      'A notarial will or Erbvertrag is held in official custody; keep the Hinterlegungsschein and a copy.',
    'orig.keep.residence': 'Passport and Aufenthaltstitel must be shown in the original on demand.',
    'orig.keep.civil_status':
      'The Ausländerbehörde and the Einbürgerung ask for certificates in the original.',
    'orig.keep.pension': 'Evidence for clarifying the pension account (Kontenklärung).',
    'orig.keep.signed_contract':
      'Only the signed original fully proves the declarations; a scan is a copy.',
  },
  lazy: import.meta.glob('./versionsI18n.[a-z][a-z].ts', { import: 'default' }),
})
