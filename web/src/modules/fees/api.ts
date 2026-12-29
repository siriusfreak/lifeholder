import { enumName } from '../../api/restShape.ts'
import {
  FeeKindSchema,
  type Hint,
  HintCodeSchema,
  type Item,
  SourceKindSchema,
} from '../../gen/lifeholder/fees/v1/fees_pb.ts'

// lifeholder.fees.v1 (§9.46): the page reads and changes FeeService with connect-query.
export type {
  AccountTotal,
  CategoryTotal,
  GetFeesResponse as Overview,
  Hint,
  Item as FeeItem,
} from '../../gen/lifeholder/fees/v1/fees_pb.ts'

export { feesKeys } from './keys.ts'

// The short names of the enums (account, fx_markup; free_account, pay_yearly), which key the
// page's messages.
export type Kind =
  | 'account'
  | 'card'
  | 'fx'
  | 'fx_markup'
  | 'atm'
  | 'payment'
  | 'return_debit'
  | 'dunning'
  | 'broker'
  | 'price_rise'
  | 'instalment'
  | 'other'
export type HintCode =
  | 'free_account'
  | 'card_fee'
  | 'fx_card'
  | 'paypal_fx'
  | 'atm'
  | 'payment'
  | 'return_debit'
  | 'dunning'
  | 'broker'
  | 'price_rise'
  | 'pay_yearly'

export const kindOf = (k: number): Kind => (enumName(FeeKindSchema, k) || 'other') as Kind
export const codeOf = (h: Hint): HintCode => enumName(HintCodeSchema, h.code) as HintCode

// eur is a Money's amount as a number (0 when the server left it out): only for sums and sorting.
export const eur = (m: { amount: string } | undefined): number => Number(m?.amount || 0)

// amountOf is a Money's decimal amount as the server sent it ('0' when it left it out): what a
// single amount is formatted from, so no float rounding touches it.
export const amountOf = (m: { amount: string } | undefined): string => m?.amount || '0'

// sumOf is what a total adds up to (paid + estimated + claimed).
export function sumOf(t: {
  paid?: { amount: string } | undefined
  estimated?: { amount: string } | undefined
  claimed?: { amount: string } | undefined
}): number {
  return eur(t.paid) + eur(t.estimated) + eur(t.claimed)
}

// sourceLink is where a fee's source opens: the booking, the letters, the subscription, the depot.
export function sourceLink(it: Item): string {
  switch (enumName(SourceKindSchema, it.sourceKind)) {
    case 'transaction':
      return `/money?tx=${encodeURIComponent(it.sourceId)}`
    case 'dunning_letter':
      return '/dunning'
    case 'subscription':
      return `/subscriptions?sub=${encodeURIComponent(it.sourceId)}`
    default:
      return '/invest'
  }
}

// hintLink is where acting on a hint starts.
export function hintLink(h: Hint): {
  to: string
  key: 'tax' | 'dunning' | 'subscription' | 'money' | 'invest'
} {
  const id = h.accountKey.slice(h.accountKey.indexOf(':') + 1)
  switch (codeOf(h)) {
    case 'free_account':
      return { to: '/tax', key: 'tax' }
    case 'dunning':
      return { to: '/dunning', key: 'dunning' }
    case 'price_rise':
    case 'pay_yearly':
      return { to: `/subscriptions?sub=${encodeURIComponent(id)}`, key: 'subscription' }
    case 'broker':
      return { to: '/invest', key: 'invest' }
    default:
      return { to: '/money/accounts', key: 'money' }
  }
}
