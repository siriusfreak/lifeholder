import { describe, expect, it } from 'vitest'
import { rollupCount } from './hubs.ts'
import { badgeText } from './MobileNav.tsx'

describe('badgeText', () => {
  it('caps a bottom-bar badge at 99+', () => {
    expect(badgeText(undefined)).toBeUndefined()
    expect(badgeText(0)).toBeUndefined()
    expect(badgeText('')).toBeUndefined()
    expect(badgeText(7)).toBe('7')
    expect(badgeText(99)).toBe('99')
    expect(badgeText(100)).toBe('99+')
    expect(badgeText(12345)).toBe('99+')
    expect(badgeText('51+')).toBe('51+')
    expect(badgeText('500+')).toBe('99+')
    expect(badgeText(rollupCount([12000, '50+', 1]))).toBe('99+')
  })
})
