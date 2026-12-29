import { defineModule } from '../../app/module.ts'
import { messages } from './i18n.ts'
import { pricesKeys } from './keys.ts'

// «История цен» (ARCHITECTURE.md §9.44): unit prices per product from receipt lines.
export default defineModule({
  id: 'prices',
  requires: ['prices'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'tag',
  hub: 'money',
  order: 52,
  path: '/money/analysis/prices',
  scope: 'household',
  // A page below «Анализ» (its card links here), not a tab of its own.
  tabs: [],
  routes: [
    {
      path: 'money/analysis/prices',
      lazy: async () => ({ Component: (await import('./PricesPage.tsx')).PricesPage }),
    },
  ],
  eventKinds: {
    'document.*': [pricesKeys.all],
    'mail.*': [pricesKeys.all],
  },
})
