import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { receivablesRpcKey } from './keys.ts'
import { useAttentionCount } from './navCount.ts'

export default defineModule({
  id: 'receivables',
  requires: ['receivables'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'receipt',
  hub: 'obligations',
  order: 60,
  path: '/obligations/receivables',
  scope: 'scoped',
  routes: [
    {
      path: 'obligations/receivables',
      lazy: async () => ({
        Component: (await import('./ReceivablesPage.tsx')).ReceivablesPage,
      }),
    },
  ],
  // The run's own changes come as receivable.*; a new booking may settle one.
  eventKinds: {
    'receivable.*': [receivablesRpcKey],
    'finance.transaction_imported': [receivablesRpcKey],
  },
  useNavCount: useAttentionCount,
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.receivables': 'Долги мне' },
    en: { 'area.receivables': 'Owed to me' },
  }),
})
