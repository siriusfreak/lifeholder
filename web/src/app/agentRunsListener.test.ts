import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  Consent,
  DecisionSchema,
  DecisionStatus,
  Origin,
} from '../gen/lifeholder/actions/v1/actions_pb.ts'
import { agentApplied } from './agentRunsListener.tsx'

const row = { entity: 'transaction', id: 't1', field: 'category', before: 'a', after: 'b' }

describe('agentApplied', () => {
  it('is an MCP apply after a «yes» in its conversation', () => {
    const d = create(DecisionSchema, {
      status: DecisionStatus.EXECUTED,
      origin: Origin.MCP,
      consent: Consent.CONVERSATION,
      diff: [row],
    })
    expect(agentApplied(d)).toBe(true)
  })

  it('is not a rule that applied itself, nor a plan with no records', () => {
    const rule = create(DecisionSchema, {
      status: DecisionStatus.EXECUTED,
      origin: Origin.RULE,
      diff: [row],
    })
    expect(agentApplied(rule)).toBe(false)
    const noConsent = create(DecisionSchema, {
      status: DecisionStatus.EXECUTED,
      origin: Origin.AGENT,
      diff: [row],
    })
    expect(agentApplied(noConsent)).toBe(false)
    const empty = create(DecisionSchema, {
      status: DecisionStatus.EXECUTED,
      origin: Origin.MCP,
      consent: Consent.CONVERSATION,
    })
    expect(agentApplied(empty)).toBe(false)
  })

  it('is not what the person approved here themselves', () => {
    const mine = create(DecisionSchema, {
      status: DecisionStatus.EXECUTED,
      origin: Origin.CHAT,
      consent: Consent.APP,
      decidedByMe: true,
      diff: [row],
    })
    expect(agentApplied(mine)).toBe(false)
  })
})
