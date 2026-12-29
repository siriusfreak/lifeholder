import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { shipmentsRpcKey } from './keys.ts'
import { SHIPMENTS_DECISION_KINDS } from './kinds.ts'
import { useOverdueReturns } from './navCount.ts'

// «Гарантии и возвраты» (roadmap #14, ARCHITECTURE.md §9.21) with the parcels (§9.9): orders from
// mail with their delivery and warranty dates, returns waiting for the refund, parcels on the way.
export default defineModule({
  id: 'warranty',
  requires: ['shipments'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'box',
  hub: 'obligations',
  order: 50,
  path: '/obligations/warranty',
  scope: 'household',
  routes: [
    {
      path: 'obligations/warranty',
      lazy: async () => ({ Component: (await import('./WarrantyPage.tsx')).WarrantyPage }),
    },
  ],
  // shipment.* covers the parcels, the purchases (shipment.purchase_updated, return and refund
  // events); a new order mail adds a purchase, a task closes a return's to-do.
  eventKinds: {
    'shipment.*': [shipmentsRpcKey],
    'mail.order_extracted': [shipmentsRpcKey],
    'task.*': [shipmentsRpcKey],
  },
  useNavCount: useOverdueReturns,
  // How the decision queue and the page's «Предложения агента» show this module's plans.
  decisionKinds: SHIPMENTS_DECISION_KINDS,
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.shipment': 'Посылки',
      'area.shipments': 'Посылки',
      'job.shipments.poll': 'DHL: опрос посылок',
      'job.shipments.poll_user': 'DHL: опрос посылок',
      'job.shipments.track': 'DHL: отслеживание посылки',
    },
    en: {
      'area.shipment': 'Parcels',
      'area.shipments': 'Parcels',
      'job.shipments.poll': 'DHL: poll parcels',
      'job.shipments.poll_user': 'DHL: poll parcels',
      'job.shipments.track': 'DHL: track a parcel',
    },
  }),
})
