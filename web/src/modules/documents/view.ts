import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  DateSource,
  DocTypeFilter,
  type Document,
  DocumentStatus,
  Sort,
  Source,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import type { Formatters } from '../../i18n/format.ts'
import { pluralCategory } from '../../i18n/format.ts'
import type { Locale, MessageKey } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// lifeholder.documents.v1 in the words of the pages: the enums by the names the URL and the
// messages use (the REST API's strings), and the small formatting every documents page shares.

type Key = MessageKey<typeof messages>

export const DOC_TYPES = [
  'receipt',
  'invoice',
  'contract',
  'bank_letter',
  'broker_statement',
  'payslip',
  'tax_notice',
  'insurance',
  'other',
  'unknown',
] as const
export type DocType = (typeof DOC_TYPES)[number]

export const DOC_TYPE_FILTER: Readonly<Record<DocType, DocTypeFilter>> = {
  receipt: DocTypeFilter.RECEIPT,
  invoice: DocTypeFilter.INVOICE,
  contract: DocTypeFilter.CONTRACT,
  bank_letter: DocTypeFilter.BANK_LETTER,
  broker_statement: DocTypeFilter.BROKER_STATEMENT,
  payslip: DocTypeFilter.PAYSLIP,
  tax_notice: DocTypeFilter.TAX_NOTICE,
  insurance: DocTypeFilter.INSURANCE,
  other: DocTypeFilter.OTHER,
  unknown: DocTypeFilter.UNKNOWN,
}

export const TAX_CATEGORIES = [
  'Werbungskosten',
  'Handwerkerleistung_35a',
  'haushaltsnahe_DL_35a',
  'Sonderausgaben',
  'Vorsorge',
  'Krankheitskosten',
  'Kapitalertraege',
] as const

// Where a document came from, as the list's «Источник» filter names it.
export const SOURCES = ['drive', 'gmail', 'upload', 'broker'] as const
export type SourceName = (typeof SOURCES)[number]

export const SOURCE_ENUM: Readonly<Record<SourceName, Source>> = {
  drive: Source.DRIVE,
  gmail: Source.GMAIL,
  upload: Source.UPLOAD,
  broker: Source.BROKER,
}

export function sourceName(s: Source): SourceName {
  switch (s) {
    case Source.DRIVE:
      return 'drive'
    case Source.GMAIL:
      return 'gmail'
    case Source.BROKER:
      return 'broker'
    default:
      return 'upload'
  }
}

export const SORTS = ['relevance', 'date', 'amount_desc', 'amount_asc', 'added'] as const
export type SortName = (typeof SORTS)[number]

export const SORT_ENUM: Readonly<Record<SortName, Sort>> = {
  relevance: Sort.RELEVANCE,
  date: Sort.DATE,
  amount_desc: Sort.AMOUNT_DESC,
  amount_asc: Sort.AMOUNT_ASC,
  added: Sort.ADDED,
}

export type StatusName =
  | 'uploaded'
  | 'extracting'
  | 'extracted'
  | 'failed'
  | 'needs_password'
  | 'split'
  | 'merged'

export function statusName(s: DocumentStatus): StatusName {
  switch (s) {
    case DocumentStatus.EXTRACTING:
      return 'extracting'
    case DocumentStatus.EXTRACTED:
      return 'extracted'
    case DocumentStatus.FAILED:
      return 'failed'
    case DocumentStatus.NEEDS_PASSWORD:
      return 'needs_password'
    case DocumentStatus.SPLIT:
      return 'split'
    case DocumentStatus.MERGED:
      return 'merged'
    default:
      return 'uploaded'
  }
}

export type VisName = 'private' | 'household'

export const VIS_ENUM: Readonly<Record<VisName, Visibility>> = {
  private: Visibility.PRIVATE,
  household: Visibility.HOUSEHOLD,
}

export function visName(v: Visibility): VisName {
  return v === Visibility.HOUSEHOLD ? 'household' : 'private'
}

export function typeKey(docType: string | undefined): Key {
  return (DOC_TYPES as readonly string[]).includes(docType ?? '') && docType !== 'unknown'
    ? (`type.${docType}` as Key)
    : 'type.unknown'
}

export function iso(ts: Timestamp | undefined): string {
  if (!ts) return ''
  return new Date(Number(ts.seconds) * 1000 + Math.floor(ts.nanos / 1e6)).toISOString()
}

// The amount in its currency, null without one.
export function money(fmt: Formatters, doc: Pick<Document, 'total' | 'currency'>): string | null {
  const a = doc.total?.amount
  return a ? fmt.money(a, doc.total?.currency || doc.currency || 'EUR') : null
}

// «REWE · 54,12 € · 18.11.2026»: the server's label plus amount and the document's own date.
export function fullTitle(fmt: Formatters, doc: Document): string {
  const parts = [doc.label || doc.title]
  const m = money(fmt, doc)
  if (m) parts.push(m)
  if (doc.documentDate) parts.push(fmt.date(doc.documentDate))
  return parts.join(' · ')
}

export function fileKind(doc: Pick<Document, 'filename' | 'mimeType'>): string {
  const ext = doc.filename.includes('.') ? doc.filename.split('.').pop() : undefined
  if (ext && ext.length <= 5) return ext.toUpperCase()
  return doc.mimeType.split('/').pop()?.toUpperCase() ?? '?'
}

// A document as «Поделиться…» takes it: from the caller's own mail it needs its own consent,
// from the spouse's mail it never goes out (§9.11).
export function pickedDoc(doc: Pick<Document, 'id' | 'label' | 'title' | 'source' | 'isMine'>): {
  id: string
  title: string
  fromMail: boolean
  foreign: boolean
} {
  const mail = doc.source === Source.GMAIL
  return {
    id: doc.id,
    title: doc.label || doc.title,
    fromMail: mail && doc.isMine,
    foreign: mail && !doc.isMine,
  }
}

export function datedByDocument(doc: Pick<Document, 'dateSource'>): boolean {
  return doc.dateSource === DateSource.DOCUMENT
}

// Which files the server can put into one PDF (GET /api/documents/combined): PDFs, JPEG and PNG.
export function combinable(doc: Pick<Document, 'mimeType'>): boolean {
  return ['application/pdf', 'image/jpeg', 'image/png'].includes(doc.mimeType)
}

// The file over plain HTTP (ARCH-V2 §2.5): the viewer reads it inline, the download as is.
export function fileUrl(doc: Pick<Document, 'id' | 'contentUrl'>, inline = false): string {
  const url = doc.contentUrl || `/api/documents/${encodeURIComponent(doc.id)}/content`
  return inline ? `${url}?disposition=inline` : url
}

export function combinedUrl(ids: readonly string[], filename?: string): string {
  const p = new URLSearchParams({ ids: ids.join(',') })
  if (filename) p.set('filename', filename)
  return `/api/documents/combined?${p.toString()}`
}

export function countText(
  t: (k: Key, v: { n: number }) => string,
  locale: Locale,
  n: number,
): string {
  const rule = pluralCategory(locale, n)
  const key: Key =
    rule === 'one' ? 'list.count.one' : rule === 'few' ? 'list.count.few' : 'list.count.many'
  return t(key, { n })
}

// sessionStorage key of the list URL, so the document page's «back» returns to the same search.
export const LIST_URL_KEY = 'lh.documents.listUrl'
