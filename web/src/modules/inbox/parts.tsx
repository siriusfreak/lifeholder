import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { Link } from 'react-router'
import { useScope } from '../../app/scope.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { ReceiptService, ReceiptStatus } from '../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { EmailKind, type Extraction, ExtractionKind } from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import type { Formatters } from '../../i18n/format.ts'
import { type TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { bookingPeriod, moneyHref } from '../money/links.ts'
import type { messages } from './i18n.ts'

export type Key = MessageKey<typeof messages>
export type T = TFunction<Key>

// An ISO string of a timestamp ('' without one), what the day grouping and row times read.
export function iso(ts: Timestamp | undefined): string {
  return ts ? timestampDate(ts).toISOString() : ''
}

// The REST name of a kind (EmailKind.PAYSLIP_NOTICE → payslip_notice), the key of its message.
export function kindName(kind: EmailKind | undefined): string | undefined {
  if (kind === undefined || kind === EmailKind.UNSPECIFIED) return undefined
  return EmailKind[kind]?.toLowerCase()
}

export function extractionKindName(kind: ExtractionKind): string {
  return ExtractionKind[kind]?.toLowerCase() ?? 'receipt'
}

const KIND_TONE: Partial<Record<EmailKind, ChipTone>> = {
  [EmailKind.RECEIPT]: 'ok',
  [EmailKind.SHIPPING]: 'info',
  [EmailKind.OFFER]: 'warn',
  [EmailKind.DISCOUNT]: 'warn',
  [EmailKind.INVOICE]: 'accent',
}

// The lh/* label the message pane offers for a kind (allowlisted on the server).
export const KIND_LABEL: Partial<Record<EmailKind, string>> = {
  [EmailKind.RECEIPT]: 'lh/receipt',
  [EmailKind.ORDER]: 'lh/order',
  [EmailKind.SHIPPING]: 'lh/order',
  [EmailKind.OFFER]: 'lh/offer',
  [EmailKind.DISCOUNT]: 'lh/offer',
  [EmailKind.INVOICE]: 'lh/invoice',
  [EmailKind.NEWSLETTER]: 'lh/newsletter',
  [EmailKind.BANK]: 'lh/bank',
  [EmailKind.PAYSLIP_NOTICE]: 'lh/payslip',
}

export function KindChip({ t, kind }: { t: T; kind: EmailKind | undefined }) {
  const name = kindName(kind)
  return (
    <Chip tone={(kind !== undefined && KIND_TONE[kind]) || 'neutral'}>
      {t((name ? `kind.${name}` : 'kind.pending') as Key)}
    </Chip>
  )
}

export function XKindChip({ t, kind }: { t: T; kind: ExtractionKind }) {
  const tone: ChipTone =
    kind === ExtractionKind.RECEIPT ? 'ok' : kind === ExtractionKind.OFFER ? 'warn' : 'neutral'
  return <Chip tone={tone}>{t(`kind.${extractionKindName(kind)}` as Key)}</Chip>
}

export function money(fmt: Formatters, x: Extraction): string {
  const total = x.total
  return total?.amount ? fmt.money(total.amount, total.currency || x.currency || 'EUR') : ''
}

// Whole days from today until an ISO date (negative when past), in the browser's zone.
export function daysUntil(isoDate: string, now = new Date()): number {
  const [y, m, d] = isoDate.split('-').map(Number)
  const end = new Date(y ?? 0, (m ?? 1) - 1, d ?? 1)
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  return Math.round((end.getTime() - start.getTime()) / 86_400_000)
}

// «12 дн.» / «истекло» of an offer, or nothing.
export function ValidityChip({ t, until }: { t: T; until: string | undefined }) {
  if (!until) return null
  const days = daysUntil(until)
  if (days < 0) return <Chip>{t('x.expired')}</Chip>
  return <Chip tone="warn">{days === 0 ? t('x.today') : t('x.daysLeft', { n: days })}</Chip>
}

// The facts line of an extraction: items, order, code, expiry.
export function factsOf(t: T, fmt: Formatters, x: Extraction): string {
  return [
    x.items.length > 0 ? t('x.items', { n: x.items.length }) : '',
    x.orderRef ? t('x.order', { ref: x.orderRef }) : '',
    x.discountCode ? t('x.code', { code: x.discountCode }) : '',
    x.discountText,
    x.validUntil ? t('x.until', { date: fmt.date(x.validUntil) }) : '',
  ]
    .filter(Boolean)
    .join(' · ')
}

// The moment an extraction is listed by, as the server orders it: the document's date, else when
// its mail came (only its owner sees the mail), else when it was found.
export function extractionWhen(x: Extraction): string {
  return x.occurredOn ?? (iso(x.source?.receivedAt) || iso(x.createdAt))
}

export function isShared(x: Extraction): boolean {
  return x.visibility === Visibility.HOUSEHOLD
}

// The fact rows of one extraction.
export function extractionRows(fmt: Formatters, x: Extraction): [Key, string][] {
  const rows: [Key, string][] = []
  if (x.occurredOn) rows.push(['md.date', fmt.date(x.occurredOn)])
  if (money(fmt, x)) rows.push(['md.amount', money(fmt, x)])
  if (x.orderRef) rows.push(['md.order', x.orderRef])
  if (x.discountText) rows.push(['md.offer', x.discountText])
  if (x.discountCode) rows.push(['md.code', x.discountCode])
  if (x.validUntil) rows.push(['md.validUntil', fmt.date(x.validUntil)])
  if (x.items.length > 0) rows.push(['md.items', x.items.map((i) => i.desc).join(', ')])
  return rows
}

const BANK: Readonly<Record<ReceiptStatus, { key: Key; tone: ChipTone } | undefined>> = {
  [ReceiptStatus.UNSPECIFIED]: undefined,
  [ReceiptStatus.MATCHED]: { key: 'bank.matched', tone: 'ok' },
  [ReceiptStatus.UNMATCHED]: { key: 'bank.unmatched', tone: 'warn' },
  [ReceiptStatus.PAID_OTHER]: { key: 'bank.paid_other', tone: 'neutral' },
  [ReceiptStatus.AWAITING]: { key: 'bank.awaiting', tone: 'info' },
}

// Whether the bank shows the payment of these receipts and invoices (finance's matcher), by id.
// Finance answers only for what the viewer may see, the same as the mail list.
export function useBankStatuses(ids: readonly string[]): ReadonlyMap<string, ReceiptStatus> {
  const q = useQuery(
    ReceiptService.method.listReceipts,
    { ids: [...ids], idsSet: true },
    { enabled: ids.length > 0 },
  )
  return useMemo(() => new Map((q.data?.items ?? []).map((r) => [r.id, r.status])), [q.data])
}

export function BankChip({ t, status }: { t: T; status: ReceiptStatus | undefined }) {
  const b = status === undefined ? undefined : BANK[status]
  if (!b) return null
  return <Chip tone={b.tone}>{t(b.key)}</Chip>
}

// The payment of an extraction: its status and the booking, linked into Деньги.
export function BankLine({ t, id }: { t: T; id: string }) {
  const { fmt } = useLocale()
  const { scope } = useScope()
  const q = useQuery(ReceiptService.method.getReceipt, { id })
  const r = q.data?.receipt
  if (!r) return null
  const first = r.transactions[0]
  return (
    <span data-testid="mail-bank">
      <BankChip t={t} status={r.status} />{' '}
      {first ? (
        <Link
          to={moneyHref({ tx: first.id, period: bookingPeriod(first.bookingDate) }, scope)}
          data-testid="mail-bank-tx"
        >
          {first.name} · {fmt.date(first.bookingDate)}
        </Link>
      ) : (
        <Link to={moneyHref({ tab: 'receipts', period: bookingPeriod(r.date) }, scope)}>
          {t('md.bankOpen')}
        </Link>
      )}
    </span>
  )
}
