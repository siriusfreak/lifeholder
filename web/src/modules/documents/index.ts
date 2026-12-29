import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { calendarRpcKey, documentsRpcKey, driveRpcKey } from './keys.ts'
import { DOCUMENTS_DECISION_KINDS } from './kinds.ts'

export default defineModule({
  id: 'documents',
  requires: ['documents'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'doc',
  hub: 'papers',
  order: 10,
  path: '/papers/documents',
  // The header's Мои / Общие / Все narrows the list (papers/documents-list.html); a document's own
  // page shows the one record whoever owns it.
  scope: 'scoped',
  // No counter: the files that could not be read and the duplex pairs are counted once, on
  // «Входящие → Не распознано», where they are handled.
  tabs: [{ id: 'documents', labelKey: 'nav.title', path: '/papers/documents' }],
  routes: [
    {
      path: 'papers/documents',
      lazy: async () => ({ Component: (await import('./DocumentsPage.tsx')).DocumentsPage }),
    },
    {
      path: 'papers/documents/:id',
      lazy: async () => ({ Component: (await import('./DocumentPage.tsx')).DocumentPage }),
    },
  ],
  eventKinds: {
    'document.*': [documentsRpcKey],
    'drive.*': [driveRpcKey],
    'calendar.*': [calendarRpcKey],
    // Linking or revoking Google changes whether Drive and Calendar are connected.
    'mail.google_linked': [driveRpcKey, calendarRpcKey],
    'mail.google_needs_reauth': [driveRpcKey, calendarRpcKey],
    'mail.google_disconnected': [driveRpcKey, calendarRpcKey],
  },
  // How the decision queue («Нужно решить») shows this module's plans.
  decisionKinds: DOCUMENTS_DECISION_KINDS,
  // Drive, the passwords of protected PDFs and the calendar on Settings → Connections.
  settings: [
    {
      id: 'drive',
      section: 'connections',
      order: 20,
      load: async () => ({ default: (await import('./DriveSettingsCard.tsx')).DriveSettingsCard }),
    },
    {
      id: 'pdfPasswords',
      section: 'connections',
      order: 30,
      load: async () => ({ default: (await import('./PdfPasswordsCard.tsx')).PdfPasswordsCard }),
    },
    {
      id: 'calendar',
      section: 'connections',
      order: 40,
      load: async () => ({
        default: (await import('./CalendarSettingsCard.tsx')).CalendarSettingsCard,
      }),
    },
  ],
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.calendar': 'Календарь',
      'area.documents': 'Документы',
      'area.drive': 'Google Drive',
      'job.calendar.poll': 'Календарь: опрос всех',
      'job.calendar.sync': 'Календарь: синхронизация',
      'job.documents.duplex': 'Документы: поиск двусторонних сканов',
      'job.documents.duplex_merge': 'Документы: склейка двустороннего скана',
      'job.documents.epc': 'Документы: QR-код платежа',
      'job.documents.extract': 'Документы: распознавание документа',
      'job.documents.pages': 'Документы: разбивка скана',
      'job.drive.poll': 'Google Drive: опрос всех',
      'job.drive.sync': 'Google Drive: синхронизация',
    },
    en: {
      'area.calendar': 'Calendar',
      'area.documents': 'Documents',
      'area.drive': 'Google Drive',
      'job.calendar.poll': 'Calendar: poll everyone',
      'job.calendar.sync': 'Calendar: sync',
      'job.documents.duplex': 'Documents: find duplex scans',
      'job.documents.duplex_merge': 'Documents: merge a duplex scan',
      'job.documents.epc': 'Documents: payment QR code',
      'job.documents.extract': 'Documents: read a document',
      'job.documents.pages': 'Documents: split a scan',
      'job.drive.poll': 'Google Drive: poll everyone',
      'job.drive.sync': 'Google Drive: sync',
    },
  }),
})
