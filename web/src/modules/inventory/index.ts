import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// Every lifeholder.inventory.v1 query (by name: the manifest is in the main bundle).
const inventoryRpcKey = serviceKey('lifeholder.inventory.v1.InventoryService')

// «Имущество» (backlog item 12, ARCHITECTURE.md §9.33): home inventory, the Hausrat sum check and
// the claim pack.
export default defineModule({
  id: 'inventory',
  requires: ['inventory'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'sofa',
  hub: 'obligations',
  order: 40,
  path: '/obligations/inventory',
  scope: 'household',
  routes: [
    {
      path: 'obligations/inventory',
      lazy: async () => ({ Component: (await import('./InventoryPage.tsx')).InventoryPage }),
    },
  ],
  // inventory.* covers items, attachments and the Hausrat data; an order's warranty change and a
  // document's visibility change move what the list shows.
  eventKinds: {
    'inventory.*': [inventoryRpcKey],
    'shipment.purchase_updated': [inventoryRpcKey],
    'document.updated': [inventoryRpcKey],
    'document.deleted': [inventoryRpcKey],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.inventory': 'Вещи' },
    en: { 'area.inventory': 'Belongings' },
  }),
})
