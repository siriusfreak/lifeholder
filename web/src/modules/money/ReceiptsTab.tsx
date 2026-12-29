import './money.css'
import { useQuery } from '@connectrpc/connect-query'
import { keepPreviousData, useMutation, useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { enumName, enumOf } from '../../api/restShape.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import { useScope } from '../../app/scope.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  PaidMethodSchema,
  type Receipt,
  ReceiptKindSchema,
  ReceiptReasonSchema,
  ReceiptService,
  ReceiptSourceSchema,
  ReceiptStatusSchema,
  type TxRef,
  TxRefRole,
} from '../../gen/lifeholder/finance/v1/receipts_pb.ts'
import type { Formatters } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Drawer } from '../../ui/Drawer.tsx'
import {
  FilterBar,
  FilterChip,
  FilterChips,
  FilterSearch,
  type Option,
  OptionList,
} from '../../ui/FilterBar.tsx'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Menu, type MenuItem } from '../../ui/Menu.tsx'
import { PeriodPicker } from '../../ui/PeriodPicker.tsx'
import { type PeriodValue, parsePeriod, periodParam, periodRange } from '../../ui/period.ts'
import { DocLink } from '../../ui/viewer/docLink.tsx'
import {
  invalidateFinance,
  type PaidMethod,
  RECEIPT_KINDS,
  RECEIPT_SOURCES,
  RECEIPT_STATUSES,
  type ReceiptKind,
  type ReceiptSource,
  type ReceiptStatus,
} from './financeApi.ts'

// The receipt enums by the short names the messages and the URL use.
const statusOf = (r: Receipt) =>
  (enumName(ReceiptStatusSchema, r.status) || 'unmatched') as ReceiptStatus
const kindOf = (r: Receipt) => (enumName(ReceiptKindSchema, r.kind) || 'receipt') as ReceiptKind
const reasonOf = (r: Receipt) => enumName(ReceiptReasonSchema, r.reason)
const methodOf = (r: Receipt) => (enumName(PaidMethodSchema, r.paidMethod) || 'other') as PaidMethod

import { messages } from './i18n.ts'
import { bookingPeriod, moneyHref } from './links.ts'
import { Amount, type T, useErrorText } from './shared.tsx'

const MATCH_PARAM = 'match'
const ID = /^[0-9A-Za-z-]{1,64}$/

export const STATUS_CHIP: Readonly<Record<ReceiptStatus, string>> = {
  matched: 'teal',
  unmatched: 'amber',
  paid_other: 'gray',
  awaiting: 'blue',
}

// A status's count in the list's counts.
function countOf(
  c: { matched: number; unmatched: number; paidOther: number; awaiting: number },
  s: ReceiptStatus,
): number {
  return s === 'paid_other' ? c.paidOther : c[s]
}

function isStatus(v: string | null): v is ReceiptStatus {
  return v !== null && (RECEIPT_STATUSES as readonly string[]).includes(v)
}

function isKind(v: string | null): v is ReceiptKind {
  return v !== null && (RECEIPT_KINDS as readonly string[]).includes(v)
}

function isSource(v: string | null): v is ReceiptSource {
  return v !== null && (RECEIPT_SOURCES as readonly string[]).includes(v)
}

// Where a document receipt came from, as the row and the drawer say it.
export function docOrigin(t: T, r: Receipt): string {
  switch (r.documentSource) {
    case 'drive':
      return t('rc.docFrom.drive')
    case 'upload':
      return t('rc.docFrom.upload')
    case 'gmail':
      return t('rc.docFrom.gmail')
    default:
      return ''
  }
}

