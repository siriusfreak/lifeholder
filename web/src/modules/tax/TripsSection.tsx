import { useQuery } from '@connectrpc/connect-query'
import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import {
  type Trip,
  TripApplicationMailKind,
  type TripCost,
  TripCostKindSchema,
  TripCostStatus,
  TripCostStatusSchema,
  TripDayRateSchema,
  TripKind,
  type TripMove,
  type TripOverview,
  TripService,
  TripSource,
  TripStatus,
  TripStatusSchema,
  WorkClaimKind,
  WorkClaimStatus,
} from '../../gen/lifeholder/taxtrips/v1/taxtrips_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import {
  type RecordGroup,
  RecordList,
  type RecordSort,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import css from './expenses.module.css'
import {
  Calc,
  ClaimBar,
  type ClaimLabels,
  MutationError,
  PrivateNote,
  SectionHead,
  useTaxMutation,
} from './expenses.tsx'
import { amt, nameOf, num } from './rpc.ts'
import { ApplicationsForm, CostForm, MoveForm, TripForm, type TT } from './tripForms.tsx'
import { tripMessages } from './tripsI18n.ts'

const SORTS = ['date', 'place', 'net'] as const
type SortCol = (typeof SORTS)[number]

// The trip open in the drawer (?open=tax_trip:<id>), the forms (?add=1 a new trip, ?edit=<id>,
// ?cost=<trip id or move claim id> a new cost, ?apps=1 the Bewerbungskosten, ?move=<date> a move,
// ?newMove=1) and the order of the list (?sort=, ?dir=).
const schema = {
  open: param.open(),
  add: param.flag(),
  edit: param.string({ max: 64 }),
  cost: param.string({ max: 64 }),
  apps: param.flag(),
  move: param.string({ max: 10 }),
  newMove: param.flag(),
  sort: param.oneOf(SORTS, 'date'),
  dir: param.oneOf(['desc', 'asc'] as const, 'desc'),
}

const STATUS_TONE: Record<number, ChipTone> = {
  [TripStatus.SUGGESTED]: 'agent',
  [TripStatus.ACCEPTED]: 'ok',
  [TripStatus.EXCLUDED]: 'outline',
}

export function claimLabels(t: TT): ClaimLabels {
  return {
    status: (s) => t(`trips.claim.status.${s}`),
    accept: t('trips.claim.accept'),
    dismiss: t('trips.claim.dismiss'),
    share: t('trips.share'),
    shareHint: t('trips.share.hint'),
  }
}

