import { Code, ConnectError } from '@connectrpc/connect'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { postForm, type UploadOptions } from '../../api/plainHttp.ts'
import { enumName, enumOf } from '../../api/restShape.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import type { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type Broker,
  type BrokerEvent,
  BrokerSchema,
  type CostSource,
  CostSourceSchema,
  type EventKind,
  EventKindSchema,
  type FundCategory,
  FundCategorySchema,
  type IbkrConnection,
  type IbkrStatus,
  IbkrStatusSchema,
  type ImportStatus,
  ImportStatusSchema,
  type InstrumentKind,
  InstrumentKindSchema,
  InvestService,
  type LossPot,
  LossPotSchema,
  type OpenLotKind,
  OpenLotKindSchema,
  type Source,
  SourceSchema,
  type VpCheckStatus,
  VpCheckStatusSchema,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { parseDecimalInput } from '../../ui/kit/money.ts'

// «Инвестиции» on lifeholder.invest.v1 (stage 5): the service, the short names of its enums (the
// REST API's strings, which the messages are keyed by: «event.buy», «lots.source.broker»), the
// upload of a broker file and the exact decimal arithmetic the views share.

export { InvestService }

export function useInvalidateInvest(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(InvestService) }),
    [queryClient],
  )
}

export const amt = (m: Money | undefined): string => m?.amount ?? '0'
export const num = (m: Money | undefined): number => (m ? Number(m.amount) : 0)

// ---- enum short names ----

export type BrokerName = 'ibkr' | 'trade_republic' | 'equateplus' | 'other'
export const brokerName = (b: Broker): BrokerName =>
  (enumName(BrokerSchema, b) || 'other') as BrokerName

export type EventKindName =
  | 'buy'
  | 'sell'
  | 'dividend'
  | 'interest'
  | 'fee'
  | 'tax'
  | 'withholding'
  | 'vorabpauschale'
  | 'corporate_action'
  | 'deposit'
  | 'withdrawal'
  | 'transfer_in'
  | 'transfer_out'
export const EVENT_KINDS: readonly EventKindName[] = [
  'buy',
  'sell',
  'dividend',
  'interest',
  'fee',
  'tax',
  'withholding',
  'vorabpauschale',
  'corporate_action',
  'deposit',
  'withdrawal',
  'transfer_in',
  'transfer_out',
]
export const eventKindName = (k: EventKind): EventKindName =>
  (enumName(EventKindSchema, k) || 'buy') as EventKindName
export const eventKindOf = (n: EventKindName): EventKind => enumOf(EventKindSchema, n) as EventKind

export type InstrumentKindName = 'stock' | 'etf' | 'fund' | 'bond' | 'other'
export const instrumentKindName = (k: InstrumentKind): InstrumentKindName =>
  (enumName(InstrumentKindSchema, k) || 'other') as InstrumentKindName
export const instrumentKindOf = (n: InstrumentKindName): InstrumentKind =>
  enumOf(InstrumentKindSchema, n) as InstrumentKind

export type FundCategoryName =
  | 'aktienfonds'
  | 'mischfonds'
  | 'immobilienfonds'
  | 'auslands_immobilienfonds'
  | 'sonstiger_fonds'
export const fundCategoryName = (c: FundCategory | undefined): FundCategoryName | undefined =>
  (enumName(FundCategorySchema, c) || undefined) as FundCategoryName | undefined
export const fundCategoryOf = (n: FundCategoryName): FundCategory =>
  enumOf(FundCategorySchema, n) as FundCategory

export type SourceName = 'ibkr_flex' | 'tr_csv' | 'broker_pdf' | 'manual' | 'equateplus_csv'
export const sourceName = (s: Source): SourceName =>
  (enumName(SourceSchema, s) || 'manual') as SourceName

export type ImportStatusName = 'queued' | 'running' | 'done' | 'failed'
export const importStatusName = (s: ImportStatus): ImportStatusName =>
  (enumName(ImportStatusSchema, s) || 'queued') as ImportStatusName

export type IbkrStatusName = 'active' | 'needs_token' | 'error'
export const ibkrStatusName = (s: IbkrStatus | undefined): IbkrStatusName | undefined =>
  (enumName(IbkrStatusSchema, s) || undefined) as IbkrStatusName | undefined

export type CostSourceName = 'trade' | 'broker' | 'user' | 'vest' | 'unknown'
export const costSourceName = (s: CostSource | undefined): CostSourceName =>
  (enumName(CostSourceSchema, s) || 'unknown') as CostSourceName

