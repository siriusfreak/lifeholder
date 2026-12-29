import { describe, expect, it } from 'vitest'
import { thresholdAmount } from './queries.ts'

// Money.amount's rule in proto/lifeholder/common/v1/money.proto.
const AMOUNT = /^-?[0-9]{1,15}(\.[0-9]{1,4})?$/

describe('thresholdAmount', () => {
  it('reads a typed threshold with the kit amount parser, in Money.amount form', () => {
    const cases: [string, string][] = [
      ['200', '200'],
      ['12,50', '12.50'],
      [',5', '0.5'],
      ['.5', '0.5'],
      ['-.5', '-0.5'],
      ['+100', '100'],
      ['007', '7'],
      ['12,', '12'],
      [' 1 000,5 ', '1000.5'],
      ['1.234,56', '1234.56'],
      ['1,234.56', '1234.56'],
      ['-€12', '-12'],
      ['-0', '0'],
    ]
    for (const [typed, want] of cases) {
      expect(thresholdAmount(typed), typed).toBe(want)
      expect(want).toMatch(AMOUNT)
    }
  })

  it('refuses what the kit parser does not read as an amount', () => {
    // «1.200» typed the German way would pass Money.amount's rule and be stored as 1.20 €.
    for (const typed of ['1.200', '12,345', '100.125', '1e3', 'abc', '.', '', '  ']) {
      expect(thresholdAmount(typed), typed).toBeNull()
    }
  })
})
