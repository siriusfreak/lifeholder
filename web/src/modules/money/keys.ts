import type { QueryClient, QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'
import type { Scope } from '../../app/scope.tsx'
import type { Period } from './financeApi.ts'
import { forecastKeys } from './forecast/queries.ts'

// Every lifeholder.finance.v1 query, for invalidation and the finance.* events. By service name
// (api/rpcKeys.ts serviceKey): the module manifest is in the main bundle, the services' generated
// code belongs to the pages that call them.
export const financeRpcKeys: readonly QueryKey[] = [
  'AccountService',
  'TransactionService',
  'CategoryService',
  'ReceiptService',
  'LinkService',
  'StoryService',
  'SavedViewService',
  'ImportService',
  'BankService',
].map((name) => serviceKey(`lifeholder.finance.v1.${name}`))

// The badge of «На проверке» on the tab and in the sidebar (navCount.ts): the queue's whole sum,
// under the AccountService key so the finance events and edits refresh it (the plans' actions.*
// events too, index.ts). The queue page writes its own sum here (review/useQueue.ts).
export const reviewCountKey = (scope: string): QueryKey => [
  'connect-query',
  {
    serviceName: 'lifeholder.finance.v1.AccountService',
    methodName: 'ReviewQueueCount',
    reviewCount: { scope },
  },
]

// The prefix of every scope's badge, for the actions.* events.
export const reviewCountKeys: QueryKey = [
  'connect-query',
  { serviceName: 'lifeholder.finance.v1.AccountService', methodName: 'ReviewQueueCount' },
]

// The services that read bookings without being finance.v1: the wallets (cash entries are
// bookings), Анализ's month review and the fee audit.
const bookingReaderKeys: readonly QueryKey[] = [
  'lifeholder.cash.v1.CashService',
  'lifeholder.reports.v1.ReportService',
  'lifeholder.fees.v1.FeeService',
].map(serviceKey)

// invalidateFinance refetches what a finance edit changes: everything under ['finance'], every
// finance.v1 query (the tabs on RPC and the ones still on REST show the same bookings), the
// services that read bookings (wallets, Анализ, fees) and the forecast (an account's share or a
// transaction moves the projected balances). The finance.* event does the same for edits from
// elsewhere; this covers the person's own edit while the event stream is down.
export function invalidateFinance(qc: QueryClient): Promise<void> {
  return Promise.all([
    qc.invalidateQueries({ queryKey: financeKeys.all }),
    ...[...financeRpcKeys, ...bookingReaderKeys].map((queryKey) =>
      qc.invalidateQueries({ queryKey }),
    ),
    qc.invalidateQueries({ queryKey: forecastKeys.all }),
  ]).then(() => undefined)
}

// Query keys: everything under ['finance'] is invalidated by finance.* events (index.ts).
export const financeKeys = {
  all: ['finance'] as const,
  categories: ['finance', 'categories'] as const,
  accounts: (scope: Scope) => ['finance', 'accounts', scope] as const,
}

// ---- periods ----

export function monthPeriod(month: string): Period {
  const [y, m] = month.split('-').map(Number) as [number, number]
  const last = new Date(Date.UTC(y, m, 0)).getUTCDate()
  const mm = String(m).padStart(2, '0')
  return { from: `${y}-${mm}-01`, to: `${y}-${mm}-${String(last).padStart(2, '0')}` }
}

export function currentMonth(now = new Date()): string {
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
}

// The bank feed guard (health/healthApi.ts). Under ['finance'], so every finance.* event
// refreshes it (money/index.ts).
export const healthKeys = {
  all: ['finance', 'health'] as const,
}
