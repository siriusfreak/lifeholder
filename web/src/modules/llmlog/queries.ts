import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  type Call,
  type ClassCount,
  type KeptCount,
  KeptReason,
  LlmLogService,
  Outcome,
  OutcomeSchema,
  RedactionClass,
  RedactionClassSchema,
  type Settings,
  type Summary,
} from '../../gen/lifeholder/llmlog/v1/llmlog_pb.ts'

// «Что видели модели» on lifeholder.llmlog.v1.LlmLogService: the service, the short names the
// messages are keyed by (class.iban, outcome.error) and the refresh after a change.

export type { Call, ClassCount, KeptCount, Settings, Summary }
export { KeptReason, LlmLogService, Outcome, RedactionClass }

export type ClassName = 'iban' | 'tax_id' | 'social_security' | 'id_document' | 'card' | 'phone'
export type OutcomeName = 'ok' | 'error' | 'refused'

export const className = (c: RedactionClass) =>
  (enumName(RedactionClassSchema, c) || 'iban') as ClassName
export const outcomeName = (o: Outcome) => (enumName(OutcomeSchema, o) || 'error') as OutcomeName

// Detection priority, as the server lists them.
export const CLASSES: readonly RedactionClass[] = [
  RedactionClass.IBAN,
  RedactionClass.CARD,
  RedactionClass.SOCIAL_SECURITY,
  RedactionClass.TAX_ID,
  RedactionClass.ID_DOCUMENT,
  RedactionClass.PHONE,
]

// A page of the log: 50 calls.
export const PAGE = 50

// All prompt tokens of a call, the cached ones included, as the summary counts them.
export const inputTokens = (c: Call) => c.inputTokens + c.cacheReadTokens + c.cacheWriteTokens

// useInvalidateLlmLog refreshes the log and the switches after a change.
export function useInvalidateLlmLog(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(LlmLogService) }),
    [queryClient],
  )
}
