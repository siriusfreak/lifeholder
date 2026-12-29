import { useInfiniteQuery, useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useMemo, useState } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useDensity } from '../../app/density.tsx'
import { useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  DeliverySource,
  EndingKind,
  GarantieSource,
  type GetPurchaseSummaryResponse,
  type Purchase,
  PurchaseFilter,
  type Return,
  ReturnAction,
  ReturnFilter,
  ReturnSource,
  type Shipment,
} from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { MenuButton, MenuItem } from '../../ui/kit/Menu.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { documentPath } from '../../ui/viewer/docLink.tsx'
import { ParcelForm, PurchaseForm, RefundForm, StartReturnForm } from './forms.tsx'
import { messages } from './i18n.ts'
import { SHIPMENTS_PLAN_KINDS } from './kinds.ts'
import { parcelMessages } from './parcelMessages.ts'
import { ParcelDrawer, ParcelProgress, ParcelStatus, parcelSub } from './parcels.tsx'
import {
  type DateKind,
  daysUntil,
  isActive,
  isOpenReturn,
  matchesPurchase,
  nextDeadline,
  parcelGroup,
  parcelTitle,
  purchaseTitle,
  ReturnStatus,
  returnStatusName,
  returnTitle,
  ShipmentService,
  Status,
  useInvalidateShipments,
} from './queries.ts'
import s from './warranty.module.css'

export type T = TFunction<MessageKey<typeof messages>>

const VIEWS = ['purchases', 'returns', 'parcels'] as const
type View = (typeof VIEWS)[number]
const PURCHASE_FILTERS = ['active', 'all', 'hidden'] as const
type PFilter = (typeof PURCHASE_FILTERS)[number]
const P_FILTER: Record<PFilter, PurchaseFilter> = {
  active: PurchaseFilter.ACTIVE,
  all: PurchaseFilter.ALL,
  hidden: PurchaseFilter.HIDDEN,
}
// Purchases shown at once; «Показать ещё» adds the next page (the active list runs into hundreds).
export const PURCHASES_PAGE = 50

// The list (?view=), its filters, the purchase open in its drawer (?purchase=), a parcel or a
// return linked from elsewhere (?open=shipment:… / purchase_return:…, and the old ?shipment= and
// ?return=), and the parcel form.
const schema = {
  view: param.oneOf(VIEWS, 'purchases'),
  filter: param.oneOf(PURCHASE_FILTERS, 'active'),
  returns: param.oneOf(['current', 'all'] as const, 'current'),
  purchase: param.string({ max: 64 }),
  open: param.open(),
  shipment: param.string({ max: 64 }),
  return: param.string({ max: 64 }),
  add: param.flag(),
}

// «Гарантии и возвраты» (PLAN §2.2 Гарантии и возвраты (+ посылки), §2.3 template 5) on
// lifeholder.shipments.v1: what needs doing on top (a refund overdue, a Widerruf or a warranty about
// to end, a parcel waiting at a pickup point or stuck), the figures, and three lists: the purchases
// with their consumer-law dates, the returns waiting for their money and the parcels. A purchase
// and a parcel open in drawers; returns, dates and new parcels are FormDrawers.
const RECENT_PAGE = 100

