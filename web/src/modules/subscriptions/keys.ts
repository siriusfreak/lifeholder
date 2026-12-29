import type { QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.subscriptions.v1 query, for the subscription.* events. By service name
// (api/rpcKeys.ts serviceKey): the manifest is in the main bundle, the generated code is not.
export const subsRpcKeys: readonly QueryKey[] = [
  'SubscriptionService',
  'ContractService',
  'PoolService',
].map((name) => serviceKey(`lifeholder.subscriptions.v1.${name}`))

// The sidebar badge (navCount.ts), under the SubscriptionService key so every event and edit of
// the module refreshes it with the rest.
export const subsCountKey = (scope: string): QueryKey => [
  'connect-query',
  {
    serviceName: 'lifeholder.subscriptions.v1.SubscriptionService',
    methodName: 'SuggestedCount',
    suggested: { scope },
  },
]
