import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { MONEY_DECISION_KINDS } from './decisions/kinds.ts'
import { forecastKeys } from './forecast/queries.ts'
import { messages } from './i18n.ts'
import { financeKeys, financeRpcKeys, reviewCountKeys } from './keys.ts'
import { useReviewCount } from './navCount.ts'

// The services of «Анализ», by name: their generated code belongs to the page.
const REPORTS = serviceKey('lifeholder.reports.v1.ReportService')
const FEES = serviceKey('lifeholder.fees.v1.FeeService')
const PRICES = serviceKey('lifeholder.prices.v1.PriceService')

export default defineModule({
  id: 'money',
  requires: ['finance'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'card',
  hub: 'money',
  order: 10,
  path: '/money',
  scope: 'scoped',
  // Деньги (PLAN §3 Этап 3): Транзакции · Чеки и счета · На проверке (one queue) · Счета · Анализ;
  // rules and saved views are the hub's «Настроить», the forecast is in «План и капитал».
  tabs: [
    { id: 'transactions', labelKey: 'tab.transactions', path: '/money', end: true, order: 10 },
    { id: 'receipts', labelKey: 'tab.receipts', path: '/money/receipts', order: 20 },
    { id: 'review', labelKey: 'tab.review', path: '/money/review', count: true, order: 30 },
    // The cash wallets are a part of Счета (the old /money/cash lands there).
    {
      id: 'accounts',
      labelKey: 'tab.accounts',
      path: '/money/accounts',
      also: ['/money/cash'],
      order: 40,
    },
    { id: 'analysis', labelKey: 'tab.analysis', path: '/money/analysis', order: 50 },
    { id: 'rules', labelKey: 'tab.rules', path: '/money/rules', settings: true },
    { id: 'views', labelKey: 'tab.views', path: '/money/views', settings: true },
    { id: 'forecast', labelKey: 'tab.forecast', path: '/plan/forecast', hub: 'plan', order: 20 },
  ],
  routes: [
    {
      path: 'money',
      lazy: async () => ({ Component: (await import('./MoneyPage.tsx')).MoneyLayout }),
      children: [
        {
          index: true,
          lazy: async () => ({
            Component: (await import('./views/TransactionsView.tsx')).TransactionsView,
          }),
        },
        {
          path: 'receipts',
          lazy: async () => ({ Component: (await import('./ReceiptsTab.tsx')).ReceiptsTab }),
        },
        {
          path: 'review',
          lazy: async () => ({
            Component: (await import('./review/ReviewQueue.tsx')).ReviewQueue,
          }),
        },
        // The category check and the stories are kinds of the one queue now.
        {
          path: 'categories',
          lazy: async () => ({ Component: (await import('./moved.tsx')).ToCategoryCheck }),
        },
        {
          path: 'stories',
          lazy: async () => ({ Component: (await import('./moved.tsx')).ToStories }),
        },
        {
          path: 'accounts',
          lazy: async () => ({ Component: (await import('./AccountsTab.tsx')).AccountsTab }),
        },
        {
          path: 'analysis',
          lazy: async () => ({
            Component: (await import('./analysis/AnalysisPage.tsx')).AnalysisPage,
          }),
        },
        // The rules are a part of «⚙ Настроить» (the drawer opens over Транзакции).
        {
          path: 'rules',
          lazy: async () => ({ Component: (await import('./moved.tsx')).ToRules }),
        },
        {
          path: 'views',
          lazy: async () => ({ Component: (await import('./ops/ViewsTab.tsx')).ViewsTab }),
        },
      ],
    },
    {
      // The forecast is a page of «План и капитал», outside the money layout.
      path: 'plan/forecast',
      lazy: async () => ({
        Component: (await import('./forecast/ForecastPage.tsx')).ForecastPage,
      }),
    },
  ],
  // Every finance.* event (transactions imported or categorised, accounts, bank links, consent
  // reminders) refreshes the module's queries, the forecast's (ForecastService) included.
  eventKinds: {
    // The review is computed from bookings (stories, pairs, categories), payslips and
    // subscriptions; the fees follow their own run (fees.updated), prices the receipts.
    'finance.*': [financeKeys.all, ...financeRpcKeys, forecastKeys.all, REPORTS],
    'payroll.*': [forecastKeys.all, REPORTS],
    'subscription.*': [forecastKeys.all, REPORTS],
    'fees.*': [FEES],
    'document.*': [PRICES],
    'mail.*': [PRICES],
    // The money plans are a part of «На проверке»: its badge counts them.
    'actions.*': [reviewCountKeys],
  },
  useNavCount: useReviewCount,
  // «⚙ Настроить» of Деньги: rules, saved views, merchants never guessed, the monthly review.
  configure: { load: () => import('./configure/ConfigureDrawer.tsx') },
  // How the decision queue («Нужно решить», «На проверке», the assistant) renders this module's
  // plans: decisions/kinds.ts.
  decisionKinds: MONEY_DECISION_KINDS,
  // The bank connections on Settings → Connections are the enablebanking plugin's card
  // (plugins/enablebanking/web).
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.finance': 'Банки',
      'area.forecast': 'Прогноз',
      'area.fx': 'Курсы валют',
      'area.reports': 'Отчёты',
      'job.finance.categorize': 'Банки: категории платежей',
      'job.finance.complete_link': 'Банки: подключение банка',
      'job.finance.match_receipts': 'Банки: привязка чеков',
      'job.finance.pair_transfers': 'Банки: поиск переводов между счетами',
      'job.finance.periodic_sync': 'Банки: плановая синхронизация',
      'job.finance.resync_user': 'Банки: повторная синхронизация',
      'job.finance.sync_account': 'Банки: синхронизация счёта',
      'job.finance.sync_user': 'Банки: синхронизация счетов',
      'job.fx.sync': 'Курсы ЕЦБ: загрузка',
    },
    en: {
      'area.finance': 'Banks',
      'area.forecast': 'Forecast',
      'area.fx': 'Exchange rates',
      'area.reports': 'Reports',
      'job.finance.categorize': 'Banks: categorise payments',
      'job.finance.complete_link': 'Banks: connect a bank',
      'job.finance.match_receipts': 'Banks: match receipts',
      'job.finance.pair_transfers': 'Banks: find transfers between accounts',
      'job.finance.periodic_sync': 'Banks: scheduled sync',
      'job.finance.resync_user': 'Banks: sync again',
      'job.finance.sync_account': 'Banks: sync an account',
      'job.finance.sync_user': 'Banks: sync accounts',
      'job.fx.sync': 'ECB rates: download',
    },
  }),
})
