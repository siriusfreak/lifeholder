import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  DecisionSchema,
  DecisionStatus,
  Origin,
} from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { translate } from '../../i18n/messages.ts'
import { type DecisionKey, decisionMessages } from './i18n.ts'
import { approvalsChip, approvalsNote, decidedText, failedText } from './labels.ts'

const t = (key: DecisionKey, vars?: Record<string, string | number>) =>
  translate(decisionMessages, 'ru', key, vars)

describe('decidedText', () => {
  it('never puts a plan nobody decided on the other member', () => {
    const expired = create(DecisionSchema, { status: DecisionStatus.REJECTED, error: 'expired' })
    expect(decidedText(t, expired, 'Олег', '')).toBe('истёк срок')
    const superseded = create(DecisionSchema, {
      status: DecisionStatus.SUPERSEDED,
      error: 'superseded',
    })
    expect(decidedText(t, superseded, 'Олег', '')).toBe('заменён новым планом')
    const old = create(DecisionSchema, { status: DecisionStatus.REJECTED })
    expect(decidedText(t, old, 'Олег', '')).toBe('')
    const rule = create(DecisionSchema, {
      status: DecisionStatus.EXECUTED,
      origin: Origin.RULE,
      executedAt: { seconds: 1n },
    })
    expect(decidedText(t, rule, 'Олег', '')).toBe('применено правилом')
  })

  it('names who decided when someone did', () => {
    const mine = create(DecisionSchema, { status: DecisionStatus.REJECTED, decidedByMe: true })
    expect(decidedText(t, mine, 'Олег', '')).toBe('отклонено вами')
    const theirs = create(DecisionSchema, {
      status: DecisionStatus.EXECUTED,
      decidedByOther: true,
      decidedAt: { seconds: 1n },
    })
    expect(decidedText(t, theirs, 'Олег', 'в приложении')).toBe('утверждено: Олег · в приложении')
  })
})

describe('failedText', () => {
  it('says why a run failed in words, never the stored error type', () => {
    expect(failedText(t, 'calendar_needs_reauth (*oauth2.RetrieveError)')).toBe(
      'Google отозвал доступ к календарю — переподключите Google',
    )
    expect(failedText(t, 'calendar_not_connected')).toContain('нет доступа к Google Календарю')
    const raw = failedText(t, 'error (*errors.joinError)')
    expect(raw).toBe('техническая ошибка, подробности — в «Источниках»')
    expect(raw).not.toContain('joinError')
  })
})

const en = (key: DecisionKey, vars?: Record<string, string | number>) =>
  translate(decisionMessages, 'en', key, vars)

describe('approvalsChip', () => {
  it('keeps the two-member words with one other member', () => {
    const waiting = create(DecisionSchema, { needsSecond: true, approvalsNeeded: 1 })
    expect(approvalsChip(t, waiting, 'Олег', 1, true)).toEqual({
      tone: 'info',
      text: '2 утверждения: вы, затем Олег',
    })
    expect(approvalsChip(t, waiting, 'Олег', 1, false)?.text).toBe('ждёт второго утверждения: Олег')
    const approved = create(DecisionSchema, {
      needsSecond: true,
      approvalsNeeded: 1,
      approvalsGiven: 1,
      spouseApproved: true,
    })
    expect(approvalsChip(t, approved, 'Олег', 1, true)).toEqual({
      tone: 'ok',
      text: 'Олег утвердил(а) вторым',
    })
    // A plan of the previous release has no counts: the same words.
    const old = create(DecisionSchema, { needsSecond: true })
    expect(approvalsChip(t, old, 'Олег', 1, true)?.text).toBe('2 утверждения: вы, затем Олег')
  })

  it('counts the approvals with more members', () => {
    const one = create(DecisionSchema, { needsSecond: true, approvalsNeeded: 1, approvalsGiven: 0 })
    expect(approvalsChip(en, one, 'Oleg', 2, true)).toEqual({
      tone: 'info',
      text: '0 of 1 approved',
    })
    const all = create(DecisionSchema, { needsSecond: true, approvalsNeeded: 2, approvalsGiven: 1 })
    expect(approvalsChip(t, all, 'Олег', 2, false)?.text).toBe('утвердили 1 из 2')
    const done = create(DecisionSchema, {
      needsSecond: true,
      approvalsNeeded: 2,
      approvalsGiven: 2,
    })
    expect(approvalsChip(en, done, 'Oleg', 2, true)?.tone).toBe('ok')
  })

  it('shows nothing when nobody else approves', () => {
    expect(approvalsChip(t, create(DecisionSchema, {}), '', 0, true)).toBeUndefined()
    expect(approvalsChip(t, create(DecisionSchema, {}), 'Олег', 2, true)).toBeUndefined()
  })
})

describe('approvalsNote', () => {
  it('names the other member, or the count with more', () => {
    const two = create(DecisionSchema, { needsSecond: true, approvalsNeeded: 1 })
    expect(approvalsNote(t, two, 'Олег', 1)).toBe(
      'Структурное изменение общих записей: после вас его утверждает Олег.',
    )
    const three = create(DecisionSchema, { needsSecond: true, approvalsNeeded: 2 })
    expect(approvalsNote(en, three, 'Oleg', 2)).toBe(
      'A structural change of shared records: after you, other members approve it (2 approvals needed).',
    )
    expect(approvalsNote(t, create(DecisionSchema, {}), 'Олег', 1)).toBeUndefined()
  })
})