// «Налоги → Расходы → Поездки» (papers/tax-trips.html): the caller's own trips of the year with the
// Verpflegungspauschalen, sortable by the headers; a trip opens in a drawer with its calculation,
// receipts and days. The year's decision, the Bewerbungskosten and the moves follow as cards.
// Everything is private to the caller; only accepted amounts reach the return.
export default function TripsSection({ year }: { year: number }) {
  const t = useT(tripMessages)
  const [p, set] = useUrlState(schema)
  const q = useQuery(TripService.method.listTaxTrips, { year })
  const refresh = useTaxMutation(TripService.method.refreshTaxTrips)
  const update = useTaxMutation(TripService.method.updateTaxTrip)
  const claim = useTaxMutation(TripService.method.setTaxWorkClaim)
  const ov = q.data?.overview
  const busy = update.isPending || claim.isPending || refresh.isPending
  const openId = p.open?.kind === 'tax_trip' ? p.open.id : null
  const editing = p.edit ? ov?.trips.find((x) => x.id === p.edit) : undefined
  const moving = p.move ? ov?.moves.find((m) => m.key === p.move) : undefined
  const costTarget = useMemo(() => {
    if (!p.cost || !ov) return undefined
    const trip = ov.trips.find((x) => x.id === p.cost)
    if (trip) return { tripId: trip.id, day: trip.startOn }
    const mv = ov.moves.find((m) => m.claim?.id === p.cost)
    return mv ? { claimId: p.cost, day: mv.key } : undefined
  }, [p.cost, ov])

  return (
    <section className={css.section} data-testid="tax-trips" aria-label={t('trips.section')}>
      <SectionHead
        title={t('trips.section')}
        lead={t('trips.lead')}
        actions={
          <>
            <Button
              isDisabled={busy}
              data-testid="tax-trips-refresh"
              onPress={() => refresh.mutate({ year })}
            >
              <Icon name="refresh" size={16} />
              {refresh.isPending ? t('trips.refreshing') : t('trips.refresh')}
            </Button>
            <Button variant="pri" data-testid="tax-trips-add" onPress={() => set({ add: true })}>
              <Icon name="plus" size={16} />
              {t('trips.add')}
            </Button>
          </>
        }
      />
      <PrivateNote testId="tax-trips-private">{t('trips.private')}</PrivateNote>
      <MutationError
        errors={[update.error, claim.error, refresh.error]}
        text={(reason) => t('trips.failed', { reason })}
        testId="tax-trips-error"
      />
      {q.isPending ? (
        <Skeleton rows={6} label={t('trips.loading')} />
      ) : q.isError || !ov ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <>
          <TripList
            t={t}
            ov={ov}
            year={year}
            busy={busy}
            openId={openId}
            sort={{ column: p.sort, dir: p.dir }}
            onSort={(s) => set({ sort: s.column as SortCol, dir: s.dir })}
            onOpen={(id) => set({ open: { kind: 'tax_trip', id } })}
            onStatus={(id, status) => update.mutate({ id, status })}
            onClaim={(status) => claim.mutate({ year, kind: WorkClaimKind.TRIPS, status })}
            onShare={(share) => claim.mutate({ year, kind: WorkClaimKind.TRIPS, share })}
          />
          <Applications t={t} ov={ov} year={year} busy={busy} onEdit={() => set({ apps: true })} />
          <Moves
            t={t}
            ov={ov}
            year={year}
            busy={busy}
            onEdit={(key) => set({ move: key })}
            onAdd={() => set({ newMove: true })}
            onCost={(claimId) => set({ cost: claimId })}
          />
        </>
      )}
      {openId && ov && (
        <TripDrawer
          t={t}
          ov={ov}
          order={sortTrips(ov.trips, { column: p.sort, dir: p.dir }).map((x) => x.id)}
          id={openId}
          busy={busy}
          onOpen={(id) => set({ open: { kind: 'tax_trip', id } })}
          onStatus={(id, status) => update.mutate({ id, status })}
          onEdit={(id) => set({ edit: id })}
          onCost={(id) => set({ cost: id })}
          onClose={() => set({ open: null })}
        />
      )}
      {ov && (
        <>
          <TripForm
            t={t}
            year={year}
            overview={ov}
            trip={undefined}
            open={p.add}
            onClose={() => set({ add: false })}
          />
          <TripForm
            t={t}
            year={year}
            overview={ov}
            trip={editing}
            open={editing !== undefined}
            onClose={() => set({ edit: '' })}
          />
          <CostForm
            t={t}
            target={costTarget}
            open={costTarget !== undefined}
            onClose={() => set({ cost: '' })}
          />
          <ApplicationsForm
            t={t}
            year={year}
            overview={ov}
            open={p.apps}
            onClose={() => set({ apps: false })}
          />
          <MoveForm
            t={t}
            year={year}
            move={moving}
            open={moving !== undefined}
            onClose={() => set({ move: '' })}
          />
          <MoveForm
            t={t}
            year={year}
            move={undefined}
            open={p.newMove}
            onClose={() => set({ newMove: false })}
          />
        </>
      )}
    </section>
  )
}

export function tripDates(fmt: { date: (d: string) => string }, trip: Trip): string {
  return trip.startOn === trip.endOn
    ? fmt.date(trip.startOn)
    : `${fmt.date(trip.startOn)} – ${fmt.date(trip.endOn)}`
}

function place(trip: Trip): string {
  return trip.destination || trip.title || '—'
}

function rateLabel(t: TT, key: string): string {
  return key === '' ? t('trip.domestic') : key.replace(' | im Übrigen', '').replace(' | ', ' · ')
}

// Verpflegung after the Kürzung.
function meals(trip: Trip): number {
  return num(trip.calc?.meals) - num(trip.calc?.mealCut)
}

// An amount the calculation takes off, as «−12,00 €»; nothing taken off reads «0,00 €», not «−0,00 €».
function minus(fmt: { money: (v: string) => string }, m: Parameters<typeof amt>[0]): string {
  const v = amt(m)
  return Number(v) === 0 ? fmt.money('0.00') : `−${fmt.money(v)}`
}