export function WarrantyPage() {
  const t = useT(messages)
  const pt = useT(parcelMessages)
  const errorText = useDescribeError(messages)
  const [p, set] = useUrlState(schema)
  const invalidate = useInvalidateShipments()
  const summary = useQuery(ShipmentService.method.getPurchaseSummary, {})
  const check = useMutation(ShipmentService.method.checkPurchases, {
    onSettled: () => invalidate(),
  })
  const { scope } = useScope()
  // Two lists, both in the page's scope: every parcel on the way (few, never cut off by age) and
  // the latest ones of any status, a page of 100 at a time with «Показать ещё».
  const active = useQuery(ShipmentService.method.listShipments, {
    scope: listScope[scope],
    active: true,
    pageSize: 200,
  })
  const recent = useInfiniteQuery(
    ShipmentService.method.listShipments,
    { scope: listScope[scope], pageSize: RECENT_PAGE, pageToken: '' },
    {
      pageParamKey: 'pageToken',
      getNextPageParam: (last) => last.page?.nextPageToken || undefined,
    },
  )
  const recentItems = useMemo(
    () => (recent.data?.pages ?? []).flatMap((x) => x.items),
    [recent.data],
  )
  const recentTotal = recent.data?.pages[0]?.page?.totalSize ?? 0
  const [refund, setRefund] = useState<Return | null>(null)
  const [returning, setReturning] = useState<Purchase | null>(null)
  const [editing, setEditing] = useState<Purchase | null>(null)
  // The old links: ?shipment=<id> (the inbox's parcels) and ?return=<id> become ?open=.
  useEffect(() => {
    if (p.shipment)
      set(
        { shipment: '', view: 'parcels', open: { kind: 'shipment', id: p.shipment } },
        { replace: true },
      )
    else if (p.return)
      set(
        {
          return: '',
          view: 'returns',
          returns: 'all',
          open: { kind: 'purchase_return', id: p.return },
        },
        { replace: true },
      )
  }, [p.shipment, p.return, set])
  const parcels = useMemo(
    () => mergeParcels(active.data?.items ?? [], recentItems),
    [active.data, recentItems],
  )
  const parcelId = p.open?.kind === 'shipment' ? p.open.id : null
  const focusReturn = p.open?.kind === 'purchase_return' ? p.open.id : null
  const view: View = parcelId ? 'parcels' : focusReturn ? 'returns' : p.view
  const onTheWay = parcels.filter((x) => isActive(x.status))
  return (
    <div className={s.page} data-testid="warranty-page">
      <ObligationsHeader>
        <Button data-testid="shipment-add-open" onPress={() => set({ add: true })}>
          <Icon name="box" size={16} />
          {pt('add.title')}
        </Button>
      </ObligationsHeader>
      {check.isError && (
        <div className="notice error" role="alert">
          {t('failed', { reason: errorText(check.error) })}
        </div>
      )}
      <RecordTracker
        testId="warranty-tracker"
        actions={
          <Actions
            t={t}
            summary={summary.data}
            parcels={onTheWay}
            onRefund={setRefund}
            onPurchase={(id) => set({ view: 'purchases', purchase: id })}
            onParcel={(id) => set({ view: 'parcels', open: { kind: 'shipment', id } })}
            checking={check.isPending}
            checked={check.isSuccess}
            onCheck={() => check.mutate({})}
          />
        }
        kpis={<Kpis t={t} summary={summary.data} parcels={onTheWay.length} />}
        proposals={<HubProposals kinds={SHIPMENTS_PLAN_KINDS} testId="warranty-proposals" />}
        list={
          <>
            <div className={s.views}>
              <SegmentedControl<View>
                label={t('view.label')}
                value={view}
                onChange={(v) => set({ view: v, open: null })}
                options={[
                  {
                    value: 'purchases',
                    label: t('view.purchases'),
                    count: summary.data?.covered ?? 0,
                  },
                  {
                    value: 'returns',
                    label: t('view.returns'),
                    count: (summary.data?.awaiting ?? 0) + (summary.data?.announced ?? 0),
                  },
                  { value: 'parcels', label: t('view.parcels'), count: onTheWay.length },
                ]}
              />
            </div>
            {view === 'purchases' && (
              <Purchases
                t={t}
                filter={p.filter}
                onFilter={(filter) => set({ filter })}
                openId={p.purchase || null}
                onOpen={(id) => set({ purchase: id ?? '' })}
                onReturn={setReturning}
                onEdit={setEditing}
              />
            )}
            {view === 'returns' && (
              <Returns
                t={t}
                filter={focusReturn ? 'all' : p.returns}
                onFilter={(returns) => set({ returns })}
                focus={focusReturn}
                onRefund={setRefund}
              />
            )}
            {view === 'parcels' && (
              <Parcels
                parcels={parcels}
                pending={active.isPending || recent.isPending}
                error={active.error ?? recent.error}
                onRetry={() => {
                  void active.refetch()
                  void recent.refetch()
                }}
                openId={parcelId}
                onOpen={(id) => set({ open: id ? { kind: 'shipment', id } : null })}
                onAdd={() => set({ add: true })}
                shown={recentItems.length}
                total={recentTotal}
                {...(recent.hasNextPage
                  ? {
                      more: {
                        loading: recent.isFetchingNextPage,
                        load: () => void recent.fetchNextPage(),
                      },
                    }
                  : {})}
              />
            )}
          </>
        }
      />
      <ParcelDrawer
        id={parcelId}
        ids={parcels.map((x) => x.id)}
        onMove={(id) => set({ open: { kind: 'shipment', id } })}
        onClose={() => set({ open: null })}
      />
      <PurchaseDrawerHost
        t={t}
        id={p.purchase || null}
        filter={p.filter}
        onClose={() => set({ purchase: '' })}
        onMove={(id) => set({ purchase: id })}
        onReturn={setReturning}
        onEdit={setEditing}
      />
      <RefundForm ret={refund} onClose={() => setRefund(null)} />
      <StartReturnForm purchase={returning} onClose={() => setReturning(null)} />
      <PurchaseForm purchase={editing} onClose={() => setEditing(null)} />
      <ParcelForm
        open={p.add}
        onClose={() => set({ add: false })}
        onAdded={(id) => set({ add: false, view: 'parcels', open: { kind: 'shipment', id } })}
      />
    </div>
  )
}