// Period, filters and the receipt being matched by hand all live in the URL.
function useReceiptParams() {
  const [params, setParams] = useSearchParams()
  const period = useMemo(() => parsePeriod(params.get('period')), [params])
  const statusRaw = params.get('status')
  const kindRaw = params.get('kind')
  const sourceRaw = params.get('source')
  const status = isStatus(statusRaw) ? statusRaw : undefined
  const kind = isKind(kindRaw) ? kindRaw : undefined
  const source = isSource(sourceRaw) ? sourceRaw : undefined
  const q = params.get('q')?.slice(0, 100) || undefined
  const matchRaw = params.get(MATCH_PARAM)
  const match = matchRaw && ID.test(matchRaw) ? matchRaw : null
  const set = (name: string, value: string | null | undefined) =>
    setParams((prev) => {
      const p = new URLSearchParams(prev)
      if (value) p.set(name, value)
      else p.delete(name)
      return p
    })
  return {
    period,
    status,
    kind,
    source,
    q,
    match,
    activeCount: (status ? 1 : 0) + (kind ? 1 : 0) + (source ? 1 : 0) + (q ? 1 : 0),
    setPeriod: (v: PeriodValue) => set('period', periodParam(v)),
    setStatus: (v: ReceiptStatus | undefined) => set('status', v),
    setKind: (v: ReceiptKind | undefined) => set('kind', v),
    setSource: (v: ReceiptSource | undefined) => set('source', v),
    setQ: (v: string) => set('q', v.trim()),
    openMatch: (id: string | null) => set(MATCH_PARAM, id),
    reset: () =>
      setParams((prev) => {
        const p = new URLSearchParams(prev)
        for (const n of ['status', 'kind', 'source', 'q']) p.delete(n)
        return p
      }),
  }
}

// «Чеки и счета» (Money): receipts, invoices and orders found in mail, and receipt and invoice
// documents (Drive scans, uploads), next to the bank payment that paid them, with the probable
// reason when none did. The owner corrects the matcher: match by hand, «paid otherwise», unlink.
export function ReceiptsTab() {
  const t = useT(messages)
  const { scope } = useScope()
  const errorText = useErrorText(t)
  const rp = useReceiptParams()
  const range = periodRange(rp.period)
  const list = useQuery(
    ReceiptService.method.listReceipts,
    {
      scope: listScope[scope],
      from: range.from,
      to: range.to,
      status: enumOf(ReceiptStatusSchema, rp.status),
      kind: enumOf(ReceiptKindSchema, rp.kind),
      source: enumOf(ReceiptSourceSchema, rp.source),
      q: rp.q || undefined,
    },
    { placeholderData: keepPreviousData },
  )
  const counts = list.data?.counts
  const items = list.data?.items ?? []
  const [helpOpen, setHelpOpen] = useState(false)

  const statusOptions = RECEIPT_STATUSES.map(
    (s): Option<ReceiptStatus> => ({
      value: s,
      label: t(`rc.status.${s}`),
      hint: counts ? String(countOf(counts, s)) : undefined,
    }),
  )
  const kindOptions = RECEIPT_KINDS.map(
    (k): Option<ReceiptKind> => ({ value: k, label: t(`rc.kind.${k}`) }),
  )
  const sourceOptions = RECEIPT_SOURCES.map(
    (s): Option<ReceiptSource> => ({ value: s, label: t(`rc.source.${s}`) }),
  )

  return (
    <>
      <FilterBar
        label={t('rc.filter.label')}
        testId="rc-filters"
        activeCount={rp.activeCount}
        onReset={rp.reset}
        help={
          <HelpPopover
            title={t('rc.how.title')}
            testId="rc-help"
            open={helpOpen}
            onOpenChange={setHelpOpen}
          >
            {t('rc.how.text')}
          </HelpPopover>
        }
      >
        <PeriodPicker value={rp.period} onChange={rp.setPeriod} />
        <FilterSearch
          value={rp.q ?? ''}
          onChange={rp.setQ}
          placeholder={t('rc.filter.search')}
          testId="rc-search"
        />
        <FilterChips>
          <FilterChip
            label={t('rc.filter.status')}
            valueLabel={
              rp.status
                ? t('rc.filter.statusValue', { name: t(`rc.status.${rp.status}`) })
                : undefined
            }
            testId="rc-filter-status"
            onClear={() => rp.setStatus(undefined)}
          >
            {(close) => (
              <OptionList
                options={statusOptions}
                value={rp.status}
                anyLabel={t('rc.filter.statusAny')}
                testIdPrefix="rc-status-option"
                onPick={(v) => {
                  rp.setStatus(v)
                  close()
                }}
              />
            )}
          </FilterChip>
          <FilterChip
            label={t('rc.filter.kind')}
            valueLabel={
              rp.kind ? t('rc.filter.kindValue', { name: t(`rc.kind.${rp.kind}`) }) : undefined
            }
            testId="rc-filter-kind"
            align="end"
            onClear={() => rp.setKind(undefined)}
          >
            {(close) => (
              <OptionList
                options={kindOptions}
                value={rp.kind}
                anyLabel={t('rc.filter.kindAny')}
                testIdPrefix="rc-kind-option"
                onPick={(v) => {
                  rp.setKind(v)
                  close()
                }}
              />
            )}
          </FilterChip>
          <FilterChip
            label={t('rc.filter.source')}
            valueLabel={
              rp.source
                ? t('rc.filter.sourceValue', { name: t(`rc.source.${rp.source}`) })
                : undefined
            }
            testId="rc-filter-source"
            align="end"
            onClear={() => rp.setSource(undefined)}
          >
            {(close) => (
              <OptionList
                options={sourceOptions}
                value={rp.source}
                anyLabel={t('rc.filter.sourceAny')}
                testIdPrefix="rc-source-option"
                onPick={(v) => {
                  rp.setSource(v)
                  close()
                }}
              />
            )}
          </FilterChip>
        </FilterChips>
      </FilterBar>
      {counts && (
        <div className="rc-counts" data-testid="rc-counts">
          {RECEIPT_STATUSES.map((s) => (
            <button
              key={s}
              type="button"
              className={`chip rc-count ${STATUS_CHIP[s]}${rp.status === s ? ' on' : ''}`}
              aria-pressed={rp.status === s}
              data-testid={`rc-count-${s}`}
              onClick={() => rp.setStatus(rp.status === s ? undefined : s)}
            >
              {t(`rc.status.${s}`)} · <span className="num">{countOf(counts, s)}</span>
            </button>
          ))}
        </div>
      )}
      <section className="card money-table-card" aria-label={t('rc.label')} data-testid="rc-list">
        {list.isPending ? (
          <p className="muted small">{t('rc.loading')}</p>
        ) : list.isError ? (
          <div className="notice error" role="alert">
            {t('rc.error', { reason: errorText(list.error) })}
          </div>
        ) : items.length === 0 ? (
          <div className="tx-empty" data-testid="rc-empty">
            <p className="muted small">
              {rp.activeCount > 0 ? t('rc.emptyFiltered') : t('rc.empty')}
            </p>
          </div>
        ) : (
          <div className="tblwrap">
            <table className="table rc-table">
              <thead>
                <tr>
                  <th className="rc-date">{t('rc.col.date')}</th>
                  <th className="rc-who">{t('rc.col.merchant')}</th>
                  <th className="rc-amt amt">{t('rc.col.total')}</th>
                  <th className="rc-st">{t('rc.col.status')}</th>
                  <th className="rc-pay-col">{t('rc.col.payment')}</th>
                  <th className="rc-act" aria-label={t('rc.act.menu')} />
                </tr>
              </thead>
              <tbody>
                {items.map((r) => (
                  <ReceiptRow key={r.id} t={t} r={r} onMatch={() => rp.openMatch(r.id)} />
                ))}
              </tbody>
            </table>
            {list.data?.truncated && (
              <p className="muted xsmall money-truncated">
                {t('rc.truncated', { n: items.length })}
              </p>
            )}
          </div>
        )}
      </section>
      <MatchDrawer t={t} id={rp.match} onClose={() => rp.openMatch(null)} />
    </>
  )
}

