import { useInfiniteQuery, useQuery } from '@connectrpc/connect-query'
import { useMemo, useState } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { type BrokerEvent, EventKind } from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList } from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { messages } from './i18n.ts'
import s from './invest.module.css'
import {
  amt,
  EVENT_KINDS,
  type EventKindName,
  eventKindName,
  eventKindOf,
  InvestService,
  num,
  quantityDigits,
  sourceName,
  useAllBrokerEvents,
} from './queries.ts'
import { TransferDrawer, type TransferTarget } from './TransferDrawer.tsx'

type T = TFunction<MessageKey<typeof messages>>

const PAGE = 50

// The chip of an incoming transfer: whether its purchase (date and price) is known.
export function TransferChip({ e }: { e: BrokerEvent }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const sm = e.lotsSummary
  if (e.internalTransfer) {
    return (
      <span data-testid="transfer-chip" title={e.internalTransfer.counterpartLabel}>
        <Chip tone="info">{t('transfer.chip.internal')}</Chip>
      </span>
    )
  }
  if (!sm) {
    return (
      <span data-testid="transfer-chip">
        <Chip tone="warn">{t('transfer.chip.none')}</Chip>
      </span>
    )
  }
  const from = fmt.date(sm.firstAcquiredOn)
  const text =
    sm.count === 1
      ? t('transfer.chip.one', { from })
      : t('transfer.chip.many', { n: sm.count, from, to: fmt.date(sm.lastAcquiredOn) })
  const unknown = Number(sm.unknownQuantity) > 0
  return (
    <span data-testid="transfer-chip">
      <Chip tone={unknown ? 'warn' : 'info'}>
        {text}
        {unknown &&
          ` · ${t('transfer.chip.unknown', {
            q: fmt.number(Number(sm.unknownQuantity), quantityDigits(sm.unknownQuantity)),
          })}`}
      </Chip>
    </span>
  )
}

const UUID = /\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi

// brokerText shortens a broker's own description of a cash event ("Interest payment for payout
// collection <uuid>"): ids mean nothing to a person, and the kind chip already names the event.
export function brokerText(text: string | null | undefined): string {
  return (text ?? '').replace(UUID, '').replace(/\s+/g, ' ').trim()
}

// The event open in its drawer (?event=<id>, the broker_event record link).
const schema = { event: param.string({ max: 64 }) }

