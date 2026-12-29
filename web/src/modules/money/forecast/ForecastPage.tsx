import { useQuery } from '@connectrpc/connect-query'
import { lazy, Suspense, useId, useMemo } from 'react'
import { useLocation, useNavigate } from 'react-router'
import { links } from '../../../app/links.ts'
import { configureHref } from '../../../app/ModuleSheet.tsx'
import { useScope } from '../../../app/scope.tsx'
import { param, useUrlState } from '../../../app/useUrlState.ts'
import { PlanHeader } from '../../../components/plan/PlanHeader.tsx'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { ButtonLink } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../../ui/kit/KpiStrip.tsx'
import { typographicMinus } from '../../../ui/kit/money.ts'
import { EmptyState, ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  RecordList,
  RecordTracker,
} from '../../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../../ui/kit/SegmentedControl.tsx'
import { FORECAST_SOURCES, FreshnessStamps } from '../../syshealth/FreshnessStamps.tsx'
import s from './forecast.module.css'
import { accountLabel, dayMonth, wholeEuros } from './format.ts'
import { messages } from './i18n.ts'
import {
  amount,
  cadenceName,
  countedAccounts,
  dueKind,
  dueToday,
  FeedHealth,
  type Forecast,
  type ForecastItem,
  ForecastService,
  forecastInput,
  inScenario,
  itemKey,
  itemRef,
  kindName,
  lowPoint,
  movementTotal,
  movingItems,
  noBalanceNames,
  nowTotal,
  SCENARIOS,
  type Scenario,
  type SeriesPoint,
  scenarioTotal,
  unreliableNames,
} from './queries.ts'

type T = ReturnType<typeof useT<MessageKey<typeof messages>>>

// The chart code loads after the page.
const LineChart = lazy(() => import('./LineChart.tsx').then((m) => ({ default: m.LineChart })))

const HORIZONS = ['30', '60', '90', '180'] as const
type Horizon = (typeof HORIZONS)[number]

// The horizon (?days=) and the scenario (?scenario=), both in the URL.
const schema = {
  days: param.oneOf(HORIZONS, '90'),
  scenario: param.oneOf(SCENARIOS, 'base'),
}

// «План и капитал → Прогноз» (money/budget.html, the forecast board; PLAN §2.3 template 8): the
// balance of the accounts in scope over the horizon as a chart (a table under it), its figures, a
// warning where an account may run short, the scenarios («Без оценок», «Без поступлений») beside
// the server's own, the expected movements by month (each opens its record), the accounts and the
// yearly set-aside. The low-balance thresholds are in the hub's «⚙ Настроить».
export function ForecastPage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const { scope } = useScope()
  const days = Number(p.days)
  const q = useQuery(ForecastService.method.getForecast, forecastInput(scope, days))
  return (
    <div className={s.page} data-testid="forecast-page">
      <PlanHeader>
        <SegmentedControl<Horizon>
          label={t('horizon')}
          size="sm"
          value={p.days}
          onChange={(v) => set({ days: v })}
          options={HORIZONS.map((n) => ({ value: n, label: t('days', { n }) }))}
        />
      </PlanHeader>
      <FreshnessStamps sources={FORECAST_SOURCES} />
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <Board t={t} f={q.data} days={days} scenario={p.scenario} set={set} />
      )}
    </div>
  )
}

function Board({
  t,
  f,
  days,
  scenario,
  set,
}: {
  t: T
  f: Forecast
  days: number
  scenario: Scenario
  set: (patch: { scenario?: Scenario }) => void
}) {
  const { fmt } = useLocale()
  const navigate = useNavigate()
  const base = useMemo(() => scenarioTotal(f, 'base'), [f])
  const shown = useMemo(() => scenarioTotal(f, scenario), [f, scenario])
  const actions: ActionItem[] = f.warnings.map((w) => ({
    id: `warn-${w.accountId}`,
    urgent: true,
    chip: { label: fmt.date(w.date).slice(0, 5), tone: 'warn' },
    text: t('warn.row', {
      name: w.name,
      date: fmt.date(w.date),
      balance: fmt.money(amount(w.balance)),
      threshold: fmt.money(amount(w.threshold)),
      min: fmt.money(amount(w.min)),
      minOn: fmt.date(w.minOn),
    }),
    action: {
      label: t('acc.thresholds'),
      onPress: () => navigate(configureHref('/plan/forecast', '', 'thresholds')),
    },
  }))
  return (
    <RecordTracker
      testId="forecast-board"
      actions={<ActionStrip title={t('warn.title')} items={actions} testId="forecast-warnings" />}
      kpis={<Kpis t={t} f={f} days={days} points={shown} scenario={scenario} />}
      list={
        <>
          <ChartCard
            t={t}
            known={countedAccounts(f) > 0}
            points={shown}
            movements={movementTotal(f, scenario)}
            moving={movingItems(f, scenario).length > 0}
            compare={scenario === 'base' ? undefined : base}
            scenario={scenario}
            onScenario={(v) => set({ scenario: v })}
          />
          <Items t={t} f={f} scenario={scenario} onOpen={(to) => navigate(to)} />
          <Accounts t={t} f={f} />
          <Yearly t={t} f={f} />
        </>
      }
    />
  )
}

