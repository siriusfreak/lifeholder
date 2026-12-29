import { createClient, type Transport } from '@connectrpc/connect'
import { listScope } from '../../api/listScope.ts'
import type { Scope } from '../../app/scope.tsx'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import type { GetFeedHealthResponse } from '../../gen/lifeholder/finance/v1/accounts_pb.ts'
import type { DebitReasonName, HealthStatusName } from './health/healthApi.ts'
import { healthKeys } from './keys.ts'

// Money's data for code in the main bundle (Home's queue, its counters): the finance descriptors
// load with the first call, in the chunk the money pages share, as navCount.ts does.

// The names of the caller's accounts in scope (AccountService.ListAccounts).
export async function fetchAccounts(
  transport: Transport,
  scope: Scope,
): Promise<{ id: string; name: string }[]> {
  const { AccountService } = await import('../../gen/lifeholder/finance/v1/accounts_pb.ts')
  const res = await createClient(AccountService, transport).listAccounts({
    scope: listScope[scope],
  })
  return res.accounts.map((a) => ({ id: a.id, name: a.name }))
}

// What Home's queue needs of the bank feed guard (AccountService.GetFeedHealth): the accounts'
// feed state and the direct debits to look at, with the enums by their short names.
export interface AccountAlert {
  accountId: string
  isMine: boolean
  status: HealthStatusName | ''
}

export interface DebitWatch {
  id: string
  isMine: boolean
  dismissed: boolean
  name: string
  reason: DebitReasonName
  amount: Money | undefined
  returnBy: string
}

export interface HomeHealth {
  accounts: AccountAlert[]
  debits: DebitWatch[]
}

// The bank feed guard as one cached value (healthKeys.all): the response as the money pages read it
// and Home's short form of it, so Home and the money pages share one query.
export interface FeedHealthData {
  raw: GetFeedHealthResponse
  home: HomeHealth
}

export function feedHealthQuery(transport: Transport) {
  return { queryKey: healthKeys.all, queryFn: () => fetchFeedHealth(transport) }
}

export async function fetchFeedHealth(transport: Transport): Promise<FeedHealthData> {
  const [{ AccountService }, { statusOf, reasonOf }] = await Promise.all([
    import('../../gen/lifeholder/finance/v1/accounts_pb.ts'),
    import('./health/healthApi.ts'),
  ])
  const res = await createClient(AccountService, transport).getFeedHealth({})
  const home: HomeHealth = {
    accounts: res.accounts.map((a) => ({
      accountId: a.accountId,
      isMine: a.isMine,
      status: statusOf(a),
    })),
    debits: res.debits.map((d) => ({
      id: d.id,
      isMine: d.isMine,
      dismissed: d.dismissed,
      name: d.name,
      reason: reasonOf(d.reason),
      amount: d.amount,
      returnBy: d.returnBy,
    })),
  }
  return { raw: res, home }
}
