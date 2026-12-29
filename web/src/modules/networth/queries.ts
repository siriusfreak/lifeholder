import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import type { Scope } from '../../app/scope.tsx'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import {
  AssetKind,
  AssetKindSchema,
  Class,
  type Item,
  ItemKind,
  ItemKindSchema,
  LiabilityKind,
  LiabilityKindSchema,
  NetWorthService,
  ShareKind,
  View,
} from '../../gen/lifeholder/networth/v1/networth_pb.ts'
import { parseDecimalInput } from '../../ui/kit/money.ts'

// «Капитал» on lifeholder.networth.v1 (stage 5): the service, the short names the messages are
// keyed by, the shell's scope as the service's view, and the share arithmetic.

export { AssetKind, Class, ItemKind, LiabilityKind, NetWorthService, ShareKind, View }

export function useInvalidateNetworth(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(NetWorthService) }),
    [queryClient],
  )
}

export const num = (m: Money | undefined): number => (m ? Number(m.amount) : 0)
export const amt = (m: Money | undefined): string => m?.amount ?? '0'

// The global Мои / Общие / Все (PLAN §3 stage 5: no page switcher of its own): «Общие» is the
// household's (the shared items plus the private ones their owner opted in); «Мои» and «Все» are
// everything the caller sees at their part (their private items plus their share of the shared
// ones). The spouse's private items are never summed anywhere, so «Все» can add nothing to the
// caller's own view, and it must not hide their private items (an asset added in «Все» stays).
export function viewOf(scope: Scope): View {
  return scope === 'household' ? View.HOUSEHOLD : View.MINE
}

export const CLASS_ORDER: readonly Class[] = [
  Class.CASH,
  Class.SAVINGS,
  Class.BROKER,
  Class.ASSETS,
  Class.RECEIVABLES,
  Class.LIABILITIES,
]
export type ClassName = 'cash' | 'savings' | 'broker' | 'assets' | 'receivables' | 'liabilities'
const CLASS_NAMES: Record<number, ClassName> = {
  [Class.CASH]: 'cash',
  [Class.SAVINGS]: 'savings',
  [Class.BROKER]: 'broker',
  [Class.ASSETS]: 'assets',
  [Class.RECEIVABLES]: 'receivables',
  [Class.LIABILITIES]: 'liabilities',
}
export const className = (c: Class): ClassName => CLASS_NAMES[c] ?? 'assets'

export type AssetKindName = 'car' | 'deposit' | 'bauspar' | 'property' | 'valuables' | 'other'
export const ASSET_KINDS: readonly AssetKind[] = [
  AssetKind.CAR,
  AssetKind.DEPOSIT,
  AssetKind.BAUSPAR,
  AssetKind.PROPERTY,
  AssetKind.VALUABLES,
  AssetKind.OTHER,
]
export const assetKindName = (k: AssetKind): AssetKindName =>
  (enumName(AssetKindSchema, k) || 'other') as AssetKindName

export type LiabilityKindName = 'installment' | 'loan' | 'card' | 'other'
export const LIABILITY_KINDS: readonly LiabilityKind[] = [
  LiabilityKind.INSTALLMENT,
  LiabilityKind.LOAN,
  LiabilityKind.CARD,
  LiabilityKind.OTHER,
]
export const liabilityKindName = (k: LiabilityKind): LiabilityKindName =>
  (enumName(LiabilityKindSchema, k) || 'other') as LiabilityKindName

// An item's key in the page's URL (?item=bank:<id>) and lists: ids of different kinds may meet.
export function itemId(i: Pick<Item, 'kind' | 'id'>): string {
  return `${enumName(ItemKindSchema, i.kind) || 'item'}:${i.id}`
}

// The share kind of an item that can have shares or be opted in (receivables cannot).
export function shareKindOf(i: Pick<Item, 'kind'>): ShareKind | undefined {
  switch (i.kind) {
    case ItemKind.BANK:
      return ShareKind.BANK
    case ItemKind.BROKER:
      return ShareKind.BROKER
    case ItemKind.ASSET:
      return ShareKind.ASSET
    case ItemKind.LIABILITY:
      return ShareKind.LIABILITY
    default:
      return undefined
  }
}

const BROKER_KEY = {
  ibkr: 'broker.ibkr',
  trade_republic: 'broker.trade_republic',
  equateplus: 'broker.equateplus',
  other: 'broker.other',
} as const

// A broker account's name and detail come from the server as the provider key («ibkr»,
// «trade_republic») when the account has no label of its own; brokerText prints the broker's name.
export function brokerText(
  t: (k: (typeof BROKER_KEY)[keyof typeof BROKER_KEY]) => string,
  item: Pick<Item, 'kind'>,
  text: string,
): string {
  if (item.kind !== ItemKind.BROKER) return text
  const key = BROKER_KEY[text as keyof typeof BROKER_KEY]
  return key ? t(key) : text
}

// sharePct converts the caller's percent input ("70" or "70,5") to the API's decimal string, or
// null when it is not a number in 0..100 with at most two decimals.
export function sharePct(input: string): string | null {
  const s = parseDecimalInput(input, { maxFractionDigits: 2, allowNegative: false })
  if (!s || !/^\d{1,3}(\.|$)/.test(s)) return null
  const v = Number(s)
  return v >= 0 && v <= 100 ? s : null
}

// rest is 100 − pct to two decimals, as a decimal string (computed in cents, no float residue).
export function rest(pct: string): string {
  const cents = 10000 - Math.round(Number(pct) * 100)
  const whole = Math.trunc(cents / 100)
  const frac = String(Math.abs(cents % 100)).padStart(2, '0')
  return frac === '00' ? String(whole) : `${whole}.${frac}`
}

// exposureRows folds the view's assets by currency into EUR, USD and the rest (§9.53).
export interface ExposureRow {
  key: string
  label: string
  value: number
  pct: number
}

export function exposureRows(
  list: readonly { currency: string; value?: Money | undefined; pct: string }[],
  otherLabel: (list: string) => string,
): ExposureRow[] {
  const rows: ExposureRow[] = []
  const others: string[] = []
  let otherValue = 0
  let otherPct = 0
  for (const e of list) {
    if (e.currency === 'EUR' || e.currency === 'USD') {
      rows.push({ key: e.currency, label: e.currency, value: num(e.value), pct: Number(e.pct) })
    } else {
      others.push(e.currency)
      otherValue += num(e.value)
      otherPct += Number(e.pct)
    }
  }
  rows.sort((a, b) => (a.key === 'EUR' ? -1 : b.key === 'EUR' ? 1 : 0))
  if (others.length > 0) {
    rows.push({
      key: 'other',
      label: otherLabel(others.join(', ')),
      value: otherValue,
      pct: otherPct,
    })
  }
  return rows
}
