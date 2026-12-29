import { createClient, type Transport } from '@connectrpc/connect'
import { listScope } from '../../api/listScope.ts'
import type { Scope } from '../../app/scope.tsx'
import {
  ReceivableService,
  StatusGroup,
} from '../../gen/lifeholder/receivables/v1/receivables_pb.ts'

// The «Долги нам» badge: what waits for the person — proposals to confirm and overdue debts.
export async function fetchAttentionCount(transport: Transport, scope: Scope): Promise<number> {
  const res = await createClient(ReceivableService, transport).listReceivables({
    scope: listScope[scope],
    status: StatusGroup.ACTIVE,
  })
  return (res.summary?.proposed ?? 0) + (res.summary?.overdue ?? 0)
}