function TxLink({ t, x }: { t: T; x: TxRef }) {
  const { fmt } = useLocale()
  const { scope } = useScope()
  return (
    <Link
      to={moneyHref({ tx: x.id, period: bookingPeriod(x.bookingDate) }, scope)}
      className="rc-tx"
      data-testid="rc-tx-link"
      title={`${x.name} · ${x.accountName}`}
    >
      {x.role === TxRefRole.REFUND ? `${t('rc.refund')}: ` : ''}
      {x.name} · {fmt.date(x.bookingDate)} ·{' '}
      {x.amount ? fmt.money(x.amount.amount, x.amount.currency) : ''}
    </Link>
  )
}

// The payment cell: the booking(s), the method a person set, the due date or the probable reason.
function PaymentCell({ t, r, fmt }: { t: T; r: Receipt; fmt: Formatters }) {
  const status = statusOf(r)
  const reason = reasonOf(r)
  if (status === 'matched')
    return (
      <span className="rc-pay">
        {r.transactions.map((x) => (
          <TxLink key={`${x.id}-${x.role ?? ''}`} t={t} x={x} />
        ))}
        {reason === 'duplicate' && (
          <span className="muted xsmall" data-testid="rc-duplicate">
            {t('rc.reason.duplicate')}
          </span>
        )}
      </span>
    )
  if (status === 'paid_other')
    return (
      <span className="muted small">
        {t('rc.paidWith', { method: t(`rc.method.${methodOf(r)}`) })}
      </span>
    )
  if (status === 'awaiting')
    return (
      <span className="muted small">
        {r.dueOn ? t('rc.due', { date: fmt.date(r.dueOn) }) : t('rc.status.awaiting')}
      </span>
    )
  return (
    <span className="muted small" data-testid="rc-reason">
      {reason ? t(`rc.reason.${reason}` as Parameters<T>[0]) : t('rc.status.unmatched')}
      {r.candidates.length > 0 ? ` · ${t('rc.candidates', { n: r.candidates.length })}` : ''}
    </span>
  )
}

