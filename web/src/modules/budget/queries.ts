import { create } from '@bufbuild/protobuf'
import { useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useMemo } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import type { Scope } from '../../app/scope.tsx'
import {
  BudgetService,
  EnvelopeSource,
  type GetBudgetOverviewResponse,
  Level,
  PeriodMode,
  Person,
  type Settings,
  TotalsSchema,
} from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { type Money, MoneySchema } from '../../gen/lifeholder/common/v1/money_pb.ts'
import { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { CategoryKind, CategoryService } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import type { ChipTone } from '../../ui/kit/Chip.tsx'
import { anchoredRange, isoDate, monthIndex, parseIsoDate } from '../../ui/period.ts'

// «Бюджет» on lifeholder.budget.v1 (stage 5): the service, the short names the messages are keyed
// by and the period arithmetic the page, the drawers and the forms share.

export { BudgetService, EnvelopeSource, Level, PeriodMode, Person }

export function useInvalidateBudget(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(BudgetService) }),
    [queryClient],
  )
}

export const num = (m: Money | undefined): number => (m ? Number(m.amount) : 0)
export const amt = (m: Money | undefined): string => m?.amount ?? '0'

// The chip and bar tone of a usage level: ok below 80 %, warn from 80 %, danger from 100 %.
export function levelTone(level: Level): ChipTone {
  return level === Level.OVER ? 'danger' : level === Level.WARN ? 'warn' : 'ok'
}

export type SourceName = 'shared' | 'mine' | 'all'
export const SOURCES: readonly SourceName[] = ['mine', 'all', 'shared']
const SOURCE_OF: Record<SourceName, EnvelopeSource> = {
  shared: EnvelopeSource.SHARED,
  mine: EnvelopeSource.MINE,
  all: EnvelopeSource.ALL,
}
export const sourceOf = (n: SourceName): EnvelopeSource => SOURCE_OF[n]
export function sourceName(s: EnvelopeSource): SourceName {
  return s === EnvelopeSource.MINE ? 'mine' : s === EnvelopeSource.ALL ? 'all' : 'shared'
}

// The bookings an envelope counts, as a list scope: the shared accounts, the owner's own, or all.
export function sourceScope(s: EnvelopeSource): ListScope {
  return s === EnvelopeSource.MINE
    ? ListScope.MINE
    : s === EnvelopeSource.ALL
      ? ListScope.ALL
      : ListScope.HOUSEHOLD
}

export type ModeName = 'month' | 'day' | 'payday'
export const MODES: readonly ModeName[] = ['month', 'day', 'payday']
const MODE_OF: Record<ModeName, PeriodMode> = {
  month: PeriodMode.MONTH,
  day: PeriodMode.DAY,
  payday: PeriodMode.PAYDAY,
}
export const modeOf = (n: ModeName): PeriodMode => MODE_OF[n]
export function modeName(m: PeriodMode | undefined): ModeName {
  return m === PeriodMode.DAY ? 'day' : m === PeriodMode.PAYDAY ? 'payday' : 'month'
}

// ---- the period's anchor (PeriodPicker with an anchor) ----

// The day a budget period starts on: 1 for a calendar month, else the chosen or learnt day.
export function anchorOf(s: Settings | undefined): number {
  if (!s || s.periodMode === PeriodMode.MONTH || s.periodMode === PeriodMode.UNSPECIFIED) return 1
  return Math.min(Math.max(1, s.anchorDay), 31)
}

function addDays(iso: string, days: number): string {
  const d = parseIsoDate(iso) ?? new Date()
  d.setDate(d.getDate() + days)
  return isoDate(d)
}

// The day of month M the page asks the period of: three days after its anchor day. A start the
// server moved back over a weekend or holiday (a pay day) is never later than the anchor day,
// and the next period never starts before three days ahead of its own, so this day lies in the
// period that nominally starts in M.
export function probeDate(year: number, month: number, anchor: number): string {
  return addDays(anchoredRange(year, month, anchor).from, 3)
}

// The month a period stands for: the one whose anchor day the server's start was moved back
// from (over a weekend and holidays: Easter or Christmas move it by four or five days; a week is
// the bound), else the start's own month.
export function periodMonth(start: string, anchor: number): { year: number; month: number } {
  const y = Number(start.slice(0, 4))
  const m = Number(start.slice(5, 7))
  const latest = addDays(start, 7)
  for (const idx of [monthIndex(y, m), monthIndex(y, m) + 1]) {
    const cy = Math.floor(idx / 12)
    const cm = (idx % 12) + 1
    const from = anchoredRange(cy, cm, anchor).from
    if (from >= start && from <= latest) return { year: cy, month: cm }
  }
  return { year: y, month: m }
}

// ---- categories ----

export interface CategoryOption {
  key: string
  name: string
  parent: boolean
}

// finance's category tree in the UI language: a key's name («Продукты · Супермаркет» for a
// child) and the expense categories an envelope may take, children after their parent.
export function useCategories(): {
  name: (key: string) => string
  expense: readonly CategoryOption[]
} {
  const { locale } = useLocale()
  const q = useQuery(
    CategoryService.method.listCategories,
    {},
    { staleTime: Number.POSITIVE_INFINITY },
  )
  return useMemo(() => {
    const list = q.data?.categories ?? []
    const own = new Map(list.map((c) => [c.key, locale === 'ru' ? c.nameRu : c.nameEn]))
    const byKey = new Map(list.map((c) => [c.key, c]))
    const name = (key: string) => {
      const c = byKey.get(key)
      if (!c) return key
      const parent = c.parent ? own.get(c.parent) : undefined
      const self = own.get(key) ?? key
      return parent ? `${parent} · ${self}` : self
    }
    const expense = list
      .filter((c) => c.kind === CategoryKind.EXPENSE)
      .map((c) => ({ key: c.key, name: name(c.key), parent: !c.parent }))
    return { name, expense }
  }, [q.data, locale])
}

// ---- the shell's Мои / Общие / Все ----

function sumMoney(ms: readonly (Money | undefined)[]): Money {
  let cents = 0n
  for (const m of ms) {
    const [int = '0', frac = ''] = (m?.amount ?? '0').replace('-', '').split('.')
    const v = BigInt(int) * 100n + BigInt(`${frac}00`.slice(0, 2))
    cents += m?.amount.startsWith('-') ? -v : v
  }
  const neg = cents < 0n
  const abs = neg ? -cents : cents
  const amount = `${neg ? '-' : ''}${abs / 100n}.${String(abs % 100n).padStart(2, '0')}`
  return create(MoneySchema, { amount, currency: 'EUR' })
}

// The overview in the shell's scope (money/budget.html shows the switch): «Мои» the caller's own
// envelopes and pots, «Общие» the household's shared ones (the page leaves the allowances out),
// «Все» everything.
// The overview itself is the household's (GetBudgetOverview takes no scope): the page narrows it
// and adds the totals up again for what it shows.
export function scopedOverview(
  o: GetBudgetOverviewResponse,
  scope: Scope,
): GetBudgetOverviewResponse {
  if (scope === 'all') return o
  const keep = (shared: boolean) => (scope === 'household' ? shared : !shared)
  const envelopes = o.envelopes.filter((e) => keep(e.isShared))
  const pots = o.pots.filter((p) => keep(p.isShared))
  const totals = create(TotalsSchema, {
    budgeted: sumMoney(envelopes.map((e) => e.limit)),
    spent: sumMoney(envelopes.map((e) => e.spent)),
    monthlyNeed: sumMoney(pots.map((p) => p.monthlyNeed)),
  })
  return { ...o, envelopes, pots, totals }
}
