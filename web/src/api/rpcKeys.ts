import type {
  DescMessage,
  DescMethodUnary,
  DescService,
  MessageInitShape,
} from '@bufbuild/protobuf'
import { createConnectQueryKey } from '@connectrpc/connect-query'
import type { QueryKey } from '@tanstack/react-query'

// Query keys of the RPC API for live updates and manual invalidation (ARCH-V2 §5.1).
//
// connect-query keys its queries itself: ["connect-query", {transport, serviceName, methodName,
// input, cardinality}]. TanStack matches invalidation filters as a partial prefix, so a key that
// leaves out transport, cardinality and input matches every query of a service (svcKey) or of one
// method (rpcKey), finite and infinite alike, whatever transport and input they ran with. A module
// manifest routes event kinds to them next to its REST key prefixes:
//
//   eventKinds: { 'tasks.*': [tasksKeys.all, svcKey(TaskService)] }
//
// createEventResolver (events.ts) needs no change: these are ordinary QueryKeys.

// Every query of the service.
export function svcKey(service: DescService): QueryKey {
  return createConnectQueryKey({ schema: service, cardinality: undefined })
}

// Every query of the service named typeName ("lifeholder.finance.v1.AccountService"): svcKey
// without the service's descriptor, for a module manifest that must not pull the generated code
// of its pages into the main bundle.
export function serviceKey(typeName: string): QueryKey {
  return ['connect-query', { serviceName: typeName }]
}

// Every query of one method, or only those whose input sets the given fields to these values
// (message keys leave out default values, so a partial input is a prefix of the full one).
export function rpcKey<I extends DescMessage, O extends DescMessage>(
  method: DescMethodUnary<I, O>,
  input?: MessageInitShape<I>,
): QueryKey {
  return createConnectQueryKey({ schema: method, input, cardinality: undefined })
}
