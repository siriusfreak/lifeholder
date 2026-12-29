import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { TaxTag, TaxTagSchema } from '../gen/lifeholder/finance/v1/finance_pb.ts'
import { TxSplitSchema } from '../gen/lifeholder/finance/v1/transactions_pb.ts'
import { enumName, enumOf, fromRest, toRest } from './restShape.ts'

describe('the REST shape of RPC messages', () => {
  it('names enum values by their short name and back', () => {
    expect(enumName(TaxTagSchema, TaxTag.HANDWERKER_35A)).toBe('handwerker_35a')
    expect(enumName(TaxTagSchema, TaxTag.UNSPECIFIED)).toBe('')
    expect(enumName(TaxTagSchema, undefined)).toBe('')
    expect(enumOf(TaxTagSchema, 'werbungskosten')).toBe(TaxTag.WERBUNGSKOSTEN)
    expect(enumOf(TaxTagSchema, 'bogus')).toBeUndefined()
    expect(enumOf(TaxTagSchema, '')).toBeUndefined()
  })

  it('writes finance Money as an object, and the defaults when asked', () => {
    const split = create(TxSplitSchema, {
      canEdit: true,
      parts: [
        { category: 'groceries', amount: { amount: '-3.45', currency: 'EUR' }, remainder: true },
      ],
    })
    expect(toRest(TxSplitSchema, split, { money: 'object', emitDefaults: true })).toEqual({
      can_edit: true,
      parts: [
        { category: 'groceries', amount: { amount: '-3.45', currency: 'EUR' }, remainder: true },
      ],
      labels_mine: false,
      labels_shared: false,
      labels_hidden: false,
      suggestions: [],
    })
    // Without emitDefaults the REST bodies leave false, "" and [] out; Money is the amount string.
    expect(toRest(TxSplitSchema, split)).toEqual({
      can_edit: true,
      parts: [{ category: 'groceries', amount: '-3.45', remainder: true }],
    })
    expect(
      fromRest(TxSplitSchema, { parts: [{ category: 'x', amount: '-1.00' }] }).parts[0]?.amount,
    ).toMatchObject({ amount: '-1.00', currency: 'EUR' })
  })
})
