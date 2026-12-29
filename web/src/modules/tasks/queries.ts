import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { listScope } from '../../api/listScope.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import type { Scope } from '../../app/scope.tsx'
import { ListScope, Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  Assignee,
  AssignTo,
  Category,
  type CreateTaskRequestSchema,
  RecurFrom,
  Recurrence,
  RecurUnit,
  Rotation,
  type SetTemplateRequestSchema,
  TaskOrigin,
  TaskPriority,
  TaskService,
  TaskStatus,
  type UpdateTaskRequestSchema,
} from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'

// The tasks module's data on lifeholder.tasks.v1.TaskService (ARCH-V2 R0.6 pilot): pages call
// useQuery(TaskService.method.x, input) and useUpdateTask; this file holds the inputs, keys and
// the short names the pages' messages are keyed by.

export type {
  Deadline,
  DoneItem,
  GetActivityResponse as Activity,
  ListDeadlinesResponse as DeadlineList,
  RundfunkFinding,
  Task,
  Template,
} from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
export {
  Assignee,
  AssignTo,
  Category,
  ListScope,
  RecurFrom,
  Recurrence,
  RecurUnit,
  Rotation,
  TaskOrigin,
  TaskPriority,
  TaskService,
  TaskStatus,
  Visibility,
}

// A change to a task: UpdateTask's fields without the id.
export type TaskPatch = Omit<MessageInitShape<typeof UpdateTaskRequestSchema>, 'id' | '$typeName'>
// A new task (CreateTask) and a template switch (SetTemplate without the key).
export type NewTask = Omit<MessageInitShape<typeof CreateTaskRequestSchema>, '$typeName'>
export type TemplateChange = Omit<
  MessageInitShape<typeof SetTemplateRequestSchema>,
  'key' | '$typeName'
>

// Every task query, for invalidation and live updates. The deadlines list reads tasks,
// subscriptions and tax, and Home's queue shows deadlines and to-dos, so the manifest refreshes
// them on every event.
export const tasksKeys = { all: svcKey(TaskService) }

// ListTasks' input for the first n open tasks in scope.
export function openTasks(scope: Scope, n: number) {
  return { scope: listScope[scope], pageSize: n }
}

// useUpdateTask is UpdateTask with every task query refreshed after it (done or failed).
export function useUpdateTask() {
  const queryClient = useQueryClient()
  return useMutation(TaskService.method.updateTask, {
    onSettled: () => queryClient.invalidateQueries({ queryKey: tasksKeys.all }),
  })
}

// Short names (the REST strings) the messages are keyed by.
export const categoryName = {
  [Category.UNSPECIFIED]: 'other',
  [Category.DOCUMENT]: 'document',
  [Category.TAX]: 'tax',
  [Category.SUBSCRIPTION]: 'subscription',
  [Category.INVOICE]: 'invoice',
  [Category.OTHER]: 'other',
} as const satisfies Record<Category, string>

export const unitName = {
  [RecurUnit.UNSPECIFIED]: 'day',
  [RecurUnit.DAY]: 'day',
  [RecurUnit.WEEK]: 'week',
  [RecurUnit.MONTH]: 'month',
  [RecurUnit.YEAR]: 'year',
} as const satisfies Record<RecurUnit, string>

export const presetName = {
  [Recurrence.MONTHLY]: 'monthly',
  [Recurrence.QUARTERLY]: 'quarterly',
  [Recurrence.YEARLY]: 'yearly',
} as const

// isShared: the task (or deadline) is visible to the household.
export function isShared(x: { visibility: Visibility }): boolean {
  return x.visibility === Visibility.HOUSEHOLD
}

// isRecurring: the task repeats.
export function isRecurring(x: { recurrence: Recurrence }): boolean {
  return x.recurrence !== Recurrence.NONE && x.recurrence !== Recurrence.UNSPECIFIED
}

// instant is an RPC timestamp as the Date the formatters take.
export function instant(ts: Parameters<typeof timestampDate>[0] | undefined): Date | undefined {
  return ts ? timestampDate(ts) : undefined
}

// daysUntil counts calendar days from today to an ISO date (YYYY-MM-DD) in the browser's zone.
export function daysUntil(due: string, now: Date = new Date()): number {
  const [y, m, d] = due.split('-').map(Number)
  const target = Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1)
  const today = Date.UTC(now.getFullYear(), now.getMonth(), now.getDate())
  return Math.round((target - today) / 86_400_000)
}

// addDays returns the ISO date (YYYY-MM-DD) n days after the ISO date iso.
export function addDays(iso: string, n: number): string {
  const [y, m, d] = iso.split('-').map(Number)
  const t = new Date(Date.UTC(y ?? 1970, (m ?? 1) - 1, (d ?? 1) + n))
  return t.toISOString().slice(0, 10)
}
