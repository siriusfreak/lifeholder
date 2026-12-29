import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import type { Scope } from '../../app/scope.tsx'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  PayrollService,
  type Payslip,
  PayslipKind,
  PayslipParser,
  PayslipStatus,
  SalaryAction,
  SalaryMatchStatus,
  type WageBasis,
  WageBasisKind,
  type WageSummary,
} from '../../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { intlLocale } from '../../i18n/format.ts'

// «Доходы» on lifeholder.payroll.v1 (stage 5): the service, the short names the messages are keyed
// by, and the month and amount arithmetic the page, its drawer and the transaction drawer share.

export {
  PayrollService,
  PayslipKind,
  PayslipParser,
  PayslipStatus,
  SalaryAction,
  SalaryMatchStatus,
  WageBasisKind,
}

export function useInvalidatePayroll(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(PayrollService) }),
    [queryClient],
  )
}

export const amt = (m: Money | undefined): string => m?.amount ?? '0'

// The years the page offers: this one and the two before (a tax return looks back that far).
export function yearsOffered(now: Date): number[] {
  const y = now.getFullYear()
  return [y - 2, y - 1, y]
}

export function parseYear(v: string | null, now: Date): number {
  const years = yearsOffered(now)
  const n = Number(v)
  return years.includes(n) ? n : now.getFullYear()
}

// Adds decimal strings exactly (cents as BigInt), for the social-insurance total.
export function sumAmounts(...amounts: string[]): string {
  let cents = 0n
  for (const a of amounts) {
    const neg = a.startsWith('-')
    const [int = '0', frac = ''] = a.replace(/^[+-]/, '').split('.')
    const c = BigInt(int || '0') * 100n + BigInt(`${frac}00`.slice(0, 2))
    cents += neg ? -c : c
  }
  const sign = cents < 0n ? '-' : ''
  const abs = cents < 0n ? -cents : cents
  return `${sign}${abs / 100n}.${String(abs % 100n).padStart(2, '0')}`
}

// The sum of the amounts that are set; undefined when none is.
export function sumIf(...amounts: (Money | undefined)[]): string | undefined {
  const present = amounts.filter((a): a is Money => a !== undefined).map((a) => a.amount)
  return present.length > 0 ? sumAmounts(...present) : undefined
}

const pad = (n: number) => String(n).padStart(2, '0')

// "02–06, 09" for months of the year.
export function monthList(months: readonly number[]): string {
  const ms = [...new Set(months)].sort((a, b) => a - b)
  const parts: string[] = []
  for (let i = 0; i < ms.length; ) {
    let j = i
    while (j + 1 < ms.length && ms[j + 1] === (ms[j] ?? 0) + 1) j++
    parts.push(j > i ? `${pad(ms[i] ?? 0)}–${pad(ms[j] ?? 0)}` : pad(ms[i] ?? 0))
    i = j + 1
  }
  return parts.join(', ')
}

function lastDay(year: number, month: number): number {
  return new Date(year, month, 0).getDate()
}

// "2025-06-15" → "15.06"
const dayMonth = (iso: string) => `${iso.slice(8, 10)}.${iso.slice(5, 7)}`

// A certificate's period as printed (line 1), by day: two certificates may meet inside a month.
export function certPeriod(b: WageBasis, year: number): { from: string; to: string } {
  return {
    from: b.periodFrom ? dayMonth(b.periodFrom) : `01.${pad(b.from)}`,
    to: b.periodTo ? dayMonth(b.periodTo) : `${lastDay(year, b.to)}.${pad(b.to)}`,
  }
}

// «октябрь 2026» for a YYYY-MM period.
export function monthName(period: string, locale: string): string {
  const [y, m] = period.split('-').map(Number)
  return new Intl.DateTimeFormat(intlLocale(locale), {
    month: 'long',
    year: 'numeric',
  }).format(new Date(y ?? 2000, (m ?? 1) - 1, 1))
}

export type StatusName = 'canonical' | 'duplicate' | 'replaced'
export function statusName(s: PayslipStatus): StatusName {
  return s === PayslipStatus.DUPLICATE
    ? 'duplicate'
    : s === PayslipStatus.REPLACED
      ? 'replaced'
      : 'canonical'
}

export type SalaryName =
  | 'matched'
  | 'differs'
  | 'missing'
  | 'pending'
  | 'no_data'
  | 'no_payout'
  | 'superseded'
  | 'dismissed'
  | 'extra'
const SALARY_NAME: Record<SalaryMatchStatus, SalaryName> = {
  [SalaryMatchStatus.UNSPECIFIED]: 'no_data',
  [SalaryMatchStatus.MATCHED]: 'matched',
  [SalaryMatchStatus.DIFFERS]: 'differs',
  [SalaryMatchStatus.MISSING]: 'missing',
  [SalaryMatchStatus.PENDING]: 'pending',
  [SalaryMatchStatus.NO_DATA]: 'no_data',
  [SalaryMatchStatus.NO_PAYOUT]: 'no_payout',
  [SalaryMatchStatus.SUPERSEDED]: 'superseded',
  [SalaryMatchStatus.DISMISSED]: 'dismissed',
  [SalaryMatchStatus.EXTRA]: 'extra',
}
export const salaryName = (s: SalaryMatchStatus): SalaryName => SALARY_NAME[s]

// A credit that differs from the payslip or never came: the owner decides.
export const salaryProblem = (s: SalaryMatchStatus): boolean =>
  s === SalaryMatchStatus.DIFFERS || s === SalaryMatchStatus.MISSING

// Whose rows a scope shows: mine — the caller's own; Общие — those shared with the household.
export function inScope(scope: Scope, isMine: boolean, visibility: Visibility): boolean {
  if (scope === 'mine') return isMine
  if (scope === 'household') return visibility === Visibility.HOUSEHOLD
  return true
}

// The payslips that count, each with the copies and replaced ones collapsed under it.
export function canonicalSlips(slips: readonly Payslip[]): {
  rows: Payslip[]
  copies: Map<string, Payslip[]>
} {
  const copies = new Map<string, Payslip[]>()
  for (const p of slips) {
    if (p.status === PayslipStatus.CANONICAL) continue
    copies.set(p.canonicalId, [...(copies.get(p.canonicalId) ?? []), p])
  }
  const rows = slips.filter(
    (p) => p.status === PayslipStatus.CANONICAL || !slips.some((c) => c.id === p.canonicalId),
  )
  return { rows, copies }
}

// The months of a person's employer no payslip and no certificate covers: from the first covered
// month (a job may start in the year) up to the last month that is over (the year's twelve, or the
// month before this one in the current year).
export function gapMonths(
  s: WageSummary,
  slips: readonly Payslip[],
  year: number,
  now: Date,
): number[] {
  const ids = new Set(s.payslipIds)
  const have = new Set<number>()
  for (const p of slips) {
    if (p.status !== PayslipStatus.CANONICAL || !ids.has(p.id)) continue
    have.add(Number(p.period.slice(5, 7)))
  }
  for (const b of s.basis) {
    if (b.kind !== WageBasisKind.CERTIFICATE) continue
    for (let m = b.from; m <= b.to; m++) have.add(m)
  }
  const last = year < now.getFullYear() ? 12 : year > now.getFullYear() ? 0 : now.getMonth()
  const first = Math.min(...have)
  const out: number[] = []
  for (let m = first; m <= last; m++) if (!have.has(m)) out.push(m)
  return out
}
