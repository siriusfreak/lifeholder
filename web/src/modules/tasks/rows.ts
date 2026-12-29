import { isRecordKind, links } from '../../app/links.ts'
import type { Scope } from '../../app/scope.tsx'
import type { EvidenceRef } from '../../gen/lifeholder/common/v1/ref_pb.ts'
import type { TFunction } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { type Case, isClosed } from './cases.ts'
import type { messages } from './i18n.ts'
import {
  Assignee,
  Category,
  type Deadline,
  daysUntil,
  isShared,
  type Task,
  TaskOrigin,
  TaskPriority,
} from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>

// One line of «Дела и сроки» (papers/tasks.html): a task, a deadline another module knows that is
// not a task yet (a Kündigung date, a tax year's Abgabefrist), or a case with the nearest due date
// of its open tasks. The row's id names its kind (task:<id>, deadline:<key>, case:<id>), the same
// as ?open= for the two that open in a drawer.
export type RowKind = 'task' | 'deadline' | 'case'

export interface WorkRow {
  id: string
  kind: RowKind
  due?: string
  isMine: boolean
  shared: boolean
  task?: Task
  deadline?: Deadline
  case?: Case
  // A case's open tasks.
  caseTasks?: number
}

export const rowId = (kind: RowKind, id: string) => `${kind}:${id}`

// buildRows merges the deadlines (open tasks with a date or a source, and the upcoming deadlines
// of other modules), the remaining open tasks (a chore beyond the horizon, a task without a date)
// and the cases. A case is due when its nearest open task is.
export function buildRows(
  deadlines: readonly Deadline[],
  tasks: readonly Task[],
  cases: readonly Case[],
): WorkRow[] {
  const out: WorkRow[] = []
  const seen = new Set<string>()
  const taskRow = (task: Task, deadline?: Deadline): WorkRow => ({
    id: rowId('task', task.id),
    kind: 'task',
    ...(task.due ? { due: task.due } : {}),
    isMine: task.isMine,
    shared: isShared(task),
    task,
    ...(deadline ? { deadline } : {}),
  })
  for (const d of deadlines) {
    if (d.task) {
      if (seen.has(d.task.id)) continue
      seen.add(d.task.id)
      out.push(taskRow(d.task, d))
      continue
    }
    out.push({
      id: rowId('deadline', d.key),
      kind: 'deadline',
      ...(d.due ? { due: d.due } : {}),
      isMine: d.isMine,
      shared: isShared(d),
      deadline: d,
    })
  }
  for (const task of tasks) {
    if (seen.has(task.id)) continue
    seen.add(task.id)
    out.push(taskRow(task))
  }
  const caseDue = new Map<string, { due?: string; n: number }>()
  for (const r of out) {
    const src = r.task?.source
    if (src?.subjectKind !== 'case') continue
    const at = caseDue.get(src.subjectId) ?? { n: 0 }
    at.n += 1
    if (r.task?.due && (!at.due || r.task.due < at.due)) at.due = r.task.due
    caseDue.set(src.subjectId, at)
  }
  for (const c of cases) {
    const at = caseDue.get(c.id)
    out.push({
      id: rowId('case', c.id),
      kind: 'case',
      ...(at?.due && !isClosed(c) ? { due: at.due } : {}),
      isMine: c.isMine,
      shared: isShared(c),
      case: c,
      caseTasks: at?.n ?? 0,
    })
  }
  return out
}

export type GroupKey =
  | 'overdue'
  | 'today'
  | 'week'
  | 'undated'
  | 'snoozed'
  | 'closed'
  | `m:${string}`

// groupOf places a row: snoozed tasks and closed cases apart, then by the days left (a week
// ahead), then by the month it is due in; without a date «когда будет время».
export function groupOf(r: WorkRow, today: string, now: Date = new Date()): GroupKey {
  if (r.case && isClosed(r.case)) return 'closed'
  if (r.task?.snoozedUntil && r.task.snoozedUntil > today) return 'snoozed'
  if (!r.due) return 'undated'
  const days = daysUntil(r.due, now)
  if (days < 0) return 'overdue'
  if (days === 0) return 'today'
  if (days <= 7) return 'week'
  return `m:${r.due.slice(0, 7)}`
}

const FIXED_FIRST: readonly GroupKey[] = ['overdue', 'today', 'week']
const FIXED_LAST: readonly GroupKey[] = ['undated', 'snoozed', 'closed']

// groupOrder sorts the groups: overdue, today, this week, the months in order, then the rest.
export function groupOrder(a: GroupKey, b: GroupKey): number {
  const rank = (k: GroupKey) => {
    const f = FIXED_FIRST.indexOf(k)
    if (f >= 0) return [f, '']
    const l = FIXED_LAST.indexOf(k)
    if (l >= 0) return [100 + l, '']
    return [10, k]
  }
  const [ra, ka] = rank(a)
  const [rb, kb] = rank(b)
  return ra !== rb ? Number(ra) - Number(rb) : String(ka).localeCompare(String(kb))
}

