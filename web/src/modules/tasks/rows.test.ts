import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { EvidenceRefSchema } from '../../gen/lifeholder/common/v1/ref_pb.ts'
import { Category, DeadlineSchema } from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { deadlineLabel, sourceHref, type T } from './rows.ts'

const ref = (subjectKind: string, subjectId: string) =>
  create(EvidenceRefSchema, { subjectKind, subjectId })

describe('sourceHref', () => {
  it('opens a tax deadline on its year', () => {
    expect(sourceHref(undefined, Category.TAX, 2025)).toBe('/papers/tax/2025')
    expect(sourceHref(ref('tax_year', 'y1'), Category.TAX, 2025)).toBe('/papers/tax/2025')
    expect(sourceHref(undefined, Category.TAX)).toBe('/papers/tax')
  })

  it('carries the year a tax record of a deadline belongs to', () => {
    expect(sourceHref(ref('tax_item', 'i1'), Category.TAX, 2025)).toBe(
      '/papers/tax?year=2025&open=tax_item%3Ai1',
    )
    expect(sourceHref(ref('tax_item', 'i1'))).toBe('/papers/tax?open=tax_item%3Ai1')
  })
})

describe('deadlineLabel', () => {
  const t = ((key: string, params?: Record<string, unknown>) =>
    `${key}(${params?.name ?? ''})`) as unknown as T
  it('names an open invoice from mail by its merchant', () => {
    const pay = create(DeadlineSchema, {
      category: Category.INVOICE,
      kind: 'pay_by',
      label: 'Moonshot AI',
    })
    expect(deadlineLabel(t, pay)).toBe('kind.pay_by(Moonshot AI)')
    const debit = create(DeadlineSchema, { category: Category.INVOICE, kind: 'debit_on' })
    expect(deadlineLabel(t, debit)).toBe('kind.debit_on(?)')
  })
})
