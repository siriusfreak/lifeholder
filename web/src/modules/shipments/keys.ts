import type { QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.shipments.v1 query (by name: the manifests are in the main bundle).
export const shipmentsRpcKey: QueryKey = serviceKey('lifeholder.shipments.v1.ShipmentService')

// The tab's badge (navCount.ts), under the service key so shipment.* events refresh it.
export const overdueReturnsKey: QueryKey = [
  'connect-query',
  { serviceName: 'lifeholder.shipments.v1.ShipmentService', methodName: 'OverdueReturns' },
]
