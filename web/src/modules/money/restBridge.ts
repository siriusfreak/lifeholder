import { create, type DescMessage, type MessageShape } from '@bufbuild/protobuf'
import type { components } from '../../api/gen/finance.ts'
import { fromRest, toRest } from '../../api/restShape.ts'
import { type Transaction, TransactionSchema } from '../../gen/lifeholder/finance/v1/finance_pb.ts'

// The REST shapes the legacy drawer sections still render (until each is rewritten on the RPC
// types): a booking and «why this category».
export type RestTransaction = components['schemas']['Transaction']
export type CategoryExplanation = components['schemas']['CategoryExplanation']

// The drawer's sections that predate the redesign (split, story, lock, the correction scope, «why
// this category») speak the REST types of api/finance.yaml. Their data now comes from
// lifeholder.finance.v1 (ARCH-V2 §7.2: the web app stops calling /api/finance for the moved
// screens); these helpers put an RPC answer into the REST shape the contract tests hold equal,
// until each section is rewritten on the RPC types with its own page.

// restOf is msg (or the message's defaults when the server left it out) in the REST shape:
// Money as {amount, currency}, short enum names, required fields at their defaults.
export function restOf<T>(schema: DescMessage, msg: MessageShape<DescMessage> | undefined): T {
  return toRest(schema, msg ?? create(schema), { money: 'object', emitDefaults: true }) as T
}

// restRequest builds an RPC request from a REST body.
export function restRequest<Desc extends DescMessage>(
  schema: Desc,
  body: unknown,
): MessageShape<Desc> {
  return fromRest(schema, body)
}

// restTx is a booking as the REST sections take it.
export function restTx(tx: Transaction): RestTransaction {
  return restOf<RestTransaction>(TransactionSchema, tx)
}
