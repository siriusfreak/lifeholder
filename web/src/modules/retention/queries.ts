import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  Condition,
  ConditionSchema,
  type GetRetentionResponse,
  type Item,
  RetentionService,
  RuleCode,
  RuleCodeSchema,
} from '../../gen/lifeholder/retention/v1/retention_pb.ts'

// «Хранить до» on lifeholder.retention.v1: the service, the short names the messages are keyed by
// (rule.handwerker, cond.vorbehalt) and the refresh after a shred mark.

export type { GetRetentionResponse as Overview, Item }
export { Condition, RetentionService, RuleCode }

export type RuleName =
  | 'never_permit'
  | 'never_civil'
  | 'payslip'
  | 'lease'
  | 'handwerker'
  | 'tax_evidence'
  | 'invoice'
  | 'receipt'
export type ConditionName =
  | 'kontenklaerung'
  | 'owner_pension'
  | 'kaution_open'
  | 'kaution_untracked'
  | 'bescheid_missing'
  | 'vorbehalt'

export const ruleName = (r: RuleCode): RuleName | '' => enumName(RuleCodeSchema, r) as RuleName | ''
export const conditionName = (c: Condition): ConditionName | '' =>
  enumName(ConditionSchema, c) as ConditionName | ''

export function useInvalidateRetention(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(RetentionService) }),
    [queryClient],
  )
}
