import { useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useMemo } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import { useMe } from '../../app/me.ts'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import { CategoryKind, CategoryService } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import {
  AccountMode,
  BookingRole,
  EntryKind,
  EntrySource,
  type Member,
  OverrideMode,
  SettleService,
  ShareReason,
  SplitMode,
} from '../../gen/lifeholder/settle/v1/settle_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'

// «Расчёты между нами» on lifeholder.settle.v1 (stage 5): the service, the short names the
// messages are keyed by, and the month and amount rules the page and its forms share.

export {
  AccountMode,
  BookingRole,
  EntryKind,
  EntrySource,
  OverrideMode,
  SettleService,
  ShareReason,
  SplitMode,
}

export function useInvalidateSettle(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(SettleService) }),
    [queryClient],
  )
}

export const num = (m: Money | undefined): number => (m ? Number(m.amount) : 0)
export const amt = (m: Money | undefined): string => m?.amount ?? '0'

export type ModeName = 'equal' | 'fixed' | 'income'
export const MODES: readonly ModeName[] = ['equal', 'fixed', 'income']
const MODE_OF: Record<ModeName, SplitMode> = {
  equal: SplitMode.EQUAL,
  fixed: SplitMode.FIXED,
  income: SplitMode.INCOME,
}
export const modeOf = (n: ModeName): SplitMode => MODE_OF[n]
export function modeName(m: SplitMode): ModeName {
  return m === SplitMode.FIXED ? 'fixed' : m === SplitMode.INCOME ? 'income' : 'equal'
}

export type ReasonName = 'equal' | 'fixed' | 'income' | 'income_missing' | 'single'
export function reasonName(r: ShareReason): ReasonName {
  switch (r) {
    case ShareReason.FIXED:
      return 'fixed'
    case ShareReason.INCOME:
      return 'income'
    case ShareReason.INCOME_MISSING:
      return 'income_missing'
    case ShareReason.SINGLE:
      return 'single'
    default:
      return 'equal'
  }
}

export type RoleName =
  | 'cost'
  | 'deposit'
  | 'settlement_out'
  | 'settlement_in'
  | 'joint'
  | 'transfer'
  | 'not_counted'
  | 'excluded'
const ROLE_NAME: Record<BookingRole, RoleName> = {
  [BookingRole.UNSPECIFIED]: 'not_counted',
  [BookingRole.COST]: 'cost',
  [BookingRole.DEPOSIT]: 'deposit',
  [BookingRole.SETTLEMENT_OUT]: 'settlement_out',
  [BookingRole.SETTLEMENT_IN]: 'settlement_in',
  [BookingRole.JOINT]: 'joint',
  [BookingRole.TRANSFER]: 'transfer',
  [BookingRole.NOT_COUNTED]: 'not_counted',
  [BookingRole.EXCLUDED]: 'excluded',
}
export const roleName = (r: BookingRole): RoleName => ROLE_NAME[r]

export type OverrideName = 'auto' | 'include' | 'exclude'
export const OVERRIDES: readonly OverrideName[] = ['auto', 'include', 'exclude']
const OVERRIDE_OF: Record<OverrideName, OverrideMode> = {
  auto: OverrideMode.AUTO,
  include: OverrideMode.INCLUDE,
  exclude: OverrideMode.EXCLUDE,
}
export const overrideOf = (n: OverrideName): OverrideMode => OVERRIDE_OF[n]
export function overrideName(m: OverrideMode): OverrideName {
  return m === OverrideMode.INCLUDE ? 'include' : m === OverrideMode.EXCLUDE ? 'exclude' : 'auto'
}

export type AccountModeName = 'joint' | 'payer'
export const accountModeName = (m: AccountMode): AccountModeName =>
  m === AccountMode.PAYER ? 'payer' : 'joint'
export const accountModeOf = (n: AccountModeName): AccountMode =>
  n === 'payer' ? AccountMode.PAYER : AccountMode.JOINT

// monthStart is the first day of the month of a YYYY-MM-DD (or YYYY-MM) value.
export function monthStart(value: string): string {
  return `${value.slice(0, 7)}-01`
}

// currentMonth is the first day of this month in local time.
export function currentMonth(now: Date = new Date()): string {
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-01`
}

// counted reports whether a category key is covered by the counted list (a top-level key covers
// its children), like the server does.
export function counted(categories: readonly string[], key: string): boolean {
  return categories.some((c) => key === c || key.startsWith(`${c}.`))
}

// pctText drops the «.00» of a percentage («40.00» → «40», «33.33» stays).
export const pctText = (pct: string): string => pct.replace(/\.00$/, '')

// useNames resolves member ids to what the page shows: «Вы» for the viewer, else the display
// name (or the e-mail's local part from the household list when the name is empty).
export function useNames(
  members: readonly Member[],
  you: string,
  partner: string,
): (id: string | undefined) => string {
  const me = useMe().data
  return useMemo(() => {
    const byId = new Map<string, string>()
    for (const m of members) {
      const fromMe = me?.household?.members.find((x) => x.id === m.id)
      const name = m.name || fromMe?.displayName || fromMe?.email.split('@')[0] || partner
      byId.set(m.id, m.me ? you : name)
    }
    return (id) => (id ? (byId.get(id) ?? partner) : partner)
  }, [members, me, you, partner])
}

export interface CategoryOption {
  key: string
  name: string
}

// finance's category tree in the UI language: a key's name and the top-level expense categories
// the split's chips offer.
export function useCategories(): { name: (key: string) => string; top: CategoryOption[] } {
  const { locale } = useLocale()
  const q = useQuery(
    CategoryService.method.listCategories,
    {},
    { staleTime: Number.POSITIVE_INFINITY },
  )
  return useMemo(() => {
    const list = q.data?.categories ?? []
    const byKey = new Map(list.map((c) => [c.key, locale === 'ru' ? c.nameRu : c.nameEn]))
    const name = (key: string) => byKey.get(key) ?? key
    const top = list
      .filter((c) => c.kind === CategoryKind.EXPENSE && !c.parent)
      .map((c) => ({ key: c.key, name: name(c.key) }))
    return { name, top }
  }, [q.data, locale])
}
