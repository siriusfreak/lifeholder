import type { QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'

// lifeholder.documents.v1 by name: the manifest is in the main bundle, the generated code loads
// with the page (and with the first count).
export const DOCUMENT_SERVICE = 'lifeholder.documents.v1.DocumentService'
export const documentsRpcKey: QueryKey = serviceKey(DOCUMENT_SERVICE)

// The tab's badge (count.ts), under the service key so document.* events refresh it.
export const unparsedCountKey: QueryKey = [
  'connect-query',
  { serviceName: DOCUMENT_SERVICE, methodName: 'UnparsedCount' },
]