export type OpenLotKindName = 'buy' | 'transfer_in'
export const openLotKindName = (k: OpenLotKind): OpenLotKindName =>
  (enumName(OpenLotKindSchema, k) || 'buy') as OpenLotKindName

export type LossPotName = 'stock' | 'general'
export const lossPotName = (p: LossPot): LossPotName =>
  (enumName(LossPotSchema, p) || 'general') as LossPotName

export type VpCheckName = 'ok' | 'mismatch' | 'not_reported' | 'self_declare' | 'forecast'
export const vpCheckName = (s: VpCheckStatus): VpCheckName =>
  (enumName(VpCheckStatusSchema, s) || 'ok') as VpCheckName

// ---- broker files ----

// A PDF goes to extraction; an XLSX is EquatePlus's «Completed transactions» export; anything else
// is read as a Trade Republic CSV export (an EquatePlus CSV is told apart by its header).
export function isPdf(file: File): boolean {
  return file.type === 'application/pdf' || file.name.toLowerCase().endsWith('.pdf')
}

export function isXlsx(file: File): boolean {
  return (
    file.type === 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' ||
    file.name.toLowerCase().endsWith('.xlsx')
  )
}

// The broker files of a page (ARCH-V2 §2.5): a preview and the import after it name the same
// upload, so the file goes up once; an import deletes the upload on the server, which also drops
// one after an hour (internal/invest/uploads.go): an id is reused for 45 minutes at most.
const uploads = new WeakMap<File, { at: number; id: Promise<string> }>()
const UPLOAD_REUSE_MS = 45 * 60 * 1000

// uploadBrokerFile sends a broker file to POST /api/invest/imports/uploads (plain HTTP: the RPCs
// cannot stream a file) and answers its upload id for PreviewImport, CommitImport and
// ImportUpcomingVests.
export function uploadBrokerFile(file: File, opts: UploadOptions = {}): Promise<string> {
  const known = uploads.get(file)
  if (known && Date.now() - known.at < UPLOAD_REUSE_MS) return known.id
  const form = new FormData()
  form.append('file', file, file.name)
  const p = postForm<{ id: string }>('/invest/imports/uploads', form, opts).then((r) => r.id)
  uploads.set(file, { at: Date.now(), id: p })
  // A failed upload is tried again next time.
  p.catch(() => uploads.delete(file))
  return p
}

// withUpload runs an RPC on the file's upload; when the server no longer has it (expired, or
// already imported by another tab) the file goes up again once and the RPC is retried.
export async function withUpload<R>(
  file: File,
  call: (uploadId: string) => Promise<R>,
): Promise<R> {
  try {
    return await call(await uploadBrokerFile(file))
  } catch (e) {
    if (ConnectError.from(e).code !== Code.NotFound) throw e
    uploads.delete(file)
    return call(await uploadBrokerFile(file))
  }
}

// The previews of a broker file: nothing is stored and no event changes them, so no manifest routes
// them; a file is told apart by its name, size and mtime.
export const investPreviewKeys = {
  tr: (file: File, accountId: string) =>
    ['invest-preview', 'tr', file.name, file.size, file.lastModified, accountId] as const,
  eqp: (file: File, date: string, isin: string, taxPaid: string) =>
    [
      'invest-preview',
      'eqp',
      file.name,
      file.size,
      file.lastModified,
      date,
      isin,
      taxPaid,
    ] as const,
}

// forgetUpload drops a file's upload after its import (the server deleted it).
export function forgetUpload(file: File): void {
  uploads.delete(file)
}

// ---- formatting helpers shared by the views ----

// Fund category labels stay German in both languages (§9.8: tax terms are German).
export const CATEGORY_LABEL: Record<FundCategoryName, string> = {
  aktienfonds: 'Aktienfonds',
  mischfonds: 'Mischfonds',
  immobilienfonds: 'Immobilienfonds',
  auslands_immobilienfonds: 'Auslands-Immobilienfonds',
  sonstiger_fonds: 'sonstiger Fonds',
}

export const BROKER_SHORT: Record<BrokerName, string> = {
  ibkr: 'IBKR',
  trade_republic: 'TR',
  equateplus: 'EQP',
  other: '—',
}

// The name of an IBKR connection: the owner's label, else its query and accounts.
export function connectionName(c: IbkrConnection): string {
  if (c.label) return c.label
  const refs = c.accounts.map((a) => a.accountRef).join(', ')
  return refs ? `IBKR ${refs}` : `IBKR · Query ${c.queryId}`
}

