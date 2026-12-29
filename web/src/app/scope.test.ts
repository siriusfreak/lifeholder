import { describe, expect, it } from 'vitest'
import { parseScope, scopeSearch } from './scope.tsx'

describe('parseScope', () => {
  const cases: [string | null, string][] = [
    [null, 'all'],
    ['', 'all'],
    ['mine', 'mine'],
    ['household', 'household'],
    ['all', 'all'],
    ['everyone', 'all'],
  ]
  for (const [input, want] of cases) {
    it(`${String(input)} -> ${want}`, () => {
      expect(parseScope(input)).toBe(want)
    })
  }
})

describe('scopeSearch', () => {
  it('omits the default scope and encodes others', () => {
    expect(scopeSearch('all')).toBe('')
    expect(scopeSearch('mine')).toBe('?scope=mine')
  })
})
