// Period values for list pages (Money, later Invest/Documents): a month, a year, a custom range or
// all time. Pure functions so the URL format, stepping and labels are unit-tested in one place.
// Dates are calendar dates in the browser's time zone, written as YYYY-MM-DD.

import { INTL_LOCALE } from '../i18n/format.ts'
import type { Locale } from '../i18n/messages.ts'

export type PeriodValue =
  | { kind: 'month'; year: number; month: number } // month: 1..12
  | { kind: 'year'; year: number }
  | { kind: 'range'; from: string; to: string }
  | { kind: 'all' }

export const PRESETS = ['thisMonth', 'lastMonth', 'thisYear', 'lastYear', 'all', 'custom'] as const
export type PresetId = (typeof PRESETS)[number]

// Earliest date an "all time" period asks the API for (the household's history start is later).
export const EARLIEST = '2000-01-01'
const MIN_YEAR = 2000

const MONTH_RE = /^(\d{4})-(\d{2})$/
const YEAR_RE = /^(\d{4})$/
const RANGE_RE = /^(\d{4}-\d{2}-\d{2})\.\.(\d{4}-\d{2}-\d{2})$/

const pad = (n: number) => String(n).padStart(2, '0')

export function isoDate(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

// todayLocalIso is today's calendar date in the browser's time zone (YYYY-MM-DD). Use it rather
// than slicing toISOString() of now: that is the UTC date, which in Germany is still yesterday
// between 00:00 and 01:00 (02:00 in summer).
export function todayLocalIso(now: Date = new Date()): string {
  return isoDate(now)
}

// Parses YYYY-MM-DD as a local date; null when it is not a real calendar date.
export function parseIsoDate(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s)
  if (!m) return null
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])]
  const date = new Date(y, mo - 1, d)
  if (date.getFullYear() !== y || date.getMonth() !== mo - 1 || date.getDate() !== d) return null
  return date
}

function lastDay(year: number, month: number): number {
  return new Date(year, month, 0).getDate()
}

export function thisMonth(now = new Date()): PeriodValue {
  return { kind: 'month', year: now.getFullYear(), month: now.getMonth() + 1 }
}

// A valid param, or null when the value is malformed (callers then drop it from the URL).
export function parsePeriodStrict(param: string | null, now = new Date()): PeriodValue | null {
  if (param === null || param === '') return thisMonth(now)
  if (param === 'all') return { kind: 'all' }
  let m = MONTH_RE.exec(param)
  if (m) {
    const year = Number(m[1])
    const month = Number(m[2])
    if (month < 1 || month > 12 || year < MIN_YEAR) return null
    return { kind: 'month', year, month }
  }
  m = YEAR_RE.exec(param)
  if (m) {
    const year = Number(m[1])
    return year < MIN_YEAR ? null : { kind: 'year', year }
  }
  m = RANGE_RE.exec(param)
  if (m) {
    const from = m[1] ?? ''
    const to = m[2] ?? ''
    if (!parseIsoDate(from) || !parseIsoDate(to) || from > to) return null
    return { kind: 'range', from, to }
  }
  return null
}

export function parsePeriod(param: string | null, now = new Date()): PeriodValue {
  return parsePeriodStrict(param, now) ?? thisMonth(now)
}

function isThisMonth(v: PeriodValue, now: Date): boolean {
  return v.kind === 'month' && v.year === now.getFullYear() && v.month === now.getMonth() + 1
}

// URL value; the current month is the default and writes nothing, so a bookmark follows the
// calendar.
export function periodParam(v: PeriodValue, now = new Date()): string | null {
  switch (v.kind) {
    case 'month':
      return isThisMonth(v, now) ? null : `${v.year}-${pad(v.month)}`
    case 'year':
      return String(v.year)
    case 'range':
      return `${v.from}..${v.to}`
    case 'all':
      return 'all'
  }
}

export function periodRange(
  v: PeriodValue,
  now = new Date(),
  earliest = EARLIEST,
): { from: string; to: string } {
  switch (v.kind) {
    case 'month':
      return {
        from: `${v.year}-${pad(v.month)}-01`,
        to: `${v.year}-${pad(v.month)}-${pad(lastDay(v.year, v.month))}`,
      }
    case 'year':
      return { from: `${v.year}-01-01`, to: `${v.year}-12-31` }
    case 'range':
      return { from: v.from, to: v.to }
    case 'all':
      return { from: earliest, to: isoDate(now) }
  }
}

function addDays(iso: string, days: number): string {
  const d = parseIsoDate(iso) ?? new Date()
  d.setDate(d.getDate() + days)
  return isoDate(d)
}

function daysBetween(from: string, to: string): number {
  const a = parseIsoDate(from)
  const b = parseIsoDate(to)
  if (!a || !b) return 0
  return Math.round((b.getTime() - a.getTime()) / 86_400_000)
}

