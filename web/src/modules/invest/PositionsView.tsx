import { create } from '@bufbuild/protobuf'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo, useState } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { MoneySchema } from '../../gen/lifeholder/common/v1/money_pb.ts'
import {
  type BrokerEvent,
  EventKind,
  type Instrument,
  type OpenLot,
  type Position,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { brokerText } from './EventsView.tsx'
import { messages } from './i18n.ts'
import s from './invest.module.css'
import {
  amt,
  BROKER_SHORT,
  brokerName,
  CATEGORY_LABEL,
  costSourceName,
  deltaPct,
  eventKindName,
  fundCategoryName,
  fundCategoryOf,
  holdingParts,
  type InstrumentKindName,
  InvestService,
  instrumentKindName,
  instrumentKindOf,
  isNegative,
  openLotKindName,
  percent,
  quantityDigits,
  sumMoney,
  sumQty,
  useAllBrokerEvents,
  useInvalidateInvest,
} from './queries.ts'
import { TransferDrawer, type TransferTarget } from './TransferDrawer.tsx'

type T = TFunction<MessageKey<typeof messages>>

// Classification choices: value "kind" or "kind:category".
const CLASSES = [
  'stock',
  'etf:aktienfonds',
  'etf:mischfonds',
  'fund:aktienfonds',
  'fund:mischfonds',
  'fund:immobilienfonds',
  'fund:auslands_immobilienfonds',
  'fund:sonstiger_fonds',
  'bond',
  'other',
] as const
type ClassValue = (typeof CLASSES)[number]

function needsClass(i: Instrument | undefined): boolean {
  if (!i) return false
  const k = instrumentKindName(i.kind)
  return k === 'other' || ((k === 'etf' || k === 'fund') && i.fundCategory === undefined)
}

export interface AccountOption {
  id: string
  label: string
}

// The accounts the positions are held in, in first-seen order.
export function positionAccounts(ps: readonly Position[]): AccountOption[] {
  const seen = new Map<string, AccountOption>()
  for (const p of ps) {
    if (!seen.has(p.accountId)) seen.set(p.accountId, { id: p.accountId, label: p.accountLabel })
  }
  return [...seen.values()]
}

const money = (amount: string) => create(MoneySchema, { amount, currency: 'EUR' })

// One row per security over all accounts (several at one broker, other brokers, the partner's
// shared ones): quantities, cost and value summed exactly, the lots of every account together,
// oldest first.
export function combinePositions(ps: readonly Position[]): { p: Position; accounts: number }[] {
  const by = new Map<string, Position[]>()
  for (const p of ps) {
    const isin = p.instrument?.isin ?? p.id
    const list = by.get(isin)
    if (list) list.push(p)
    else by.set(isin, [p])
  }
  return [...by.values()].map((list) => {
    const first = list[0] as Position
    if (list.length === 1) return { p: first, accounts: 1 }
    const lots = list
      .flatMap((p) => p.lots)
      .sort((a, b) => a.acquiredOn.localeCompare(b.acquiredOn))
    const combined: Position = {
      ...first,
      id: `combined:${first.instrument?.isin ?? first.id}`,
      quantity: sumQty(list.map((p) => p.quantity)),
      costEur: money(sumMoney(list.map((p) => amt(p.costEur)))),
      unknownCostQuantity: sumQty(list.map((p) => p.unknownCostQuantity)),
      valueEur: money(sumMoney(list.map((p) => amt(p.valueEur)))),
      isMine: list.every((p) => p.isMine),
      lots,
      lotNotices: list.flatMap((p) => p.lotNotices),
    }
    if (!list.every((p) => p.priceSource !== undefined)) delete combined.priceSource
    return { accounts: new Set(list.map((p) => p.accountId)).size, p: combined }
  })
}

// The open lot of a position that came by transfer and still has the broker's price only.
function pendingTransfer(p: Position): OpenLot | undefined {
  return p.lots.find(
    (l) =>
      openLotKindName(l.kind) === 'transfer_in' &&
      costSourceName(l.costSource) === 'broker' &&
      !l.internal,
  )
}

// The position open in its drawer (?position=<id>).
const schema = { position: param.string({ max: 80 }) }

// «Портфель» (PLAN §3 stage 5): the holdings as a list — a card per security on a phone, no fixed
// table width — filtered by account and grouped per account or per security; a row opens the
// position's drawer with its lots, its operations and the security's type. Positions are always
// today's: under a past year the page says so.
export function PositionsView({ year }: { year?: number } = {}) {
  const t = useT(messages)
  const { scope } = useScope()
  const { fmt } = useLocale()
  const [p, set] = useUrlState(schema)
  const [drawer, setDrawer] = useState<TransferTarget | null>(null)
  const [account, setAccount] = useState('')
  const [combined, setCombined] = useState(false)
  const list = useQuery(InvestService.method.listPositions, { scope: listScope[scope] })
  const all = list.data?.items ?? []
  const accounts = useMemo(() => positionAccounts(all), [all])
  const several = accounts.length > 1
  const shownAccount = accounts.some((a) => a.id === account) ? account : ''
  const rows = useMemo(() => {
    const filtered = shownAccount ? all.filter((x) => x.accountId === shownAccount) : all
    return combined && !shownAccount
      ? combinePositions(filtered)
      : filtered.map((x) => ({ p: x, accounts: 1 }))
  }, [all, shownAccount, combined])
  const inAccounts = new Map(rows.map((r) => [r.p.id, r.accounts]))

  if (list.isPending) {
    return (
      <div data-testid="positions-loading">
        <Skeleton rows={5} label={t('positions.loading')} />
      </div>
    )
  }
  if (list.isError) {
    return (
      <div data-testid="positions-error">
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      </div>
    )
  }
  if (all.length === 0) {
    return (
      <div data-testid="positions-empty">
        <EmptyState title={t('tab.positions')} message={t('positions.empty')} />
      </div>
    )
  }

  const typeChip = (i: Instrument | undefined) => {
    if (!i) return ''
    const k = instrumentKindName(i.kind)
    const cat = fundCategoryName(i.fundCategory)
    if ((k === 'etf' || k === 'fund') && cat)
      return `${CATEGORY_LABEL[cat]} ${percent(i.teilfreistellung)}`
    return t(`kind.${k}`)
  }
  const shown = rows.map((r) => r.p)

  return (
    <section className={s.col} aria-label={t('tab.positions')}>
      {/* The positions are always today's: under a past year say so, its 31.12 value is elsewhere. */}
      {year !== undefined && year < new Date().getFullYear() && (
        <p className={s.muted} data-testid="positions-today">
          {t('positions.today', { year })}
        </p>
      )}
      <RecordList<Position>
        label={t('tab.positions')}
        testId="positions-table"
        rowTestId="position-row"
        rows={shown}
        rowKey={(x) => x.id}
        rowName={(x) => x.instrument?.name || x.instrument?.isin || x.id}
        titleLabel={t('positions.instrument')}
        toolbar={
          several ? (
            <div className={s.toolbar} data-testid="positions-accounts">
              <div className={s.filter} data-testid="positions-account">
                <Select<string>
                  aria-label={t('positions.accountFilter')}
                  options={[
                    { id: '', label: t('positions.allAccounts') },
                    ...accounts.map((a) => ({ id: a.id, label: a.label })),
                  ]}
                  value={shownAccount}
                  onChange={(v) => setAccount(v ?? '')}
                />
              </div>
              {!shownAccount && (
                <div data-testid="positions-group">
                  <SegmentedControl<'accounts' | 'combined'>
                    label={t('positions.group')}
                    size="sm"
                    options={[
                      { value: 'accounts', label: t('positions.group.accounts') },
                      { value: 'combined', label: t('positions.group.combined') },
                    ]}
                    value={combined ? 'combined' : 'accounts'}
                    onChange={(v) => setCombined(v === 'combined')}
                  />
                </div>
              )}
            </div>
          ) : undefined
        }
        title={(x) => {
          const pending = pendingTransfer(x)
          const unknown = x.lots.some((l) => costSourceName(l.costSource) === 'unknown')
          return (
            <span className={s.title}>
              {x.instrument?.name || x.instrument?.isin}
              {(pending || unknown) && (
                <span data-testid="position-transfer-chip">
                  <Chip tone="warn">
                    {pending ? t('transfer.chip.none') : t('lots.source.unknown')}
                  </Chip>
                </span>
              )}
              {x.lotNotices.length > 0 && (
                <span data-testid="position-lot-notice">
                  <Chip tone="warn">{t('positions.lotNoticeChip')}</Chip>
                </span>
              )}
              {needsClass(x.instrument) && (
                <span data-testid="position-unclassified">
                  <Chip tone="warn">{t('positions.classifyPrompt')}</Chip>
                </span>
              )}
            </span>
          )
        }}
        sub={(x) => {
          const n = inAccounts.get(x.id) ?? 1
          return (
            <span data-testid="position-account">
              {x.instrument?.isin} ·{' '}
              {n > 1
                ? t('positions.inAccounts', { n })
                : several
                  ? x.accountLabel
                  : BROKER_SHORT[brokerName(x.broker)]}{' '}
              · {x.isMine ? t('owner.mine') : t('owner.partner')} · {typeChip(x.instrument)}
            </span>
          )
        }}
        columns={[
          {
            id: 'quantity',
            label: t('positions.quantity'),
            align: 'end',
            width: 'md',
            priority: 'low',
            render: (x) => (
              <span className={s.mono}>
                {fmt.number(Number(x.quantity), quantityDigits(x.quantity))}
              </span>
            ),
          },
          {
            id: 'value',
            label: t('positions.value'),
            align: 'end',
            width: 'md',
            render: (x) => {
              const incomplete = Number(x.unknownCostQuantity) > 0
              return (
                <span className={s.colEnd}>
                  <Amount value={amt(x.valueEur)} tone="none" />
                  {x.priceSource === undefined && (
                    <span className={s.muted}>
                      {incomplete ? t('positions.atCostIncomplete') : t('positions.atCost')}
                    </span>
                  )}
                </span>
              )
            },
          },
          {
            id: 'delta',
            label: 'Δ',
            align: 'end',
            width: 'sm',
            render: (x) => <Delta t={t} p={x} />,
          },
        ]}
        openId={p.position || null}
        onOpen={(id) => set({ position: id })}
      />
      <PositionDrawer
        t={t}
        rows={shown}
        id={p.position || null}
        onMove={(id) => set({ position: id })}
        onClose={() => set({ position: '' })}
        onTransfer={setDrawer}
      />
      <TransferDrawer target={drawer} onClose={() => setDrawer(null)} />
    </section>
  )
}

// The change of value against cost; none while units of unknown cost are held (a gain against a
// partial cost would be invented).
function Delta({ t, p }: { t: T; p: Position }) {
  const { fmt } = useLocale()
  const incomplete = Number(p.unknownCostQuantity) > 0
  const delta = incomplete ? null : deltaPct(amt(p.valueEur), amt(p.costEur))
  return (
    <span className={s.colEnd}>
      <span className={s.mono} data-sign={delta === null ? undefined : delta >= 0 ? 'pos' : 'neg'}>
        {delta === null
          ? '—'
          : `${delta > 0 ? '+' : delta < 0 ? '−' : ''}${fmt.number(Math.abs(delta), 1)} %`}
      </span>
      {incomplete && (
        <span className={s.muted} data-testid="position-cost-incomplete">
          {t('positions.costIncomplete', {
            q: fmt.number(Number(p.unknownCostQuantity), quantityDigits(p.unknownCostQuantity)),
          })}
        </span>
      )}
    </span>
  )
}

type Tab = 'lots' | 'events' | 'security'

// One position (?position=<id>): its value, then its open lots (acquisition date, holding period,
// cost and P&L, a transfer's purchase to enter), the operations of the security in its account,
// and the security's type for the Teilfreistellung. J/K move through the list.
function PositionDrawer({
  t,
  rows,
  id,
  onMove,
  onClose,
  onTransfer,
}: {
  t: T
  rows: readonly Position[]
  id: string | null
  onMove: (id: string) => void
  onClose: () => void
  onTransfer: (target: TransferTarget) => void
}) {
  const { fmt } = useLocale()
  const [tab, setTab] = useState<Tab>('lots')
  const ids = rows.map((x) => x.id)
  const index = id ? ids.indexOf(id) : -1
  const p = index >= 0 ? rows[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const tabs: RecordTab<Tab>[] = p
    ? [
        {
          id: 'lots',
          label: t('lots.show'),
          count: p.lots.length,
          ...(pendingTransfer(p) || p.lotNotices.length > 0 ? { attn: true } : {}),
          render: () => <LotsPanel t={t} p={p} onTransfer={onTransfer} />,
        },
        { id: 'events', label: t('drawer.events'), render: () => <EventsPanel t={t} p={p} /> },
        {
          id: 'security',
          label: t('drawer.security'),
          ...(needsClass(p.instrument) ? { attn: true } : {}),
          render: () => <SecurityPanel t={t} p={p} />,
        },
      ]
    : []
  return (
    <RecordDrawer
      open={id !== null && p !== undefined}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="trend"
      testId="position-drawer"
      title={p ? p.instrument?.name || p.instrument?.isin : undefined}
      amount={p ? <Amount value={amt(p.valueEur)} size="xl" tone="none" /> : undefined}
      meta={
        p ? (
          <span className={s.title}>
            <span className={s.mono}>{p.instrument?.isin}</span>
            <span>
              {fmt.number(Number(p.quantity), quantityDigits(p.quantity))} ·{' '}
              {p.id.startsWith('combined:') ? t('positions.group.combined') : p.accountLabel}
            </span>
            <Chip tone={p.isMine ? 'private' : 'neutral'}>
              {p.isMine ? t('owner.mine') : t('owner.partner')}
            </Chip>
          </span>
        ) : undefined
      }
      nav={{
        onPrev: prev ? () => onMove(prev) : undefined,
        onNext: next ? () => onMove(next) : undefined,
        index,
        total: ids.length,
      }}
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
    />
  )
}

// The open FIFO lots of a position: original acquisition date, holding period, cost, P&L; a lot that
// came by transfer with the broker's price only asks for its purchase (Depotübertrag).
function LotsPanel({
  t,
  p,
  onTransfer,
}: {
  t: T
  p: Position
  onTransfer: (target: TransferTarget) => void
}) {
  const { fmt } = useLocale()
  const pending = pendingTransfer(p)
  return (
    <div className={s.col}>
      {pending && (
        <div className={s.notice}>
          <span>{t('transfer.chip.none')}</span>
          {p.isMine && (
            <Button
              size="sm"
              onPress={() => onTransfer({ kind: 'edit', eventId: pending.eventId })}
              data-testid="position-transfer-set"
            >
              {t('transfer.set')}
            </Button>
          )}
        </div>
      )}
      {p.lotNotices.map((n) => (
        <div key={n.eventId} className={s.notice} role="note">
          <span>
            {t('positions.lotNotice', {
              own: fmt.money(amt(n.ownCostEur)),
              vest: fmt.money(amt(n.vestCostEur)),
              q: fmt.number(Number(n.quantity), quantityDigits(n.quantity)),
            })}
          </span>
          {p.isMine && (
            <Button
              size="sm"
              onPress={() => onTransfer({ kind: 'edit', eventId: n.eventId })}
              data-testid="position-lot-notice-edit"
            >
              {t('transfer.set')}
            </Button>
          )}
        </div>
      ))}
      {p.lots.length === 0 ? (
        <p className={s.muted}>{t('drawer.noLots')}</p>
      ) : (
        <ul
          className={s.rows}
          aria-label={t('lots.title', { name: p.instrument?.name || p.instrument?.isin || '' })}
        >
          {p.lots.map((l, i) => {
            const { years, months } = holdingParts(l.holdingDays)
            const source = costSourceName(l.costSource)
            const transferIn = openLotKindName(l.kind) === 'transfer_in'
            const editable = p.isMine && transferIn && !l.internal
            // Units moved from another of the owner's IBKR accounts: their purchase is edited there.
            const atSource = p.isMine && l.internal && transferIn ? l.sourceEventId : undefined
            return (
              // biome-ignore lint/suspicious/noArrayIndexKey: lots have no id; the order is FIFO.
              <li key={i} className={s.lot} data-testid="lot-row">
                <span className={s.colTight}>
                  <span className={s.title}>
                    <span className={s.mono}>{fmt.date(l.acquiredOn)}</span>
                    {l.internal ? (
                      <span data-testid="lot-internal">
                        <Chip tone={source === 'unknown' ? 'warn' : 'neutral'}>
                          {t('lots.source.internal')}
                        </Chip>
                      </span>
                    ) : (
                      <Chip tone={source === 'unknown' || source === 'broker' ? 'warn' : 'neutral'}>
                        {t(`lots.source.${source}`)}
                      </Chip>
                    )}
                  </span>
                  <span className={s.muted}>
                    {t('lots.period', { y: years, m: months })}
                    {l.receivedOn && ` · ${t('lots.received', { date: fmt.date(l.receivedOn) })}`}
                    {l.note && ` · ${l.note}`}
                  </span>
                  {(atSource || editable) && (
                    <span className={s.actions}>
                      {atSource && (
                        <Button
                          size="sm"
                          variant="ghost"
                          onPress={() => onTransfer({ kind: 'edit', eventId: atSource })}
                          data-testid="lot-edit-source"
                        >
                          {source === 'broker' ? t('lots.setAtSource') : t('transfer.edit')}
                        </Button>
                      )}
                      {editable && (
                        <Button
                          size="sm"
                          variant="ghost"
                          onPress={() => onTransfer({ kind: 'edit', eventId: l.eventId })}
                          data-testid="lot-edit"
                        >
                          {source === 'broker' ? t('transfer.set') : t('transfer.edit')}
                        </Button>
                      )}
                    </span>
                  )}
                </span>
                <span className={s.colEnd}>
                  <span className={s.mono}>
                    {fmt.number(Number(l.quantity), quantityDigits(l.quantity))}
                  </span>
                  <span className={s.muted}>{l.costEur ? fmt.money(amt(l.costEur)) : '—'}</span>
                  {l.unrealizedEur ? (
                    <span
                      className={s.mono}
                      data-sign={isNegative(amt(l.unrealizedEur)) ? 'neg' : 'pos'}
                    >
                      {fmt.money(amt(l.unrealizedEur))}
                    </span>
                  ) : (
                    <span className={s.muted}>—</span>
                  )}
                </span>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}

// The security's operations in the position's account (every account for a combined row), newest
// first: buys, sales, dividends, transfers.
function EventsPanel({ t, p }: { t: T; p: Position }) {
  const { fmt } = useLocale()
  const { scope } = useScope()
  const combined = p.id.startsWith('combined:')
  const q = useAllBrokerEvents({
    scope: listScope[scope],
    ...(combined ? {} : { accountId: p.accountId }),
  })
  if (q.isPending) return <Skeleton rows={3} label={t('events.loading')} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const isin = p.instrument?.isin
  const events = q.data.filter((e: BrokerEvent) => e.instrument?.isin === isin)
  if (events.length === 0) return <p className={s.muted}>{t('events.empty')}</p>
  return (
    <ul className={s.rows} data-testid="position-events">
      {events.map((e) => (
        <li key={e.id} className={s.lot} data-testid="position-event">
          <span className={s.colTight}>
            <span className={s.title}>
              <span className={s.mono}>{fmt.date(e.tradeDate)}</span>
              <Chip>{t(`event.${eventKindName(e.kind)}`)}</Chip>
            </span>
            <span className={s.muted}>
              {e.quantity ? fmt.number(Number(e.quantity), quantityDigits(e.quantity)) : ''}
              {e.kind === EventKind.CORPORATE_ACTION && ` ${brokerText(e.description)}`}
            </span>
          </span>
          <Amount value={amt(e.amountEur)} />
        </li>
      ))}
    </ul>
  )
}

// The security: its type and fund category (the Teilfreistellung), set by its owner when the broker
// did not say.
function SecurityPanel({ t, p }: { t: T; p: Position }) {
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateInvest()
  const classify = useMutation(InvestService.method.classifyInstrument, {
    onSettled: () => invalidate(),
  })
  const i = p.instrument
  if (!i) return null
  const k = instrumentKindName(i.kind)
  const cat = fundCategoryName(i.fundCategory)
  return (
    <div className={s.col}>
      <dl className={s.kv}>
        <dt>ISIN</dt>
        <dd className={s.mono}>{i.isin}</dd>
        {i.symbol && (
          <>
            <dt>{t('drawer.symbol')}</dt>
            <dd>{i.symbol}</dd>
          </>
        )}
        <dt>{t('positions.type')}</dt>
        <dd>
          {(k === 'etf' || k === 'fund') && cat
            ? `${CATEGORY_LABEL[cat]} ${percent(i.teilfreistellung)}`
            : t(`kind.${k}`)}
        </dd>
      </dl>
      {needsClass(i) && i.isMine && (
        <div data-testid="position-classify">
          <Select<ClassValue>
            label={t('positions.classify', { name: i.name || i.isin })}
            options={CLASSES.map((c) => ({ id: c, label: t(`class.${c}`) }))}
            value={null}
            isDisabled={classify.isPending}
            onChange={(v) => {
              if (!v) return
              const [kind, category] = v.split(':') as [InstrumentKindName, string | undefined]
              classify.mutate({
                id: i.id,
                kind: instrumentKindOf(kind),
                ...(category
                  ? {
                      fundCategory: fundCategoryOf(
                        category as Parameters<typeof fundCategoryOf>[0],
                      ),
                    }
                  : {}),
              })
            }}
          />
        </div>
      )}
      {classify.isError && (
        <p className={s.error} role="alert">
          {t('positions.classifyFailed', { reason: errorText(classify.error) })}
        </p>
      )}
    </div>
  )
}