// Сейчас · Минимум · Через N дней · Откладывать в месяц: the figures of the shown scenario.
function Kpis({
  t,
  f,
  days,
  points,
  scenario,
}: {
  t: T
  f: Forecast
  days: number
  points: SeriesPoint[]
  scenario: Scenario
}) {
  const { fmt } = useLocale()
  // Without an account balance the total is only the movements from zero: no figure to show.
  const known = countedAccounts(f) > 0
  const now = known ? nowTotal(f) : undefined
  const last = known ? points.at(-1) : undefined
  const min = known ? lowPoint(points) : undefined
  const excluded = unreliableNames(f)
  const noBalance = noBalanceNames(f)
  const unknown = known ? {} : { sub: t('kpi.unknown') }
  // Expected today or overdue, not booked yet: not in «Сейчас», the line has it from today on.
  const due = dueToday(f, scenario)
  const dueAs = known ? dueKind(due) : null
  const items: Kpi[] = [
    {
      id: 'now',
      label: t('kpi.now'),
      value: now !== undefined ? <Amount value={now.toFixed(2)} tone="none" /> : '—',
      ...unknown,
      ...(dueAs
        ? {
            sub: t(`kpi.due.${dueAs}`, {
              out: fmt.money(due.out.toFixed(2)),
              in: fmt.money(due.in.toFixed(2)),
            }),
          }
        : {}),
    },
    {
      id: 'min',
      label: t('kpi.min'),
      value: min ? <Amount value={min.value.toFixed(2)} tone="none" /> : '—',
      ...(min ? { sub: t('kpi.minOn', { date: fmt.date(min.date) }) } : unknown),
      ...(min && min.value < 0 ? { tone: 'danger' as const } : {}),
    },
    {
      id: 'end',
      label: t('kpi.end', { n: days }),
      value: last ? <Amount value={last.value.toFixed(2)} tone="none" /> : '—',
      sub: t('kpi.flow', {
        in: fmt.money(amount(f.in)),
        out: typographicMinus(fmt.money(amount(f.out))),
      }),
    },
    {
      id: 'yearly',
      label: t('kpi.yearly'),
      value: <Amount value={amount(f.yearly?.monthly)} tone="none" />,
      sub: t('kpi.yearlySub'),
    },
  ]
  return (
    <div className={s.kpiBlock} data-testid="forecast-kpis-block">
      <div data-testid="forecast-kpis">
        <KpiStrip label={t('kpi.label', { n: days })} items={items} />
      </div>
      {excluded.length > 0 && (
        <p className={s.muted} data-testid="forecast-excluded">
          {t('excluded', { names: excluded.join(', ') })}
        </p>
      )}
      {noBalance.length > 0 && (
        <p className={s.muted} data-testid="forecast-no-balance">
          {t('noBalance', { names: noBalance.join(', ') })}
        </p>
      )}
    </div>
  )
}

