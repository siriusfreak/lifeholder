import { describe, expect, it } from 'vitest'
import { GetSummaryRequestSchema } from '../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { CreateRuleRequestSchema } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { RuleField, RuleOp } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { protoResolver } from './protoForm.ts'

interface RuleValues {
  value: string
  category: string
  amountMin: string
}

const resolver = protoResolver(CreateRuleRequestSchema, (v: RuleValues) => ({
  field: RuleField.MERCHANT,
  op: RuleOp.EQUALS,
  value: v.value,
  category: v.category,
  amountMin: v.amountMin,
}))

const run = (values: RuleValues) =>
  resolver(values, undefined, { fields: {}, shouldUseNativeValidation: false })

describe('protoResolver', () => {
  it('passes values the request rules accept', async () => {
    const values = { value: 'muster gmbh', category: 'housing.repairs', amountMin: '12.50' }
    await expect(run(values)).resolves.toEqual({ values, errors: {} })
  })

  it('puts each broken rule on its field, with the rule id as the type', async () => {
    const res = await run({ value: 'x'.repeat(121), category: 'ok', amountMin: '12,5' })
    expect(res.values).toEqual({})
    expect(res.errors).toEqual({
      value: { type: 'string.max_len', message: '' },
      amountMin: { type: 'string.pattern', message: '' },
    })
  })

  it('leaves out violations of fields the form does not have, and knows the app rules', async () => {
    // iso_date is a predefined rule of lifeholder.common.v1: the validator must know it.
    const summary = protoResolver(GetSummaryRequestSchema, (v: { q: string }) => ({
      q: v.q,
      from: 'not a date',
    }))
    const res = await summary({ q: 'rewe' }, undefined, {
      fields: {},
      shouldUseNativeValidation: false,
    })
    expect(res.errors).toEqual({})
  })
})
