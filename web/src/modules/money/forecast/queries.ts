import { listScope } from '../../../api/listScope.ts'
import { svcKey } from '../../../api/rpcKeys.ts'
import { isRecordKind, type RecordKindName } from '../../../app/links.ts'
import type { Scope } from '../../../app/scope.tsx'
import type { Money } from '../../../gen/lifeholder/common/v1/money_pb.ts'
import {
  Cadence,
  FeedHealth,
  ForecastService,
  type GetForecastResponse,
  type Item,
  ItemKind,
} from '../../../gen/lifeholder/forecast/v1/forecast_pb.ts'
import { parseMoneyInput } from '../../../ui/kit/money.ts'

// The forecast's data on lifeholder.forecast.v1.ForecastService (ARCH-V2 R0.6 pilot): the views
// call useQuery(ForecastService.method.x, input); this file holds the inputs, keys and the short
// names the messages are keyed by.

export type {
  AccountForecast,
  GetForecastResponse as Forecast,
  GetNetWorthResponse as NetWorth,
  Item as ForecastItem,
  Point,
  YearlyPayment,
} from '../../../gen/lifeholder/forecast/v1/forecast_pb.ts'
export { Cadence, FeedHealth, ForecastService, ItemKind }

// Every forecast query. The money manifest refreshes them on finance.*, subscription.* and
// payroll.* events (their REST keys sat under ['finance']).
export const forecastKeys = { all: svcKey(ForecastService) }

// GetForecast's input for the scope and horizon.
export function forecastInput(scope: Scope, days: number) {
  return { scope: listScope[scope], days }
}

// thresholdAmount turns a typed low-balance threshold into Money.amount's form
// (^-?[0-9]{1,15}(\.[0-9]{1,4})?$) with the kit's amount parser, the one every amount field uses:
// «,5» is 0.5, «+100» is 100, «1.234,56» is 1234.56. It returns null for what is not an amount,
// «1.200» included (three fraction digits: Money.amount would take it as 1.20 €), «1e3» and
// «100.125» (more than cents is refused, not rounded); the form says so instead of sending it.
export function thresholdAmount(raw: string): string | null {
  return parseMoneyInput(raw) || null
}

// amount is a Money's decimal string, the form the formatters take ("0" when unset).
export function amount(m: Money | undefined): string {
  return m?.amount ?? '0'
}

// Short names (the REST strings) the messages are keyed by.
export const kindName = {
  [ItemKind.UNSPECIFIED]: 'subscription',
  [ItemKind.SALARY]: 'salary',
  [ItemKind.SUBSCRIPTION]: 'subscription',
  [ItemKind.INVOICE]: 'invoice',
  [ItemKind.TAX_PREPAYMENT]: 'tax_prepayment',
  [ItemKind.KLARNA]: 'klarna',
  [ItemKind.RECEIVABLE]: 'receivable',
  [ItemKind.BUDGET]: 'budget',
  [ItemKind.POT]: 'pot',
} as const satisfies Record<ItemKind, string>

export const cadenceName = {
  [Cadence.UNSPECIFIED]: 'yearly',
  [Cadence.HALFYEARLY]: 'halfyearly',
  [Cadence.YEARLY]: 'yearly',
} as const satisfies Record<Cadence, string>

// unreliableNames are the accounts whose bank feed is stale or drifting: the server leaves their
// balance out of the projection and so out of `total` (§9.22), which the views must say.
export function unreliableNames(f: GetForecastResponse): string[] {
  return f.accounts
    .filter((a) => a.feedHealth !== undefined && a.balance !== undefined)
    .map((a) => a.name)
}

// A stable React key: one item per source, kind, day and account.
export function itemKey(it: Item): string {
  return `${kindName[it.kind]}|${it.sourceId ?? it.label}|${it.date}|${it.accountId ?? ''}`
}

// ---- scenarios (PLAN §3 stage 5: the forecast redesigned with scenarios) ----

// What the total would be without some expected movements, computed here from the server's total
// and items: «Как есть» is the server's; «Без оценок» leaves out the guessed amounts (variable
// subscriptions, learnt instalments, the budget's envelopes); «Без поступлений» asks what happens
// when the salary and the other money in do not come.
export const SCENARIOS = ['base', 'no_estimates', 'no_income'] as const
export type Scenario = (typeof SCENARIOS)[number]

export function inScenario(it: Item, scenario: Scenario): boolean {
  if (scenario === 'no_estimates') return !it.estimated
  if (scenario === 'no_income') return Number(amount(it.amount)) <= 0
  return true
}

export interface SeriesPoint {
  date: string
  value: number
}