// «Операции» (PLAN §3 stage 5): the broker events of the page's year, newest first, with a kind
// and an account filter, as a list (a card per event on a phone); a row opens the event's drawer,
// an incoming transfer the purchases behind it. Transfers from another broker are added by hand.
export function EventsView({ year }: { year: number }) {
  const t = useT(messages)
  const { scope } = useScope()
  const { fmt } = useLocale()
  const [p, set] = useUrlState(schema)
  const [kind, setKind] = useState<EventKindName | ''>('')
  const [accountId, setAccountId] = useState('')
  const accounts = useQuery(InvestService.method.listBrokerAccounts, { scope: listScope[scope] })
  const accountList = accounts.data?.items ?? []
  const shownAccount = accountList.some((a) => a.id === accountId) ? accountId : ''
  const [drawer, setDrawer] = useState<TransferTarget | null>(null)
  const list = useInfiniteQuery(
    InvestService.method.listBrokerEvents,
    {
      scope: listScope[scope],
      year,
      pageSize: PAGE,
      pageToken: '',
      ...(kind ? { kind: eventKindOf(kind) } : {}),
      ...(shownAccount ? { accountId: shownAccount } : {}),
    },
    {
      pageParamKey: 'pageToken',
      getNextPageParam: (last) => last.page?.nextPageToken || undefined,
    },
  )
  const loaded = useMemo(() => list.data?.pages.flatMap((pg) => pg.items) ?? [], [list.data])
  // A link to an event not among the pages loaded (a dividend further down the year, a
  // broker_event link to another year) looks it up in all the scope's events and opens it.
  const missing = p.event !== '' && list.isSuccess && !loaded.some((e) => e.id === p.event)
  const all = useAllBrokerEvents({ scope: listScope[scope] }, missing)
  const found = missing ? all.data?.find((e) => e.id === p.event) : undefined
  const items = useMemo(() => (found ? [...loaded, found] : loaded), [loaded, found])
  const kinds = useMemo(
    () => [
      { id: '' as const, label: t('events.allKinds') },
      ...EVENT_KINDS.map((k) => ({ id: k, label: t(`event.${k}`) })),
    ],
    [t],
  )
  const openTransfer = (e: BrokerEvent) => setDrawer({ kind: 'edit', eventId: e.id })

  return (
    <section className={s.col} aria-label={t('tab.events')} data-testid="events-card">
      <RecordList<BrokerEvent>
        label={t('tab.events')}
        testId="events-table"
        rowTestId="event-row"
        rows={items}
        rowKey={(e) => e.id}
        rowName={(e) => `${fmt.date(e.tradeDate)} ${t(`event.${eventKindName(e.kind)}`)}`}
        titleLabel={t('positions.instrument')}
        toolbar={
          <div className={s.toolbar}>
            <div className={s.filter} data-testid="events-kind">
              <Select<EventKindName | ''>
                aria-label={t('events.kind')}
                options={kinds}
                value={kind}
                onChange={(v) => setKind(v ?? '')}
              />
            </div>
            {accountList.length > 1 && (
              <div className={s.filter} data-testid="events-account">
                <Select<string>
                  aria-label={t('events.account')}
                  options={[
                    { id: '', label: t('events.allAccounts') },
                    ...accountList.map((a) => ({ id: a.id, label: a.label })),
                  ]}
                  value={shownAccount}
                  onChange={(v) => setAccountId(v ?? '')}
                />
              </div>
            )}
            <span className={s.spacer} />
            <Button
              size="sm"
              icon={<Icon name="plus" size={14} />}
              onPress={() => setDrawer({ kind: 'new' })}
              data-testid="transfer-new"
            >
              {t('transfer.add')}
            </Button>
          </div>
        }
        title={(e) => (
          <span className={s.title}>
            <span className={s.mono}>{fmt.date(e.tradeDate)}</span>
            {e.kind === EventKind.TRANSFER_IN && e.instrument ? (
              <TransferChip e={e} />
            ) : e.internalTransfer ? (
              <TransferChip e={e} />
            ) : (
              <Chip>{t(`event.${eventKindName(e.kind)}`)}</Chip>
            )}
            {!e.isMine && <Chip>{t('owner.partner')}</Chip>}
          </span>
        )}
        sub={(e) => (
          <span>
            {e.instrument ? (
              <>
                {e.instrument.name || e.instrument.isin}
                {e.quantity && ` · ${fmt.number(Number(e.quantity), quantityDigits(e.quantity))}`}
              </>
            ) : (
              <span className={s.desc} title={e.description} data-testid="event-desc">
                {brokerText(e.description) || '—'}
              </span>
            )}
            {e.inferredTransfer && (
              <span data-testid="transfer-inferred"> · {t('transfer.inferred')}</span>
            )}
          </span>
        )}
        columns={[
          {
            id: 'amount',
            label: t('events.amount'),
            align: 'end',
            width: 'md',
            render: (e) => (
              <span className={s.colEnd}>
                <Amount value={amt(e.amountEur)} />
                {e.currency !== 'EUR' && (
                  <span className={s.muted}>{fmt.money(amt(e.amount), e.currency)}</span>
                )}
              </span>
            ),
          },
          {
            id: 'tax',
            label: t('events.tax'),
            align: 'end',
            width: 'md',
            priority: 'low',
            render: (e) => (num(e.taxEur) === 0 ? '' : fmt.money(amt(e.taxEur))),
          },
        ]}
        decisions={(e) =>
          e.kind === EventKind.TRANSFER_IN && e.instrument
            ? [
                {
                  label:
                    !e.isMine || e.internalTransfer
                      ? t('transfer.view')
                      : e.lotsSummary
                        ? t('transfer.edit')
                        : t('transfer.set'),
                  onPress: () => openTransfer(e),
                  testId: 'transfer-open',
                },
              ]
            : undefined
        }
        openId={p.event || null}
        onOpen={(id) => set({ event: id })}
        {...(list.isPending
          ? { status: <Skeleton rows={4} label={t('events.loading')} /> }
          : list.isError
            ? {
                status: (
                  <div data-testid="events-error">
                    <ErrorState error={list.error} onRetry={() => void list.refetch()} />
                  </div>
                ),
              }
            : items.length === 0
              ? {
                  status: (
                    <div data-testid="events-empty">
                      <EmptyState
                        title={t('tab.events')}
                        message={t('events.emptyYear', { year })}
                        inline
                      />
                    </div>
                  ),
                }
              : {})}
        foot={
          list.hasNextPage ? (
            <Button
              size="sm"
              isDisabled={list.isFetchingNextPage}
              onPress={() => void list.fetchNextPage()}
              data-testid="events-more"
            >
              {t('events.more')}
            </Button>
          ) : undefined
        }
      />
      <EventDrawer
        t={t}
        items={items}
        id={p.event || null}
        onMove={(id) => set({ event: id })}
        onClose={() => set({ event: '' })}
        onTransfer={openTransfer}
      />
      <TransferDrawer target={drawer} onClose={() => setDrawer(null)} />
    </section>
  )
}

