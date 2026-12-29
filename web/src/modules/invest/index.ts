import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { INVEST_DECISION_KINDS } from './kinds.ts'
import { navMessages } from './navI18n.ts'

// Every lifeholder.invest.v1 query, by service name: the manifest is in the main bundle, the
// generated code belongs to the page.
const investKeys = { all: serviceKey('lifeholder.invest.v1.InvestService') }

export default defineModule({
  id: 'invest',
  requires: ['invest'],
  messages: navMessages,
  navLabelKey: 'nav.title',
  icon: 'trend',
  hub: 'plan',
  order: 40,
  path: '/plan/invest',
  scope: 'scoped',
  routes: [
    {
      path: 'plan/invest',
      lazy: async () => ({ Component: (await import('./InvestPage.tsx')).InvestPage }),
    },
    // Операции · Дивиденды · Налоги · Импорт, each its own address (InvestPage.tsx).
    {
      path: 'plan/invest/:view',
      lazy: async () => ({ Component: (await import('./InvestPage.tsx')).InvestPage }),
    },
  ],
  // Every invest.* event (imports, positions, accounts, instruments, the IBKR connection) can change
  // any of the module's views.
  eventKinds: { 'invest.*': [investKeys.all] },
  // How the decision queue and the page's «Предложения агента» show this module's plans.
  decisionKinds: INVEST_DECISION_KINDS,
  // The broker connections on Settings → Connections are the ibkr plugin's card (plugins/ibkr/web).
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.invest': 'Инвестиции',
      'job.invest.ibkr_daily': 'Interactive Brokers: ежедневная выгрузка',
      'job.invest.ibkr_sync': 'Interactive Brokers: синхронизация',
      'job.invest.pdf_extract': 'Инвестиции: распознавание выписки',
    },
    en: {
      'area.invest': 'Investments',
      'job.invest.ibkr_daily': 'Interactive Brokers: daily download',
      'job.invest.ibkr_sync': 'Interactive Brokers: sync',
      'job.invest.pdf_extract': 'Investments: read a statement',
    },
  }),
})
