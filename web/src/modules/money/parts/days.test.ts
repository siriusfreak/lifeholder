import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { TransactionSchema } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { cents, decimal, groupByDay, sumOf } from './days.ts'

const tx = (id: string, date: string, amount: string, currency = 'EUR') =>
  create(TransactionSchema, { id, bookingDate: date, amount: { amount, currency } })

describe('day groups', () => {
  it('reads and writes exact cents', () => {
    expect(cents('-12.3')).toBe(-1230)
    expect(cents('0.07')).toBe(7)
    expect(cents('3400')).toBe(340000)
    expect(cents('x')).toBeNaN()
    expect(decimal(-1230)).toBe('-12.30')
    expect(decimal(5)).toBe('0.05')
    // 0.1 + 0.2 in floats is not 0.3; in cents it is.
    expect(sumOf([tx('a', 'd', '0.10'), tx('b', 'd', '0.20')]).sum).toBe('0.30')
  })

  it('groups by booking day in list order and sums each day', () => {
    const days = groupByDay([
      tx('a', '2026-11-24', '-62.40'),
      tx('b', '2026-11-24', '-480.00'),
      tx('c', '2026-11-23', '-34.50'),
      tx('d', '2026-11-23', '12.00', 'USD'),
    ])
    expect(days.map((d) => [d.date, d.items.map((x) => x.id), d.sum, d.mixed])).toEqual([
      ['2026-11-24', ['a', 'b'], '-542.40', false],
      ['2026-11-23', ['c', 'd'], '-34.50', true],
    ])
  })

  it('marks the last day partial while the list has more pages', () => {
    const items = [tx('a', '2026-11-24', '-1.00'), tx('b', '2026-11-23', '-2.00')]
    expect(groupByDay(items).map((d) => d.partial)).toEqual([false, false])
    expect(groupByDay(items, true).map((d) => d.partial)).toEqual([false, true])
  })

  it('leaves transfers between own accounts out of a day’s sum, not out of a selection’s', () => {
    const opening = create(TransactionSchema, {
      id: 'o',
      bookingDate: '2026-11-24',
      amount: { amount: '100.00', currency: 'EUR' },
      isTransfer: true,
    })
    const items = [tx('a', '2026-11-24', '-12.50'), opening]
    expect(groupByDay(items)[0]?.sum).toBe('-12.50')
    expect(sumOf(items).sum).toBe('87.50')
  })
})
