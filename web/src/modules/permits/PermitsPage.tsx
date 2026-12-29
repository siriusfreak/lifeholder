import { useMutation, useQuery } from '@connectrpc/connect-query'
import { type ReactNode, useMemo } from 'react'
import { useDensity } from '../../app/density.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { PapersHeader } from '../../components/papers/PapersHeader.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ExternalLink } from '../../ui/kit/ExternalLink.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  type RecordGroup,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import { DocForm, HolderForm, holderLabel, TripForm } from './forms.tsx'
import { messages } from './i18n.ts'
import { PermitDrawer } from './PermitDrawer.tsx'
import { StateChip, type T, untilText } from './parts.tsx'
import s from './permits.module.css'
import {
  DocState,
  type Document,
  type Holder,
  ItemStatus,
  kindName,
  needsAction,
  needsReturnChoice,
  type Overview,
  PermitsService,
  type Trip,
  TripSource,
  useInvalidatePermits,
  validUntil,
} from './queries.ts'
import { Readiness } from './Readiness.tsx'

const VIEWS = ['docs', 'trips', 'ready'] as const
type View = (typeof VIEWS)[number]
const schema = {
  view: param.oneOf(VIEWS, 'docs'),
  doc: param.string({ max: 64 }),
  trip: param.string({ max: 64 }),
  holder: param.string({ max: 64 }),
  add: param.optionalOneOf(['doc', 'trip', 'holder'] as const),
}

