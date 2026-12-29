import type { QueryKey } from '@tanstack/react-query'
import { serviceKey } from '../../api/rpcKeys.ts'

// The services the inbox reads, by name: the manifests are in the main bundle, the generated
// code loads with the pages.
export const MAIL_SERVICE = 'lifeholder.mail.v1.MailService'
export const mailRpcKey: QueryKey = serviceKey(MAIL_SERVICE)

// The hub's badge (navCount.ts), under the service key so mail.* events refresh it.
export const triageCountKey: QueryKey = [
  'connect-query',
  { serviceName: MAIL_SERVICE, methodName: 'TriageCount' },
]