function sortTrips(trips: readonly Trip[], sort: RecordSort): Trip[] {
  const by: Record<string, (a: Trip, b: Trip) => number> = {
    date: (a, b) => a.startOn.localeCompare(b.startOn),
    place: (a, b) => (a.destination || a.title).localeCompare(b.destination || b.title),
    net: (a, b) => num(a.calc?.net) - num(b.calc?.net),
  }
  const cmp = by[sort.column] ?? by.date
  const out = [...trips].sort(cmp)
  return sort.dir === 'desc' ? out.reverse() : out
}

function TripList({
  t,
  ov,
  year,
  busy,
  openId,
  sort,
  onSort,
  onOpen,
  onStatus,
  onClaim,
  onShare,
}: {
  t: TT
  ov: TripOverview
  year: number
  busy: boolean
  openId: string | null
  sort: RecordSort
  onSort: (s: RecordSort) => void
  onOpen: (id: string) => void
  onStatus: (id: string, s: TripStatus) => void
  onClaim: (s: WorkClaimStatus) => void
  onShare: (v: boolean) => void
}) {
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const rows = useMemo(() => sortTrips(ov.trips, sort), [ov.trips, sort])
  const accepted = ov.accepted
  const open = ov.open
  const groups: RecordGroup<Trip>[] = [
    {
      id: String(year),
      label: (
        <>
          {year} <span>{rows.length}</span>
        </>
      ),
      meta: t('trips.groupMeta', {
        accepted: fmt.money(amt(accepted?.net)),
        open: fmt.money(amt(open?.net)),
      }),
      rows,
    },
  ]
  const c = ov.tripsClaim
  const fig = (v: string) => (Number(v) === 0 ? '—' : <Amount value={v} />)
  return (
    <RecordTracker
      testId="tax-trips-tracker"
      kpis={
        <KpiStrip
          label={t('trips.section')}
          items={[
            {
              id: 'accepted',
              label: t('trips.kpi.accepted'),
              value: <Amount value={amt(accepted?.net)} />,
              testId: 'tax-trips-kpi-accepted',
            },
            {
              id: 'open',
              label: t('trips.kpi.open'),
              value: <Amount value={amt(open?.net)} />,
              ...(num(open?.net) > 0 ? { tone: 'warn' as const } : {}),
              testId: 'tax-trips-kpi-open',
            },
            { id: 'count', label: t('trips.kpi.count'), value: String(ov.trips.length) },
            {
              id: 'reimb',
              label: t('trips.kpi.reimb'),
              value: (
                <Amount
                  value={(num(accepted?.reimbTravel) + num(accepted?.reimbMeals)).toFixed(2)}
                />
              ),
            },
          ]}
        />
      }
      actions={
        ov.trips.length > 0 &&
        c && (
          <div className={css.card} data-testid="tax-trips-summary">
            <div className={css.cardHead}>
              <h3 className={css.cardTitle}>{t('trips.claim.title', { year })}</h3>
            </div>
            <p className={css.muted}>
              {t('trips.lines', {
                travel: fmt.money(amt(accepted?.travel)),
                reimbTravel: minus(fmt, accepted?.reimbTravel),
                d8: accepted?.daysOver8h ?? 0,
                dAn: accepted?.daysArrdep ?? 0,
                d24: accepted?.daysFull ?? 0,
                cut: minus(fmt, accepted?.mealCut),
                foreign: fmt.money(amt(accepted?.mealsForeign)),
                reimbMeals: minus(fmt, accepted?.reimbMeals),
              })}
            </p>
            <ClaimBar
              labels={claimLabels(t)}
              status={c.status}
              share={c.share}
              busy={busy}
              testId="tax-trips-claim"
              amount={
                c.status === WorkClaimStatus.ACCEPTED ? (
                  <span className={css.muted}>
                    {t('trips.accepted', { amount: fmt.money(amt(accepted?.net)) })}
                  </span>
                ) : undefined
              }
              onStatus={onClaim}
              onShare={onShare}
            />
          </div>
        )
      }
      list={
        <RecordList<Trip>
          label={t('trips.section')}
          testId="tax-trips-list"
          rowTestId="tax-trip-row"
          rows={rows}
          groups={groups}
          rowKey={(x) => x.id}
          rowName={(x) => place(x)}
          titleLabel={t('col.place')}
          title={(x) => place(x)}
          sub={(x) =>
            [
              tripDates(fmt, x),
              x.title && x.title !== x.destination ? x.title : '',
              rateLabel(t, x.rateKey),
            ]
              .filter(Boolean)
              .join(' · ')
          }
          lead={() => <Icon name="calendar" size={16} />}
          columns={[
            {
              id: 'date',
              label: t('col.dates'),
              width: 'md',
              sortable: true,
              priority: 'low',
              render: (x) => tripDates(fmt, x),
            },
            {
              id: 'kind',
              label: t('col.kind'),
              width: 'md',
              priority: 'low',
              render: (x) => (
                <Chip tone={x.kind === TripKind.INTERVIEW ? 'info' : 'neutral'}>
                  {t(x.kind === TripKind.INTERVIEW ? 'trip.kind.interview' : 'trip.kind.business')}
                </Chip>
              ),
            },
            {
              id: 'days',
              label: t('col.days'),
              width: 'xs',
              align: 'end',
              priority: 'low',
              render: (x) => String(x.calc?.days.length ?? 0),
            },
            {
              id: 'meals',
              label: t('col.meals'),
              width: 'sm',
              align: 'end',
              priority: 'low',
              render: (x) => fig(meals(x).toFixed(2)),
            },
            {
              id: 'fahrt',
              label: t('col.fahrt'),
              width: 'sm',
              align: 'end',
              priority: 'low',
              render: (x) => fig(amt(x.calc?.fahrt)),
            },
            {
              id: 'hotel',
              label: t('col.hotel'),
              width: 'sm',
              align: 'end',
              priority: 'low',
              render: (x) => fig(amt(x.calc?.lodging)),
            },
            {
              id: 'net',
              label: t('col.total'),
              width: 'sm',
              align: 'end',
              sortable: true,
              render: (x) => (
                <span data-testid="tax-trip-net">
                  <Amount value={amt(x.calc?.net)} />
                </span>
              ),
            },
            {
              id: 'status',
              label: t('col.status'),
              width: 'md',
              render: (x) => (
                <Chip tone={STATUS_TONE[x.status] ?? 'neutral'}>
                  {t(`trip.status.${nameOf(TripStatusSchema, x.status) || 'suggested'}` as never)}
                </Chip>
              ),
            },
          ]}
          sort={sort.column === 'place' ? { column: 'title', dir: sort.dir } : sort}
          onSort={(s) => onSort(s.column === 'title' ? { column: 'place', dir: s.dir } : s)}
          openId={openId}
          onOpen={onOpen}
          decisions={(x) =>
            x.status === TripStatus.SUGGESTED
              ? [
                  {
                    label: t('trip.accept'),
                    primary: true,
                    isDisabled: busy,
                    testId: 'tax-trip-accept',
                    onPress: () => onStatus(x.id, TripStatus.ACCEPTED),
                  },
                  {
                    label: t('trip.exclude'),
                    isDisabled: busy,
                    testId: 'tax-trip-exclude',
                    onPress: () => onStatus(x.id, TripStatus.EXCLUDED),
                  },
                ]
              : undefined
          }
          tone={(x) =>
            x.status === TripStatus.SUGGESTED
              ? 'agent'
              : x.status === TripStatus.EXCLUDED
                ? 'dim'
                : (x.calc?.limited ?? 0) > 0 || (x.calc?.overlap ?? 0) > 0
                  ? 'attn'
                  : undefined
          }
          density={{ value: density, onChange: setDensity }}
          {...(rows.length === 0
            ? {
                status: (
                  <p className={css.empty} data-testid="tax-trips-empty">
                    {t('trips.empty')}
                  </p>
                ),
              }
            : {})}
          foot={t('trips.foot', {
            amount: fmt.money(amt(accepted?.net)),
            year,
          })}
        />
      }
    />
  )
}

