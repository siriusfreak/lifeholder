import { describe, expect, it } from 'vitest'
import { type SankeyLinkView, type SankeyNodeView, tipShare } from './Sankey.tsx'

// A year with payroll: gross pay 5000 → salary 3000 (→ 2500 into all money, 500 net paid
// elsewhere) and 2000 taxes; 500 other income; spending 2400 out of all money.
const nodes: SankeyNodeView[] = [
  { id: 'g', kind: 'gross', column: 0, value: 5000, label: 'Gross' },
  { id: 'sal', kind: 'category', column: 1, value: 3000, label: 'Salary' },
  { id: 'tax', kind: 'deduction', column: 1, value: 2000, label: 'Taxes' },
  { id: 'else', kind: 'deduction', column: 2, value: 500, label: 'Net elsewhere' },
  { id: 'other', kind: 'category', column: 1, value: 500, label: 'Other income' },
  { id: 'hub', kind: 'hub', column: 2, value: 3000, label: 'All money' },
  { id: 'food', kind: 'category', column: 3, value: 2400, label: 'Food' },
]
const links: SankeyLinkView[] = [
  { source: 'g', target: 'sal', value: 3000 },
  { source: 'g', target: 'tax', value: 2000 },
  { source: 'sal', target: 'else', value: 500 },
  { source: 'sal', target: 'hub', value: 2500 },
  { source: 'other', target: 'hub', value: 500 },
  { source: 'hub', target: 'food', value: 2400 },
]
const at = (source: string, target: string) =>
  links.findIndex((l) => l.source === source && l.target === target)

describe('tipShare', () => {
  it('measures the payroll part against gross pay, never above 100 %', () => {
    expect(tipShare(nodes, links, { link: at('g', 'sal') })).toEqual({ share: 0.6, of: 'gross' })
    expect(tipShare(nodes, links, { link: at('sal', 'else') })).toEqual({ share: 0.1, of: 'gross' })
    expect(tipShare(nodes, links, { node: 'tax' })).toEqual({ share: 0.4, of: 'gross' })
    expect(tipShare(nodes, links, { node: 'else' })).toEqual({ share: 0.1, of: 'gross' })
  })
  it('measures net pay delivered as shares against gross pay', () => {
    const n: SankeyNodeView[] = [
      ...nodes,
      { id: 'shares', kind: 'shares', column: 2, value: 1000, label: 'Shares' },
    ]
    const l: SankeyLinkView[] = [...links, { source: 'sal', target: 'shares', value: 1000 }]
    expect(tipShare(n, l, { node: 'shares' })).toEqual({ share: 0.2, of: 'gross' })
    expect(tipShare(n, l, { link: l.length - 1 })).toEqual({ share: 0.2, of: 'gross' })
  })
  it('measures the rest against income', () => {
    expect(tipShare(nodes, links, { link: at('hub', 'food') })).toEqual({
      share: 0.8,
      of: 'income',
    })
    expect(tipShare(nodes, links, { node: 'other' })).toEqual({ share: 500 / 3000, of: 'income' })
    expect(tipShare(nodes, links, { node: 'hub' })).toBeNull()
    expect(tipShare(nodes, links, null)).toBeNull()
  })
})
