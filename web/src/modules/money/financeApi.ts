import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { Client } from '@connectrpc/connect'
import type { UploadOptions } from '../../api/plainHttp.ts'
import { postForm } from '../../api/plainHttp.ts'
import { enumName } from '../../api/restShape.ts'
import type { Uploader } from '../../api/upload.ts'
import { Visibility as VisibilityEnum } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import type { BankConnection } from '../../gen/lifeholder/finance/v1/bank_pb.ts'
import {
  AccountKind as AccountKindEnum,
  AccountKindSchema,
  ConnectionStatusSchema,
  TaxTag as TaxTagEnum,
  TaxTagSchema,
} from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import type { Import, ImportService } from '../../gen/lifeholder/finance/v1/imports_pb.ts'

// lifeholder.finance.v1: the Money pages read and change it with connect-query and the generated
// types. This file keeps the names the pages and their messages use for the enums, the filters,
// the statement upload and a few helpers.
export type {
  Bank,
  BankConnection,
  GetBankStatusResponse as BankStatus,
  StartBankLinkResponse as LinkStart,
} from '../../gen/lifeholder/finance/v1/bank_pb.ts'
export type { Category } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
export type {
  Account,
  Rule,
  Transaction,
} from '../../gen/lifeholder/finance/v1/finance_pb.ts'
export type { Import } from '../../gen/lifeholder/finance/v1/imports_pb.ts'
export { currentMonth, financeKeys, invalidateFinance, monthPeriod } from './keys.ts'

export type Visibility = 'private' | 'household'
export type AccountKind = 'checking' | 'savings' | 'card' | 'wallet' | 'bnpl' | 'other' | 'cash'
export type TaxTag =
  | 'werbungskosten'
  | 'vorsorge'
  | 'spende'
  | 'kirchensteuer'
  | 'kinderbetreuung'
  | 'haushaltsnah_35a'
  | 'handwerker_35a'
  | 'krankheitskosten'
  | 'kapital'
export type ReceiptStatus = 'matched' | 'unmatched' | 'paid_other' | 'awaiting'
export type ReceiptKind = 'receipt' | 'invoice' | 'order'
export type ReceiptSource = 'mail' | 'document'
export type PaidMethod = 'cash' | 'card' | 'other'

// The enums by their short names and back.
export const visibilityName = (v: VisibilityEnum): Visibility =>
  v === VisibilityEnum.HOUSEHOLD ? 'household' : 'private'
export const visibilityOf = (v: Visibility): VisibilityEnum =>
  v === 'household' ? VisibilityEnum.HOUSEHOLD : VisibilityEnum.PRIVATE
export const kindName = (k: AccountKindEnum): AccountKind =>
  (enumName(AccountKindSchema, k) || 'checking') as AccountKind
export const kindOf = (k: AccountKind): AccountKindEnum =>
  AccountKindSchema.values.find((v) => v.localName.toLowerCase() === k)?.number ??
  AccountKindEnum.CHECKING
export const tagName = (t: TaxTagEnum | undefined): TaxTag | undefined =>
  (enumName(TaxTagSchema, t) || undefined) as TaxTag | undefined
export const tagOf = (t: TaxTag): TaxTagEnum =>
  TaxTagSchema.values.find((v) => v.localName.toLowerCase() === t)?.number ?? TaxTagEnum.UNSPECIFIED
export const connectionStatus = (s: number | undefined): string =>
  enumName(ConnectionStatusSchema, s)

export const ACCOUNT_KINDS: readonly AccountKind[] = [
  'checking',
  'savings',
  'card',
  'wallet',
  'bnpl',
  'other',
]

// Countries Enable Banking serves (the bank picker's choice; American Express is under FR).
export const BANK_COUNTRIES: readonly string[] = [
  'AT',
  'BE',
  'DE',
  'DK',
  'EE',
  'ES',
  'FI',
  'FR',
  'GB',
  'IE',
  'IT',
  'LT',
  'LU',
  'LV',
  'NL',
  'NO',
  'PL',
  'PT',
  'SE',
]

export const TAX_TAGS: readonly TaxTag[] = [
  'werbungskosten',
  'vorsorge',
  'spende',
  'kirchensteuer',
  'kinderbetreuung',
  'haushaltsnah_35a',
  'handwerker_35a',
  'krankheitskosten',
  'kapital',
]

export interface Period {
  from: string // YYYY-MM-DD
  to: string
}