// «Бумаги и дела → Личные документы» (PLAN §3 stage 6, the record tracker of the hubs on main):
// passports, residence titles, ID cards and the rest per person on lifeholder.permits.v1. On top
// what needs a hand (a title to renew, a document read from a scan, a trip from the calendar, being
// abroad now) and the figures; then the documents by person with their state, validity and access,
// each in a drawer (?doc=<id>) with its renewal task. «Поездки» and «ВНЖ и гражданство» are the other
// two views. Everything is the caller's own; the spouse's document shows only when they share it.
export function PermitsPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  const q = useQuery(PermitsService.method.getPermitsOverview, {})
  const check = useMutation(PermitsService.method.checkPermits)
  const o = q.data?.overview
  const today = o?.today || todayLocalIso()
  const holders = o?.holders ?? []

  const docs = useMemo(() => {
    const d = docRows(o)
    const label = (id: string) => {
      if (id === 'proposed') return t('group.proposed')
      if (id === 'shared') return t('group.shared')
      if (id === 'history') return t('group.history')
      const h = holders.find((x) => `h:${x.id}` === id)
      return h ? holderLabel(t, h) : ''
    }
    return {
      ...d,
      groups: d.groups.map((g) => ({ ...g, label: label(g.id) })),
    }
  }, [o, holders, t])
  const ids = docs.groups.flatMap((g) => g.rows.map((d) => d.id))
  const allDocs = [...(o?.documents ?? []), ...(o?.shared ?? [])]
  const openDoc = p.doc ? allDocs.find((d) => d.id === p.doc) : undefined
  const at = p.doc ? ids.indexOf(p.doc) : -1
  const nav = {
    onPrev: at > 0 ? () => set({ doc: ids[at - 1] ?? '' }) : undefined,
    onNext: at >= 0 && at < ids.length - 1 ? () => set({ doc: ids[at + 1] ?? '' }) : undefined,
    ...(at >= 0 ? { index: at, total: ids.length } : {}),
  }
  const trips = (o?.trips ?? []).filter((x) => x.status !== ItemStatus.DISMISSED)
  const openTrip = p.trip ? trips.find((x) => x.id === p.trip) : undefined
  const editHolder = p.holder ? holders.find((h) => h.id === p.holder) : undefined

  const actions = o ? actionItems(t, o, fmt.date, set) : []
  const status = q.isPending ? (
    <Skeleton rows={5} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : undefined

  return (
    <div className={s.page} data-testid="permits-page">
      <PapersHeader>
        <Button
          variant="ghost"
          onPress={() => set({ add: 'holder' })}
          data-testid="permits-add-holder"
        >
          <Icon name="plus" size={16} />
          {t('act.addHolder')}
        </Button>
        <Button onPress={() => set({ add: 'trip' })} data-testid="permits-add-trip">
          <Icon name="plus" size={16} />
          {t('act.addTrip')}
        </Button>
        <Button
          variant="pri"
          isDisabled={holders.length === 0}
          onPress={() => set({ add: 'doc' })}
          data-testid="permits-add-doc"
        >
          <Icon name="plus" size={16} />
          {t('act.addDoc')}
        </Button>
      </PapersHeader>
      <p className={s.lead}>{t('page.lead')}</p>
      <RecordTracker
        testId="permits-tracker"
        actions={
          <ActionStrip
            items={actions}
            onCheck={() => check.mutate({})}
            checking={check.isPending}
            checkLabel={check.isSuccess ? t('check.queued') : t('check.now')}
            testId="permits-actions"
          />
        }
        kpis={o && <Kpis t={t} o={o} />}
        list={
          <>
            <div className={s.views}>
              <SegmentedControl<View>
                label={t('view.label')}
                value={p.view}
                onChange={(view) => set({ view })}
                options={[
                  { value: 'docs', label: t('view.docs'), count: docs.count },
                  { value: 'trips', label: t('view.trips'), count: trips.length },
                  { value: 'ready', label: t('view.ready') },
                ]}
              />
            </div>
            {p.view === 'docs' && (
              <RecordList<Document>
                label={t('list.label')}
                testId="permits-list"
                rowTestId="permits-doc"
                rows={docs.groups.flatMap((g) => g.rows)}
                groups={docs.groups}
                rowKey={(d) => d.id}
                rowName={(d) => t(`kind.${kindName(d.kind)}`)}
                titleLabel={t('col.doc')}
                title={(d) => t(`kind.${kindName(d.kind)}`)}
                sub={(d) => docSub(t, d)}
                lead={() => <Icon name="id" size={16} />}
                columns={[
                  {
                    id: 'until',
                    label: t('col.until'),
                    width: 'lg',
                    render: (d) => <span className={s.num}>{untilText(t, d, fmt.date)}</span>,
                  },
                  {
                    id: 'state',
                    label: t('col.state'),
                    width: 'lg',
                    render: (d) => <StateChip t={t} state={d.state} />,
                  },
                  {
                    id: 'access',
                    label: t('col.access'),
                    width: 'md',
                    priority: 'low',
                    render: (d) => (
                      <Chip
                        tone={
                          d.isMine && d.visibility !== Visibility.HOUSEHOLD ? 'private' : 'neutral'
                        }
                      >
                        {!d.isMine
                          ? t('access.spouse')
                          : d.visibility === Visibility.HOUSEHOLD
                            ? t('access.shared')
                            : t('access.private')}
                      </Chip>
                    ),
                  },
                ]}
                openId={p.doc || null}
                onOpen={(id) => set({ doc: id })}
                decisions={(d) =>
                  d.status === ItemStatus.PROPOSED
                    ? [
                        {
                          label: t('due.review'),
                          primary: true,
                          onPress: () => set({ doc: d.id }),
                          testId: 'permits-row-review',
                        },
                      ]
                    : undefined
                }
                tone={(d) =>
                  d.state === DocState.SUPERSEDED
                    ? 'dim'
                    : d.status === ItemStatus.PROPOSED
                      ? 'agent'
                      : needsAction(d)
                        ? 'attn'
                        : undefined
                }
                density={{ value: density, onChange: setDensity }}
                {...(status
                  ? { status }
                  : docs.count === 0
                    ? { status: <p className={s.empty}>{t('list.empty')}</p> }
                    : {})}
                foot={t('list.foot', { n: docs.count })}
              />
            )}
            {p.view === 'trips' && (
              <TripList
                t={t}
                trips={trips}
                holders={holders}
                today={today}
                status={status}
                onOpen={(id) => set({ trip: id })}
              />
            )}
            {p.view === 'ready' &&
              (status ?? (
                <Readiness
                  t={t}
                  holders={holders}
                  docCount={(id) =>
                    (o?.documents ?? []).filter(
                      (d) => d.holderId === id && d.status === ItemStatus.CONFIRMED,
                    ).length
                  }
                  onEdit={(id) => set({ holder: id })}
                />
              ))}
          </>
        }
      />
      {check.isError && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(check.error) })}
        </p>
      )}
      {o && o.sources.length > 0 && (
        <details className={s.sources} data-testid="permits-sources">
          <summary>{t('sources.title')}</summary>
          <ul>
            {o.sources.map((x) => (
              <li key={x.key}>
                <ExternalLink href={x.url}>{x.label}</ExternalLink>
              </li>
            ))}
          </ul>
          <p className={s.muted}>{t('sources.note')}</p>
        </details>
      )}
      {p.doc && !p.add && o && (
        <PermitDrawer
          doc={openDoc}
          holders={holders}
          nav={nav}
          onEdit={() => set({ add: 'doc' })}
          onClose={() => set({ doc: '' })}
        />
      )}
      <DocForm
        open={p.add === 'doc'}
        doc={p.doc && openDoc?.isMine ? openDoc : null}
        holders={holders}
        onClose={() => set({ add: undefined })}
      />
      <TripForm
        open={p.add === 'trip' || !!openTrip}
        trip={p.add === 'trip' ? null : (openTrip ?? null)}
        holders={holders}
        today={today}
        onClose={() => set({ add: undefined, trip: '' })}
      />
      <HolderForm
        open={p.add === 'holder' || !!editHolder}
        holder={p.add === 'holder' ? null : (editHolder ?? null)}
        onClose={() => set({ add: undefined, holder: '' })}
      />
    </div>
  )
}

