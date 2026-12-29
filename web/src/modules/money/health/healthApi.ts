import { enumName } from '../../../api/restShape.ts'
import {
  type AccountHealth,
  DebitAlertReasonSchema,
  HealthStatusSchema,
} from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'

// Bank feed guard (internal/finance/health*.go, debitwatch.go) on lifeholder.finance.v1
// AccountService: per account whether the bank feed is complete and fresh, and the direct debits
// worth a second look.
export type {
  AccountHealth,
  DebitAlert,
  GetFeedHealthResponse as FeedHealth,
} from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'

export { healthKeys } from '../keys.ts'

export type HealthStatusName = 'ok' | 'drift' | 'stale' | 'gap'
export type DebitReasonName = 'new_creditor' | 'new_mandate' | 'amount_jump'

// The enums' short names, which key the messages ('' for an unset value).
export const statusOf = (h: Pick<AccountHealth, 'status'>): HealthStatusName | '' =>
  enumName(HealthStatusSchema, h.status) as HealthStatusName | ''
export const reasonOf = (r: number): DebitReasonName =>
  (enumName(DebitAlertReasonSchema, r) || 'new_creditor') as DebitReasonName
