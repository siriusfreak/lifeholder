import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { dunningRpcKey } from './keys.ts'
import { useCourtCount } from './navCount.ts'

export default defineModule({
  id: 'dunning',
  requires: ['dunning'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'alert',
  hub: 'obligations',
  order: 70,
  path: '/obligations/dunning',
  scope: 'household',
  routes: [
    {
      path: 'obligations/dunning',
      lazy: async () => ({
        Component: (await import('./DunningPage.tsx')).DunningPage,
      }),
    },
  ],
  // The run's own changes come as dunning.updated; a new booking may be the payment.
  eventKinds: {
    'dunning.*': [dunningRpcKey],
    'finance.transaction_imported': [dunningRpcKey],
  },
  useNavCount: useCourtCount,
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.dunning': 'Напоминания об оплате' },
    en: { 'area.dunning': 'Payment reminders' },
  }),
})
