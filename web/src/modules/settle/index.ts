import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// Every lifeholder.settle.v1 query, by service name: the manifest is in the main bundle, the
// generated code belongs to the page.
const settleKeys = { all: serviceKey('lifeholder.settle.v1.SettleService') }

// «План и капитал → Расчёты между нами» (ARCHITECTURE.md §9.54): shared household costs and the settle-up between the
// spouses.
export default defineModule({
  id: 'settle',
  requires: ['settle'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'split',
  hub: 'plan',
  order: 60,
  path: '/plan/settle',
  scope: 'household',
  routes: [
    {
      path: 'plan/settle',
      lazy: async () => ({ Component: (await import('./SettlePage.tsx')).SettlePage }),
    },
  ],
  // The runs' and the other member's changes come as settle.updated; the caller's own bookings
  // list follows finance's events.
  eventKinds: {
    'settle.*': [settleKeys.all],
    'finance.*': [settleKeys.all],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.settle': 'Взаиморасчёты' },
    en: { 'area.settle': 'Settlements' },
  }),
})
