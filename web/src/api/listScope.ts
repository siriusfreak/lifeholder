import type { Scope } from '../app/scope.tsx'
import { ListScope } from '../gen/lifeholder/common/v1/scope_pb.ts'

// The page scope (?scope=) as the RPC API's lifeholder.common.v1.ListScope.
export const listScope: Record<Scope, ListScope> = {
  mine: ListScope.MINE,
  household: ListScope.HOUSEHOLD,
  all: ListScope.ALL,
}
