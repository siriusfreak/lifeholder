import { formatOpen, OPEN_PARAM } from '../../app/links.ts'
import { DEFAULT_SCOPE, SCOPE_PARAM, type Scope } from '../../app/scope.tsx'
import { periodParam } from '../../ui/period.ts'
import type { TaxTag } from './financeApi.ts'

export const MONEY_TABS = [
  'transactions',
  'receipts',
  'review',
  'categories',
  'stories',
  'accounts',
  'forecast',
  'rules',
  'views',
] as const
export type MoneyTab = (typeof MONEY_TABS)[number]

// g then a letter (useListKeyboard): «r» is the review queue, «c» the categories and rules, «b»
// the receipts (Belege), «k» the category check (Kategorien), «p» the forecast (Prognose).
export const GOTO_KEYS: Readonly<Record<string, MoneyTab>> = {
  t: 'transactions',
  b: 'receipts',
  r: 'review',
  a: 'accounts',
  p: 'forecast',
  c: 'rules',
  k: 'categories',
}

// The forecast is a page of «План и капитал» (PLAN §2.2); the other sections are under /money.
export function tabPath(tab: MoneyTab): string {
  if (tab === 'forecast') return '/plan/forecast'
  return tab === 'transactions' ? '/money' : `/money/${tab}`
}

export interface MoneyLink {
  tab?: MoneyTab
  // URL value of the period (ui/period.ts periodParam); absent = this month.
  period?: string | null | undefined
  account?: string | undefined
  category?: string | undefined
  tag?: TaxTag | undefined
  q?: string | undefined
  tx?: string | undefined
  hash?: string | undefined
}

// Every link into Money goes through here: defaults are left out and the scope is kept.
export function moneyHref(opts: MoneyLink, scope: Scope = DEFAULT_SCOPE): string {
  const p = new URLSearchParams()
  if (opts.period) p.set('period', opts.period)
  if (opts.account) p.set('account', opts.account)
  if (opts.category) p.set('category', opts.category)
  if (opts.tag) p.set('tag', opts.tag)
  if (opts.q) p.set('q', opts.q.slice(0, 100))
  if (opts.tx) p.set(OPEN_PARAM, formatOpen({ kind: 'transaction', id: opts.tx }))
  if (scope !== DEFAULT_SCOPE) p.set(SCOPE_PARAM, scope)
  const qs = p.toString()
  return `${tabPath(opts.tab ?? 'transactions')}${qs ? `?${qs}` : ''}${opts.hash ? `#${opts.hash}` : ''}`
}

// The month a date (YYYY-MM-DD) belongs to, as Money's ?period= value.
export function bookingPeriod(date: string): string | null {
  const [y, m] = date.split('-').map(Number) as [number, number]
  return periodParam({ kind: 'month', year: y, month: m })
}