export function scenarioTotal(f: GetForecastResponse, scenario: Scenario): SeriesPoint[] {
  const base = f.total.map((p) => ({ date: p.date, value: Number(amount(p.balance)) }))
  if (scenario === 'base') return base
  // The server says what each item moved the total by; one the total never had (the spouse's
  // private account, an account without a balance or with a stale feed) has no effect to take out.
  const dropped = f.items.filter((it) => it.totalEffect !== undefined && !inScenario(it, scenario))
  return base.map((p) => {
    let v = p.value
    for (const it of dropped) if (it.date <= p.date) v -= Number(amount(it.totalEffect))
    return { date: p.date, value: Math.round(v * 100) / 100 }
  })
}

// Without any account balance the total is a flat zero, but the movements on the accounts in
// scope still say how the money changes: by each day of the horizon, the sum of the shown
// scenario's movements up to it (today's and the overdue ones included). The accounts the server
// would not project (a stale or drifting feed) and the movements of an account not in scope (the
// spouse's private one) or of an unknown amount stay out, as they would from the total.
export function movementTotal(f: GetForecastResponse, scenario: Scenario): SeriesPoint[] {
  const moving = movingItems(f, scenario)
  return f.total.map((p) => {
    let v = 0
    for (const it of moving) if (it.date <= p.date) v += Number(amount(it.amount))
    return { date: p.date, value: Math.round(v * 100) / 100 }
  })
}

// The movements movementTotal adds up: some of them move money (a non-zero amount).
export function movingItems(f: GetForecastResponse, scenario: Scenario): Item[] {
  const projected = new Set(f.accounts.filter((a) => a.feedHealth === undefined).map((a) => a.id))
  return f.items.filter(
    (it) =>
      it.accountId !== undefined &&
      projected.has(it.accountId) &&
      !it.amountUnknown &&
      Number(amount(it.amount)) !== 0 &&
      inScenario(it, scenario),
  )
}

// The money there is now: the accounts' bank balances, before today's expected movements (an
// estimate due today, an overdue invoice, a receipt not booked yet), whatever the scenario. The
// server sums it (the same figure Главная shows); undefined without a horizon.
export function nowTotal(f: GetForecastResponse): number | undefined {
  if (!f.total[0]) return undefined
  return Number(amount(f.now))
}

// What is expected today or overdue and not booked yet: money in and money out (both as positive
// numbers). The line has them from today on, «now» does not. A scenario leaves out what it drops
// from the line (scenarioTotal), so the figure under «Сейчас» moves with the chart.
export function dueToday(
  f: GetForecastResponse,
  scenario: Scenario = 'base',
): { in: number; out: number } {
  let dueIn = Number(amount(f.dueIn))
  let dueOut = -Number(amount(f.dueOut))
  const first = f.total[0]
  if (first && scenario !== 'base') {
    for (const it of f.items) {
      if (it.totalEffect === undefined || inScenario(it, scenario) || it.date > first.date) continue
      const e = Number(amount(it.totalEffect))
      if (e > 0) dueIn -= e
      else dueOut += e
    }
  }
  const cents = (v: number) => Math.max(0, Math.round(v * 100) / 100)
  return { in: cents(dueIn), out: cents(dueOut) }
}

// Which line says what is due today (a «due.<kind>» message of the view): none when nothing is.
export function dueKind(due: { in: number; out: number }): 'out' | 'in' | 'both' | null {
  if (due.out > 0 && due.in > 0) return 'both'
  if (due.out > 0) return 'out'
  if (due.in > 0) return 'in'
  return null
}

// The accounts the total has a balance of. Without any, the total is only the movements: no
// «now», «lowest» or «at the end» to show.
export function countedAccounts(f: GetForecastResponse): number {
  return f.accounts.filter((a) => a.balance !== undefined && a.feedHealth === undefined).length
}

// The accounts the total leaves out because the bank reports no balance for them.
export function noBalanceNames(f: GetForecastResponse): string[] {
  return f.accounts.filter((a) => a.balance === undefined).map((a) => a.name)
}

// The low point of a series (the first, when several days share it).
export function lowPoint(points: readonly SeriesPoint[]): SeriesPoint | undefined {
  let min = points[0]
  for (const p of points) if (min && p.value < min.value) min = p
  return min
}

// Where an expected movement's record opens (?open=<kind>:<id>), when it has one.
export function itemRef(it: Item): { kind: RecordKindName; id: string } | null {
  const kind = it.sourceKind ?? ''
  if (!it.sourceId || !isRecordKind(kind)) return null
  return { kind, id: it.sourceId }
}