// rowOrder within a group: by date, an urgent task first on a day, then by name.
export function rowOrder(a: WorkRow, b: WorkRow): number {
  const da = a.due ?? '9999'
  const db = b.due ?? '9999'
  if (da !== db) return da.localeCompare(db)
  const ua = a.task?.priority === TaskPriority.HIGH ? 0 : 1
  const ub = b.task?.priority === TaskPriority.HIGH ? 0 : 1
  if (ua !== ub) return ua - ub
  return rawTitle(a).localeCompare(rawTitle(b))
}

function rawTitle(r: WorkRow): string {
  return r.task?.title ?? r.case?.title ?? r.deadline?.label ?? ''
}

export type KindFilter = 'all' | 'tasks' | 'deadlines' | 'cases'
export type WhoFilter = 'me' | 'partner'

export interface RowFilter {
  scope: Scope
  kind: KindFilter
  q: string
  who: WhoFilter | undefined
  agent: boolean
  closed: boolean
}

// inScope follows the header's Мои / Общие / Все.
export function inScope(r: Pick<WorkRow, 'isMine' | 'shared'>, scope: Scope): boolean {
  if (scope === 'mine') return r.isMine
  if (scope === 'household') return r.shared
  return true
}

// whoDoes: a task assigned to someone is theirs; otherwise the owner's. «partner» is any other
// member (the URL keeps the name of the two-member filter).
function whoDoes(r: WorkRow): WhoFilter {
  const a = r.task?.assignee
  if (a === Assignee.ME) return 'me'
  if (a === Assignee.OTHER) return 'partner'
  return r.isMine ? 'me' : 'partner'
}

export const fromAgent = (r: WorkRow) => r.task?.origin === TaskOrigin.ACTION

// matches applies the filter bar (the search reads the names the row shows).
export function matches(r: WorkRow, f: RowFilter, title: string): boolean {
  if (!inScope(r, f.scope)) return false
  if (f.kind === 'tasks' && r.kind !== 'task') return false
  if (f.kind === 'deadlines' && r.kind !== 'deadline' && !(r.kind === 'task' && r.due)) return false
  if (f.kind === 'cases' && r.kind !== 'case') return false
  if (r.case && isClosed(r.case) && !(f.closed || f.kind === 'cases')) return false
  if (f.who && whoDoes(r) !== f.who) return false
  if (f.agent && !fromAgent(r)) return false
  if (f.q) {
    const hay = [title, r.task?.notes ?? '', r.case?.reference ?? '', r.case?.notes ?? '']
      .join(' ')
      .toLocaleLowerCase()
    if (!hay.includes(f.q.toLocaleLowerCase())) return false
  }
  return true
}

// deadlineLabel names an upcoming deadline that is not a task (a task carries its own title).
export function deadlineLabel(t: T, d: Deadline): string {
  if (d.task) return d.task.title
  if (d.kind === 'cancel_by') return t('kind.cancel_by', { name: d.label })
  if (d.kind === 'pay_by') return t('kind.pay_by', { name: d.label || '?' })
  if (d.kind === 'debit_on') return t('kind.debit_on', { name: d.label || '?' })
  const year = d.year ?? ''
  switch (d.kind) {
    case 'filing':
    case 'advisor':
    case 'voluntary':
    case 'verlustbesch':
    case 'lst_ermaessigung':
    case 'basisrente':
      return t(`tax.${d.kind}`, { year })
  }
  if (d.kind.startsWith('vz_')) return t('tax.vz', { year })
  return d.label || t('tax.other', { year })
}

export function rowTitle(t: T, r: WorkRow): string {
  if (r.task) return r.task.title
  if (r.case) return r.case.title
  return r.deadline ? deadlineLabel(t, r.deadline) : ''
}

// sourceHref is where a task's or a deadline's record is handled; undefined when nowhere. A tax
// deadline's year (year) opens that year's tax pages, and a tax record of it its year's section.
export function sourceHref(
  src: EvidenceRef | undefined,
  category?: Category,
  year?: number,
): string | undefined {
  const kind = src?.subjectKind ?? ''
  const id = src?.subjectId ?? ''
  const taxYear = year ? `${links.hub('papers', { tab: 'tax' })}/${year}` : undefined
  if (kind && id) {
    if (isRecordKind(kind)) {
      return links.record(
        kind,
        id,
        kind.startsWith('tax_') && year ? { params: { year: String(year) } } : {},
      )
    }
    if (kind.startsWith('permit_')) return `${links.hub('papers', { tab: 'permits' })}`
    if (kind === 'tax_year') return taxYear ?? links.hub('papers', { tab: 'tax' })
    if (kind === 'emergency_binder') return links.hub('papers', { tab: 'emergency' })
  }
  if (category === Category.TAX) return taxYear ?? links.hub('papers', { tab: 'tax' })
  if (category === Category.INVOICE) return links.hub('inbox')
  return undefined
}

export type SourceName = 'document' | 'subscription' | 'case' | 'tax' | 'mail_extraction' | 'other'

export function sourceName(src: EvidenceRef | undefined): SourceName {
  const k = src?.subjectKind ?? ''
  if (k === 'document' || k === 'subscription' || k === 'case' || k === 'mail_extraction') return k
  if (k.startsWith('tax')) return 'tax'
  return 'other'
}
