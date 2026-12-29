import { useQuery } from '@connectrpc/connect-query'
import { lazy, Suspense, useId } from 'react'
import { scopeSearch, useScope } from '../../app/scope.tsx'
import { ListScope } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { ForecastService } from '../../gen/lifeholder/forecast/v1/forecast_pb.ts'
import { ItemKind, NetWorthService, View } from '../../gen/lifeholder/networth/v1/networth_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { countedAccounts, dueKind, dueToday, nowTotal } from '../money/forecast/queries.ts'
import type { T } from './BudgetPage.tsx'
import s from './budget.module.css'
import { amt, num } from './queries.ts'

// The chart code loads with the aside, after the page.
const Sparkline = lazy(() =>
  import('../../ui/kit/Sparkline.tsx').then((m) => ({ default: m.Sparkline })),
)

const DAYS = 60

// Beside the budget (money/budget.html, the right column): the balance on the accounts over the
// next 60 days with its low, and the household's net worth with its largest items; each links to
// its tab.
export function Aside({ t }: { t: T }) {
  return (
    <div className={s.aside}>
      <ForecastCard t={t} />
      <CapitalCard t={t} />
    </div>
  )
}

function ForecastCard({ t }: { t: T }) {
  const { fmt } = useLocale()
  const id = useId()
  const { scope } = useScope()
  const q = useQuery(ForecastService.method.getForecast, { scope: ListScope.ALL, days: DAYS })
  // As «Прогноз» shows it: no figures while no account has a balance (the total is then only the
  // movements from zero), and «Сейчас» the accounts' balances, before today's expected items (said
  // apart: the line has them from today on).
  const known = q.data ? countedAccounts(q.data) > 0 : false
  const points = known
    ? (q.data?.total ?? []).map((p) => ({ date: p.date, value: num(p.balance) }))
    : []
  const now = known && q.data ? nowTotal(q.data) : undefined
  const first = points[0] && now !== undefined ? { ...points[0], value: now } : undefined
  const due = q.data ? dueToday(q.data) : { in: 0, out: 0 }
  const dueAs = known ? dueKind(due) : null
  const last = points.at(-1)
  let low = 0
  points.forEach((p, i) => {
    if (p.value < (points[low]?.value ?? 0)) low = i
  })
  const min = points[low]
  return (
    <section className={s.card} aria-labelledby={id} data-testid="budget-aside-forecast">
      <header className={s.cardHead}>
        <h2 id={id} className={s.h}>
          {t('aside.forecast')}
        </h2>
        <span className={s.muted}>{t('aside.forecastSub', { n: DAYS })}</span>
      </header>
      {points.length > 1 && (
        <Suspense fallback={<div className={s.sparkSpace} />}>
          <Sparkline
            points={points}
            label={`${t('aside.forecast')}, ${t('aside.forecastSub', { n: DAYS })}`}
            markIndex={low}
            formatValue={(v) => fmt.money(v.toFixed(2))}
            formatDate={(d) => fmt.date(d)}
            height={96}
          />
        </Suspense>
      )}
      {q.data && !known && <p className={s.muted}>{t('aside.noBalance')}</p>}
      {first && last && min && (
        <dl className={s.three}>
          <div>
            <dt>{t('aside.now')}</dt>
            <dd>
              <Amount value={first.value.toFixed(2)} tone="none" />
            </dd>
          </div>
          <div>
            <dt>{t('aside.min', { date: fmt.date(min.date).slice(0, 5) })}</dt>
            <dd>
              <Amount value={min.value.toFixed(2)} tone="none" />
            </dd>
          </div>
          <div>
            <dt>{t('aside.end', { n: DAYS })}</dt>
            <dd>
              <Amount value={last.value.toFixed(2)} tone="none" />
            </dd>
          </div>
        </dl>
      )}
      {first && dueAs && (
        <p className={s.muted} data-testid="budget-aside-due">
          {t(`aside.due.${dueAs}`, {
            out: fmt.money(due.out.toFixed(2)),
            in: fmt.money(due.in.toFixed(2)),
          })}
        </p>
      )}
      <ButtonLink
        variant="link"
        size="sm"
        href={`/plan/forecast${scopeSearch(scope)}`}
        data-testid="budget-to-forecast"
      >
        {t('aside.toForecast')} →
      </ButtonLink>
    </section>
  )
}

function CapitalCard({ t }: { t: T }) {
  const id = useId()
  const { scope } = useScope()
  const q = useQuery(NetWorthService.method.getNetWorth, { view: View.HOUSEHOLD })
  const top = [...(q.data?.items ?? [])]
    .filter((x) => x.kind !== ItemKind.LIABILITY && num(x.value) > 0)
    .sort((a, b) => num(b.value) - num(a.value))
    .slice(0, 3)
  return (
    <section className={s.card} aria-labelledby={id} data-testid="budget-aside-capital">
      <header className={s.cardHead}>
        <h2 id={id} className={s.h}>
          {t('aside.capital')}
        </h2>
        {q.data?.totals && <Amount value={amt(q.data.totals.net)} tone="none" />}
      </header>
      {top.length > 0 && (
        <ul className={s.capList}>
          {top.map((x) => (
            <li key={`${x.kind}:${x.id}`} className={s.capRow}>
              <span className={s.txName}>
                {x.name}
                {!x.shared && <Chip tone="private">{t('aside.private')}</Chip>}
              </span>
              <Amount value={amt(x.value)} tone="none" />
            </li>
          ))}
        </ul>
      )}
      <ButtonLink
        variant="link"
        size="sm"
        href={`/plan/networth${scopeSearch(scope)}`}
        data-testid="budget-to-capital"
      >
        {t('aside.toCapital')} →
      </ButtonLink>
    </section>
  )
}
