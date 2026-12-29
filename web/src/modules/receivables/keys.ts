import type { QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.receivables.v1 query (by name: the manifest is in the main bundle).
export const receivablesRpcKey: QueryKey = serviceKey('lifeholder.receivables.v1.ReceivableService')

// The tab's badge (navCount.ts), under the service key so receivable.* events refresh it.
export const receivablesCountKey = (scope: string): QueryKey => [
  'connect-query',
  {
    serviceName: 'lifeholder.receivables.v1.ReceivableService',
    methodName: 'AttentionCount',
    attention: { scope },
  },
]
