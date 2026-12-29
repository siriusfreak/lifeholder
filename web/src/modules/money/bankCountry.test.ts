import { describe, expect, it } from 'vitest'
import { defaultBankCountry } from './bank.tsx'

describe('defaultBankCountry', () => {
  it("is the household's country where Enable Banking serves it", () => {
    expect(defaultBankCountry('NL')).toBe('NL')
    expect(defaultBankCountry('nl')).toBe('NL')
    expect(defaultBankCountry('DE')).toBe('DE')
  })
  it('is DE without a household or for a country Enable Banking does not serve', () => {
    expect(defaultBankCountry(undefined)).toBe('DE')
    expect(defaultBankCountry('')).toBe('DE')
    expect(defaultBankCountry('RU')).toBe('DE')
  })
})
