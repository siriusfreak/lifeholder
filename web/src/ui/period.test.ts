import { readFileSync } from 'node:fs'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  anchoredRange,
  canStep,
  parsePeriod,
  parsePeriodStrict,
  periodContains,
  periodLabel,
  periodParam,
  periodRange,
  presetOf,
  presetValue,
  stepPeriod,
  todayLocalIso,
} from './period.ts'

const now = new Date(2026, 10, 20) // 20 Nov 2026

describe('period', () => {
  it('anchors a month at a day: the budget period from the pay day', () => {
    expect(anchoredRange(2026, 11, 1)).toEqual({ from: '2026-11-01', to: '2026-11-30' })
    expect(anchoredRange(2026, 10, 27)).toEqual({ from: '2026-10-27', to: '2026-11-26' })
    expect(anchoredRange(2026, 12, 25)).toEqual({ from: '2026-12-25', to: '2027-01-24' })
    // 31 is each month's last day.
    expect(anchoredRange(2026, 11, 31)).toEqual({ from: '2026-11-30', to: '2026-12-30' })
    expect(anchoredRange(2027, 1, 31)).toEqual({ from: '2027-01-31', to: '2027-02-27' })
  })

  it('parses the URL forms and rejects bad values', () => {
    expect(parsePeriod(null, now)).toEqual({ kind: 'month', year: 2026, month: 11 })
    expect(parsePeriod('2026-10', now)).toEqual({ kind: 'month', year: 2026, month: 10 })
    expect(parsePeriod('2025', now)).toEqual({ kind: 'year', year: 2025 })
    expect(parsePeriod('all', now)).toEqual({ kind: 'all' })
    expect(parsePeriod('2026-10-03..2026-11-10', now)).toEqual({
      kind: 'range',
      from: '2026-10-03',
      to: '2026-11-10',
    })
    for (const bad of ['2026-13', '1999', '2026-02-30..2026-03-01', '2026-03-02..2026-03-01', 'x'])
      expect(parsePeriodStrict(bad, now), bad).toBeNull()
    expect(parsePeriod('nonsense', now)).toEqual({ kind: 'month', year: 2026, month: 11 })
  })

  it('writes this month as no param and everything else concretely', () => {
    const param = (id: Parameters<typeof presetValue>[0]) => {
      const v = presetValue(id, now)
      return v ? periodParam(v, now) : 'none'
    }
    expect(param('thisMonth')).toBeNull()
    expect(param('lastMonth')).toBe('2026-10')
    expect(param('thisYear')).toBe('2026')
    expect(param('lastYear')).toBe('2025')
    expect(param('all')).toBe('all')
    expect(presetValue('custom', now)).toBeNull()
  })

  it('computes API ranges', () => {
    expect(periodRange({ kind: 'month', year: 2024, month: 2 }, now)).toEqual({
      from: '2024-02-01',
      to: '2024-02-29',
    })
    expect(periodRange({ kind: 'year', year: 2025 }, now)).toEqual({
      from: '2025-01-01',
      to: '2025-12-31',
    })
    expect(periodRange({ kind: 'all' }, now)).toEqual({ from: '2000-01-01', to: '2026-11-20' })
    expect(periodContains({ kind: 'month', year: 2026, month: 11 }, '2026-11-30', now)).toBe(true)
    expect(periodContains({ kind: 'month', year: 2026, month: 11 }, '2025-11-30', now)).toBe(false)
  })

  it('steps months across years, ranges by their length, and never into the future', () => {
    expect(stepPeriod({ kind: 'month', year: 2026, month: 1 }, -1)).toEqual({
      kind: 'month',
      year: 2025,
      month: 12,
    })
    expect(stepPeriod({ kind: 'range', from: '2026-10-01', to: '2026-10-10' }, 1)).toEqual({
      kind: 'range',
      from: '2026-10-11',
      to: '2026-10-20',
    })
    expect(canStep({ kind: 'month', year: 2026, month: 11 }, 1, now)).toBe(false)
    expect(canStep({ kind: 'month', year: 2026, month: 10 }, 1, now)).toBe(true)
    expect(canStep({ kind: 'all' }, -1, now)).toBe(false)
    expect(canStep({ kind: 'month', year: 2000, month: 1 }, -1, now)).toBe(false)
  })

  it('recognises presets and labels periods', () => {
    expect(presetOf({ kind: 'month', year: 2026, month: 10 }, now)).toBe('lastMonth')
    expect(presetOf({ kind: 'year', year: 2025 }, now)).toBe('lastYear')
    expect(presetOf({ kind: 'month', year: 2026, month: 3 }, now)).toBeNull()
    expect(periodLabel({ kind: 'month', year: 2026, month: 11 }, 'ru', 'Всё время')).toBe(
      'Ноябрь 2026',
    )
    expect(periodLabel({ kind: 'month', year: 2026, month: 11 }, 'en', 'All time')).toBe(
      'November 2026',
    )
    expect(periodLabel({ kind: 'all' }, 'ru', 'Всё время')).toBe('Всё время')
    expect(periodLabel({ kind: 'range', from: '2026-10-03', to: '2026-11-10' }, 'en', '')).toMatch(
      /^3 Oct – 10 Nov 2026$/,
    )
  })
})

describe('todayLocalIso', () => {
  const tz = process.env.TZ
  afterEach(() => {
    vi.useRealTimers()
    // Assigning undefined would set the string 'undefined', a zone that acts as UTC.
    if (tz === undefined) delete process.env.TZ
    else process.env.TZ = tz
  })

  it('is the Berlin day at 00:30 in Berlin, when the UTC day is still yesterday', () => {
    process.env.TZ = 'Europe/Berlin'
    vi.useFakeTimers({ toFake: ['Date'] })
    // 00:30 on 16 Jan in Berlin (CET) is 23:30 on 15 Jan in UTC.
    vi.setSystemTime(new Date('2026-01-15T23:30:00Z'))
    expect(new Date().toISOString().slice(0, 10)).toBe('2026-01-15')
    expect(todayLocalIso()).toBe('2026-01-16')
    // Summer time: 00:30 on 1 Jul in Berlin (CEST) is 22:30 on 30 Jun in UTC.
    vi.setSystemTime(new Date('2026-06-30T22:30:00Z'))
    expect(todayLocalIso()).toBe('2026-07-01')
    // New year.
    expect(todayLocalIso(new Date('2025-12-31T23:30:00Z'))).toBe('2026-01-01')
    expect(todayLocalIso(new Date('2026-03-10T12:00:00Z'))).toBe('2026-03-10')
  })
})

describe('today in the browser zone', () => {
  it('no source takes today from the UTC date', () => {
    // new Date().toISOString().slice(0, 10) is yesterday between 00:00 and 01:00/02:00 in Germany;
    // todayLocalIso() is the local day. The glob only lists the files; they are read from disk.
    const utcToday = /new Date\(\)\.toISOString\(\)\.slice\(0, ?10\)/
    const offenders = Object.keys(
      import.meta.glob(['../**/*.{ts,tsx}', '!../**/*.test.{ts,tsx}']),
    ).filter((path) => utcToday.test(readFileSync(new URL(path, import.meta.url), 'utf8')))
    expect(offenders).toEqual([])
  })
})
