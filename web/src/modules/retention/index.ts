import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// The overview's queries, by name: the manifest is in the main bundle, the generated code is not.
const retentionKey = serviceKey('lifeholder.retention.v1.RetentionService')

// «Хранить до» (ARCHITECTURE.md §9.52): which paper originals may be shredded, which never.
export default defineModule({
  id: 'retention',
  requires: ['retention'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'archive',
  hub: 'system',
  order: 51,
  path: '/system/retention',
  scope: 'household',
  tabs: [{ id: 'retention', labelKey: 'nav.title', path: '/system/retention', group: 'data' }],
  routes: [
    {
      path: 'system/retention',
      lazy: async () => ({ Component: (await import('./RetentionPage.tsx')).RetentionPage }),
    },
  ],
  // A shred mark, and any document change (type, date, paper location, sharing).
  eventKinds: {
    'retention.*': [retentionKey],
    'document.*': [retentionKey],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.retention': 'Сроки хранения' },
    en: { 'area.retention': 'Retention' },
  }),
})