type DrawerTab = 'details' | 'costs' | 'days'

function TripDrawer({
  t,
  ov,
  order,
  id,
  busy,
  onOpen,
  onStatus,
  onEdit,
  onCost,
  onClose,
}: {
  t: TT
  ov: TripOverview
  // The trips' ids as the list shows them.
  order: readonly string[]
  id: string
  busy: boolean
  onOpen: (id: string) => void
  onStatus: (id: string, s: TripStatus) => void
  onEdit: (id: string) => void
  onCost: (id: string) => void
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const [tab, setTab] = useState<DrawerTab>('details')
  const { confirm, dialog } = useConfirm()
  const remove = useTaxMutation(TripService.method.deleteTaxTrip)
  // The list's order (its sort, newest first by default): J/K and ↑/↓ move as the rows read.
  const ids = order
  const at = ids.indexOf(id)
  const trip = ov.trips.find((x) => x.id === id)
  const common = {
    open: true,
    onClose,
    kind: t('trip.kind'),
    icon: 'calendar' as const,
    testId: 'tax-trip-drawer',
    closeTestId: 'tax-trip-drawer-close',
    nav: {
      onPrev: at > 0 ? () => onOpen(ids[at - 1] ?? '') : undefined,
      onNext: at >= 0 && at < ids.length - 1 ? () => onOpen(ids[at + 1] ?? '') : undefined,
      ...(at >= 0 ? { index: at, total: ids.length } : {}),
    },
  }
  if (!trip) {
    return <RecordDrawer {...common} status={<p className={css.empty}>{t('trip.gone')}</p>} />
  }
  const c = trip.calc
  const tabs: RecordTab<DrawerTab>[] = [
    {
      id: 'details',
      label: t('trip.tab.details'),
      render: () => (
        <div className={css.pad}>
          {(c?.limited ?? 0) > 0 && (
            <p className={css.warn} data-testid="tax-trip-limited">
              {t('trip.limited', { n: c?.limited ?? 0 })}
            </p>
          )}
          {(c?.overlap ?? 0) > 0 && (
            <p className={css.warn} data-testid="tax-trip-overlap">
              {t('trip.overlap', { n: c?.overlap ?? 0 })}
            </p>
          )}
          <Calc
            testId="tax-trip-calc"
            rows={[
              {
                label: (
                  <>
                    {t('trip.calc.mealsL')}
                    {c?.rateFallback ? ` · ${t('trip.fallback')}` : ''}
                  </>
                ),
                value: amt(c?.meals),
              },
              ...(num(c?.mealCut) > 0
                ? [{ label: t('trip.calc.cutL'), value: `-${amt(c?.mealCut)}` }]
                : []),
              {
                label: t('trip.calc.fahrtL', { car: fmt.money(amt(c?.car)) }),
                value: amt(c?.fahrt),
              },
              {
                label: t('trip.calc.lodgingL', { breakfast: minus(fmt, c?.breakfastCut) }),
                value: amt(c?.lodging),
                testId: 'tax-trip-lodging',
              },
              { label: t('trip.calc.otherL'), value: amt(c?.other) },
              ...(trip.reimbursementKnown || num(c?.credits) > 0
                ? [
                    {
                      label: t('trip.calc.reimbL'),
                      value: `-${(num(c?.reimbTravel) + num(c?.reimbMeals)).toFixed(2)}`,
                      testId: 'tax-trip-reimb',
                    },
                  ]
                : [
                    {
                      label: t('trip.calc.reimbUnknown'),
                      value: <span>—</span>,
                      testId: 'tax-trip-reimb',
                    },
                  ]),
              { label: t('trip.net'), value: amt(c?.net), total: true },
            ]}
          />
          <dl className={css.facts}>
            <div>
              <dt>{t('form.country')}</dt>
              <dd>{rateLabel(t, trip.rateKey)}</dd>
            </div>
            {Number(trip.carKm) > 0 && (
              <div>
                <dt>{t('form.carKm')}</dt>
                <dd>{fmt.number(Number(trip.carKm))}</dd>
              </div>
            )}
            {(trip.breakfasts > 0 || trip.lunches > 0 || trip.dinners > 0) && (
              <div>
                <dt>{t('form.meals')}</dt>
                <dd>
                  {t('trip.mealsGiven', {
                    b: trip.breakfasts,
                    l: trip.lunches,
                    d: trip.dinners,
                  })}
                </dd>
              </div>
            )}
            {trip.note && (
              <div>
                <dt>{t('form.note')}</dt>
                <dd>{trip.note}</dd>
              </div>
            )}
          </dl>
        </div>
      ),
    },
    {
      id: 'costs',
      label: t('trip.costs'),
      count: trip.costs.length,
      render: () => (
        <div className={css.pad}>
          <CostList t={t} costs={trip.costs} canDelete />
          <div>
            <Button size="sm" data-testid="tax-cost-add" onPress={() => onCost(trip.id)}>
              <Icon name="plus" size={14} />
              {t('cost.add')}
            </Button>
          </div>
        </div>
      ),
    },
    {
      id: 'days',
      label: t('trip.tab.days'),
      count: c?.days.length ?? 0,
      render: () => (
        <ul className={`${css.list} ${css.pad}`} data-testid="tax-trip-days">
          {(c?.days ?? []).map((d) => (
            <li
              key={d.date}
              className={`${css.item}${d.limited || d.overlap || d.otherYear ? ` ${css.dim}` : ''}`}
            >
              <span className={css.itemMain}>
                {fmt.date(d.date)} ·{' '}
                {t(`trip.day.${nameOf(TripDayRateSchema, d.rate) || 'full'}` as never)}
              </span>
              <span className={css.itemAmt}>
                {d.otherYear ? (
                  t('trip.day.otherYear')
                ) : (
                  <>
                    <Amount value={amt(d.allowance)} />
                    {num(d.cut) > 0 && (
                      <>
                        {' '}
                        <Amount value={`-${amt(d.cut)}`} tone="muted" />
                      </>
                    )}
                  </>
                )}
              </span>
            </li>
          ))}
        </ul>
      ),
    },
  ]
  return (
    <>
      <RecordDrawer<DrawerTab>
        {...common}
        title={`${place(trip)} · ${tripDates(fmt, trip)}`}
        amount={<Amount value={amt(c?.net)} size="xl" />}
        meta={
          <>
            <Chip tone={STATUS_TONE[trip.status] ?? 'neutral'}>
              {t(`trip.status.${nameOf(TripStatusSchema, trip.status) || 'suggested'}` as never)}
            </Chip>
            <Chip>
              {t(trip.kind === TripKind.INTERVIEW ? 'trip.kind.interview' : 'trip.kind.business')}
            </Chip>
            <Chip tone="private">{t('trip.private')}</Chip>
          </>
        }
        byline={t(
          trip.source === TripSource.MANUAL ? 'trip.source.manual' : 'trip.source.calendar',
        )}
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        footer={
          <div className={css.foot}>
            {trip.status !== TripStatus.ACCEPTED && (
              <Button
                variant="pri"
                isDisabled={busy}
                data-testid="tax-trip-drawer-accept"
                onPress={() => onStatus(trip.id, TripStatus.ACCEPTED)}
              >
                {t('trip.accept')}
              </Button>
            )}
            {trip.status !== TripStatus.EXCLUDED && (
              <Button
                isDisabled={busy}
                data-testid="tax-trip-drawer-exclude"
                onPress={() => onStatus(trip.id, TripStatus.EXCLUDED)}
              >
                {t('trip.exclude')}
              </Button>
            )}
            <span className={css.grow} />
            {trip.source === TripSource.MANUAL && (
              <Button
                variant="ghost"
                data-testid="tax-trip-delete"
                onPress={() =>
                  void confirm({
                    title: t('trip.deleteConfirm', { name: place(trip) }),
                    tone: 'danger',
                    icon: <Icon name="trash" />,
                    onConfirm: async () => {
                      await remove.mutateAsync({ id: trip.id })
                      onClose()
                    },
                  })
                }
              >
                {t('form.delete')}
              </Button>
            )}
            <Button data-testid="tax-trip-edit" onPress={() => onEdit(trip.id)}>
              {t('trip.edit')}
            </Button>
          </div>
        }
      />
      {dialog}
    </>
  )
}

// The receipts and bookings of a trip or a move: count it or not, open it, delete one added by
// hand.
function CostList({
  t,
  costs,
  canDelete,
}: {
  t: TT
  costs: readonly TripCost[]
  canDelete?: boolean
}) {
  const { fmt } = useLocale()
  const update = useTaxMutation(TripService.method.updateTaxTripCost)
  const remove = useTaxMutation(TripService.method.deleteTaxTripCost)
  const busy = update.isPending || remove.isPending
  if (costs.length === 0) return <p className={css.muted}>{t('trip.costs.none')}</p>
  return (
    <>
      <MutationError
        errors={[update.error, remove.error]}
        text={(reason) => t('trips.failed', { reason })}
      />
      <ul className={css.list}>
        {costs.map((k) => {
          const excluded = k.status === TripCostStatus.EXCLUDED
          return (
            <li
              key={k.id}
              className={css.item}
              data-testid={`tax-cost-${k.id}`}
              data-status={nameOf(TripCostStatusSchema, k.status)}
            >
              <div className={`${css.itemMain}${excluded ? ` ${css.dim}` : ''}`}>
                <p className={`${css.itemTitle}${excluded ? ` ${css.strike}` : ''}`}>
                  {k.label || '—'}
                </p>
                <p className={css.itemSub}>
                  {[
                    k.on ? fmt.date(k.on) : '',
                    t(`cost.kind.${nameOf(TripCostKindSchema, k.kind) || 'other'}` as never),
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                  {k.url && (
                    <>
                      {' · '}
                      <Link to={k.url}>{t('cost.open')}</Link>
                    </>
                  )}
                </p>
              </div>
              <span className={css.itemAmt}>
                <Amount value={amt(k.amount)} />
              </span>
              <span className={css.itemActions}>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={busy}
                  data-testid={excluded ? 'tax-cost-include' : 'tax-cost-exclude'}
                  onPress={() =>
                    update.mutate({
                      id: k.id,
                      status: excluded ? TripCostStatus.LINKED : TripCostStatus.EXCLUDED,
                    })
                  }
                >
                  {excluded ? t('cost.include') : t('cost.exclude')}
                </Button>
                {canDelete && k.sourceKind === 'manual' && (
                  <Button
                    size="sm"
                    variant="ghost"
                    isDisabled={busy}
                    data-testid="tax-cost-delete"
                    onPress={() => remove.mutate({ id: k.id })}
                  >
                    {t('cost.delete')}
                  </Button>
                )}
              </span>
            </li>
          )
        })}
      </ul>
    </>
  )
}

// Bewerbungskosten: the applications found in the caller's mail, the figures and the decision.
function Applications({
  t,
  ov,
  year,
  busy,
  onEdit,
}: {
  t: TT
  ov: TripOverview
  year: number
  busy: boolean
  onEdit: () => void
}) {
  const { fmt } = useLocale()
  const claim = useTaxMutation(TripService.method.setTaxWorkClaim)
  const mail = useTaxMutation(TripService.method.setTaxTripApplication)
  const [showMails, setShowMails] = useState(false)
  const a = ov.applications
  if (!a || (!a.claim?.exists && a.mails.length === 0)) return null
  const set = (body: { status?: WorkClaimStatus; share?: boolean; countDetected?: boolean }) =>
    claim.mutate({ year, kind: WorkClaimKind.APPLICATION, ...body })
  const pending = busy || claim.isPending || mail.isPending
  return (
    <section className={css.card} data-testid="tax-applications" aria-labelledby="tax-app-title">
      <div className={css.cardHead}>
        <h3 id="tax-app-title" className={css.cardTitle}>
          {t('app.title')}
        </h3>
        <Button size="sm" data-testid="tax-app-edit" onPress={onEdit}>
          {t('app.edit')}
        </Button>
      </div>
      <p className={css.muted}>{t('app.intro')}</p>
      <MutationError
        errors={[claim.error, mail.error]}
        text={(reason) => t('trips.failed', { reason })}
      />
      <Calc
        rows={[
          {
            label: t('app.countLine', { n: a.count, rate: fmt.money(amt(a.rate)) }),
            value: (a.count * num(a.rate)).toFixed(2),
          },
          ...(num(a.claim?.extra) > 0
            ? [{ label: t('app.extraL'), value: amt(a.claim?.extra) }]
            : []),
          ...(num(a.interviewTrips) > 0
            ? [{ label: t('app.tripsL'), value: amt(a.interviewTrips) }]
            : []),
          { label: t('app.total'), value: amt(a.amount), total: true, testId: 'tax-app-amount' },
        ]}
      />
      <p className={css.muted} data-testid="tax-app-detected">
        {t('app.detected', { n: a.detected, i: a.interviews })}
        {a.countManual && (
          <>
            {' '}
            <Button
              size="sm"
              variant="link"
              isDisabled={pending}
              data-testid="tax-app-count-reset"
              onPress={() => set({ countDetected: true })}
            >
              {t('app.countReset')}
            </Button>
          </>
        )}
      </p>
      {a.interviews > 0 && <p className={css.muted}>{t('app.interviewHint')}</p>}
      {a.claim && (
        <ClaimBar
          labels={claimLabels(t)}
          status={a.claim.status}
          share={a.claim.share}
          busy={pending}
          testId="tax-app-claim"
          onStatus={(status) => set({ status })}
          onShare={(share) => set({ share })}
        />
      )}
      {a.mails.length > 0 && (
        <div>
          <Button
            size="sm"
            variant="ghost"
            aria-expanded={showMails}
            data-testid="tax-app-mails-toggle"
            onPress={() => setShowMails((v) => !v)}
          >
            {t('app.mails')} ({a.mails.length})
          </Button>
          {showMails && (
            <ul className={css.list} data-testid="tax-app-mails">
              {a.mails.map((m) => (
                <li key={m.id} className={css.item}>
                  <span className={`${css.itemMain}${m.excluded ? ` ${css.dim}` : ''}`}>
                    {fmt.date(m.receivedOn)} ·{' '}
                    {t(
                      m.kind === TripApplicationMailKind.INTERVIEW
                        ? 'app.mail.interview'
                        : 'app.mail.sent',
                    )}{' '}
                    · {m.portal || '—'}
                  </span>
                  <Button
                    size="sm"
                    variant="ghost"
                    isDisabled={pending}
                    onPress={() => mail.mutate({ id: m.id, excluded: !m.excluded })}
                  >
                    {m.excluded ? t('cost.include') : t('cost.exclude')}
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </section>
  )
}

// Umzugskosten: each move with its Pauschale, the removal costs and the decision; a move is added
// by its date.
function Moves({
  t,
  ov,
  year,
  busy,
  onEdit,
  onAdd,
  onCost,
}: {
  t: TT
  ov: TripOverview
  year: number
  busy: boolean
  onEdit: (key: string) => void
  onAdd: () => void
  onCost: (claimId: string) => void
}) {
  const claim = useTaxMutation(TripService.method.setTaxWorkClaim)
  const pending = busy || claim.isPending
  return (
    <section className={css.card} data-testid="tax-moves" aria-labelledby="tax-move-title">
      <div className={css.cardHead}>
        <h3 id="tax-move-title" className={css.cardTitle}>
          {t('move.title')}
        </h3>
        <Button size="sm" data-testid="tax-move-add" onPress={onAdd}>
          <Icon name="plus" size={14} />
          {t('move.add')}
        </Button>
      </div>
      <p className={css.muted}>{t('move.intro')}</p>
      <MutationError errors={[claim.error]} text={(reason) => t('trips.failed', { reason })} />
      {ov.moves.length === 0 && <p className={css.muted}>{t('move.none')}</p>}
      {ov.moves.map((m) => (
        <Move
          key={m.key}
          t={t}
          m={m}
          busy={pending}
          onEdit={() => onEdit(m.key)}
          onCost={onCost}
          onClaim={(body) => claim.mutate({ year, kind: WorkClaimKind.MOVE, key: m.key, ...body })}
        />
      ))}
    </section>
  )
}

function Move({
  t,
  m,
  busy,
  onEdit,
  onCost,
  onClaim,
}: {
  t: TT
  m: TripMove
  busy: boolean
  onEdit: () => void
  onCost: (claimId: string) => void
  onClaim: (b: { status?: WorkClaimStatus; share?: boolean }) => void
}) {
  const { fmt } = useLocale()
  return (
    <div className={css.card} data-testid={`tax-move-${m.key}`}>
      <div className={css.cardHead}>
        <h4 className={css.cardTitle}>{t('move.date', { date: fmt.date(m.key) })}</h4>
        <Button size="sm" variant="ghost" data-testid="tax-move-edit" onPress={onEdit}>
          {t('move.edit')}
        </Button>
        {m.claim?.id && (
          <Button size="sm" variant="ghost" onPress={() => onCost(m.claim?.id ?? '')}>
            {t('cost.add')}
          </Button>
        )}
      </div>
      <Calc
        rows={[
          {
            label: (
              <>
                {t('move.pauschaleL', { n: m.persons })}
                {!m.pauschaleSource?.verified && ` · ${t('move.toVerify')}`}
              </>
            ),
            value: amt(m.pauschale),
          },
          { label: t('move.removalL'), value: amt(m.removal) },
          ...(num(m.claim?.extra) > 0
            ? [{ label: t('move.extraL'), value: amt(m.claim?.extra) }]
            : []),
          { label: t('app.total'), value: amt(m.amount), total: true },
        ]}
      />
      <CostList t={t} costs={m.costs} />
      {m.claim && (
        <ClaimBar
          labels={claimLabels(t)}
          status={m.claim.status}
          share={m.claim.share}
          busy={busy}
          testId={`tax-move-claim-${m.key}`}
          onStatus={(status) => onClaim({ status })}
          onShare={(share) => onClaim({ share })}
        />
      )}
    </div>
  )
}
