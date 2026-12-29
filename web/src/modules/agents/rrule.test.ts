import { describe, expect, it } from 'vitest'
import { parseRRule, toRRule } from './rrule.ts'

describe('rrule', () => {
  it('round-trips the subset the server keeps', () => {
    for (const r of [
      'FREQ=DAILY;BYHOUR=7;BYMINUTE=0',
      'FREQ=WEEKLY;BYDAY=MO,SU;BYHOUR=8;BYMINUTE=30',
      'FREQ=MONTHLY;BYMONTHDAY=-1;BYHOUR=6;BYMINUTE=0',
    ]) {
      expect(toRRule(parseRRule(r))).toBe(r)
    }
  })
  it('reads a server rule with Sunday first', () => {
    const w = parseRRule('FREQ=WEEKLY;BYDAY=SU,MO;BYHOUR=10;BYMINUTE=5')
    expect(w.days).toEqual(['SU', 'MO'])
    expect(w.time).toBe(605)
    expect(toRRule(w)).toBe('FREQ=WEEKLY;BYDAY=MO,SU;BYHOUR=10;BYMINUTE=5')
  })
})