// The documents by person (current ones), then those read from scans, those the spouse shared and
// the old and replaced ones.
function docRows(o: Overview | undefined): { groups: RecordGroup<Document>[]; count: number } {
  if (!o) return { groups: [], count: 0 }
  const confirmed = o.documents.filter((d) => d.status === ItemStatus.CONFIRMED)
  const byDate = (a: Document, b: Document) =>
    (validUntil(a) ?? '9999').localeCompare(validUntil(b) ?? '9999')
  const groups: RecordGroup<Document>[] = []
  const proposed = o.documents.filter((d) => d.status === ItemStatus.PROPOSED)
  if (proposed.length > 0) groups.push({ id: 'proposed', rows: proposed })
  for (const h of o.holders) {
    const rows = confirmed
      .filter((d) => d.holderId === h.id && d.state !== DocState.SUPERSEDED)
      .sort(byDate)
    if (rows.length > 0) groups.push({ id: `h:${h.id}`, rows })
  }
  if (o.shared.length > 0) groups.push({ id: 'shared', rows: o.shared })
  const history = confirmed.filter((d) => d.state === DocState.SUPERSEDED)
  if (history.length > 0) groups.push({ id: 'history', rows: history })
  const count = groups.reduce((n, g) => n + (g.id === 'history' ? 0 : g.rows.length), 0)
  return { groups, count }
}

function docSub(t: T, d: Document): string {
  return [
    // The person is the group; a spouse's shared document names theirs.
    d.isMine ? '' : d.holderName,
    d.title && d.title !== t(`kind.${kindName(d.kind)}`) ? d.title : '',
    d.country,
    d.numberTail ? `…${d.numberTail}` : '',
    d.legalBasis,
  ]
    .filter(Boolean)
    .join(' · ')
}

