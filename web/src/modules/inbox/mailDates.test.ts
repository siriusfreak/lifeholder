import { describe, expect, it } from 'vitest'
import {
  beforeOfMonth,
  dayHeading,
  dayKey,
  groupByDay,
  monthLabel,
  parseMonth,
  rowWhen,
} from './mailDates.ts'

// Local times, so the expectations hold in any zone the tests run in.
const now = new Date(2026, 10, 24, 15, 0) // Tuesday 24 November 2026
const at = (y: number, m: number, d: number, h = 12, min = 0) =>
  new Date(y, m - 1, d, h, min).toISOString()
const ru = { today: 'сегодня', yesterday: 'вчера' }

describe('rowWhen', () => {
  it('says the time today, «вчера», day and month this year, the full date before', () => {
    expect(rowWhen(at(2026, 11, 24, 9, 5), 'ru', ru, now)).toBe('09:05')
    expect(rowWhen('2026-11-24', 'ru', ru, now)).toBe('сегодня')
    expect(rowWhen(at(2026, 11, 23, 23, 59), 'ru', ru, now)).toBe('вчера')
    expect(rowWhen('2026-11-23', 'ru', ru, now)).toBe('вчера')
    expect(rowWhen(at(2026, 10, 12), 'ru', ru, now)).toMatch(/^12 окт/)
    expect(rowWhen('2025-10-12', 'ru', ru, now)).toBe('12.10.2025')
    expect(rowWhen('2025-10-12', 'en', { today: 'today', yesterday: 'yesterday' }, now)).toBe(
      '12/10/2025',
    )
  })
})

describe('dayHeading', () => {
  it('names today, yesterday, the weekdays of this week, then dates', () => {
    expect(dayHeading('2026-11-24', 'ru', ru, now)).toBe('Сегодня')
    expect(dayHeading('2026-11-23', 'ru', ru, now)).toBe('Вчера')
    expect(dayHeading('2026-11-20', 'ru', ru, now)).toBe('Пятница, 20 ноября')
    expect(dayHeading('2026-11-03', 'ru', ru, now)).toBe('3 ноября')
    expect(dayHeading('2025-11-03', 'ru', ru, now)).toBe('3 ноября 2025 г.')
    // A document dated ahead reads as a plain date.
    expect(dayHeading('2026-12-01', 'ru', ru, now)).toBe('1 декабря')
  })
})

describe('groupByDay', () => {
  it('cuts a newest-first list into runs of one local day, timestamps and dates alike', () => {
    const rows = [
      { id: 'a', when: at(2026, 11, 24, 10) },
      { id: 'b', when: at(2026, 11, 24, 0, 5) },
      { id: 'c', when: '2026-11-23' },
      { id: 'd', when: at(2026, 11, 23, 8) },
      { id: 'e', when: at(2026, 10, 2) },
    ]
    const groups = groupByDay(rows, (r) => r.when)
    expect(groups.map((g) => [g.key, g.items.map((r) => r.id).join('')])).toEqual([
      ['2026-11-24', 'ab'],
      ['2026-11-23', 'cd'],
      ['2026-10-02', 'e'],
    ])
    expect(dayKey('2026-11-23')).toBe('2026-11-23')
  })
})

describe('months', () => {
  it('reads ?month=, bounds the list by the next month and names it', () => {
    expect(parseMonth('2026-10')).toBe('2026-10')
    expect(parseMonth('2026-13')).toBeNull()
    expect(parseMonth('oct')).toBeNull()
    expect(parseMonth(null)).toBeNull()
    expect(beforeOfMonth('2026-10')).toBe('2026-11-01')
    expect(beforeOfMonth('2026-12')).toBe('2027-01-01')
    expect(monthLabel('2026-10', 'ru')).toBe('Октябрь 2026')
    expect(monthLabel('2026-10', 'en')).toBe('October 2026')
  })
})
