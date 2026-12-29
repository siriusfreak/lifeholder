import type { DescService } from '@bufbuild/protobuf'
import { type Client, createClient } from '@connectrpc/connect'
import { useTransport } from '@connectrpc/connect-query'
import { useMemo } from 'react'

// useRpcClient is a promise client of an RPC service on the app's transport, for code that calls
// methods itself (a page's own TanStack query with a custom key, a sequence of calls) rather than
// through connect-query's hooks.
export function useRpcClient<S extends DescService>(service: S): Client<S> {
  const transport = useTransport()
  return useMemo(() => createClient(service, transport), [service, transport])
}
