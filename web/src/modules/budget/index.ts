import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { budgetKeys } from './keys.ts'
import { BUDGET_DECISION_KINDS } from './kinds.ts'

export default defineModule({
  id: 'budget',
  requires: ['budget'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'pie',
  hub: 'plan',
  order: 10,
  path: '/plan/budget',
  // Мои / Общие / Все narrow the household's overview on the page (GetBudgetOverview takes no
  // scope): the caller's own envelopes, the shared ones, or all.
  scope: 'scoped',
  routes: [
    {
      path: 'plan/budget',
      lazy: async () => ({ Component: (await import('./BudgetPage.tsx')).BudgetPage }),
    },
  ],
  // Spending is computed from bookings and the pay day from salary matches; the module's own
  // changes (settings, envelopes, pots, the partner's shared allowance total) come as budget.*.
  eventKinds: {
    'budget.*': [budgetKeys.all],
    'finance.transaction_imported': [budgetKeys.all],
    'finance.transaction_categorized': [budgetKeys.all],
    'finance.account_updated': [budgetKeys.all],
  },
  // How the decision queue and the page's «Предложения агента» show this module's plans.
  decisionKinds: BUDGET_DECISION_KINDS,
  // «⚙ Настроить» of «План и капитал»: the budget period (PLAN §3 stage 5: not a card on the page).
  // Only on «Бюджет» and «Прогноз», each opening its own part.
  configure: {
    load: () => import('./ConfigureDrawer.tsx'),
    part: 'period',
    pages: { '/plan/budget': 'period', '/plan/forecast': 'thresholds' },
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.budget': 'Бюджет' },
    en: { 'area.budget': 'Budget' },
  }),
})