// Every parcel on the way (their own query, never cut off by the page of the latest) and the
// latest of any state.
function mergeParcels(active: readonly Shipment[], recent: readonly Shipment[]): Shipment[] {
  const out = active.filter((x) => isActive(x.status))
  const ids = new Set(out.map((x) => x.id))
  for (const x of recent) if (!ids.has(x.id)) out.push(x)
  return out
}

// «Требует действия»: returns whose money is overdue, the dates about to end (a Widerruf first),
// and parcels at a pickup point or with a problem.
function Actions({
  t,
  summary,
  parcels,
  onRefund,
  onPurchase,
  onParcel,
  checking,
  checked,
  onCheck,
}: {
  t: T
  summary: GetPurchaseSummaryResponse | undefined
  parcels: readonly Shipment[]
  onRefund: (r: Return) => void
  onPurchase: (id: string) => void
  onParcel: (id: string) => void
  checking: boolean
  checked: boolean
  onCheck: () => void
}) {
  const { fmt } = useLocale()
  const pt = useT(parcelMessages)
  const items: ActionItem[] = []
  for (const r of summary?.returns ?? []) {
    if (!r.overdue || !isOpenReturn(r)) continue
    items.push({
      id: `return-${r.id}`,
      urgent: true,
      chip: { label: t('status.overdue'), tone: 'danger' },
      text: `${returnTitle(r) || t('return.untitled', { date: fmt.date(r.startedOn) })} — ${t('return.waiting', { n: r.waitingDays })}`,
      ...(r.expectedAmount
        ? {
            amount: (
              <Amount value={r.expectedAmount.amount} currency={r.currency || 'EUR'} tone="none" />
            ),
          }
        : {}),
      action: { label: t('action.refunded'), onPress: () => onRefund(r) },
    })
  }
  for (const e of summary?.ending ?? []) {
    const n = daysUntil(e.date)
    items.push({
      id: `ending-${e.purchaseId}-${e.kind}`,
      urgent: e.kind === EndingKind.WITHDRAWAL && n <= 3,
      chip: {
        label: t('act.until', { date: fmt.date(e.date) }),
        tone: e.kind === EndingKind.WITHDRAWAL ? 'warn' : 'info',
      },
      text: `${t(`kind.${endingKind(e.kind)}`)}: ${e.title || e.shop}`,
      action: { label: t('act.open'), onPress: () => onPurchase(e.purchaseId) },
    })
  }
  for (const x of parcels) {
    if (x.status !== Status.READY_FOR_PICKUP && x.status !== Status.EXCEPTION) continue
    items.push({
      id: `parcel-${x.id}`,
      chip: {
        label: pt(x.status === Status.EXCEPTION ? 'status.exception' : 'status.ready_for_pickup'),
        tone: x.status === Status.EXCEPTION ? 'danger' : 'warn',
      },
      text: `${parcelTitle(x)}${x.pickupPoint ? ` · ${x.pickupPoint}` : ''}`,
      action: { label: t('act.open'), onPress: () => onParcel(x.id) },
    })
  }
  return (
    <ActionStrip
      items={items}
      onCheck={onCheck}
      checking={checking}
      checkLabel={checked ? t('check.queuedShort') : t('check.now')}
      testId="warranty-actions"
    />
  )
}