function ReceiptRow({ t, r, onMatch }: { t: T; r: Receipt; onMatch: () => void }) {
  const { fmt } = useLocale()
  const isDoc = enumName(ReceiptSourceSchema, r.source) === 'document'
  const status = statusOf(r)
  const sub = [
    t(`rc.kind.${kindOf(r)}`),
    isDoc ? [t('rc.source.document'), docOrigin(t, r)].filter(Boolean).join(', ') : '',
    r.items.length > 0 ? t('rc.items', { n: r.items.length }) : '',
    r.orderRef,
    r.isMine
      ? ''
      : isDoc
        ? t('rc.fromDocsOf', { name: r.ownerName })
        : t('rc.fromMailOf', { name: r.ownerName }),
    r.visibility === Visibility.HOUSEHOLD ? t('rc.shared') : '',
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <tr data-testid="rc-row" data-id={r.id}>
      <td className="rc-cell rc-date num" title={fmt.date(r.date)}>
        {fmt.date(r.date)}
      </td>
      <td className="rc-cell rc-who">
        {isDoc && r.documents[0] ? (
          <DocLink
            id={r.documents[0].id}
            title={r.documents[0].filename}
            className="rc-name"
            testId="rc-doc-link"
          >
            {r.merchant || r.documents[0].filename || '—'}
          </DocLink>
        ) : (
          <span className="rc-name">{r.merchant || '—'}</span>
        )}
        <span className="tx-sub">
          <span className="rc-st-narrow">
            {t(`rc.status.${status}`)} · {fmt.date(r.date)} ·{' '}
          </span>
          {sub}
        </span>
      </td>
      <td className="rc-cell rc-amt amt">
        <span className="num">{r.total ? fmt.money(r.total.amount, r.total.currency) : ''}</span>
      </td>
      <td className="rc-cell rc-st">
        <span className={`chip ${STATUS_CHIP[status]}`} data-testid="rc-status">
          {t(`rc.status.${status}`)}
        </span>
      </td>
      <td className="rc-cell rc-pay-col">
        <PaymentCell t={t} r={r} fmt={fmt} />
      </td>
      <td className="rc-cell rc-act">
        {r.isMine ? (
          <ReceiptActions t={t} r={r} onMatch={onMatch} />
        ) : (
          <span
            className="muted xsmall"
            title={t(isDoc ? 'rc.notMineDoc' : 'rc.notMine', {
              name: r.ownerName,
            })}
          >
            —
          </span>
        )}
      </td>
    </tr>
  )
}

function useReceiptMutation(t: T) {
  const queryClient = useQueryClient()
  const errorText = useErrorText(t)
  const m = useMutation({
    mutationFn: (fn: () => Promise<unknown>) => fn(),
    onSettled: () => invalidateFinance(queryClient),
  })
  return { m, error: m.isError ? t('rc.failed', { reason: errorText(m.error) }) : null }
}