export interface TxFilters {
  period: Period
  accountId?: string | undefined
  category?: string | undefined
  taxTag?: TaxTag | undefined
  q?: string | undefined
}

export const RECEIPT_STATUSES: readonly ReceiptStatus[] = [
  'matched',
  'unmatched',
  'paid_other',
  'awaiting',
]
export const RECEIPT_KINDS: readonly ReceiptKind[] = ['receipt', 'invoice', 'order']
export const RECEIPT_SOURCES: readonly ReceiptSource[] = ['mail', 'document']

// The list filters without the period: the summary narrows its totals by them too.
export type SummaryFilters = Omit<TxFilters, 'period'>

// created is false when the same file was imported before.
export interface ImportOutcome {
  result: Import
  created: boolean
}

// The statement uploads of a page's files (ARCH-V2 §2.5): a preview and the import after it name
// the same upload, so the file goes up once.
const uploads = new WeakMap<File, Promise<string>>()

// uploadStatement sends a statement file to POST /api/finance/imports/uploads (plain HTTP, the
// RPCs cannot stream a file) and answers its upload id; the same File object is sent once.
export function uploadStatement(file: File, opts: UploadOptions = {}): Promise<string> {
  const known = uploads.get(file)
  if (known) return known
  const form = new FormData()
  form.append('file', file, file.name)
  const p = postForm<{ id: string }>('/finance/imports/uploads', form, opts).then((r) => r.id)
  uploads.set(file, p)
  // A failed upload is tried again next time.
  p.catch(() => uploads.delete(file))
  return p
}

// forgetUpload drops a file's upload after its import (CommitImport deletes it on the server).
export function forgetUpload(file: File): void {
  uploads.delete(file)
}

// commitStatement imports an uploaded statement (ImportService.CommitImport). skipRows, when
// given, replaces the rows left out when the same file was imported before.
export async function commitStatement(
  client: Client<typeof ImportService>,
  file: File,
  opts: {
    accountId?: string | undefined
    visibility: Visibility
    skipRows?: number[] | undefined
    onProgress?: ((fraction: number) => void) | undefined
    uploader?: Uploader | undefined
  },
): Promise<ImportOutcome> {
  const uploadId = await uploadStatement(file, {
    uploader: opts.uploader,
    onProgress: opts.onProgress,
  })
  const res = await client.commitImport({
    uploadId,
    accountId: opts.accountId,
    visibility: visibilityOf(opts.visibility),
    ...(opts.skipRows ? { skipRows: opts.skipRows, skipRowsSet: true } : {}),
  })
  forgetUpload(file)
  if (!res.import) throw new Error('import: empty answer')
  return { result: res.import, created: res.created }
}

// ---- helpers ----

// Days until an ISO timestamp, rounded down; negative when past.
export function daysUntil(iso: string, now = new Date()): number {
  return Math.floor((new Date(iso).getTime() - now.getTime()) / 86_400_000)
}

// One row per bank login: replaced and revoked connections are hidden, and so is a connection
// without accounts (active, expired or error) when a newer active one to the same bank exists (a
// re-login or renewal the server's upkeep has not replaced yet). The order of conns is kept.
export function visibleBankConnections(conns: readonly BankConnection[]): BankConnection[] {
  const status = (c: BankConnection) => connectionStatus(c.status)
  const live = conns.filter((c) => status(c) !== 'replaced' && status(c) !== 'revoked')
  const key = (c: BankConnection) => `${c.country}|${c.bankName}`
  const created = (c: BankConnection) => (c.createdAt ? timestampMs(c.createdAt) : 0)
  const newest = new Map<string, number>()
  for (const c of live) {
    if (status(c) !== 'active') continue
    const seen = newest.get(key(c))
    if (seen === undefined || created(c) > seen) newest.set(key(c), created(c))
  }
  return live.filter((c) => {
    if (c.accounts.length > 0) return true
    const latest = newest.get(key(c))
    return latest === undefined || latest <= created(c)
  })
}

// Consent chip of Settings.dc.html: teal while valid, amber within 14 days, red when over.
export function consentTone(days: number, status: string): 'teal' | 'amber' | 'red' {
  if (status !== 'active' || days < 0) return 'red'
  return days <= 14 ? 'amber' : 'teal'
}

export function maskIban(iban: string): string {
  return iban.length > 8 ? `${iban.slice(0, 4)} … ${iban.slice(-4)}` : iban
}
