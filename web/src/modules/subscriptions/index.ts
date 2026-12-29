import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { subsRpcKeys } from './keys.ts'
import { SUBS_DECISION_KINDS } from './kinds.ts'
import { useSuggestedCount } from './navCount.ts'

export default defineModule({
  id: 'subscriptions',
  requires: ['subscriptions'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'repeat',
  hub: 'obligations',
  order: 10,
  path: '/obligations/subscriptions',
  scope: 'scoped',
  tabs: [
    {
      id: 'subscriptions',
      labelKey: 'tabs.subs',
      path: '/obligations/subscriptions',
      end: true,
      count: true,
    },
    {
      id: 'contracts',
      labelKey: 'tabs.contracts',
      path: '/obligations/contracts',
      order: 11,
    },
  ],
  routes: [
    {
      path: 'obligations/subscriptions',
      lazy: async () => ({
        Component: (await import('./SubscriptionsPage.tsx')).SubscriptionsPage,
      }),
    },
    {
      // «Договоры»: the contracts register over the same subscriptions.
      path: 'obligations/contracts',
      lazy: async () => ({
        Component: (await import('./ContractsPage.tsx')).ContractsPage,
      }),
    },
  ],
  // subscription.* (detected, alerts, edits) and the inputs that move them: bookings and receipts;
  // actions.* when a plan of the module is decided.
  eventKinds: {
    'subscription.*': subsRpcKeys,
    'finance.transaction_imported': subsRpcKeys,
    'finance.account_updated': subsRpcKeys,
  },
  useNavCount: useSuggestedCount,
  // How the decision queue and the page's «Предложения агента» show this module's plans.
  decisionKinds: SUBS_DECISION_KINDS,
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.subscriptions': 'Подписки',
      'job.subscriptions.detect': 'Подписки: поиск подписок',
    },
    en: {
      'area.subscriptions': 'Subscriptions',
      'job.subscriptions.detect': 'Subscriptions: find subscriptions',
    },
  }),
})
