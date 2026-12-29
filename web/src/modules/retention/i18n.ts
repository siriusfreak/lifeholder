import { defineMessages } from '../../i18n/messages.ts'

// «Хранить до» (§9.52). German legal terms (Festsetzungsfrist, Bescheid, Vorbehalt der Nachprüfung,
// Kontenklärung, Kaution, Urkunde) stay German in both languages (§9.8).
export const messages = defineMessages({
  en: {
    'nav.title': 'Keep until',
    'page.title': 'Keep until: papers and the shredder',
    'page.lead':
      'Which paper originals may be shredded now, which never, and until when to keep the rest. The rule follows the document type and links; each cites the law. Only papers with a digital copy and a recorded place are offered for shredding; the digital copy stays.',
    loading: 'Loading…',
    error: 'Could not load: {reason}',
    retry: 'Retry',
    failed: 'Failed: {reason}',

    'kpi.label': 'Paper originals',
    'kpi.shredded': 'Shredded',
    'col.document': 'Document',
    'col.rule': 'Rule',
    'col.until': 'Keep',
    'col.where': 'Where',
    'col.shredded': 'When and who',
    'kpi.may': 'May be shredded',
    'kpi.never': 'Never shred',
    'kpi.keep': 'Keep',

    'may.title': 'May be shredded now',
    'may.empty': 'Nothing to shred right now.',
    'may.shred': 'Shredded',
    'may.confirm': 'Is the paper “{title}” shredded? Its place is cleared, the digital copy stays.',
    'may.yes': 'Yes, shredded',
    'never.title': 'Never shred',
    'never.empty': 'No such documents yet.',
    'never.noPaper': 'no paper recorded',
    'keep.title': 'Keep',
    'keep.empty': 'No papers with a retention date.',
    'keep.until': 'until {date}',
    'keep.untilLatest': 'at the latest until {date}',
    'shredded.title': 'Shredded',
    'shredded.by': '{date} · {name}',
    'shredded.byMe': '{date} · you',
    'shredded.undo': 'Undo',
    'item.shared': 'shared',
    'item.year': '{year}',
    'notes.noRule': 'Papers without a rule: {count} — no retention date known, your call.',
    'notes.noCopy':
      'Papers without a digital copy: {count} — never offered for shredding (upload a scan first).',
    'notes.noPaper':
      'Documents with a retention rule but no recorded paper location: {count}. They are in neither «May be shredded» nor «Keep». Digital-only documents (from mail or portals) need no place; if you keep the paper original, note where it is on the document page, under «Paper original».',
    'may.emptyNoPaper': 'Nothing to shred right now among papers with a recorded place.',
    'keep.emptyNoPaper': 'No papers with a retention date and a recorded place.',
    'rules.title': 'Rules and laws',

    'rule.never_permit':
      'Passport, residence permit, naturalisation papers (Einbürgerung), driving licence',
    'rule.never_civil':
      'Certificates (Urkunden), school and work references (Zeugnisse), will, land register (Grundbuch)',
    'rule.payslip': 'Payslips — until the Kontenklärung',
    'rule.lease': 'Lease and Kaution — 6 months after the Kaution is repaid',
    'rule.handwerker': 'Handwerker invoice — 2 years after the year ends',
    'rule.tax_evidence': 'Tax Belege and the Bescheid — until the Festsetzungsfrist ends',
    'rule.invoice': 'Other invoices — 3-year limitation period',
    'rule.receipt': 'Receipts — 2-year warranty',

    'cond.kontenklaerung':
      'waiting for the Kontenklärung: the Versicherungsverlauf does not yet cover this year without gaps',
    'cond.owner_pension': 'the owner decides (their pension data)',
    'cond.kaution_open': 'the Kaution has not been repaid yet',
    'cond.kaution_untracked':
      'no Kaution from this landlord in “Owed to us” — nothing shows it came back',
    'cond.bescheid_missing': 'no Bescheid for {year} found yet',
    'cond.vorbehalt': 'the Bescheid is under Vorbehalt der Nachprüfung',
  },
  // Navigation and tab labels, in the main bundle in every locale; the rest loads on use.
  eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
  lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
})
