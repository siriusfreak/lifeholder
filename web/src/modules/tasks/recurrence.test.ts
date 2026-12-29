import { describe, expect, it } from 'vitest'
import { RecurFrom, Recurrence, RecurUnit } from './queries.ts'
import { monthOf, presetOf, recurrenceOf, shiftMonth, toFields, validEvery } from './recurrence.ts'

describe('recurrence helpers', () => {
  it('reads presets and custom intervals', () => {
    expect(recurrenceOf({ recurrence: Recurrence.NONE, recurFrom: RecurFrom.DUE })).toBeNull()
    expect(
      recurrenceOf({ recurrence: Recurrence.QUARTERLY, recurFrom: RecurFrom.COMPLETION }),
    ).toEqual({ every: 3, unit: RecurUnit.MONTH, from: RecurFrom.COMPLETION })
    expect(
      recurrenceOf({
        recurrence: Recurrence.CUSTOM,
        recurEvery: 10,
        recurUnit: RecurUnit.DAY,
        recurFrom: RecurFrom.DUE,
      }),
    ).toEqual({ every: 10, unit: RecurUnit.DAY, from: RecurFrom.DUE })
  })

  it('names presets and builds request fields', () => {
    expect(presetOf(null)).toBe('none')
    expect(presetOf({ every: 2, unit: RecurUnit.WEEK, from: RecurFrom.DUE })).toBe('biweekly')
    expect(presetOf({ every: 12, unit: RecurUnit.MONTH, from: RecurFrom.DUE })).toBe('yearly')
    expect(presetOf({ every: 10, unit: RecurUnit.DAY, from: RecurFrom.DUE })).toBe('custom')
    expect(toFields(null)).toEqual({ recurrence: Recurrence.NONE })
    expect(toFields({ every: 2, unit: RecurUnit.WEEK, from: RecurFrom.COMPLETION })).toEqual({
      recurEvery: 2,
      recurUnit: RecurUnit.WEEK,
      recurFrom: RecurFrom.COMPLETION,
    })
    expect(validEvery(0)).toBe(false)
    expect(validEvery(1.5)).toBe(false)
    expect(validEvery(999)).toBe(true)
  })

  it('moves months across years', () => {
    expect(monthOf(new Date(2026, 10, 20))).toBe('2026-11')
    expect(shiftMonth('2026-12', 1)).toBe('2027-01')
    expect(shiftMonth('2027-01', -1)).toBe('2026-12')
  })
})
