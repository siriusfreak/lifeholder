import { describe, expect, it } from 'vitest'
import { daysUntil as subscriptionDays, todayIso } from '../../modules/subscriptions/queries.ts'
import { householdDay, householdDaysUntil } from './dates.ts'

describe('household days', () => {
  // 20:00 in New York on 30 November is 02:00 on 1 December in Berlin.
  const evening = new Date('2026-12-01T01:00:00Z')

  it('is the day in Berlin, whatever the browser’s zone', () => {
    expect(householdDay(evening)).toBe('2026-12-01')
    expect(householdDay(new Date('2026-11-30T22:59:00Z'))).toBe('2026-11-30')
    expect(todayIso(evening)).toBe('2026-12-01')
  })

  it('counts days to a date from the household’s day', () => {
    expect(householdDaysUntil('2026-11-30', evening)).toBe(-1)
    expect(householdDaysUntil('2026-12-05', evening)).toBe(4)
    expect(subscriptionDays('2026-12-01', evening)).toBe(0)
  })
})
