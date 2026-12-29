import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// The overview's queries, by name: the manifest is in the main bundle, the generated code is not.
const permitsKey = serviceKey('lifeholder.permits.v1.PermitsService')

export default defineModule({
  id: 'permits',
  requires: ['permits'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'id',
  hub: 'papers',
  order: 20,
  path: '/papers/permits',
  scope: 'household',
  tabs: [{ id: 'permits', labelKey: 'nav.tab', path: '/papers/permits' }],
  routes: [
    {
      path: 'papers/permits',
      lazy: async () => ({ Component: (await import('./PermitsPage.tsx')).PermitsPage }),
    },
  ],
  // The check's own changes come as permits.*; a new document may hold a card.
  eventKinds: { 'permits.*': [permitsKey], 'document.extracted': [permitsKey] },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.permits': 'ВНЖ' },
    en: { 'area.permits': 'Permits' },
  }),
})
