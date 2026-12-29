import type { MessageInitShape } from '@bufbuild/protobuf'
import { postForBlob } from '../../../api/plainHttp.ts'
import { enumName, fromRest } from '../../../api/restShape.ts'
import { serviceKey } from '../../../api/rpcKeys.ts'
import type {
  BulkUpdateDocumentsRequestSchema,
  BulkUpdateDocumentsResponse,
} from '../../../gen/lifeholder/documents/v1/documents_pb.ts'
import {
  BookingFilterSchema,
  type BookingFilter as ProtoFilter,
} from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import {
  ReconcileStatusSchema,
  ReconciliationBasisSchema,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import type { Visibility } from '../financeApi.ts'

// Reconciliation and lock (§9.56), bulk edit and saved views (§9.57) on lifeholder.finance.v1
// (TransactionService, SavedViewService) with connect-query; the documents bulk edit is
// lifeholder.documents.v1's (internal/documents/bulk_docs.go). The CSV export is a file download
// and stays plain HTTP (ARCH-V2 §2.5).
export type {
  BulkOp,
  BulkResult,
  BulkRun,
  ReconcileSuggestionResponse as ReconcileSuggestion,
  Reconciliation,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
export type { SavedView } from '../../../gen/lifeholder/finance/v1/views_pb.ts'

export type ViewModule = 'bookings' | 'documents'

// A bookings filter as a saved view stores it (SavedView.filter, a JSON object) and as the
// search sends it: the field names and short enum values of the finance API (scope mine,
// direction out). toFilter makes the request message of it.
export interface BookingFilter {
  scope?: 'mine' | 'household' | 'all'
  from?: string
  to?: string
  account_id?: string
  category?: string
  tax_tag?: string
  direction?: 'out' | 'in'
  amount_min?: string
  amount_max?: string
  counterparty?: string
  iban?: string
  has_receipt?: boolean
  q?: string
}

export function toFilter(f: BookingFilter): ProtoFilter {
  return fromRest(BookingFilterSchema, f)
}

// The enums by the short names the messages use.
export const recStatus = (s: number) => enumName(ReconcileStatusSchema, s)
export const recBasis = (b: number) => enumName(ReconciliationBasisSchema, b)

// The documents bulk edit (lifeholder.documents.v1 BulkUpdateDocuments): what it sets (unset
// fields stay) and what it answers.
export type DocBulkPatch = Omit<MessageInitShape<typeof BulkUpdateDocumentsRequestSchema>, 'ids'>
export type DocBulkResult = BulkUpdateDocumentsResponse

// The documents a saved view lists: under lifeholder.documents.v1's key, so document.* events
// refresh them.
export const opsKeys = {
  documents: (scope: string, filter: object) =>
    [...serviceKey('lifeholder.documents.v1.DocumentService'), 'ops-view', scope, filter] as const,
}

// The CSV of the bookings a filter finds (a download: plain HTTP, the REST body).
export function exportCsv(filter: BookingFilter, name?: string): Promise<Blob> {
  return postForBlob('/finance/transactions/export', name ? { filter, name } : { filter })
}

// What a view's visibility select edits.
export type ViewVisibility = Visibility

// Saves a blob as a file (the CSV export).
export function saveBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.append(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

// The filter without empty fields (what a view stores and the search sends).
export function cleanFilter(
  f: {
    [K in keyof BookingFilter]?: BookingFilter[K] | undefined
  },
): BookingFilter {
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(f)) {
    if (v === undefined || v === null || v === '') continue
    out[k] = v
  }
  return out as BookingFilter
}

// A CSV file of documents rows (semicolon, BOM) for the documents view export, made in the browser
// from the list the person sees.
export function documentsCsv(
  head: readonly string[],
  rows: readonly (readonly (string | number | null | undefined)[])[],
): Blob {
  const cell = (v: string | number | null | undefined) => {
    let s = v === null || v === undefined ? '' : String(v)
    if (/^[=+\-@\t\r]/.test(s)) s = `'${s}`
    return /[;"\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s
  }
  const lines = [head, ...rows].map((r) => r.map(cell).join(';'))
  return new Blob([`\ufeff${lines.join('\r\n')}\r\n`], { type: 'text/csv;charset=utf-8' })
}
