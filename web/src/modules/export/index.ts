import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// The overview's queries, by name: the manifest is in the main bundle, the generated code is not.
const exportKey = serviceKey('lifeholder.export.v1.ExportService')

// «Экспорт архива» (ARCHITECTURE.md §9.61): the member's data as an open-format ZIP.
export default defineModule({
  id: 'export',
  requires: ['export'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'folder',
  hub: 'system',
  order: 50,
  path: '/system/export',
  scope: 'household',
  tabs: [{ id: 'export', labelKey: 'nav.title', path: '/system/export', group: 'data' }],
  routes: [
    {
      path: 'system/export',
      lazy: async () => ({ Component: (await import('./ExportPage.tsx')).ExportPage }),
    },
  ],
  eventKinds: {
    'export.*': [exportKey],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.export': 'Экспорт' },
    en: { 'area.export': 'Export' },
  }),
})