function actionItems(
  t: T,
  o: Overview,
  date: (v: string) => string,
  set: (p: { doc?: string; trip?: string; view?: View }) => void,
): ActionItem[] {
  const out: ActionItem[] = []
  for (const d of o.documents) {
    if (d.status === ItemStatus.PROPOSED) {
      out.push({
        id: `p-${d.id}`,
        chip: { label: t('due.proposed'), tone: 'agent' },
        text: `${t(`kind.${kindName(d.kind)}`)}${d.holderHint ? ` · ${d.holderHint}` : ''}`,
        action: { label: t('due.review'), onPress: () => set({ doc: d.id }) },
      })
      continue
    }
    if (!needsAction(d)) continue
    const until = validUntil(d)
    const expired = d.state === DocState.EXPIRED
    out.push({
      id: `d-${d.id}`,
      urgent: expired,
      chip: {
        label: expired
          ? t('due.expired', { date: until ? date(until) : '—' })
          : t('due.expiring', { date: date(d.dueOn ?? until ?? o.today) }),
        tone: expired ? 'danger' : 'warn',
      },
      text: `${t(`kind.${kindName(d.kind)}`)} · ${holderName(t, o.holders, d)}`,
      action: { label: t('due.open'), onPress: () => set({ doc: d.id }) },
    })
  }
  for (const x of o.trips) {
    if (x.status !== ItemStatus.PROPOSED) continue
    out.push({
      id: `t-${x.id}`,
      chip: { label: t('due.trip'), tone: 'agent' },
      text: `${x.destination || '—'} · ${date(x.leftOn)}`,
      action: { label: t('due.review'), onPress: () => set({ view: 'trips', trip: x.id }) },
    })
  }
  for (const h of o.holders) {
    const back = h.readiness?.abroad?.returnBy
    if (!back) continue
    out.push({
      id: `a-${h.id}`,
      urgent: true,
      chip: { label: t('due.abroad', { date: date(back) }), tone: 'danger' },
      text: `${t('abroad.title')} · ${holderLabel(t, h)}`,
      action: { label: t('due.open'), onPress: () => set({ view: 'ready' }) },
    })
  }
  return out
}

function holderName(t: T, holders: readonly Holder[], d: Document): string {
  const h = holders.find((x) => x.id === d.holderId)
  return h ? holderLabel(t, h) : d.holderName || t('unnamed')
}