// The neighbouring period; a custom range shifts by its own length.
export function stepPeriod(v: PeriodValue, delta: -1 | 1): PeriodValue {
  switch (v.kind) {
    case 'month': {
      const idx = v.year * 12 + (v.month - 1) + delta
      return { kind: 'month', year: Math.floor(idx / 12), month: (idx % 12) + 1 }
    }
    case 'year':
      return { kind: 'year', year: v.year + delta }
    case 'range': {
      const len = daysBetween(v.from, v.to) + 1
      return { kind: 'range', from: addDays(v.from, delta * len), to: addDays(v.to, delta * len) }
    }
    case 'all':
      return v
  }
}

// A period that starts on another day than the 1st (a budget from the pay day, PLAN §2.4
// «произвольный якорь бюджета»): month M stands for the days from anchorDay of M to the day before
// anchorDay of M + 1, each clamped to its month's length (31 → 30.11, 31.12).
export function anchoredRange(
  year: number,
  month: number,
  anchorDay: number,
): { from: string; to: string } {
  const day = Math.min(Math.max(1, anchorDay), 31)
  const start = new Date(year, month - 1, Math.min(day, lastDay(year, month)))
  const ny = month === 12 ? year + 1 : year
  const nm = month === 12 ? 1 : month + 1
  const end = new Date(ny, nm - 1, Math.min(day, lastDay(ny, nm)))
  end.setDate(end.getDate() - 1)
  return { from: isoDate(start), to: isoDate(end) }
}

// The month index (year × 12 + month − 1) the stepping and the grids compare by.
export function monthIndex(year: number, month: number): number {
  return year * 12 + month - 1
}

// No stepping into the future, before 2000, or from "all time".
export function canStep(v: PeriodValue, delta: -1 | 1, now = new Date()): boolean {
  if (v.kind === 'all') return false
  const next = periodRange(stepPeriod(v, delta), now)
  if (delta === 1) return next.from <= isoDate(now)
  return next.to >= EARLIEST
}

export function presetValue(id: PresetId, now = new Date()): PeriodValue | null {
  const y = now.getFullYear()
  switch (id) {
    case 'thisMonth':
      return thisMonth(now)
    case 'lastMonth':
      return stepPeriod(thisMonth(now), -1)
    case 'thisYear':
      return { kind: 'year', year: y }
    case 'lastYear':
      return { kind: 'year', year: y - 1 }
    case 'all':
      return { kind: 'all' }
    case 'custom':
      return null
  }
}

export function presetOf(v: PeriodValue, now = new Date()): PresetId | null {
  if (v.kind === 'all') return 'all'
  if (v.kind === 'range') return 'custom'
  for (const id of ['thisMonth', 'lastMonth', 'thisYear', 'lastYear'] as const) {
    if (samePeriod(presetValue(id, now), v)) return id
  }
  return null
}

export function samePeriod(a: PeriodValue | null, b: PeriodValue | null): boolean {
  if (!a || !b) return a === b
  return periodParam(a, new Date(0)) === periodParam(b, new Date(0))
}

// Whether a date (YYYY-MM-DD) falls inside the period.
export function periodContains(v: PeriodValue, date: string, now = new Date()): boolean {
  const r = periodRange(v, now)
  return date >= r.from && date <= r.to
}

const INTL: Record<Locale, string> = INTL_LOCALE

function capitalise(s: string): string {
  return s.charAt(0).toLocaleUpperCase() + s.slice(1)
}

export function monthName(month: number, locale: Locale, style: 'long' | 'short' = 'long'): string {
  const name = new Intl.DateTimeFormat(INTL[locale], { month: style }).format(
    new Date(2000, month - 1, 1),
  )
  return style === 'long' ? capitalise(name) : name.replace(/\.$/, '')
}

function shortDate(iso: string, locale: Locale, withYear: boolean): string {
  const d = parseIsoDate(iso)
  if (!d) return iso
  const base = `${d.getDate()} ${monthName(d.getMonth() + 1, locale, 'short')}`
  return withYear ? `${base} ${d.getFullYear()}` : base
}

// «Ноябрь 2026», «2026», «3 окт – 10 нояб 2026», «Всё время» (allLabel comes from i18n).
export function periodLabel(v: PeriodValue, locale: Locale, allLabel: string): string {
  switch (v.kind) {
    case 'month':
      return `${monthName(v.month, locale)} ${v.year}`
    case 'year':
      return String(v.year)
    case 'range': {
      const sameYear = v.from.slice(0, 4) === v.to.slice(0, 4)
      return `${shortDate(v.from, locale, !sameYear)} – ${shortDate(v.to, locale, true)}`
    }
    case 'all':
      return allLabel
  }
}
