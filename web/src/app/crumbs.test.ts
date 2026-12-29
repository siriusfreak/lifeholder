import { describe, expect, it } from 'vitest'
import { foldCrumbs, foldLevel } from './ShellHeader.tsx'

// The header's trail folds rather than cutting names (ShellHeader.stories.tsx checks it laid out).
describe('crumbs fold', () => {
  // «План и капитал › Анализ › Комиссии и проценты»: 110 + 60 + 170, a «…» crumb of 30, gaps of 8.
  const widths = [110, 60, 170]
  it('keeps the whole trail while it fits', () => {
    expect(foldLevel(widths, 30, 8, 356)).toBe(0)
  })
  it('folds the sections between the hub and the page first', () => {
    expect(foldLevel(widths, 30, 8, 355)).toBe(1)
    expect(foldLevel(widths, 30, 8, 326)).toBe(1)
  })
  it('folds the hub too when only the page fits', () => {
    expect(foldLevel(widths, 30, 8, 325)).toBe(2)
    expect(foldLevel(widths, 30, 8, 10)).toBe(2)
    // Hub and page: no section to fold, so the hub folds.
    expect(foldLevel([110, 170], 30, 8, 287)).toBe(2)
    expect(foldLevel([110, 170], 30, 8, 288)).toBe(0)
    // A lone page never folds.
    expect(foldLevel([170], 30, 8, 10)).toBe(0)
  })
  it('names what a «…» hides', () => {
    const trail = ['План и капитал', 'Анализ', 'Комиссии и проценты']
    expect(foldCrumbs(trail, 0).map((c) => [c.names, c.fold])).toEqual([
      [['План и капитал'], false],
      [['Анализ'], false],
      [['Комиссии и проценты'], false],
    ])
    expect(foldCrumbs(trail, 1).map((c) => [c.names, c.fold])).toEqual([
      [['План и капитал'], false],
      [['Анализ'], true],
      [['Комиссии и проценты'], false],
    ])
    expect(foldCrumbs(trail, 2).map((c) => [c.names, c.fold])).toEqual([
      [['План и капитал', 'Анализ'], true],
      [['Комиссии и проценты'], false],
    ])
    expect(foldCrumbs(['Деньги', 'Транзакции'], 1).map((c) => c.names)).toEqual([
      ['Деньги'],
      ['Транзакции'],
    ])
    expect(foldCrumbs([], 2)).toEqual([])
  })
})
