import { createClient, type Transport } from '@connectrpc/connect'
import { DunningService, StatusGroup } from '../../gen/lifeholder/dunning/v1/dunning_pb.ts'

// The «Mahnungen» badge: open court letters (two weeks to answer), as the summary counts them.
export async function fetchCourtCount(transport: Transport): Promise<number> {
  const res = await createClient(DunningService, transport).listDunning({
    status: StatusGroup.ACTIVE,
  })
  return res.summary?.court ?? 0
}