// Teilfreistellung "0.3" → "30 %"; exact, no float rounding surprises for these rates.
export function percent(rate: string): string {
  const n = Math.round(Number(rate) * 1000) / 10
  return `${n} %`
}

// Change of value against cost in percent, one decimal; null when there is no cost.
export function deltaPct(value: string, cost: string): number | null {
  const c = Number(cost)
  if (!Number.isFinite(c) || c === 0) return null
  return Math.round(((Number(value) - c) / c) * 1000) / 10
}

// Decimal places a quantity string needs (trailing zeros dropped, at most 8): fractional shares
// such as "0.0044" keep every digit instead of rounding to 0.
export function quantityDigits(quantity: string): number {
  const frac = quantity.trim().split('.')[1] ?? ''
  return Math.min(frac.replace(/0+$/, '').length, 8)
}

export function isNegative(amount: string): boolean {
  return amount.trim().startsWith('-') && Number(amount) !== 0
}

// ---- exact quantities (8 decimals) without floats ----

const SCALE = 100_000_000n
const QTY = /^\d{1,12}([.,]\d{1,8})?$/

// Parses a non-negative decimal with at most 8 decimals ("10,3928" too) into units of 1e-8.
export function parseQty(s: string): bigint | null {
  const v = s.trim()
  if (!QTY.test(v)) return null
  const [int = '0', frac = ''] = v.replace(',', '.').split('.')
  return BigInt(int) * SCALE + BigInt(frac.padEnd(8, '0'))
}

export function formatQty(v: bigint): string {
  const neg = v < 0n
  const a = neg ? -v : v
  const int = a / SCALE
  const frac = (a % SCALE).toString().padStart(8, '0').replace(/0+$/, '')
  return `${neg ? '-' : ''}${int}${frac ? `.${frac}` : ''}`
}

// A non-negative decimal amount ("1234,5", "1 234,5"); returns it with a dot.
export function normDecimal(s: string, maxFrac = 8): string | null {
  const v = parseDecimalInput(s, { maxFractionDigits: maxFrac, allowNegative: false })
  if (!v || !/^\d{1,12}(\.|$)/.test(v)) return null
  return v
}

// Whole years and months of a holding period in days.
export function holdingParts(days: number): { years: number; months: number } {
  const years = Math.floor(days / 365.25)
  const months = Math.floor((days - years * 365.25) / 30.4375)
  return { years, months }
}

// Exact sums of decimal strings (money with 2 decimals): no floats.
export function sumMoney(values: readonly string[]): string {
  const cents = values.reduce((acc, v) => {
    const neg = v.trim().startsWith('-')
    const [int = '0', frac = ''] = v.trim().replace('-', '').split('.')
    const c = BigInt(int || '0') * 100n + BigInt(frac.padEnd(2, '0').slice(0, 2))
    return acc + (neg ? -c : c)
  }, 0n)
  const neg = cents < 0n
  const a = neg ? -cents : cents
  return `${neg ? '-' : ''}${a / 100n}.${(a % 100n).toString().padStart(2, '0')}`
}

// Exact sums of quantities (up to 8 decimals), signs dropped.
export function sumQty(values: readonly string[]): string {
  return formatQty(values.reduce((acc, v) => acc + (parseQty(v.replace('-', '')) ?? 0n), 0n))
}

// ---- every broker event of a filter ----

// Every page of the events of a filter, under the service's key (the module's events refresh it).
export const investEventKeys = {
  all: (input: AllEventsInput) => [...svcKey(InvestService), 'all-broker-events', input] as const,
}

export interface AllEventsInput {
  scope: ListScope
  accountId?: string
  year?: number
}

// A busy account has more than one page (500) of events in a year: a year's dividends and a
// security's history would silently stop there. useAllBrokerEvents reads the pages until the last
// (under the service's key, so the module's events refresh it).
export function useAllBrokerEvents(input: AllEventsInput, enabled = true) {
  const client = useRpcClient(InvestService)
  return useQuery({
    queryKey: investEventKeys.all(input),
    enabled,
    queryFn: async () => {
      const items: BrokerEvent[] = []
      let pageToken = ''
      // 200 pages of 500: far more than any household's history; never an endless loop.
      for (let i = 0; i < 200; i++) {
        const r = await client.listBrokerEvents({ ...input, pageSize: 500, pageToken })
        items.push(...r.items)
        pageToken = r.page?.nextPageToken ?? ''
        if (!pageToken) break
      }
      return items
    },
  })
}
