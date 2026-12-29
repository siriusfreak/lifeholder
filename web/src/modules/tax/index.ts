import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { TAX_DECISION_KINDS } from './kinds.ts'
import { manifestMessages, TAX_RPC_SERVICES } from './manifestMessages.ts'
import { TAX_BASE } from './paths.ts'

// Every tax query: the core's and the seven modules' RPC services by name.
const taxQueries = TAX_RPC_SERVICES.map(serviceKey)

const page = async () => ({ Component: (await import('./TaxPage.tsx')).TaxPage })
const redirect = async () => ({ Component: (await import('./TaxRedirect.tsx')).TaxRedirect })

// «Бумаги и дела → Налоги» (papers/tax.html, PLAN §2.2): four views of a year at
// /papers/tax/:year/:view[/:section] (paths.ts). /papers/tax, /papers/tax/:year, the old
// ?view= addresses and /nebenkosten redirect there once the years are known.
export default defineModule({
  id: 'tax',
  // The server's optional tax unit (ADR 0001 §6: a disabled unit's web module is not shown). The
  // seven register units it reads (taxpurchases …) require it on the server, so tax alone gates
  // the module; a disabled register's section answers the server's 404 as before.
  requires: ['tax'],
  messages: manifestMessages,
  navLabelKey: 'nav.title',
  icon: 'receipt',
  hub: 'papers',
  order: 40,
  path: TAX_BASE,
  scope: 'household',
  routes: [
    { path: 'papers/tax', lazy: redirect },
    { path: 'papers/tax/:year', lazy: redirect },
    { path: 'papers/tax/:year/:view', lazy: page },
    { path: 'papers/tax/:year/:view/:section', lazy: page },
    // /nebenkosten is where people look for the utility statements; they live in a tax section.
    { path: 'nebenkosten', lazy: redirect },
  ],
  // The estimate depends on payroll, bank, broker, calendar and document data as well.
  eventKinds: {
    'tax.*': taxQueries,
    'payroll.*': taxQueries,
    'finance.transaction_imported': taxQueries,
    'finance.transaction_categorized': taxQueries,
    'invest.*': taxQueries,
    'calendar.*': taxQueries,
    'document.*': taxQueries,
    'health.bonus_paid': taxQueries,
  },
  // How the decision queue («Нужно решить») shows this module's plans (kinds.ts).
  decisionKinds: TAX_DECISION_KINDS,
})
