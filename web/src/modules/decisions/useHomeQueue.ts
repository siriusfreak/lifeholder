import { useQuery as useRpcQuery, useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useScope } from '../../app/scope.tsx'
import { ActionsService } from '../../components/decisions/queries.ts'
import { AgentInstructionService } from '../../gen/lifeholder/agent/v1/schedules_pb.ts'
import { CommentService } from '../../gen/lifeholder/comments/v1/comments_pb.ts'
import { PipelineService } from '../../gen/lifeholder/pipelines/v1/pipelines_pb.ts'
import { financeKeys } from '../money/keys.ts'
import { feedHealthQuery, fetchAccounts } from '../money/lazyApi.ts'
import { TaskService } from '../tasks/queries.ts'
import { buildQueue, isoDay, queueInput } from './queries.ts'

// Deadlines read for the week ahead (overdue ones come first anyway).
export const HORIZON_DAYS = 8

// Home's queue as one set: the page lists it, its heading counts it, and the hub tab and the
// sidebar badge count it (through the manifest's useNavCount), all from the same queries, so the
// three never disagree. With a session only that agent session's plans are in it (the page's
// «Сессия» filter); the people's rows are left out then.
export function useHomeQueue(session = '') {
  const { scope } = useScope()
  const queue = useRpcQuery(
    ActionsService.method.listDecisions,
    session ? { ...queueInput, sessionId: session } : queueInput,
  )
  const deadlines = useRpcQuery(TaskService.method.listDeadlines, { horizonDays: HORIZON_DAYS })
  const inbox = useRpcQuery(CommentService.method.getCommentsInbox, {})
  const transport = useTransport()
  const health = useQuery({ ...feedHealthQuery(transport), select: (d) => d.home })
  const rules = useRpcQuery(PipelineService.method.listRules, {})
  const instructions = useRpcQuery(AgentInstructionService.method.listInstructions, {})
  const alerts = (health.data?.accounts ?? []).filter(
    (a) => a.isMine && a.status !== 'ok' && a.status !== '',
  )
  const own = useQuery({
    queryKey: financeKeys.accounts('mine'),
    queryFn: () => fetchAccounts(transport, 'mine'),
    enabled: alerts.length > 0,
  })
  const today = deadlines.data?.today || isoDay(new Date())

  const items = useMemo(
    () =>
      buildQueue({
        today,
        scope,
        decisions: queue.data?.items ?? [],
        deadlines: session ? [] : (deadlines.data?.items ?? []),
        comments: session ? [] : (inbox.data?.items ?? []),
        commentMembers: inbox.data?.members ?? [],
        accounts: session ? [] : (health.data?.accounts ?? []),
        accountNames: new Map((own.data ?? []).map((a) => [a.id, a.name])),
        debits: session ? [] : (health.data?.debits ?? []),
        rules: session ? [] : (rules.data?.items ?? []),
        instructions: session ? [] : (instructions.data?.items ?? []),
      }),
    [
      today,
      scope,
      session,
      queue.data,
      deadlines.data,
      inbox.data,
      health.data,
      own.data,
      rules.data,
      instructions.data,
    ],
  )
  // The count is known once the plans are; the people's rows join it as they arrive.
  const total = queue.data ? items.length : undefined
  return { items, total, queue }
}
