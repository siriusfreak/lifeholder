import { useMutation, useQuery } from '@connectrpc/connect-query'
import type { UseQueryResult } from '@tanstack/react-query'
import { useCallback, useMemo, useState } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useDensity } from '../../app/density.tsx'
import { useScope } from '../../app/scope.tsx'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { ObligationsHeader } from '../../components/obligations/ObligationsHeader.tsx'
import {
  type GetSubscriptionSummaryResponse,
  type Subscription,
  SubscriptionStatus,
} from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { intlLocale, pluralCategory } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { FilterSearch } from '../../ui/FilterBar.tsx'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  type RecordGroup,
  RecordList,
  type RecordSort,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { UpcomingCalendar } from './Calendar.tsx'
import { PoolShares } from './drawer/PoolTab.tsx'
import { SubDrawer } from './drawer/SubDrawer.tsx'
import { AddForm } from './forms/AddForm.tsx'
import { messages } from './i18n.ts'
import { SUBS_PLAN_KINDS } from './kinds.ts'
import { type Show, useSubParams, type Who } from './params.ts'
import {
  MonthlyAmount,
  NextCharge,
  SubStatus,
  subLine,
  type T,
  useListName,
  WhoPays,
} from './parts.tsx'
import {
  CATEGORIES,
  categoryName,
  daysUntil,
  displayName,
  initials,
  isEnded,
  isShared,
  moneyOf,
  num,
  PoolService,
  SubscriptionService,
  useInvalidateSubs,
  useSpouse,
} from './queries.ts'
import s from './subscriptions.module.css'

