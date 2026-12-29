import {
  BaseUnit,
  type Product,
  ProductGroup,
  type Purchase,
  PurchaseSourceKind,
} from '../../gen/lifeholder/prices/v1/prices_pb.ts'

// lifeholder.prices.v1 (§9.44): the page reads PriceService with connect-query.
export type {
  Product,
  Purchase,
  Summary,
} from '../../gen/lifeholder/prices/v1/prices_pb.ts'

// Receipts come from mail and documents: their events refresh the history.
export { pricesKeys } from './keys.ts'

// The page's names of the proto enums: its baskets, the kg/l of a base price and where a purchase
// was read from (they key the messages and test ids).
export type Basket = 'everyday' | 'other' | 'services'
export type Unit = 'kg' | 'l'
export type SourceKind = 'mail_extraction' | 'document'

export function basketOf(p: Product): Basket {
  return p.group === ProductGroup.SERVICES
    ? 'services'
    : p.group === ProductGroup.OTHER
      ? 'other'
      : 'everyday'
}

export function unitOf(u: BaseUnit | undefined): Unit | null {
  return u === BaseUnit.KG ? 'kg' : u === BaseUnit.L ? 'l' : null
}

export function sourceOf(p: Purchase): SourceKind {
  return p.sourceKind === PurchaseSourceKind.DOCUMENT ? 'document' : 'mail_extraction'
}

// amountOf is a Money's decimal amount, '' when the server left it out.
export function amountOf(m: { amount: string } | undefined): string {
  return m?.amount ?? ''
}

// changeTone colours a price change: dearer is red, cheaper teal, within ±1 % grey — the same
// threshold the server counts «moved» by (prices.Threshold).
export function changeTone(pct: string | null | undefined): 'red' | 'teal' | 'gray' {
  const v = Number(pct ?? 0)
  if (v > 1) return 'red'
  if (v < -1) return 'teal'
  return 'gray'
}

// The page's baskets: everyday purchases (groceries, drugstore, household — what the page opens
// on), every other product with a shelf price, and subscriptions and services, which have no shelf
// price. Inside a basket of goods the tabs show what got dearer / cheaper over the period, or all.
export type Tab = 'up' | 'down' | 'all'
export type Sort = 'impact' | 'change' | 'last' | 'count'

export function tabOf(p: Product): Tab | null {
  const tone = changeTone(p.periodChangePct)
  return tone === 'red' ? 'up' : tone === 'teal' ? 'down' : null
}

export function inTab(p: Product, tab: Tab): boolean {
  return tab === 'all' || tabOf(p) === tab
}

// The basket a page opens on: everyday purchases, else whatever has products.
export function defaultBasket(items: readonly Product[]): Basket {
  for (const b of ['everyday', 'other', 'services'] as const)
    if (items.some((p) => basketOf(p) === b)) return b
  return 'everyday'
}

// The tab a basket opens on: what moved — dearer first, else cheaper, else everything.
export function defaultTab(items: readonly Product[]): Tab {
  if (items.some((p) => inTab(p, 'up'))) return 'up'
  if (items.some((p) => inTab(p, 'down'))) return 'down'
  return 'all'
}

// The order a basket opens with: goods by their effect on the budget (the change applied to a year
// of spending on it — for groceries, what weighs on the shopping bill comes first), services by
// the last purchase.
export function defaultSort(basket: Basket): Sort {
  return basket === 'services' ? 'last' : 'impact'
}

const num = (v: string | null | undefined) => Math.abs(Number(v || 0))
const lastDate = (p: Product) => p.last?.date ?? ''

export function sortProducts(items: readonly Product[], sort: Sort): Product[] {
  const by: Record<Sort, (a: Product, b: Product) => number> = {
    impact: (a, b) =>
      num(b.impact?.amount) - num(a.impact?.amount) ||
      num(b.periodChangePct) - num(a.periodChangePct),
    change: (a, b) => num(b.periodChangePct) - num(a.periodChangePct),
    last: (a, b) => lastDate(b).localeCompare(lastDate(a)),
    count: (a, b) => b.purchases - a.purchases,
  }
  // Ties keep the server's order (most recent first), so the list does not jump between loads.
  return [...items].sort((a, b) => by[sort](a, b) || lastDate(b).localeCompare(lastDate(a)))
}
