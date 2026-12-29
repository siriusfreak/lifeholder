import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// Every lifeholder.rent.v1 query (by name: the manifest is in the main bundle).
const rentRpcKey = serviceKey('lifeholder.rent.v1.RentService')

export default defineModule({
  id: 'rent',
  requires: ['rent'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'home',
  hub: 'obligations',
  order: 20,
  path: '/obligations/rent',
  scope: 'household',
  routes: [
    {
      path: 'obligations/rent',
      lazy: async () => ({ Component: (await import('./RentPage.tsx')).RentPage }),
    },
  ],
  // The run's and the partner's changes come as rent.updated; new bookings and documents may add
  // steps and statements.
  eventKinds: {
    'rent.*': [rentRpcKey],
    'finance.transaction_imported': [rentRpcKey],
    'document.extracted': [rentRpcKey],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.rent': 'Аренда' },
    en: { 'area.rent': 'Rent' },
  }),
})
