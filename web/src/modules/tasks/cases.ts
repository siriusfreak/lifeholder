import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  type Case,
  type CaseDetail,
  CasesService,
  type Item,
  ItemKind,
  ItemKindSchema,
  Kind,
  KindSchema,
  RefKindSchema,
  Status,
  StatusSchema,
  type Suggestion,
} from '../../gen/lifeholder/cases/v1/cases_pb.ts'
import { TaskService } from './queries.ts'

// Cases («Дела», Vorgänge §9.44) on lifeholder.cases.v1: the service, the short names the messages
// are keyed by (topic.accident, status.waiting, item.note) and the refresh after a change. A case's
// tasks are tasks too, so a change refreshes both services.

export type { Case, CaseDetail, Item, Suggestion }
export { CasesService, ItemKind, Kind, Status }

export const KINDS: readonly Kind[] = [
  Kind.GENERAL,
  Kind.ACCIDENT,
  Kind.INSURANCE_CLAIM,
  Kind.TAX,
  Kind.RESIDENCE,
  Kind.NATURALISATION,
  Kind.PENSION,
  Kind.DISPUTE,
  Kind.MOVE,
  Kind.HEALTH,
]
export const STATUSES: readonly Status[] = [Status.OPEN, Status.WAITING, Status.CLOSED]

export type KindName =
  | 'general'
  | 'accident'
  | 'insurance_claim'
  | 'tax'
  | 'residence'
  | 'naturalisation'
  | 'pension'
  | 'dispute'
  | 'move'
  | 'health'
export type StatusName = 'open' | 'waiting' | 'closed'
export type ItemName =
  | 'document'
  | 'transaction'
  | 'task'
  | 'mail_extraction'
  | 'email'
  | 'note'
  | 'dunning_letter'
export type RefName =
  | 'aktenzeichen'
  | 'claim'
  | 'file'
  | 'kassenzeichen'
  | 'tax_number'
  | 'pension_number'

export const kindName = (k: Kind) => (enumName(KindSchema, k) || 'general') as KindName
export const statusName = (s: Status) => (enumName(StatusSchema, s) || 'open') as StatusName
export const itemName = (k: ItemKind) => (enumName(ItemKindSchema, k) || 'note') as ItemName
export const refName = (k: number) => (enumName(RefKindSchema, k) || 'file') as RefName

export const isClosed = (c: Pick<Case, 'status'>) => c.status === Status.CLOSED

// useInvalidateCases refreshes every case and task query after a change.
export function useInvalidateCases(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: svcKey(CasesService) }),
      queryClient.invalidateQueries({ queryKey: svcKey(TaskService) }),
    ])
  }, [queryClient])
}

// todayIso is the local calendar day as YYYY-MM-DD.
export function todayIso(now: Date = new Date()): string {
  const m = String(now.getMonth() + 1).padStart(2, '0')
  const d = String(now.getDate()).padStart(2, '0')
  return `${now.getFullYear()}-${m}-${d}`
}
