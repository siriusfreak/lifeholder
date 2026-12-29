import { createClient, type Transport } from '@connectrpc/connect'
import { listScope } from '../../api/listScope.ts'
import type { Scope } from '../../app/scope.tsx'
import { SubscriptionService } from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'

// The «Подписки» badge away from the page: the subscriptions the detector found that wait for a
// confirmation (the summary's count).
export async function fetchSuggestedCount(transport: Transport, scope: Scope): Promise<number> {
  const res = await createClient(SubscriptionService, transport).getSubscriptionSummary({
    scope: listScope[scope],
  })
  return res.suggested
}