function endingKind(k: EndingKind): DateKind {
  switch (k) {
    case EndingKind.WITHDRAWAL:
      return 'withdrawal'
    case EndingKind.PRESUMPTION:
      return 'presumption'
    case EndingKind.GARANTIE:
      return 'garantie'
    default:
      return 'warranty'
  }
}

function Kpis({
  t,
  summary,
  parcels,
}: {
  t: T
  summary: GetPurchaseSummaryResponse | undefined
  parcels: number
}) {
  const items: Kpi[] = [
    {
      id: 'waiting',
      label: t('kpi.waiting'),
      value: String((summary?.awaiting ?? 0) + (summary?.announced ?? 0)),
      ...(summary?.expected
        ? { sub: <Amount value={summary.expected.amount} currency="EUR" tone="none" /> }
        : {}),
    },
    {
      id: 'overdue',
      label: t('kpi.overdue'),
      value: <span data-testid="warranty-overdue">{summary?.overdue ?? 0}</span>,
      ...((summary?.overdue ?? 0) > 0 ? { tone: 'danger' as const } : {}),
    },
    { id: 'covered', label: t('kpi.covered'), value: String(summary?.covered ?? 0) },
    { id: 'parcels', label: t('kpi.parcels'), value: String(parcels) },
  ]
  return (
    <div data-testid="warranty-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

// ---- purchases ----

function Purchases({
  t,
  filter,
  onFilter,
  openId,
  onOpen,
  onReturn,
  onEdit,
}: {
  t: T
  filter: PFilter
  onFilter: (f: PFilter) => void
  openId: string | null
  onOpen: (id: string | null) => void
  onReturn: (p: Purchase) => void
  onEdit: (p: Purchase) => void
}) {
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const q = useQuery(ShipmentService.method.listPurchases, { filter: P_FILTER[filter] })
  const [search, setSearch] = useState('')
  const [limit, setLimit] = useState(PURCHASES_PAGE)
  const all = q.data?.items ?? []
  const found = search.trim() ? all.filter((x) => matchesPurchase(x, search)) : all
  const shown = found.slice(0, limit)
  const tracked = filter !== 'hidden'
  const status = q.isPending ? (
    <Skeleton rows={5} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : all.length === 0 ? (
    <p className={s.empty} data-testid="purchases-empty">
      {t(`purchases.empty.${filter}`)}
    </p>
  ) : found.length === 0 ? (
    <p className={s.empty}>{t('purchases.noneFound')}</p>
  ) : undefined
  return (
    <RecordList<Purchase>
      label={t('purchases.title')}
      testId="purchases-list"
      rowTestId="purchase-row"
      rows={shown}
      rowKey={(x) => x.id}
      rowName={purchaseTitle}
      titleLabel={t('col.purchase')}
      title={(x) => (
        <>
          {purchaseTitle(x)}
          {x.items.length > 1 && (
            <span className={s.muted}> {t('purchases.more', { n: x.items.length - 1 })}</span>
          )}
        </>
      )}
      sub={(x) =>
        [
          purchaseTitle(x) === x.shopName.trim() ? '' : x.shopName,
          purchaseTitle(x) === x.orderRef ? '' : x.orderRef,
          deliveryText(t, fmt, x),
        ]
          .filter(Boolean)
          .join(' · ')
      }
      lead={() => <Icon name="shield" size={16} />}
      columns={[
        {
          id: 'next',
          label: t('col.next'),
          width: 'lg',
          render: (x) => <NextChip t={t} p={x} tracked={tracked} />,
        },
        {
          id: 'warranty',
          label: t('col.warranty'),
          width: 'md',
          priority: 'low',
          render: (x) =>
            x.warranty?.warrantyUntil && tracked ? (
              <span className={s.date}>{fmt.date(x.warranty.warrantyUntil)}</span>
            ) : (
              '—'
            ),
        },
        {
          id: 'total',
          label: t('col.total'),
          width: 'sm',
          align: 'end',
          render: (x) =>
            x.total ? (
              <Amount value={x.total.amount} currency={x.currency || 'EUR'} tone="none" />
            ) : (
              '—'
            ),
        },
      ]}
      openId={openId}
      onOpen={onOpen}
      tone={(x) => (x.returnStatus ? 'attn' : undefined)}
      menu={(x) => <PurchaseMenu t={t} p={x} onReturn={onReturn} onEdit={onEdit} />}
      toolbar={
        <div className={s.toolbar}>
          <SegmentedControl<PFilter>
            label={t('purchases.filter.label')}
            size="sm"
            value={filter}
            onChange={(f) => {
              onFilter(f)
              setLimit(PURCHASES_PAGE)
            }}
            options={PURCHASE_FILTERS.map((f) => ({ value: f, label: t(`purchases.filter.${f}`) }))}
          />
          {(all.length > PURCHASES_PAGE || search !== '') && (
            <TextField
              aria-label={t('purchases.search')}
              placeholder={t('purchases.search')}
              value={search}
              onChange={(v) => {
                setSearch(v)
                setLimit(PURCHASES_PAGE)
              }}
              start={<Icon name="search" size={16} />}
              data-testid="purchases-search"
            />
          )}
        </div>
      }
      density={{ value: density, onChange: setDensity }}
      {...(status ? { status } : {})}
      foot={
        found.length > shown.length ? (
          <Button
            size="sm"
            variant="ghost"
            onPress={() => setLimit(limit + PURCHASES_PAGE)}
            data-testid="purchases-more"
          >
            {t('purchases.showMore', {
              n: Math.min(PURCHASES_PAGE, found.length - shown.length),
              total: found.length - shown.length,
            })}
          </Button>
        ) : (
          t('purchases.foot', { n: found.length })
        )
      }
    />
  )
}

function deliveryText(t: T, fmt: ReturnType<typeof useLocale>['fmt'], x: Purchase): string {
  if (!x.deliveredOn || x.delivery === DeliverySource.UNKNOWN) return t('delivery.unknown')
  if (x.delivery === DeliverySource.ESTIMATED)
    return t('delivery.estimated', { date: fmt.date(x.orderedOn ?? x.deliveredOn) })
  return x.delivery === DeliverySource.MANUAL
    ? t('delivery.manual', { date: fmt.date(x.deliveredOn) })
    : t('delivery.shipment', { date: fmt.date(x.deliveredOn) })
}

function NextChip({ t, p: x, tracked }: { t: T; p: Purchase; tracked: boolean }) {
  if (!tracked) return <Chip>{t('purchases.untracked')}</Chip>
  const next = nextDeadline(x)
  if (!next) return <span className={s.muted}>{t('expired')}</span>
  const n = daysUntil(next.date)
  return (
    <StatusChip tone={n <= 30 ? 'warn' : 'ok'}>
      <span data-testid="purchase-next">
        {t(`kind.${next.kind}`)} ·{' '}
        {n === 0 ? t('next.today') : n === 1 ? t('next.tomorrow') : t('next.in', { n })}
      </span>
    </StatusChip>
  )
}

// The row's «Действия»: start a return, the dates, hide or show it, the order mail and invoice.
function PurchaseMenu({
  t,
  p: x,
  onReturn,
  onEdit,
}: {
  t: T
  p: Purchase
  onReturn: (p: Purchase) => void
  onEdit: (p: Purchase) => void
}) {
  const invalidate = useInvalidateShipments()
  const update = useMutation(ShipmentService.method.updatePurchase, {
    onSettled: () => invalidate(),
  })
  if (!x.isMine) return null
  return (
    <MenuButton label={t('action.more')} iconOnly size="sm">
      {(!x.returnStatus || x.returnStatus === ReturnStatus.DISMISSED) && (
        <MenuItem onAction={() => onReturn(x)}>{t('action.return')}</MenuItem>
      )}
      <MenuItem onAction={() => onEdit(x)}>{t('action.edit')}</MenuItem>
      <MenuItem onAction={() => update.mutate({ id: x.id, hidden: !x.hidden })}>
        {x.hidden ? t('action.unhide') : t('action.hide')}
      </MenuItem>
      {x.extractionId && (
        <MenuItem href={`/inbox/orders?extraction=${encodeURIComponent(x.extractionId)}`}>
          {t('link.mail')}
        </MenuItem>
      )}
      {x.documentId && <MenuItem href={documentPath(x.documentId)}>{t('link.invoice')}</MenuItem>}
    </MenuButton>
  )
}

// ---- one purchase ----

function PurchaseDrawerHost({
  t,
  id,
  filter,
  onClose,
  onMove,
  onReturn,
  onEdit,
}: {
  t: T
  id: string | null
  filter: PFilter
  onClose: () => void
  onMove: (id: string) => void
  onReturn: (p: Purchase) => void
  onEdit: (p: Purchase) => void
}) {
  const { fmt } = useLocale()
  const q = useQuery(
    ShipmentService.method.listPurchases,
    { filter: P_FILTER[filter] },
    { enabled: id !== null },
  )
  const all = useQuery(
    ShipmentService.method.listPurchases,
    { filter: PurchaseFilter.ALL },
    { enabled: id !== null && !q.data?.items.some((x) => x.id === id) },
  )
  const list = q.data?.items ?? []
  const x = list.find((y) => y.id === id) ?? all.data?.items.find((y) => y.id === id)
  const ids = list.map((y) => y.id)
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('dr.kind'),
    icon: 'shield' as const,
    testId: 'purchase-drawer',
    closeTestId: 'purchase-drawer-close',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!x) return <RecordDrawer {...common} status={<p className={s.muted}>{t('loading')}</p>} />
  const w = x.warranty
  const dates: { kind: DateKind; date: string }[] = []
  if (w) {
    if (x.delivery !== DeliverySource.ESTIMATED && w.withdrawalUntil)
      dates.push({ kind: 'withdrawal', date: w.withdrawalUntil })
    if (w.presumptionUntil) dates.push({ kind: 'presumption', date: w.presumptionUntil })
    if (w.warrantyUntil) dates.push({ kind: 'warranty', date: w.warrantyUntil })
    if (w.garantieUntil) dates.push({ kind: 'garantie', date: w.garantieUntil })
  }
  return (
    <RecordDrawer
      {...common}
      title={purchaseTitle(x)}
      {...(x.total
        ? {
            amount: (
              <Amount value={x.total.amount} currency={x.currency || 'EUR'} size="xl" tone="none" />
            ),
          }
        : {})}
      meta={
        <>
          {x.shopName && <Chip>{x.shopName}</Chip>}
          {x.returnStatus && (
            <Chip tone="info">{t(`status.${returnStatusName(x.returnStatus)}`)}</Chip>
          )}
          {x.garantieSource !== undefined && x.garantieMonths > 0 && (
            <Chip>
              {t('garantie.chip', {
                n: x.garantieMonths,
                source: t(
                  x.garantieSource === GarantieSource.MANUAL ? 'garantie.manual' : 'garantie.mail',
                ),
              })}
            </Chip>
          )}
          {!x.isMine ? (
            <Chip tone="private">{t('owner.partner')}</Chip>
          ) : (
            x.visibility === Visibility.HOUSEHOLD && <Chip>{t('owner.shared')}</Chip>
          )}
        </>
      }
      tabs={[
        {
          id: 'dates',
          label: t('dr.dates'),
          render: () => (
            <div className={s.col}>
              <p className={s.muted}>
                {[x.orderRef, deliveryText(t, fmt, x)].filter(Boolean).join(' · ')}
              </p>
              <ol className={s.dates} data-testid="purchase-dates">
                {dates.map((d) => {
                  const n = daysUntil(d.date)
                  return (
                    <li key={d.kind} data-past={n < 0 ? '' : undefined}>
                      <span>{t(`kind.${d.kind}`)}</span>
                      <span className={s.date}>{fmt.date(d.date)}</span>
                      <span className={s.muted}>
                        {n < 0
                          ? t('dr.over')
                          : n === 0
                            ? t('next.today')
                            : n === 1
                              ? t('next.tomorrow')
                              : t('next.in', { n })}
                      </span>
                    </li>
                  )
                })}
              </ol>
              {x.items.length > 0 && (
                <ul className={s.plain}>
                  {x.items.map((it) => (
                    <li key={it}>{it}</li>
                  ))}
                </ul>
              )}
            </div>
          ),
        },
      ]}
      tab="dates"
      footer={
        x.isMine ? (
          <div className={s.actions}>
            {(!x.returnStatus || x.returnStatus === ReturnStatus.DISMISSED) && (
              <Button variant="pri" onPress={() => onReturn(x)}>
                {t('action.return')}
              </Button>
            )}
            <Button onPress={() => onEdit(x)}>{t('action.edit')}</Button>
          </div>
        ) : undefined
      }
    />
  )
}

// ---- returns ----

const RETURN_TONE: Record<ReturnStatus, StatusTone> = {
  [ReturnStatus.UNSPECIFIED]: 'neutral',
  [ReturnStatus.AWAITING]: 'warn',
  [ReturnStatus.ANNOUNCED]: 'info',
  [ReturnStatus.REFUNDED]: 'ok',
  [ReturnStatus.DISMISSED]: 'neutral',
}

function Returns({
  t,
  filter,
  onFilter,
  focus,
  onRefund,
}: {
  t: T
  filter: 'current' | 'all'
  onFilter: (f: 'current' | 'all') => void
  focus: string | null
  onRefund: (r: Return) => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateShipments()
  const q = useQuery(ShipmentService.method.listReturns, {
    filter: filter === 'all' ? ReturnFilter.ALL : ReturnFilter.CURRENT,
  })
  const decide = useMutation(ShipmentService.method.decideReturn, { onSettled: () => invalidate() })
  const items = q.data?.items ?? []
  const status = q.isPending ? (
    <Skeleton rows={4} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : items.length === 0 ? (
    <p className={s.empty} data-testid="returns-empty">
      {t('returns.empty')}
    </p>
  ) : undefined
  const facts = (r: Return) => {
    const open = isOpenReturn(r)
    const out: string[] = [t('return.started', { date: fmt.date(r.startedOn) })]
    if (r.orderRef) out.push(t('return.order', { ref: r.orderRef }))
    if (open && r.waitingDays > 0) out.push(t('return.waiting', { n: r.waitingDays }))
    if (r.refundAnnouncedOn && r.status !== ReturnStatus.REFUNDED)
      out.push(t('return.announced', { date: fmt.date(r.refundAnnouncedOn) }))
    if (r.status === ReturnStatus.REFUNDED && r.refundedOn)
      out.push(
        r.refundAmount
          ? t('return.refunded', {
              date: fmt.date(r.refundedOn),
              amount: fmt.money(r.refundAmount.amount, r.currency || 'EUR'),
            })
          : r.manual
            ? t('return.refundedManual', { date: fmt.date(r.refundedOn) })
            : t('return.refundedMail', { date: fmt.date(r.refundedOn) }),
      )
    return out.join(' · ')
  }
  return (
    <>
      {decide.isError && (
        <div className="notice error" role="alert">
          {t('failed', { reason: errorText(decide.error) })}
        </div>
      )}
      <RecordList<Return>
        label={t('returns.title')}
        testId="returns-list"
        rowTestId="return-row"
        rows={items}
        rowKey={(r) => r.id}
        rowName={(r) => returnTitle(r) || t('return.untitled', { date: fmt.date(r.startedOn) })}
        titleLabel={t('returns.title')}
        title={(r) => returnTitle(r) || t('return.untitled', { date: fmt.date(r.startedOn) })}
        sub={facts}
        lead={() => <Icon name="undo" size={16} />}
        columns={[
          {
            id: 'status',
            label: t('col.status'),
            width: 'md',
            render: (r) => (
              <StatusChip tone={r.overdue ? 'danger' : RETURN_TONE[r.status]}>
                <span data-testid="return-status">
                  {r.overdue ? t('status.overdue') : t(`status.${returnStatusName(r.status)}`)}
                </span>
              </StatusChip>
            ),
          },
          {
            id: 'source',
            label: t('col.source'),
            width: 'sm',
            priority: 'low',
            render: (r) => (
              <span className={s.muted}>
                {t(
                  `source.${r.source === ReturnSource.SHIPMENT ? 'shipment' : r.source === ReturnSource.MANUAL ? 'manual' : 'mail'}`,
                )}
              </span>
            ),
          },
          {
            id: 'amount',
            label: t('col.expected'),
            width: 'sm',
            align: 'end',
            render: (r) =>
              r.expectedAmount ? (
                <Amount
                  value={r.expectedAmount.amount}
                  currency={r.currency || 'EUR'}
                  tone="none"
                />
              ) : (
                '—'
              ),
          },
        ]}
        openId={focus}
        onOpen={() => undefined}
        tone={(r) => (r.overdue ? 'attn' : isOpenReturn(r) ? undefined : 'dim')}
        decisions={(r) =>
          r.overdue && isOpenReturn(r)
            ? [{ label: t('act.refundShort'), primary: true, onPress: () => onRefund(r) }]
            : undefined
        }
        menu={(r) => (
          <MenuButton label={t('action.more')} iconOnly size="sm">
            {r.status !== ReturnStatus.REFUNDED && (
              <MenuItem onAction={() => onRefund(r)}>{t('action.refunded')}</MenuItem>
            )}
            {r.status !== ReturnStatus.DISMISSED && (
              <MenuItem onAction={() => decide.mutate({ id: r.id, action: ReturnAction.DISMISS })}>
                {t('action.dismiss')}
              </MenuItem>
            )}
            {r.manual && (
              <MenuItem onAction={() => decide.mutate({ id: r.id, action: ReturnAction.REOPEN })}>
                {t('action.reopen')}
              </MenuItem>
            )}
            {r.startEmailId && (
              <MenuItem href={`/inbox?email=${encodeURIComponent(r.startEmailId)}`}>
                {t('return.mailStart')}
              </MenuItem>
            )}
            {r.refundEmailId && (
              <MenuItem href={`/inbox?email=${encodeURIComponent(r.refundEmailId)}`}>
                {t('return.mailRefund')}
              </MenuItem>
            )}
          </MenuButton>
        )}
        toolbar={
          <SegmentedControl<'current' | 'all'>
            label={t('returns.filter.label')}
            size="sm"
            value={filter}
            onChange={onFilter}
            options={(['current', 'all'] as const).map((f) => ({
              value: f,
              label: t(`returns.filter.${f}`),
            }))}
          />
        }
        {...(status ? { status } : {})}
        foot={t('returns.foot', { n: items.length })}
      />
    </>
  )
}

// ---- parcels ----

function Parcels({
  parcels,
  pending,
  error,
  onRetry,
  openId,
  onOpen,
  onAdd,
  shown,
  total,
  more,
}: {
  parcels: Shipment[]
  pending: boolean
  error: unknown
  onRetry: () => void
  openId: string | null
  onOpen: (id: string | null) => void
  onAdd: () => void
  // How many of the latest parcels are loaded, of how many in the scope, and the next page.
  shown: number
  total: number
  more?: { loading: boolean; load: () => void }
}) {
  const t = useT(parcelMessages)
  const { fmt, locale } = useLocale()
  const { density, setDensity } = useDensity()
  const groups = (['active', 'delivered', 'closed'] as const)
    .map((g) => ({
      id: g,
      label: t(`list.${g}`),
      rows: parcels.filter((x) => parcelGroup(x) === g),
    }))
    .filter((g) => g.rows.length > 0)
  const status = pending ? (
    <Skeleton rows={4} label={t('parcels.loading')} />
  ) : error ? (
    <ErrorState error={error} onRetry={onRetry} />
  ) : parcels.length === 0 ? (
    <p className={s.empty} data-testid="shipments-empty">
      {t('list.empty')}
    </p>
  ) : undefined
  return (
    <RecordList<Shipment>
      label={t('list.label')}
      testId="shipments-list"
      rowTestId="shipment-row"
      rows={parcels}
      groups={groups}
      rowKey={(x) => x.id}
      rowName={parcelTitle}
      titleLabel={t('list.label')}
      title={parcelTitle}
      sub={(x) => parcelSub(x, t, fmt, locale)}
      lead={(x) => <Chip>{x.carrierName}</Chip>}
      columns={[
        {
          id: 'status',
          label: t('detail.status'),
          width: 'md',
          render: (x) => <ParcelStatus t={t} s={x} />,
        },
        {
          id: 'progress',
          label: t('list.progress'),
          width: 'md',
          priority: 'low',
          render: (x) => <ParcelProgress t={t} s={x} />,
        },
      ]}
      openId={openId}
      onOpen={onOpen}
      tone={(x) =>
        x.status === Status.EXCEPTION ? 'attn' : isActive(x.status) ? undefined : 'dim'
      }
      toolbar={
        <Button size="sm" icon={<Icon name="plus" size={16} />} onPress={onAdd}>
          {t('add.title')}
        </Button>
      }
      density={{ value: density, onChange: setDensity }}
      {...(status ? { status } : {})}
      foot={
        <>
          {t('list.foot', { n: parcels.length })}
          {total > shown && (
            <span data-testid="shipments-more">
              {' '}
              {t('list.more', { shown, total })}{' '}
              {more && (
                <Button size="sm" variant="ghost" isDisabled={more.loading} onPress={more.load}>
                  {t('list.showMore')}
                </Button>
              )}
            </span>
          )}
        </>
      }
    />
  )
}
