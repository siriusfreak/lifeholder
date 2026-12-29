import type { QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.dunning.v1 query (by name: the manifest is in the main bundle).
export const dunningRpcKey: QueryKey = serviceKey('lifeholder.dunning.v1.DunningService')

// The tab's badge (navCount.ts): court letters, the most urgent of all.
export const dunningCountKey: QueryKey = [
  'connect-query',
  { serviceName: 'lifeholder.dunning.v1.DunningService', methodName: 'CourtCount' },
]
