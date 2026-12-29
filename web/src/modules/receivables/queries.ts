import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  type Receivable,
  ReceivableKind,
  ReceivableKindSchema,
  ReceivableService,
  ReceivableStatus,
  ReceivableStatusSchema,
} from '../../gen/lifeholder/receivables/v1/receivables_pb.ts'

// «Долги нам» on lifeholder.receivables.v1 (stage 4): the service, the short names the messages
// are keyed by (kind.deposit, status.open) and the helpers the page, the drawer and the form share.

export { ReceivableService }

export type KindName =
  | 'deposit'
  | 'loan_to_person'
  | 'rail_comp'
  | 'flight_comp'
  | 'reimbursement'
  | 'insurance_payout'
  | 'bonus'
  | 'refund'
  | 'other'
export type StatusName = 'proposed' | 'open' | 'claimed' | 'paid' | 'written_off' | 'dismissed'

export const kindName = (k: ReceivableKind): KindName =>
  (enumName(ReceivableKindSchema, k) || 'other') as KindName
export const statusName = (s: ReceivableStatus): StatusName =>
  (enumName(ReceivableStatusSchema, s) || 'open') as StatusName

export const KINDS: readonly ReceivableKind[] = [
  ReceivableKind.DEPOSIT,
  ReceivableKind.LOAN_TO_PERSON,
  ReceivableKind.RAIL_COMP,
  ReceivableKind.FLIGHT_COMP,
  ReceivableKind.REIMBURSEMENT,
  ReceivableKind.INSURANCE_PAYOUT,
  ReceivableKind.BONUS,
  ReceivableKind.REFUND,
  ReceivableKind.OTHER,
]

// Still expected: open or claimed.
export const isExpected = (r: Pick<Receivable, 'status'>) =>
  r.status === ReceivableStatus.OPEN || r.status === ReceivableStatus.CLAIMED

export function useInvalidateReceivables(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(ReceivableService) }),
    [queryClient],
  )
}

// The name to show: the title, else who owes it, else what kind it is.
export function receivableName(r: Receivable, kindLabel: string): string {
  return r.title || r.counterparty || kindLabel
}