// The balance over the horizon: the chart (its code loads lazily), the scenario switch above it
// and the same points as a table under it, by week. Without an account balance the total is a
// flat zero line: a note says when the chart comes instead, and while the accounts in scope expect
// movements the table stays, as the change from today rather than a balance.
function ChartCard({
  t,
  known,
  points,
  movements,
  moving,
  compare,
  scenario,
  onScenario,
}: {
  t: T
  known: boolean
  points: SeriesPoint[]
  movements: SeriesPoint[]
  moving: boolean
  compare: SeriesPoint[] | undefined
  scenario: Scenario
  onScenario: (s: Scenario) => void
}) {
  const { fmt } = useLocale()
  const id = useId()
  const weekly = (known ? points : movements).filter(
    (_, i, all) => i % 7 === 0 || i === all.length - 1,
  )
  return (
    <section className={s.card} aria-labelledby={id} data-testid="forecast-chart-card">
      <header className={s.cardHead}>
        <h2 id={id} className={s.h}>
          {t('page.label')}
        </h2>
        <SegmentedControl<Scenario>
          label={t('scenario.label')}
          size="sm"
          value={scenario}
          onChange={onScenario}
          options={SCENARIOS.map((x) => ({ value: x, label: t(`scenario.${x}`) }))}
        />
      </header>
      {scenario !== 'base' && (
        <p className={s.muted} data-testid="forecast-scenario-hint">
          {t(`scenario.hint.${scenario}`)}
        </p>
      )}
      {known ? (
        <Suspense fallback={<div className={s.chartSpace} />}>
          <LineChart
            testId="forecast-chart"
            label={t('chart.label')}
            points={points}
            compare={compare}
            compareLabel={t('chart.compare')}
            formatValue={(v) => fmt.money(v.toFixed(2))}
            formatTick={(v) => wholeEuros(fmt.money(v.toFixed(2)))}
            formatDate={(d) => fmt.date(d)}
          />
        </Suspense>
      ) : (
        <p className={s.muted} data-testid="forecast-chart-unknown">
          {t('chart.unknown')}
        </p>
      )}
      {(known || moving) && (
        <details className={s.details}>
          <summary>{t('chart.table')}</summary>
          <table className={s.table} data-testid="forecast-chart-table">
            <thead>
              <tr>
                <th scope="col">{t('chart.col.date')}</th>
                <th scope="col" className={s.r}>
                  {t(known ? 'chart.col.balance' : 'chart.col.change')}
                </th>
              </tr>
            </thead>
            <tbody>
              {weekly.map((x) => (
                <tr key={x.date}>
                  <td>{fmt.date(x.date)}</td>
                  <td className={s.r}>
                    {known ? (
                      <Amount value={x.value.toFixed(2)} tone="none" />
                    ) : (
                      <Amount value={x.value.toFixed(2)} sign="always" />
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </details>
      )}
    </section>
  )
}

// What is expected, by month: each movement with its kind, account and chips; one that is not in
// the shown scenario is dimmed. A row opens its record (the subscription, the invoice's mail).
function Items({
  t,
  f,
  scenario,
  onOpen,
}: {
  t: T
  f: Forecast
  scenario: Scenario
  onOpen: (to: string) => void
}) {
  const { fmt } = useLocale()
  const { scope } = useScope()
  const names = new Map(f.accounts.map((a) => [a.id, accountLabel(a)]))
  const byKey = new Map(f.items.map((it) => [itemKey(it), it]))
  const sum = (sign: 1 | -1) =>
    f.items
      .filter((it) => Math.sign(Number(amount(it.amount))) === sign)
      .reduce((n, it) => n + Number(amount(it.amount)), 0)
  return (
    <RecordList<ForecastItem>
      label={t('items.label')}
      testId="forecast-items"
      rowTestId="forecast-item"
      rows={f.items}
      rowKey={itemKey}
      rowName={(it) => it.label}
      titleLabel={t('items.col.what')}
      title={(it) => (
        <span className={s.title}>
          {it.label}
          {it.overdue && <Chip tone="warn">{t('chip.overdue')}</Chip>}
          {it.amountUnknown ? (
            <Chip>{t('chip.unknown')}</Chip>
          ) : (
            it.estimated && <Chip>{t('chip.estimated')}</Chip>
          )}
          {!it.isShared && <Chip tone="private">{t('chip.private')}</Chip>}
          {!inScenario(it, scenario) && <Chip tone="outline">{t('items.dropped')}</Chip>}
        </span>
      )}
      sub={(it) =>
        `${t(`kind.${kindName[it.kind]}`)} · ${
          it.accountId ? (names.get(it.accountId) ?? '') : t('items.noAccount')
        }`
      }
      groupBy={{ date: (it) => it.date, unit: 'month' }}
      columns={[
        {
          id: 'date',
          label: t('items.col.date'),
          width: 'sm',
          render: (it) => (
            <time className={s.mono} dateTime={it.date} title={fmt.date(it.date)}>
              {dayMonth(fmt.date(it.date))}
            </time>
          ),
        },
        {
          id: 'amount',
          label: t('items.col.amount'),
          align: 'end',
          width: 'md',
          render: (it) => <Amount value={amount(it.amount)} sign="always" />,
        },
      ]}
      tone={(it) => (inScenario(it, scenario) ? undefined : 'dim')}
      onOpen={(key) => {
        const it = byKey.get(key)
        const ref = it ? itemRef(it) : null
        if (ref) onOpen(links.record(ref.kind, ref.id, { scope }))
      }}
      {...(f.items.length === 0
        ? { status: <EmptyState title={t('items.title')} message={t('items.empty')} inline /> }
        : {})}
      foot={t('items.foot', {
        in: fmt.money(sum(1).toFixed(2)),
        out: fmt.money(sum(-1).toFixed(2)),
      })}
    />
  )
}

// The accounts in scope: today, at the horizon's end and their low; an account whose feed the
// projection cannot trust says so instead. «Пороги остатка» opens the thresholds in «⚙ Настроить».
function Accounts({ t, f }: { t: T; f: Forecast }) {
  const { fmt } = useLocale()
  const here = useLocation()
  const id = useId()
  return (
    <section className={s.card} aria-labelledby={id}>
      <header className={s.cardHead}>
        <h2 id={id} className={s.h}>
          {t('acc.title')}
        </h2>
        <ButtonLink
          variant="link"
          size="sm"
          href={configureHref(here.pathname, here.search, 'thresholds')}
          data-testid="forecast-thresholds-link"
        >
          {t('acc.thresholds')}
        </ButtonLink>
      </header>
      <ul className={s.accounts} data-testid="forecast-accounts">
        {f.accounts.map((a) => (
          <li key={a.id} className={s.account}>
            <span className={s.accName}>
              <span title={accountLabel(a)}>{accountLabel(a)}</span>
              {a.isShared && <Chip tone="info">{t('acc.shared')}</Chip>}
            </span>
            {a.feedHealth !== undefined ? (
              <span className={s.muted} data-testid="forecast-unreliable">
                {t(a.feedHealth === FeedHealth.STALE ? 'acc.stale' : 'acc.drift')}
              </span>
            ) : a.balance === undefined ? (
              <span className={s.muted}>{t('acc.noBalance')}</span>
            ) : (
              <dl className={s.accFigures}>
                <div>
                  <dt>{t('acc.col.now')}</dt>
                  <dd>
                    <Amount
                      value={amount(a.now ?? a.balance)}
                      currency={a.currency || 'EUR'}
                      tone="none"
                    />
                    {/* «Сейчас» as the total's: the bank's balance plus the bookings after it,
                        before today's expected items. Say so when it is not the bank's figure. */}
                    {a.now &&
                      a.balanceAt &&
                      Number(amount(a.now)) !== Number(amount(a.balance)) && (
                        <span className={s.muted} data-testid="forecast-bank-balance">
                          {' '}
                          {t('acc.bank', {
                            amount: fmt.money(amount(a.balance), a.currency || 'EUR'),
                            date: fmt.date(a.balanceAt),
                          })}
                        </span>
                      )}
                  </dd>
                </div>
                <div>
                  <dt>{t('acc.col.min')}</dt>
                  <dd>
                    <Amount value={amount(a.min)} currency={a.currency || 'EUR'} tone="none" />
                    <span className={s.muted}> {fmt.date(a.minOn)}</span>
                  </dd>
                </div>
                <div>
                  <dt>{t('acc.col.end')}</dt>
                  <dd>
                    <Amount value={amount(a.end)} currency={a.currency || 'EUR'} tone="none" />
                  </dd>
                </div>
              </dl>
            )}
          </li>
        ))}
      </ul>
    </section>
  )
}

// The yearly and half-yearly payments: what to set aside each month, and what the next ones need.
function Yearly({ t, f }: { t: T; f: Forecast }) {
  const { fmt } = useLocale()
  const id = useId()
  const y = f.yearly
  return (
    <section className={s.card} aria-labelledby={id} data-testid="forecast-yearly">
      <h2 id={id} className={s.h}>
        {t('yearly.title')}
      </h2>
      {!y || y.items.length === 0 ? (
        <p className={s.muted}>{t('yearly.empty')}</p>
      ) : (
        <>
          <p className={s.text}>{t('yearly.total', { amount: fmt.money(amount(y.monthly)) })}</p>
          {Number(amount(y.needed)) > Number(amount(y.monthly)) && (
            <p className={s.muted}>{t('yearly.needed', { amount: fmt.money(amount(y.needed)) })}</p>
          )}
          <ul className={s.yearly}>
            {y.items.map((x) => (
              <li key={x.subscriptionId} className={s.yearlyRow}>
                <span className={s.title}>
                  {x.name}
                  {!x.isShared && <Chip tone="private">{t('chip.private')}</Chip>}
                </span>
                <span className={s.muted}>
                  {t(`cadence.${cadenceName[x.cadence]}`)}
                  {x.nextCharge ? ` · ${fmt.date(x.nextCharge)}` : ''}
                </span>
                <span className={s.yearlyAmounts}>
                  <Amount value={amount(x.amount)} tone="none" />
                  <span className={s.muted}>
                    {t('yearly.col.monthly')}: {fmt.money(amount(x.monthly))}
                  </span>
                  {/* The next charge comes sooner than a year of set-aside covers. */}
                  {Number(amount(x.needed)) > Number(amount(x.monthly)) && (
                    <span className={s.muted} data-testid="forecast-yearly-needed">
                      {t('yearly.col.needed')}: {fmt.money(amount(x.needed))}
                    </span>
                  )}
                </span>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  )
}
