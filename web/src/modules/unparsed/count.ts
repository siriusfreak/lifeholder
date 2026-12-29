import { createClient, type Transport } from '@connectrpc/connect'
import { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { DocumentService, DocumentStatus } from '../../gen/lifeholder/documents/v1/documents_pb.ts'

// The «Не распознано» badge: the caller's open duplex pairs plus their own files whose reading
// failed or that wait for a password (the totals of the lists the page shows).
export async function fetchUnparsedCount(transport: Transport): Promise<number> {
  const client = createClient(DocumentService, transport)
  const own = async (status: DocumentStatus) => {
    const r = await client.listDocuments({ status, scope: ListScope.MINE, pageSize: 1 })
    return r.page?.totalSize || r.items.length
  }
  const [failed, locked, pairs] = await Promise.all([
    own(DocumentStatus.FAILED),
    own(DocumentStatus.NEEDS_PASSWORD),
    client.listDuplexPairs({}).then((r) => r.items.length),
  ])
  return failed + locked + pairs
}