// «Подписки» (obligations/obligations-subscriptions.html, mobile/mobile-money.html) on
// lifeholder.subscriptions.v1, as a record tracker: what needs action (a Kündigung deadline, a
// participant behind with their share, an alert, a mail signal), the key figures, the agent's
// plans, the list (suggestions first with their decision, the running ones, the ending ones) and
// this month's charges beside it; a row opens the SubDrawer (?open=subscription:<id>).
export function SubscriptionsPage() {
  const t = useT(messages)
  const { locale, fmt } = useLocale()
  const { scope } = useScope()
  const sp = useSubParams()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const { density, setDensity } = useDensity()
  const spouse = useSpouse()
  const listName = useListName(t)
  const ls = listScope[scope]
  const list = useQuery(SubscriptionService.method.listSubscriptions, { scope: ls, lang: locale })
  const summary = useQuery(SubscriptionService.method.getSubscriptionSummary, {
    scope: ls,
    lang: locale,
  })
  const debts = useQuery(PoolService.method.listPoolDebts, { lang: locale })
  const detect = useMutation(SubscriptionService.method.detectSubscriptions)
  const update = useMutation(SubscriptionService.method.updateSubscription, {
    onSettled: () => void invalidate(),
  })
  const [sort, setSort] = useState<RecordSort>({ column: 'next', dir: 'asc' })

  const all = list.data?.items ?? []
  const owing = useMemo(() => {
    const m = new Map<string, string>()
    for (const d of debts.data?.items ?? [])
      if (!m.has(d.subscriptionId)) m.set(d.subscriptionId, d.name)
    return m
  }, [debts.data])

  // The rows of the tab, filtered and sorted.
  const rows = useMemo(() => {
    const q = sp.q.toLocaleLowerCase()
    const byShow = (x: Subscription): boolean => {
      if (sp.show === 'new') return x.status === SubscriptionStatus.SUGGESTED
      if (sp.show === 'ended') return isEnded(x)
      return !isEnded(x)
    }
    const byWho = (x: Subscription): boolean =>
      sp.who === 'all' ||
      (sp.who === 'shared' && isShared(x)) ||
      (sp.who === 'mine' && x.isMine && !isShared(x)) ||
      (sp.who === 'spouse' && !x.isMine && !isShared(x))
    const out = all.filter(
      (x) =>
        byShow(x) &&
        byWho(x) &&
        (sp.category === '' || categoryName(x.category) === sp.category) &&
        (!q ||
          `${displayName(x)} ${x.name} ${x.merchant} ${x.viaMerchant ?? ''}`
            .toLocaleLowerCase()
            .includes(q)),
    )
    const dir = sort.dir === 'asc' ? 1 : -1
    const key = (x: Subscription): string | number =>
      sort.column === 'title'
        ? displayName(x).toLocaleLowerCase()
        : sort.column === 'amount'
          ? num(x.monthly)
          : isEnded(x)
            ? '9999'
            : (x.nextCharge ?? '9998')
    return out.sort((a, b) => {
      const ka = key(a)
      const kb = key(b)
      return (ka < kb ? -1 : ka > kb ? 1 : 0) * dir || displayName(a).localeCompare(displayName(b))
    })
  }, [all, sp.show, sp.who, sp.category, sp.q, sort])

  const groups = useMemo((): RecordGroup<Subscription>[] => {
    if (sp.show !== 'active') return [{ id: 'all', rows }]
    const suggested = rows.filter((x) => x.status === SubscriptionStatus.SUGGESTED)
    const ending = rows.filter((x) => x.status !== SubscriptionStatus.SUGGESTED && x.cancellation)
    const main = rows.filter((x) => x.status !== SubscriptionStatus.SUGGESTED && !x.cancellation)
    return [
      ...(suggested.length > 0
        ? [
            {
              id: 'new',
              label: t('group.new'),
              rows: suggested,
            } satisfies RecordGroup<Subscription>,
          ]
        : []),
      { id: 'main', ...(suggested.length > 0 ? { label: t('group.running') } : {}), rows: main },
      ...(ending.length > 0
        ? [
            {
              id: 'ending',
              label: t('group.ending'),
              rows: ending,
            } satisfies RecordGroup<Subscription>,
          ]
        : []),
    ]
  }, [rows, sp.show, t])
  const ids = useMemo(() => groups.flatMap((g) => g.rows.map((x) => x.id)), [groups])

  const actionItems = useActionItems(t, all, sp.open, (id) => sp.setAdding(true, id))
  const newCount = all.filter((x) => x.status === SubscriptionStatus.SUGGESTED).length
  const running = all.filter((x) => x.status === SubscriptionStatus.ACTIVE)
  const runningSum = running.reduce((n, x) => n + num(x.monthly), 0)

  const status = list.isPending ? (
    <Skeleton rows={6} label={t('list.loading')} />
  ) : list.isError ? (
    <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  ) : rows.length === 0 ? (
    <div className={s.empty} data-testid="subs-empty">
      <p>{sp.filtered ? t('list.emptyFiltered') : t('list.empty')}</p>
      {sp.filtered && (
        <Button size="sm" onPress={sp.reset}>
          {t('filter.reset')}
        </Button>
      )}
    </div>
  ) : undefined

  const decide = (x: Subscription, st: SubscriptionStatus) =>
    update.mutate({ id: x.id, status: st })

  return (
    <div className={s.page}>
      <ObligationsHeader>
        <Button data-testid="subs-add" onPress={() => sp.setAdding(true)}>
          <Icon name="plus" size={16} />
          {t('page.addShort')}
        </Button>
      </ObligationsHeader>
      {detect.isSuccess && (
        <div className="notice" role="status" data-testid="subs-detect-queued">
          {t('page.detected')}
        </div>
      )}
      {update.isError && (
        <div className="notice error" role="alert">
          {t('act.failed', { reason: errorText(update.error) })}
        </div>
      )}
      <RecordTracker
        testId="subs-page"
        actions={
          <ActionStrip
            items={actionItems}
            onCheck={() => detect.mutate({})}
            checking={detect.isPending}
            checkLabel={t('page.detect')}
            testId="subs-actions"
          />
        }
        kpis={<Kpis t={t} summary={summary} />}
        proposals={<HubProposals kinds={SUBS_PLAN_KINDS} testId="subs-proposals" />}
        list={
          <RecordList<Subscription>
            label={t('list.label')}
            testId="subs-list"
            rowTestId="subs-row"
            rows={rows}
            rowKey={(x) => x.id}
            rowName={displayName}
            titleLabel={t('col.name')}
            title={listName}
            sub={(x) => subLine(t, x, fmt.date)}
            lead={(x) => initials(displayName(x))}
            columns={[
              {
                id: 'who',
                label: t('col.who'),
                width: 'sm',
                priority: 'low',
                render: (x) => <WhoPays x={x} />,
              },
              {
                id: 'next',
                label: t('col.next'),
                width: 'md',
                sortable: true,
                render: (x) => <NextCharge x={x} />,
              },
              {
                id: 'status',
                label: t('col.status'),
                width: 'md',
                render: (x) => <SubStatus x={x} owing={owing.get(x.id)} />,
              },
              {
                id: 'amount',
                label: t('col.monthly'),
                width: 'md',
                align: 'end',
                sortable: true,
                render: (x) => <MonthlyAmount x={x} />,
              },
            ]}
            groups={groups}
            sort={sort}
            onSort={setSort}
            openId={sp.openId}
            onOpen={sp.open}
            decisions={(x) =>
              x.status === SubscriptionStatus.SUGGESTED && x.editable
                ? [
                    {
                      label: t('row.confirm'),
                      primary: true,
                      testId: 'subs-confirm',
                      isDisabled: update.isPending,
                      onPress: () => decide(x, SubscriptionStatus.ACTIVE),
                    },
                    {
                      label: t('row.ignore'),
                      testId: 'subs-ignore',
                      isDisabled: update.isPending,
                      onPress: () => decide(x, SubscriptionStatus.IGNORED),
                    },
                  ]
                : undefined
            }
            expand={(x) => ((x.poolMembers ?? 0) > 0 ? <PoolShares id={x.id} /> : null)}
            tone={(x) =>
              x.status === SubscriptionStatus.SUGGESTED ? 'agent' : isEnded(x) ? 'dim' : undefined
            }
            toolbar={
              <>
                <FilterSearch
                  value={sp.q}
                  onChange={sp.setQ}
                  placeholder={t('filter.search')}
                  testId="subs-search"
                />
                <SegmentedControl<Show>
                  label={t('filter.show')}
                  size="sm"
                  value={sp.show}
                  onChange={sp.setShow}
                  options={[
                    { value: 'active', label: t('show.active') },
                    {
                      value: 'new',
                      label: t('show.new'),
                      ...(newCount ? { count: newCount } : {}),
                    },
                    { value: 'ended', label: t('show.ended') },
                  ]}
                />
                <span className={s.filter}>
                  <Select<Who>
                    aria-label={t('filter.who')}
                    value={sp.who}
                    onChange={(v) => sp.setWho(v ?? 'all')}
                    options={[
                      { id: 'all', label: t('who.all') },
                      { id: 'mine', label: t('who.mine') },
                      ...(spouse ? [{ id: 'spouse' as const, label: spouse.name }] : []),
                      { id: 'shared', label: t('who.shared') },
                    ]}
                    data-testid="subs-filter-who"
                  />
                </span>
                <span className={s.filter}>
                  <Select<string>
                    aria-label={t('filter.category')}
                    value={sp.category || 'any'}
                    onChange={(v) => sp.setCategory(v === 'any' || v === null ? '' : v)}
                    options={[
                      { id: 'any', label: t('filter.categoryAny') },
                      ...CATEGORIES.map((c) => ({
                        id: categoryName(c),
                        label: t(`cat.${categoryName(c)}`),
                      })),
                    ]}
                    data-testid="subs-filter-category"
                  />
                </span>
                <HelpPopover title={t('help.title')} testId="subs-help">
                  {t('help.text')}
                </HelpPopover>
              </>
            }
            density={{ value: density, onChange: setDensity }}
            {...(status ? { status } : {})}
            foot={
              <span data-testid="subs-foot">
                {t('foot.running', { n: running.length })} · {t('foot.monthly')}{' '}
                <Amount value={runningSum.toFixed(2)} tone="none" />
              </span>
            }
          />
        }
        aside={
          summary.data ? <UpcomingCalendar summary={summary.data} onOpen={sp.open} /> : undefined
        }
      />
      <SubDrawer
        id={sp.openId}
        ids={ids}
        onMove={sp.open}
        onClose={() => sp.open(null)}
        returnFocusTo={() =>
          sp.openId
            ? document.querySelector<HTMLElement>(`[data-record-open="${CSS.escape(sp.openId)}"]`)
            : null
        }
      />
      <AddForm
        open={sp.add}
        signalId={sp.signal}
        onClose={() => sp.setAdding(false)}
        onCreated={sp.created}
      />
    </div>
  )
}