function Kpis({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const confirmed = o.documents.filter(
    (d) => d.status === ItemStatus.CONFIRMED && d.state !== DocState.SUPERSEDED,
  )
  const renew = confirmed.filter(needsAction)
  const self = o.holders.find((h) => h.isSelf) ?? o.holders[0]
  const r = self?.readiness
  const items: Kpi[] = [
    {
      id: 'docs',
      label: t('kpi.docs'),
      value: <span data-testid="permits-kpi-docs">{confirmed.length}</span>,
    },
    {
      id: 'renew',
      label: t('kpi.renew'),
      value: <span data-testid="permits-kpi-renew">{renew.length}</span>,
      ...(renew.some((d) => d.state === DocState.EXPIRED)
        ? { tone: 'danger' as const }
        : renew.length > 0
          ? { tone: 'warn' as const }
          : {}),
    },
    {
      id: 'title',
      label: t('kpi.title'),
      value: r?.currentKind ? t(`kind.${kindName(r.currentKind)}`) : '—',
      ...(r?.currentKind
        ? {
            sub: r.currentValidUntil
              ? t('status.until', { date: fmt.date(r.currentValidUntil) })
              : t('status.unlimited'),
          }
        : { sub: t('kpi.none') }),
    },
    {
      id: 'abroad',
      label: t('kpi.abroad'),
      value: t('abroad.days', { n: r?.abroad?.daysLast12Months ?? 0 }),
      ...(r?.abroad
        ? { sub: `${t('abroad.longest')} ${t('abroad.days', { n: r.abroad.longestDays })}` }
        : {}),
    },
  ]
  return <KpiStrip label={t('kpi.label')} items={items} columns={4} />
}

function TripList({
  t,
  trips,
  holders,
  today,
  status,
  onOpen,
}: {
  t: T
  trips: readonly Trip[]
  holders: readonly Holder[]
  today: string
  status: ReactNode
  onOpen: (id: string) => void
}) {
  const { fmt } = useLocale()
  const { density, setDensity } = useDensity()
  const errorText = useDescribeError()
  const invalidate = useInvalidatePermits()
  const save = useMutation(PermitsService.method.savePermitTrip, {
    onSettled: () => void invalidate(),
  })
  const remove = useMutation(PermitsService.method.deletePermitTrip, {
    onSettled: () => void invalidate(),
  })
  const sorted = [...trips].sort((a, b) => b.leftOn.localeCompare(a.leftOn))
  const years = new Map<string, Trip[]>()
  for (const x of sorted) {
    const y = x.leftOn.slice(0, 4)
    years.set(y, [...(years.get(y) ?? []), x])
  }
  const groups: RecordGroup<Trip>[] = [...years.entries()].map(([y, rows]) => ({
    id: y,
    label: y,
    meta: t('abroad.days', { n: rows.reduce((n, x) => n + x.days, 0) }),
    rows,
  }))
  const who = (x: Trip) => {
    const h = holders.find((h) => h.id === x.holderId)
    return h ? holderLabel(t, h) : ''
  }
  return (
    <>
      <RecordList<Trip>
        label={t('trips.label')}
        testId="permits-trips"
        rowTestId="permits-trip"
        rows={sorted}
        groups={groups}
        rowKey={(x) => x.id}
        rowName={(x) => x.destination || '—'}
        titleLabel={t('trips.where')}
        title={(x) => x.destination || '—'}
        sub={(x) =>
          [
            x.source === TripSource.CALENDAR ? t('trips.fromCalendar') : '',
            holders.length > 1 ? who(x) : '',
          ]
            .filter(Boolean)
            .join(' · ')
        }
        lead={() => <Icon name="calendar" size={16} />}
        columns={[
          {
            id: 'when',
            label: t('trips.col.when'),
            width: 'lg',
            render: (x) => (
              <span className={s.num}>
                {fmt.date(x.leftOn)} – {x.returnedOn ? fmt.date(x.returnedOn) : t('trips.open')}
              </span>
            ),
          },
          {
            id: 'days',
            label: t('trips.col.days'),
            width: 'xs',
            align: 'end',
            render: (x) => <span className={s.num}>{x.days}</span>,
          },
        ]}
        onOpen={onOpen}
        decisions={(x) =>
          x.status === ItemStatus.PROPOSED
            ? [
                {
                  label: t('trips.confirm'),
                  primary: true,
                  isDisabled: save.isPending,
                  testId: 'permits-trip-confirm',
                  // A trip that began long ago without a return asks first.
                  onPress: () =>
                    needsReturnChoice(x.leftOn, x.returnedOn, today)
                      ? onOpen(x.id)
                      : save.mutate({
                          id: x.id,
                          trip: {
                            holderId: x.holderId,
                            leftOn: x.leftOn,
                            returnedOn: x.returnedOn ?? '',
                            destination: x.destination,
                          },
                        }),
                },
                {
                  label: t('trips.dismiss'),
                  isDisabled: remove.isPending,
                  testId: 'permits-trip-dismiss',
                  onPress: () => remove.mutate({ id: x.id }),
                },
              ]
            : undefined
        }
        tone={(x) => (x.status === ItemStatus.PROPOSED ? 'agent' : undefined)}
        density={{ value: density, onChange: setDensity }}
        {...(status
          ? { status }
          : trips.length === 0
            ? { status: <p className={s.empty}>{t('trips.none')}</p> }
            : {})}
        foot={`${t('trips.foot', { n: trips.length })} · ${t('trips.lead')}`}
      />
      {(save.error ?? remove.error) != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(save.error ?? remove.error) })}
        </p>
      )}
    </>
  )
}
