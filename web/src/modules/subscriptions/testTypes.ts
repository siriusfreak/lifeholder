import type { components } from '../../api/gen/subscriptions.ts'

// The REST shapes of api/subscriptions.yaml the tests write their MSW fixtures in (the RPC
// answers come from them through test/restBacked.ts). Test-only.
type S = components['schemas']
export type Subscription = S['Subscription']
export type SubscriptionDetail = S['SubscriptionDetail']
export type Summary = S['Summary']
export type Signal = S['Signal']
export type ContractList = S['ContractList']
export type Letter = S['Letter']
export type Promo = S['SubscriptionPromo']
export type Pool = S['Pool']
export type PoolCandidate = S['PoolCandidate']
export type PoolDebtList = S['PoolDebtList']
