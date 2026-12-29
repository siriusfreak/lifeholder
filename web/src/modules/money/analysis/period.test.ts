import { describe, expect, it } from 'vitest'
import {
  isFuture,
  isPeriod,
  lastMonth,
  periodKind,
  shiftPeriod,
  thisMonth,
  toggleKind,
} from './period.ts'

describe('review periods', () => {
  const now = new Date(2026, 10, 21) // 21 Nov 2026
  it('parses and shifts months and years', () => {
    expect(lastMonth(now)).toBe('2026-10')
    expect(lastMonth(new Date(2026, 0, 5))).toBe('2025-12')
    expect(thisMonth(new Date(2026, 0, 5))).toBe('2026-01')
    expect(isPeriod('2026-10')).toBe(true)
    expect(isPeriod('2026')).toBe(true)
    expect(isPeriod('2026-13')).toBe(false)
    expect(isPeriod(null)).toBe(false)
    expect(periodKind('2026')).toBe('year')
    expect(shiftPeriod('2026-01', -1)).toBe('2025-12')
    expect(shiftPeriod('2026-12', 1)).toBe('2027-01')
    expect(shiftPeriod('2026', -1)).toBe('2025')
  })
  it('knows the future and switches kinds', () => {
    expect(isFuture('2026-11', now)).toBe(false)
    expect(isFuture('2026-12', now)).toBe(true)
    expect(isFuture('2027', now)).toBe(true)
    expect(toggleKind('2026-03', now)).toBe('2026')
    expect(toggleKind('2026', now)).toBe('2026-10')
    expect(toggleKind('2025', now)).toBe('2025-12')
  })
})
