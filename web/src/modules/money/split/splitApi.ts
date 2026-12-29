import { useMemo } from 'react'
import type { components } from '../../../api/gen/finance.ts'
import { useRpcClient } from '../../../api/rpcClient.ts'
import {
  SetTransactionSplitRequestSchema,
  TransactionService,
  TxSplitSchema,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { restOf, restRequest } from '../restBridge.ts'

// «Разделить покупку» (internal/finance/splits*.go, ARCHITECTURE.md §9.47): one payment split into
// parts with their own category, tax tag and member, pre-filled from the linked receipt's lines.
export type TxSplit = components['schemas']['TxSplit']
export type SplitPart = components['schemas']['SplitPart']
export type SplitSuggestion = components['schemas']['SplitSuggestion']
export type SplitPartInput = components['schemas']['SplitPartInput']
export type SplitRequest = components['schemas']['SplitRequest']

// Under ['finance'], so every finance.* event (a split publishes finance.transaction_categorized)
// refreshes it.
export const splitKeys = {
  tx: (id: string) => ['finance', 'split', id] as const,
}

export interface SplitApi {
  get(id: string): Promise<TxSplit>
  set(id: string, body: SplitRequest): Promise<TxSplit>
  remove(id: string): Promise<TxSplit>
  shareLabels(id: string, shared: boolean): Promise<TxSplit>
}

// The split operations of lifeholder.finance.v1.TransactionService, answered in the REST shape
// this section's editor is written against (restBridge.ts).
export function useSplitApi(): SplitApi {
  const c = useRpcClient(TransactionService)
  return useMemo<SplitApi>(
    () => ({
      async get(id) {
        return restOf<TxSplit>(TxSplitSchema, (await c.getTransactionSplit({ id })).split)
      },
      async set(id, body) {
        const req = restRequest(SetTransactionSplitRequestSchema, { id, ...body })
        return restOf<TxSplit>(TxSplitSchema, (await c.setTransactionSplit(req)).split)
      },
      async remove(id) {
        return restOf<TxSplit>(TxSplitSchema, (await c.deleteTransactionSplit({ id })).split)
      },
      async shareLabels(id, shared) {
        const res = await c.shareTransactionSplitLabels({ id, shared })
        return restOf<TxSplit>(TxSplitSchema, res.split)
      },
    }),
    [c],
  )
}

// ---- cents arithmetic (no floats near money) ----

// Parses «3,45», «-1.5», «12» into cents; null when it is not an amount.
export function toCents(s: string): number | null {
  const m = /^\s*(-?)(\d{1,10})(?:[.,](\d{1,2}))?\s*$/.exec(s)
  if (!m) return null
  const cents = Number(m[2]) * 100 + Number((m[3] ?? '0').padEnd(2, '0'))
  return m[1] === '-' ? -cents : cents
}

// Cents as the API's decimal string («-12.30»).
export function fromCents(c: number): string {
  const sign = c < 0 ? '-' : ''
  const a = Math.abs(c)
  return `${sign}${Math.floor(a / 100)}.${String(a % 100).padStart(2, '0')}`
}

// Cents as an input value in the locale's decimal separator («12,30»).
export function inputCents(c: number, comma: boolean): string {
  const s = fromCents(c)
  return comma ? s.replace('.', ',') : s
}
