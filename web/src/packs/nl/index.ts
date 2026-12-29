import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { messages } from './i18n.ts'

// The Dutch pack's web part (ADR 0004 §10; packs/nl, docs/packs/nl.md): «Система → Нидерланды», the
// pack's disclaimer, what it covers and what it does not yet. Shown only while the server runs the
// pack (GetMe's packs list nl): a Dutch household.
export default defineModule({
  id: 'nl',
  requires: ['nl'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'info',
  hub: 'system',
  order: 90,
  path: '/system/nl',
  scope: 'household',
  routes: [
    {
      path: 'system/nl',
      lazy: async () => ({ Component: (await import('./NlPage.tsx')).NlPage }),
    },
  ],
  // The household line follows the household's settings.
  eventKinds: {
    'identity.household_updated': [serviceKey('lifeholder.identity.v1.IdentityService')],
  },
})
