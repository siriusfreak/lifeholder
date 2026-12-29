import type { LocaleMessages } from '../../i18n/messages.ts'
import type { previewMessages } from './BrokerPreview.tsx'

// German of previewMessages (BrokerPreview.tsx), loaded when German is first used.
export default {
  'bp.toggle': 'Erst zeigen, was hinzugefügt wird',
  'bp.loading': '„{file}“ wird gelesen…',
  'bp.title': 'Vorschau von „{file}“ → {account}',
  'bp.counts': 'Neu: {new} · bekannt: {dup} · keine Ereignisse: {skipped}',
  'bp.possible':
    'Vielleicht schon aus einem PDF bekannt: {n} — Haken entfernen, wenn es dasselbe Geschäft ist, sonst zählt es doppelt.',
  'bp.include': 'Ereignis {n} importieren',
  'bp.status.new': 'neu',
  'bp.status.duplicate': 'bekannt',
  'bp.status.skipped': 'übersprungen',
  'bp.fromPdf': 'sieht aus wie ein Ereignis aus einem PDF',
  'bp.commit': '{n} importieren',
  'bp.cancel': 'Abbrechen',
} satisfies LocaleMessages<typeof previewMessages>
