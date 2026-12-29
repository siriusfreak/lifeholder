import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import { useMe } from '../../app/me.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { ContractService } from '../../gen/lifeholder/subscriptions/v1/contracts_pb.ts'
import { PoolService } from '../../gen/lifeholder/subscriptions/v1/pools_pb.ts'
import {
  Cadence,
  CadenceSchema,
  type Category,
  CategorySchema,
  type Charge,
  type Subscription,
  SubscriptionService,
  SubscriptionStatus,
  SubscriptionStatusSchema,
} from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import type { Locale } from '../../i18n/messages.ts'
import { type AvatarTone, toneAt } from '../../ui/kit/Avatar.tsx'
import { householdDay, householdDaysUntil } from '../../ui/kit/dates.ts'

// «Подписки» and «Договоры» on lifeholder.subscriptions.v1 (ARCH-V2 §5, stage 4): the pages call
// useQuery(SubscriptionService.method.x, input) themselves; this file holds the services, the
// short names the messages are keyed by (status.active, cat.streaming, per.monthly) and the
// helpers the list, the drawer and the forms share.

export { ContractService, PoolService, SubscriptionService }

// Every subscriptions query (the three services read the same records).
export function useInvalidateSubs(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(async () => {
    await Promise.all(
      [SubscriptionService, ContractService, PoolService].map((s) =>
        queryClient.invalidateQueries({ queryKey: svcKey(s) }),
      ),
    )
  }, [queryClient])
}

// The language the server builds names in (display_name, the upcoming names).
export const langOf = (locale: Locale): string => locale

// ---- short names (the REST API's strings, which the messages are keyed by) ----

export type StatusName = 'suggested' | 'active' | 'ignored' | 'cancelled'
export type CategoryName =
  | 'rent'
  | 'insurance'
  | 'telecom'
  | 'streaming'
  | 'software'
  | 'news'
  | 'fitness'
  | 'utilities'
  | 'broadcast'
  | 'loan'
  | 'mobility'
  | 'membership'
  | 'other'
export type CadenceName = 'weekly' | 'monthly' | 'quarterly' | 'halfyearly' | 'yearly'

export const statusName = (s: SubscriptionStatus): StatusName =>
  (enumName(SubscriptionStatusSchema, s) || 'active') as StatusName
export const categoryName = (c: Category): CategoryName =>
  (enumName(CategorySchema, c) || 'other') as CategoryName
export const cadenceName = (c: Cadence): CadenceName =>
  (enumName(CadenceSchema, c) || 'monthly') as CadenceName

export const CATEGORIES: readonly Category[] = CategorySchema.values
  .map((v) => v.number as Category)
  .filter((v) => v !== 0)
export const CADENCES: readonly Cadence[] = [
  Cadence.WEEKLY,
  Cadence.MONTHLY,
  Cadence.QUARTERLY,
  Cadence.HALFYEARLY,
  Cadence.YEARLY,
]
// Categories that are contracts by nature (the server's contractCategories), first in the
// contracts register's filter.
export const CONTRACT_CATEGORIES: readonly CategoryName[] = [
  'rent',
  'insurance',
  'telecom',
  'utilities',
  'fitness',
  'loan',
  'membership',
]

export const isShared = (x: { visibility: Visibility }) => x.visibility === Visibility.HOUSEHOLD
export const isEnded = (s: Pick<Subscription, 'status'>) =>
  s.status === SubscriptionStatus.CANCELLED || s.status === SubscriptionStatus.IGNORED

// ---- money ----

export interface MoneyValue {
  amount: string
  currency: string
}

// A Money field the server may leave out, as a value the formatters take.
export function moneyOf(m: MoneyValue | undefined, currency = 'EUR'): MoneyValue {
  return { amount: m?.amount ?? '0', currency: m?.currency || currency }
}

export const num = (m: MoneyValue | undefined): number => Number(m?.amount ?? 0)