function ReceiptActions({ t, r, onMatch }: { t: T; r: Receipt; onMatch: () => void }) {
  const api = useRpcClient(ReceiptService)
  const { m, error } = useReceiptMutation(t)
  const status = statusOf(r)
  const paid = (method: PaidMethod) => () =>
    m.mutate(() =>
      api.markReceiptPaidOther({ id: r.id, method: enumOf(PaidMethodSchema, method) ?? 0 }),
    )
  const items: MenuItem[] = [
    { id: 'match', label: t('rc.act.match'), onSelect: onMatch, testId: 'rc-act-match' },
  ]
  if (status !== 'paid_other') {
    items.push(
      { id: 'cash', label: t('rc.act.paidCash'), onSelect: paid('cash'), testId: 'rc-act-cash' },
      { id: 'card', label: t('rc.act.paidCard'), onSelect: paid('card'), testId: 'rc-act-card' },
      {
        id: 'other',
        label: t('rc.act.paidOther'),
        onSelect: paid('other'),
        testId: 'rc-act-other',
      },
    )
  }
  if (status === 'matched') {
    items.push({
      id: 'unlink',
      label: t('rc.act.unlink'),
      onSelect: () => m.mutate(() => api.unlinkReceipt({ id: r.id })),
      testId: 'rc-act-unlink',
    })
  } else if (r.manual) {
    items.push({
      id: 'reset',
      label: t('rc.act.reset'),
      onSelect: () => m.mutate(() => api.unlinkReceipt({ id: r.id })),
      testId: 'rc-act-reset',
    })
  }
  return (
    <>
      <Menu label={t('rc.act.menu')} icon="⋯" items={items} testId="rc-actions" />
      {error && (
        <span className="rc-err xsmall" role="alert">
          {error}
        </span>
      )}
    </>
  )
}

const MATCH_TITLE = 'rc-match-title'

// «Сопоставить вручную»: the matcher's candidates and everything near the date, best fit first.
function MatchDrawer({ t, id, onClose }: { t: T; id: string | null; onClose: () => void }) {
  const api = useRpcClient(ReceiptService)
  const { fmt } = useLocale()
  const errorText = useErrorText(t)
  const receipt = useQuery(
    ReceiptService.method.getReceipt,
    { id: id ?? '' },
    { enabled: id !== null, select: (res) => res.receipt },
  )
  const cands = useQuery(
    ReceiptService.method.listReceiptCandidates,
    { id: id ?? '' },
    { enabled: id !== null, select: (res) => res.candidates },
  )
  const [picked, setPicked] = useState<string[]>([])
  const { m, error } = useReceiptMutation(t)
  const close = () => {
    setPicked([])
    onClose()
  }
  const r = receipt.data
  return (
    <Drawer open={id !== null} onClose={close} labelledBy={MATCH_TITLE} testId="rc-match">
      <h2 id={MATCH_TITLE} className="drawer-title">
        {t('rc.match.title', { merchant: r?.merchant ?? '…' })}
      </h2>
      {r && (
        <div className="muted small">
          {t(`rc.kind.${kindOf(r)}`)} · {fmt.date(r.date)} ·{' '}
          <span className="num">{r.total ? fmt.money(r.total.amount, r.total.currency) : ''}</span>
        </div>
      )}
      <p className="muted small">{t('rc.match.hint')}</p>
      {cands.isPending ? (
        <p className="muted small">{t('rc.match.loading')}</p>
      ) : cands.isError ? (
        <div className="notice error" role="alert">
          {t('rc.error', { reason: errorText(cands.error) })}
        </div>
      ) : (cands.data ?? []).length === 0 ? (
        <p className="muted small" data-testid="rc-match-none">
          {t('rc.match.none')}
        </p>
      ) : (
        <ul className="rc-cands">
          {(cands.data ?? []).map((x) => (
            <li key={x.id}>
              <label className="rc-cand" data-testid="rc-cand">
                <input
                  type="checkbox"
                  checked={picked.includes(x.id)}
                  onChange={(e) =>
                    setPicked((p) =>
                      e.target.checked ? [...p, x.id].slice(-5) : p.filter((v) => v !== x.id),
                    )
                  }
                />
                <span className="rc-cand-who">
                  {x.name}
                  <span className="tx-sub">
                    {fmt.date(x.bookingDate)} · {x.accountName}
                  </span>
                </span>
                <Amount amount={x.amount?.amount ?? '0'} currency={x.amount?.currency ?? 'EUR'} />
              </label>
            </li>
          ))}
        </ul>
      )}
      {error && (
        <div className="notice error" role="alert">
          {error}
        </div>
      )}
      <div className="drawer-actions">
        <button
          type="button"
          className="btn pri"
          disabled={picked.length === 0 || m.isPending || id === null}
          data-testid="rc-match-save"
          onClick={() =>
            id &&
            m.mutate(() => api.matchReceipt({ id, transactionIds: picked }), {
              onSuccess: () => close(),
            })
          }
        >
          {t('rc.match.save')}
        </button>
      </div>
    </Drawer>
  )
}
