import { useQuery } from '@connectrpc/connect-query'
import { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  DocumentService,
  type DocumentStatus,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'

const PAGE = 50

// The caller's own documents in a state (a failed reading, a locked PDF): never the spouse's, whose
// files only their owner can read again or unlock.
export function useOwnDocuments(status: DocumentStatus) {
  return useQuery(DocumentService.method.listDocuments, {
    status,
    scope: ListScope.MINE,
    pageSize: PAGE,
  })
}

// The caller's open duplex proposals (owner only on the server).
export function useDuplexPairs() {
  return useQuery(DocumentService.method.listDuplexPairs, {})
}