// Monthly cost of an amount per period (for edits before saving; the server sends monthly).
const PER_MONTH: Record<CadenceName, number> = {
  weekly: 52 / 12,
  monthly: 1,
  quarterly: 1 / 3,
  halfyearly: 1 / 6,
  yearly: 1 / 12,
}

export function monthly(amount: string, cadence: Cadence): number {
  return Math.round(Number(amount) * PER_MONTH[cadenceName(cadence)] * 100) / 100
}

// ---- names ----

// The name a person recognises. The server sends it (display_name): their own name for it, else
// the creator their receipts name inside a platform («Patreon · Musterkanal»), else the price when
// several share a merchant; else the merchant behind PayPal/Klarna when a receipt names it.
export function displayName(s: Pick<Subscription, 'name' | 'viaMerchant' | 'displayName'>): string {
  if (s.displayName.trim()) return s.displayName
  const via = s.viaMerchant?.trim()
  if (!via || s.name.toLocaleLowerCase().includes(via.toLocaleLowerCase())) return s.name
  return `${via} · ${s.name}`
}

// withoutPrice leaves out of a name the price part a list gives same-merchant subscriptions
// («Patreon · 5,50 € в месяц», internal/subscriptions/names.go), for views that show the amount
// in a column of its own. perLabels are the «в месяц»-style words of every cadence. Spaces and
// separators are ignored when comparing: the server writes plain spaces and no thousands grouping.
export function withoutPrice(name: string, price: string, perLabels: readonly string[]): string {
  const bare = (v: string) => v.replace(/[\s.,]/g, '')
  const priced = new Set(perLabels.map((p) => bare(`${price}${p}`)))
  const parts = name.split(' · ')
  return parts.filter((part, i) => i === 0 || !priced.has(bare(part))).join(' · ')
}

// The two letters on a subscription's tile («DB», «N»).
export function initials(name: string): string {
  const words = name
    .replace(/[^\p{L}\p{N}\s]/gu, ' ')
    .split(/\s+/)
    .filter(Boolean)
  if (words.length === 0) return '·'
  const first = words[0] ?? ''
  if (words.length === 1) return first.slice(0, 2).toLocaleUpperCase()
  return `${first[0] ?? ''}${words[1]?.[0] ?? ''}`.toLocaleUpperCase()
}

// ---- price history ----

export interface PriceStep {
  amount: string
  from: string
  to: string
  count: number
}

// One step per change of the amount, oldest first.
export function priceHistory(charges: readonly Charge[]): PriceStep[] {
  const out: PriceStep[] = []
  const sorted = [...charges].sort((a, b) => a.chargedOn.localeCompare(b.chargedOn))
  for (const c of sorted) {
    const amount = c.amount?.amount ?? '0'
    const last = out.at(-1)
    if (last && Number(last.amount) === Number(amount)) {
      last.to = c.chargedOn
      last.count++
    } else out.push({ amount, from: c.chargedOn, to: c.chargedOn, count: 1 })
  }
  return out
}

// ---- dates ----

// Whole household days from today to an ISO date; negative = past.
export function daysUntil(iso: string, now: Date = new Date()): number {
  return householdDaysUntil(iso, now)
}

// Today in the household's zone (Europe/Berlin), not the browser's.
export function todayIso(now: Date = new Date()): string {
  return householdDay(now)
}

// ---- people ----

// The avatar tone of a household member: their place in the household (the members' palette, toneAt).
export function useMemberTone(): (ownerId: string) => AvatarTone {
  const me = useMe().data
  return useCallback(
    (ownerId: string) => {
      const i = me?.household?.members.findIndex((m) => m.id === ownerId) ?? -1
      return toneAt(i)
    },
    [me],
  )
}

// The other member of the household (the spouse), for «who pays» on a shared subscription.
export function useSpouse(): { id: string; name: string } | undefined {
  const me = useMe().data
  const m = me?.household?.members.find((x) => !x.isMe)
  return m ? { id: m.id, name: m.displayName.trim() || m.email } : undefined
}
