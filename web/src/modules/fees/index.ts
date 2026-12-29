import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { feesKeys } from './keys.ts'

// «Комиссии» (ARCHITECTURE.md §9.46): what the household paid in fees over the last 12 months.
export default defineModule({
  id: 'fees',
  requires: ['fees'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'percent',
  hub: 'money',
  order: 51,
  path: '/money/analysis/fees',
  scope: 'scoped',
  // A page below «Анализ» (its card links here), not a tab of its own.
  tabs: [],
  routes: [
    {
      path: 'money/analysis/fees',
      lazy: async () => ({ Component: (await import('./FeesPage.tsx')).FeesPage }),
    },
  ],
  // The run's own changes come as fees.updated (debounced after bookings, broker events,
  // subscriptions and letters change).
  eventKinds: {
    'fees.*': [feesKeys.all],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.fees': 'Комиссии' },
    en: { 'area.fees': 'Fees' },
  }),
})
