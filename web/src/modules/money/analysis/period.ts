// The review's periods: "YYYY-MM" (a month) or "YYYY" (a year), as reports.v1 names them.
export type PeriodKind = 'month' | 'year'

export function periodKind(p: string): PeriodKind {
  return p.length === 4 ? 'year' : 'month'
}

// lastMonth is the last complete month before now ("YYYY-MM").
export function lastMonth(now: Date = new Date()): string {
  const d = new Date(now.getFullYear(), now.getMonth() - 1, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

// thisMonth is the month of now ("YYYY-MM"): Анализ opens on it, as Транзакции does
// (money-analysis.html shows the current month; the review says when it is not complete yet).
export function thisMonth(now: Date = new Date()): string {
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
}

export function isPeriod(p: string | null): p is string {
  return p !== null && /^\d{4}(-(0[1-9]|1[0-2]))?$/.test(p)
}

// shiftPeriod moves a period by n months or years.
export function shiftPeriod(p: string, n: number): string {
  if (periodKind(p) === 'year') return String(Number(p) + n)
  const [y, m] = p.split('-').map(Number) as [number, number]
  const d = new Date(y, m - 1 + n, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

// isFuture: the period starts after now.
export function isFuture(p: string, now: Date = new Date()): boolean {
  if (periodKind(p) === 'year') return Number(p) > now.getFullYear()
  const [y, m] = p.split('-').map(Number) as [number, number]
  return y * 12 + m > now.getFullYear() * 12 + now.getMonth() + 1
}

// toggleKind switches between a month and its year (a year goes to its last complete month, or
// December).
export function toggleKind(p: string, now: Date = new Date()): string {
  if (periodKind(p) === 'month') return p.slice(0, 4)
  const lm = lastMonth(now)
  return lm.startsWith(p) ? lm : `${p}-12`
}
