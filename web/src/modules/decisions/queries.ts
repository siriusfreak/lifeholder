import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery as useRpcQuery } from '@connectrpc/connect-query'
import type { Scope } from '../../app/scope.tsx'
import {
  ActionsService,
  type Decision,
  GroupBy,
  isBatchable,
} from '../../components/decisions/queries.ts'
import type { AgentInstruction } from '../../gen/lifeholder/agent/v1/schedules_pb.ts'
import type { InboxItem, Member } from '../../gen/lifeholder/comments/v1/comments_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import type { Rule } from '../../gen/lifeholder/pipelines/v1/pipelines_pb.ts'
import type { AccountAlert, DebitWatch } from '../money/lazyApi.ts'
import { type Deadline, TaskPriority, TaskStatus } from '../tasks/queries.ts'

// Home's queue: the open decisions of ActionsService and what people have to do (deadlines and
// to-dos, comments addressed to the caller, bank alerts, rules on trial), grouped by urgency.

export type Group = 'overdue' | 'today' | 'week'
export const GROUPS: readonly Group[] = ['overdue', 'today', 'week']

export type Filter = 'all' | 'plans' | 'questions' | 'tasks' | 'me'
export const FILTERS: readonly Filter[] = ['all', 'plans', 'questions', 'tasks', 'me']

export type Item =
  | { kind: 'decision'; key: string; group: Group; decision: Decision }
  | { kind: 'deadline'; key: string; group: Group; deadline: Deadline; days: number }
  | { kind: 'comment'; key: string; group: Group; item: InboxItem; members: readonly Member[] }
  | { kind: 'account'; key: string; group: Group; account: AccountAlert; name: string }
  | { kind: 'debit'; key: string; group: Group; debit: DebitWatch; days: number | undefined }
  | { kind: 'rule'; key: string; group: Group; rule: Rule }
  | { kind: 'instruction'; key: string; group: Group; instruction: AgentInstruction }

// The queue's decisions: every open one the caller sees, grouped by session for the dense view.
export const QUEUE_SIZE = 200
export const queueInput = { pageSize: QUEUE_SIZE, groupBy: GroupBy.SESSION }

export function useQueue() {
  return useRpcQuery(ActionsService.method.listDecisions, queueInput)
}

// How many days a ISO day is after today (negative: before).
export function daysFrom(today: string, day: string): number {
  const a = Date.UTC(+today.slice(0, 4), +today.slice(5, 7) - 1, +today.slice(8, 10))
  const b = Date.UTC(+day.slice(0, 4), +day.slice(5, 7) - 1, +day.slice(8, 10))
  return Math.round((b - a) / 86_400_000)
}