// One broker event (?event=<id>): its amount in EUR and in its currency, the fee and tax, where it
// came from and the broker's own text; an incoming transfer opens its purchases.
function EventDrawer({
  t,
  items,
  id,
  onMove,
  onClose,
  onTransfer,
}: {
  t: T
  items: readonly BrokerEvent[]
  id: string | null
  onMove: (id: string) => void
  onClose: () => void
  onTransfer: (e: BrokerEvent) => void
}) {
  const { fmt } = useLocale()
  const ids = items.map((e) => e.id)
  const index = id ? ids.indexOf(id) : -1
  const e = index >= 0 ? items[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  return (
    <RecordDrawer
      open={id !== null && e !== undefined}
      onClose={onClose}
      kind={t('drawer.event')}
      icon="trend"
      testId="event-drawer"
      title={e ? e.instrument?.name || t(`event.${eventKindName(e.kind)}`) : undefined}
      amount={e ? <Amount value={amt(e.amountEur)} size="xl" /> : undefined}
      meta={
        e ? (
          <span className={s.title}>
            <span className={s.mono}>{fmt.date(e.tradeDate)}</span>
            <Chip>{t(`event.${eventKindName(e.kind)}`)}</Chip>
            {!e.isMine && <Chip>{t('owner.partner')}</Chip>}
          </span>
        ) : undefined
      }
      nav={{
        onPrev: prev ? () => onMove(prev) : undefined,
        onNext: next ? () => onMove(next) : undefined,
        index,
        total: ids.length,
      }}
      tabs={
        e
          ? [
              {
                id: 'details',
                label: t('drawer.details'),
                render: () => (
                  <div className={s.col}>
                    <dl className={s.kv}>
                      {e.instrument && (
                        <>
                          <dt>ISIN</dt>
                          <dd className={s.mono}>{e.instrument.isin}</dd>
                        </>
                      )}
                      {e.quantity && (
                        <>
                          <dt>{t('positions.quantity')}</dt>
                          <dd className={s.mono}>
                            {fmt.number(Number(e.quantity), quantityDigits(e.quantity))}
                          </dd>
                        </>
                      )}
                      {e.price && (
                        <>
                          <dt>{t('drawer.price')}</dt>
                          <dd className={s.mono}>
                            {fmt.number(Number(e.price), quantityDigits(e.price))} {e.currency}
                          </dd>
                        </>
                      )}
                      {e.currency !== 'EUR' && (
                        <>
                          <dt>{t('drawer.native')}</dt>
                          <dd>{fmt.money(amt(e.amount), e.currency)}</dd>
                        </>
                      )}
                      {num(e.feeEur) !== 0 && (
                        <>
                          <dt>{t('drawer.fee')}</dt>
                          <dd>{fmt.money(amt(e.feeEur))}</dd>
                        </>
                      )}
                      {num(e.taxEur) !== 0 && (
                        <>
                          <dt>{t('events.tax')}</dt>
                          <dd>{fmt.money(amt(e.taxEur))}</dd>
                        </>
                      )}
                      <dt>{t('drawer.source')}</dt>
                      <dd>{t(`source.${sourceName(e.source)}`)}</dd>
                    </dl>
                    {brokerText(e.description) && (
                      <p className={s.muted}>{brokerText(e.description)}</p>
                    )}
                  </div>
                ),
              },
            ]
          : []
      }
      footer={
        e?.kind === EventKind.TRANSFER_IN && e.instrument ? (
          <Button variant="pri" onPress={() => onTransfer(e)}>
            {!e.isMine || e.internalTransfer
              ? t('transfer.view')
              : e.lotsSummary
                ? t('transfer.edit')
                : t('transfer.set')}
          </Button>
        ) : undefined
      }
    />
  )
}
