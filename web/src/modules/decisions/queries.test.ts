import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { describe, expect, it } from 'vitest'
import { DecisionSchema, DecisionStatus } from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { AgentInstructionSchema } from '../../gen/lifeholder/agent/v1/schedules_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { DeadlineSchema, TaskSchema, TaskStatus } from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { buildQueue, dayGroup, daysFrom, decisionGroup, isoDay, matches } from './queries.ts'

const at = (iso: string) => timestampFromDate(new Date(`${iso}T12:00:00`))

describe('the queue’s groups', () => {
  it('counts whole days and puts a day in overdue, today or this week', () => {
    expect(daysFrom('2026-11-29', '2026-11-28')).toBe(-1)
    expect(daysFrom('2026-11-29', '2026-12-06')).toBe(7)
    expect(dayGroup(-3)).toBe('overdue')
    expect(dayGroup(0)).toBe('today')
    expect(dayGroup(7)).toBe('week')
    expect(dayGroup(8)).toBeUndefined()
    expect(isoDay(new Date(2026, 0, 5))).toBe('2026-01-05')
  })

  it('puts a plan made today or running out today in today, the rest in this week', () => {
    const today = '2026-11-29'
    const plan = (made: string, ends?: string) =>
      create(DecisionSchema, {
        id: made,
        status: DecisionStatus.PROPOSED,
        createdAt: at(made),
        ...(ends ? { expiresAt: at(ends) } : {}),
      })
    expect(decisionGroup(plan('2026-11-29'), today)).toBe('today')
    expect(decisionGroup(plan('2026-11-25', '2026-11-29'), today)).toBe('today')
    expect(decisionGroup(plan('2026-11-25', '2026-12-02'), today)).toBe('week')
  })

  it('lists a shared instruction the spouse changed as the caller’s to decide', () => {
    const pending = create(AgentInstructionSchema, { id: 'i1', no: 3, pending: true })
    const settled = create(AgentInstructionSchema, { id: 'i2', no: 4, pending: false })
    const input = {
      today: '2026-11-29',
      decisions: [],
      deadlines: [],
      comments: [],
      commentMembers: [],
      accounts: [],
      accountNames: new Map<string, string>(),
      debits: [],
      rules: [],
      instructions: [pending, settled],
    }
    const items = buildQueue(input)
    expect(items.map((x) => x.key)).toEqual(['i:i1'])
    expect(items.filter((x) => matches(x, 'me'))).toHaveLength(1)
    expect(buildQueue({ ...input, scope: 'mine' })).toHaveLength(0)
  })

  it('filters plans, tasks and what is addressed to the caller', () => {
    const mine = create(DecisionSchema, { id: 'a', status: DecisionStatus.PROPOSED })
    const second = create(DecisionSchema, {
      id: 'b',
      status: DecisionStatus.PROPOSED,
      can: { secondApprove: true },
    })
    const items = buildQueue({
      today: '2026-11-29',
      decisions: [mine, second],
      deadlines: [],
      comments: [],
      commentMembers: [],
      accounts: [],
      accountNames: new Map(),
      debits: [],
      rules: [],
    })
    expect(items.map((x) => x.key)).toEqual(['d:a', 'd:b'])
    expect(items.filter((x) => matches(x, 'plans'))).toHaveLength(2)
    expect(items.filter((x) => matches(x, 'tasks'))).toHaveLength(0)
    // «Мне»: the spouse's plan waiting for the caller's second approval.
    expect(items.filter((x) => matches(x, 'me')).map((x) => x.key)).toEqual(['d:b'])
  })

  it('follows the header’s Мои / Общие / Все', () => {
    const own = create(DecisionSchema, {
      id: 'own',
      status: DecisionStatus.PROPOSED,
      author: { isMe: true },
    })
    const ownShared = create(DecisionSchema, {
      id: 'own-shared',
      status: DecisionStatus.PROPOSED,
      author: { isMe: true },
      shared: true,
    })
    const theirs = create(DecisionSchema, {
      id: 'theirs',
      status: DecisionStatus.PROPOSED,
      shared: true,
    })
    const deadline = (key: string, visibility: Visibility) =>
      create(DeadlineSchema, { key, isMine: true, due: '2026-11-30', visibility })
    const keys = (scope: 'mine' | 'household' | 'all') =>
      buildQueue({
        today: '2026-11-29',
        scope,
        decisions: [own, ownShared, theirs],
        deadlines: [deadline('p', Visibility.PRIVATE), deadline('h', Visibility.HOUSEHOLD)],
        comments: [],
        commentMembers: [],
        accounts: [],
        accountNames: new Map(),
        debits: [],
        rules: [],
      }).map((x) => x.key)
    expect(keys('mine')).toEqual(['d:own', 'd:own-shared', 't:p'])
    expect(keys('household')).toEqual(['d:own-shared', 'd:theirs', 't:h'])
    expect(keys('all')).toEqual(['d:own', 'd:own-shared', 'd:theirs', 't:p', 't:h'])
  })

  it('leaves out a task snoozed past today and brings it back on its day', () => {
    const overdue = (key: string, snoozedUntil?: string) =>
      create(DeadlineSchema, {
        key,
        isMine: true,
        due: '2026-12-05',
        visibility: Visibility.PRIVATE,
        task: create(TaskSchema, { id: key, status: TaskStatus.OPEN, snoozedUntil }),
      })
    const keys = (today: string) =>
      buildQueue({
        today,
        decisions: [],
        deadlines: [overdue('plain'), overdue('snoozed', '2027-07-01')],
        comments: [],
        commentMembers: [],
        accounts: [],
        accountNames: new Map(),
        debits: [],
        rules: [],
      }).map((x) => x.key)
    expect(keys('2026-12-20')).toEqual(['t:plain'])
    expect(keys('2027-07-01')).toEqual(['t:plain', 't:snoozed'])
  })
})
