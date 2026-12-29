import { createClient, type Transport } from '@connectrpc/connect'
import { ShipmentService } from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'

// The «Гарантии» badge: returns whose money is overdue (their to-do is open).
export async function fetchOverdueReturns(transport: Transport): Promise<number> {
  const res = await createClient(ShipmentService, transport).getPurchaseSummary({})
  return res.overdue
}
