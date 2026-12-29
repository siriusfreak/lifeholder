import { createClient, type Transport } from '@connectrpc/connect'
import { MailService } from '../../gen/lifeholder/mail/v1/mail_pb.ts'

// The «Почта» badge: the caller's own classified mail waiting to be sorted.
export async function fetchTriageCount(transport: Transport): Promise<number> {
  const res = await createClient(MailService, transport).getMailSummary({})
  return res.summary?.triage ?? 0
}