// «2 списания»: the KPI's count with the language's plural.
const PLURAL: Partial<Record<Intl.LDMLPluralRule, 'kpi.upcomingN.one' | 'kpi.upcomingN.few'>> = {
  one: 'kpi.upcomingN.one',
  few: 'kpi.upcomingN.few',
}

function Kpis({ t, summary }: { t: T; summary: UseQueryResult<GetSubscriptionSummaryResponse> }) {
  const { fmt, locale } = useLocale()
  const d = summary.data
  if (summary.isPending) return <Skeleton rows={1} label={t('kpi.loading')} />
  if (!d) return <ErrorState error={summary.error} onRetry={() => void summary.refetch()} />
  const m = moneyOf(d.monthly)
  const y = moneyOf(d.yearly)
  const shared = moneyOf(d.sharedMonthly)
  const upcomingSum = d.upcoming.reduce((n, u) => n + Number(u.amount?.amount ?? 0), 0)
  const deadline = d.deadlines[0]
  const items: Kpi[] = [
    {
      id: 'month',
      label: t('kpi.month'),
      value: <Amount value={m.amount} currency={m.currency} tone="none" />,
      sub: t('kpi.monthSub', { shared: fmt.money(shared.amount), n: d.suggested }),
    },
    {
      id: 'year',
      label: t('kpi.year'),
      value: <Amount value={y.amount} currency={y.currency} tone="none" />,
      sub:
        d.byPerson.length === 0
          ? t('kpi.noPersons')
          : d.byPerson
              .map((p) =>
                t('kpi.person', {
                  name: p.name.trim() || '—',
                  amount: fmt.money((Number(p.monthly?.amount ?? 0) * 12).toFixed(2)),
                }),
              )
              .join(' · '),
    },
    {
      id: 'upcoming',
      label: t('kpi.upcoming'),
      value: t(PLURAL[pluralCategory(locale, d.upcoming.length)] ?? 'kpi.upcomingN.many', {
        n: d.upcoming.length,
      }),
      sub: d.upcoming.length > 0 ? fmt.money(upcomingSum.toFixed(2)) : t('kpi.upcomingNone'),
    },
    {
      id: 'deadlines',
      label: t('kpi.deadlines'),
      value: String(d.deadlines.length),
      ...(deadline ? { tone: 'warn' as const } : {}),
      sub: deadline
        ? t('kpi.deadlinesNext', { name: deadline.name, date: fmt.date(deadline.date) })
        : t('kpi.deadlinesNone'),
    },
  ]
  return (
    <div data-testid="subs-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}

// «Требует действия»: Kündigung deadlines within 30 days, participants behind with their share,
// open alerts, and what the caller's mail found that no subscription took.
function useActionItems(
  t: T,
  all: readonly Subscription[],
  open: (id: string) => void,
  add: (signalId: string) => void,
): ActionItem[] {
  const { fmt, locale } = useLocale()
  const { scope } = useScope()
  const summary = useQuery(SubscriptionService.method.getSubscriptionSummary, {
    scope: listScope[scope],
    lang: locale,
  })
  const debts = useQuery(PoolService.method.listPoolDebts, { lang: locale })
  const signals = useQuery(SubscriptionService.method.listSubscriptionSignals, {})
  const invalidate = useInvalidateSubs()
  const dismiss = useMutation(SubscriptionService.method.updateSubscriptionSignal, {
    onSettled: () => void invalidate(),
  })
  const short = useCallback(
    (iso: string) =>
      new Intl.DateTimeFormat(intlLocale(locale), {
        day: 'numeric',
        month: 'short',
      }).format(new Date(`${iso}T00:00:00`)),
    [locale],
  )
  const items: ActionItem[] = []
  for (const d of summary.data?.deadlines ?? []) {
    const days = daysUntil(d.date)
    if (days < 0 || days > 30) continue
    const a = moneyOf(d.amount, d.currency)
    items.push({
      id: `deadline-${d.subscriptionId}`,
      urgent: days <= 7,
      chip: { label: t('act.until', { date: short(d.date) }), tone: 'warn' },
      text: t('act.deadline', { name: d.name }),
      amount: <Amount value={a.amount} currency={a.currency} tone="none" />,
      action: { label: t('act.decide'), onPress: () => open(d.subscriptionId) },
    })
  }
  for (const d of debts.data?.items ?? []) {
    const a = moneyOf(d.owes, d.currency)
    items.push({
      id: `debt-${d.memberId}`,
      chip: { label: t('row.pool'), tone: 'warn' },
      text: t('act.debt', { sub: d.subscriptionName, name: d.name }),
      amount: <Amount value={a.amount} currency={a.currency} tone="none" />,
      action: { label: t('act.open'), onPress: () => open(d.subscriptionId) },
    })
  }
  for (const x of all) {
    if (x.openEvents === 0 || isEnded(x)) continue
    items.push({
      id: `alerts-${x.id}`,
      chip: { label: t('act.alert'), tone: 'info' },
      text: `${displayName(x)} — ${t('row.alerts', { n: x.openEvents })}`,
      action: { label: t('act.open'), onPress: () => open(x.id) },
    })
  }
  for (const g of signals.data?.items ?? []) {
    items.push({
      id: `signal-${g.id}`,
      chip: { label: t('act.mail'), tone: 'private' },
      text: `${g.sender || '—'}: ${g.subject}${g.effectiveOn ? ` · ${t('signals.effective', { date: fmt.date(g.effectiveOn) })}` : ''}`,
      ...(g.amount ? { amount: <Amount value={g.amount} tone="none" /> } : {}),
      action: { label: t('signals.create'), onPress: () => add(g.id) },
      dismiss: {
        label: t('signals.dismiss'),
        isDisabled: dismiss.isPending,
        onPress: () => dismiss.mutate({ id: g.id, dismissed: true }),
      },
    })
  }
  return items
}
