import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  DeadlineKindSchema,
  DunningService,
  FindingCodeSchema,
  type Letter,
  LetterSourceSchema,
  LetterStatus,
  LetterStatusSchema,
  ReplyKindSchema,
  SeveritySchema,
  Stage,
  StageSchema,
  StaleReasonSchema,
} from '../../gen/lifeholder/dunning/v1/dunning_pb.ts'

// «Mahnungen» on lifeholder.dunning.v1 (stage 4): the service and the short names the messages
// are keyed by (stage.inkasso, status.open, f.paid_before).

export { DunningService }

export const STAGES: readonly Stage[] = [
  Stage.REMINDER,
  Stage.MAHNUNG,
  Stage.INKASSO,
  Stage.LAWYER,
  Stage.COURT_ORDER,
  Stage.ENFORCEMENT_ORDER,
]

export type StageName =
  | 'reminder'
  | 'mahnung'
  | 'inkasso'
  | 'lawyer'
  | 'court_order'
  | 'enforcement_order'
export type StatusName = 'open' | 'paid' | 'disputed' | 'resolved' | 'dismissed' | 'stale'
export type ReplyName = 'paid' | 'time_barred' | 'disputed' | 'fees'

export const stageName = (s: Stage) => (enumName(StageSchema, s) || 'mahnung') as StageName
export const statusName = (s: LetterStatus) =>
  (enumName(LetterStatusSchema, s) || 'open') as StatusName
export const sourceName = (s: number) =>
  (enumName(LetterSourceSchema, s) || 'manual') as 'document' | 'mail' | 'manual'
export const replyName = (k: number) => (enumName(ReplyKindSchema, k) || 'disputed') as ReplyName
export const findingName = (c: number) => enumName(FindingCodeSchema, c)
export const severityName = (s: number) =>
  (enumName(SeveritySchema, s) || 'info') as 'critical' | 'warn' | 'info'
export const deadlineName = (k: number) =>
  (enumName(DeadlineKindSchema, k) || 'pay_by') as 'widerspruch' | 'einspruch' | 'pay_by' | 'reply'
export const staleName = (r: number) =>
  (enumName(StaleReasonSchema, r) || 'manual') as 'time_barred' | 'quiet' | 'manual'

// A settled letter is closed for good (a disputed one is not): the server's rule.
export function settled(status: LetterStatus): boolean {
  return (
    status === LetterStatus.PAID ||
    status === LetterStatus.RESOLVED ||
    status === LetterStatus.STALE ||
    status === LetterStatus.DISMISSED
  )
}

export const isCourt = (s: Stage) => s === Stage.COURT_ORDER || s === Stage.ENFORCEMENT_ORDER

// byCase keeps the list's order (newest first) and puts the letters of one claim together.
export function byCase(items: readonly Letter[]): Letter[][] {
  const groups = new Map<string, Letter[]>()
  for (const l of items) {
    const g = groups.get(l.caseId)
    if (g) g.push(l)
    else groups.set(l.caseId, [l])
  }
  return [...groups.values()]
}

export function useInvalidateDunning(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(DunningService) }),
    [queryClient],
  )
}

export const LetterStatusOpen = LetterStatus.OPEN