export function isoDay(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// A day's group; undefined when it is further than a week away.
export function dayGroup(days: number): Group | undefined {
  if (days < 0) return 'overdue'
  if (days === 0) return 'today'
  if (days <= 7) return 'week'
  return undefined
}

// A decision waits today when it was made today or runs out today; else this week.
export function decisionGroup(d: Decision, today: string): Group {
  const made = d.createdAt ? isoDay(timestampDate(d.createdAt)) : ''
  const ends = d.expiresAt ? isoDay(timestampDate(d.expiresAt)) : ''
  return made === today || (ends !== '' && ends <= today) ? 'today' : 'week'
}

export interface QueueInput {
  today: string
  // The header's Мои / Общие / Все: mine keeps the caller's own (their plans, their rows);
  // household the shared ones (plans on shared records, shared deadlines, discussions).
  scope?: Scope
  decisions: readonly Decision[]
  deadlines: readonly Deadline[]
  comments: readonly InboxItem[]
  commentMembers: readonly Member[]
  accounts: readonly AccountAlert[]
  // Account names by id (feed health rows carry none).
  accountNames: ReadonlyMap<string, string>
  debits: readonly DebitWatch[]
  rules: readonly Rule[]
  // Shared standing instructions the spouse changed and the caller has not accepted or rejected.
  instructions?: readonly AgentInstruction[]
}

// forMe keeps the discussions waiting for the caller: a question or review request addressed to
// them (§9.63 «спросить супруга»), or an unread mention.
export function forMe(items: readonly InboxItem[]): InboxItem[] {
  return items.filter((it) => it.forMe.length > 0 || it.mentioned)
}

export function buildQueue(input: QueueInput): Item[] {
  const out: Item[] = []
  const { today } = input
  const scope = input.scope ?? 'all'
  const mine = scope !== 'household'
  const shared = scope !== 'mine'
  for (const d of input.decisions) {
    if (scope === 'mine' && !d.author?.isMe) continue
    if (scope === 'household' && !d.shared) continue
    out.push({ kind: 'decision', key: `d:${d.id}`, group: decisionGroup(d, today), decision: d })
  }
  for (const x of input.deadlines) {
    if (x.task && x.task.status !== TaskStatus.OPEN) continue
    // A snoozed task comes back on its day (ListDeadlines includes them for the caller to mark).
    if (x.task?.snoozedUntil && x.task.snoozedUntil > today) continue
    if (!x.isMine) continue
    const household = x.visibility === Visibility.HOUSEHOLD
    if ((household && !shared) || (!household && !mine)) continue
    const days = x.due ? daysFrom(today, x.due) : undefined
    const group =
      days !== undefined
        ? dayGroup(days)
        : x.task?.priority === TaskPriority.HIGH
          ? ('today' as const)
          : undefined
    if (group)
      out.push({ kind: 'deadline', key: `t:${x.key}`, group, deadline: x, days: days ?? 0 })
  }
  for (const it of shared ? forMe(input.comments) : []) {
    out.push({
      kind: 'comment',
      key: `c:${it.thread?.id}`,
      group: 'today',
      item: it,
      members: input.commentMembers,
    })
  }
  for (const a of input.accounts) {
    if (mine && a.isMine && a.status !== 'ok' && a.status !== '')
      out.push({
        kind: 'account',
        key: `a:${a.accountId}`,
        group: 'today',
        account: a,
        name: input.accountNames.get(a.accountId) ?? '',
      })
  }
  for (const d of input.debits) {
    if (!mine || !d.isMine || d.dismissed) continue
    const days = d.returnBy ? daysFrom(today, d.returnBy) : undefined
    const group = days === undefined ? 'today' : days < 0 ? undefined : (dayGroup(days) ?? 'week')
    if (group) out.push({ kind: 'debit', key: `b:${d.id}`, group, debit: d, days })
  }
  for (const r of input.rules) {
    if (mine && r.trial && r.isMine)
      out.push({ kind: 'rule', key: `r:${r.id}`, group: 'week', rule: r })
  }
  for (const x of input.instructions ?? []) {
    if (shared && x.pending)
      out.push({ kind: 'instruction', key: `i:${x.id}`, group: 'today', instruction: x })
  }
  return out
}

export function matches(item: Item, f: Filter): boolean {
  switch (f) {
    case 'all':
      return true
    case 'plans':
      return item.kind === 'decision'
    case 'questions':
      return false
    case 'tasks':
      return ['deadline', 'account', 'debit', 'rule'].includes(item.kind)
    case 'me':
      return (
        item.kind === 'comment' ||
        item.kind === 'instruction' ||
        (item.kind === 'decision' && item.decision.can?.secondApprove === true)
      )
  }
}

// The batchable decisions among items.
export function batchable(items: readonly Item[]): Decision[] {
  return items.flatMap((x) =>
    x.kind === 'decision' && isBatchable(x.decision) ? [x.decision] : [],
  )
}

export function openDecisions(items: readonly Item[]): Decision[] {
  return items.flatMap((x) => (x.kind === 'decision' ? [x.decision] : []))
}
