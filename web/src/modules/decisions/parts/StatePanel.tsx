import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery as useRpcQuery } from '@connectrpc/connect-query'
import { lazy, Suspense } from 'react'
import { listScope } from '../../../api/listScope.ts'
import { links } from '../../../app/links.ts'
import { useScope } from '../../../app/scope.tsx'
import { HomeService } from '../../../components/decisions/queries.ts'
import { DocumentService, Sort } from '../../../gen/lifeholder/documents/v1/documents_pb.ts'
import type { Kpi as BriefKpi, Forecast } from '../../../gen/lifeholder/home/v1/home_pb.ts'
import { BriefPart, KpiKey } from '../../../gen/lifeholder/home/v1/home_pb.ts'
import { intlLocale } from '../../../i18n/format.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { ButtonLink } from '../../../ui/kit/Button.tsx'
import { Card } from '../../../ui/kit/Card.tsx'
import { type Kpi, KpiStrip } from '../../../ui/kit/KpiStrip.tsx'
import { Skeleton } from '../../../ui/kit/QueryState.tsx'
import { dueKind } from '../../money/forecast/queries.ts'
import { PinnedViews } from '../../money/ops/PinnedViews.tsx'
import { messages as sourceMessages } from '../../syshealth/i18n.ts'
import { messages } from '../i18n.ts'
import s from './StatePanel.module.css'

// Recharts (fe-charts) loads only with the chart, after the queue.
const Sparkline = lazy(() =>
  import('../../../ui/kit/Sparkline.tsx').then((m) => ({ default: m.Sparkline })),
)

// New documents looked at for the line «Новых документов за сутки».
const DOC_LIMIT = 20

// «Состояние» beside the queue (shell/shell-home.html): the month's figures, the balance forecast
// as a sparkline with today and its low, the sources line (the overview «Источники» reads, counted
// the same way: ok of all, failing and stale named) and the views pinned to Home. It reads
// HomeService.GetBrief in the page's scope, one part per request: the month's totals and the
// sources come at once, the net worth and the forecast (seconds on a large household) each when
// they are ready. A figure the server could not read is left out.
export function StatePanel() {
  const t = useT(messages)
  const ts = useT(sourceMessages)
  const { fmt, locale } = useLocale()
  const { scope } = useScope()
  // The source's name as «Источники» names it (the same overview feeds both lines).
  const sourceLabel = (key: string) => {
    const k = `source.${key}`
    return k in sourceMessages.ru ? ts(k as keyof typeof sourceMessages.ru) : key
  }
  const part = (p: BriefPart) => ({ scope: listScope[scope], parts: [p] })
  const money = useRpcQuery(HomeService.method.getBrief, part(BriefPart.MONEY))
  const forecast = useRpcQuery(HomeService.method.getBrief, part(BriefPart.FORECAST))
  const worth = useRpcQuery(HomeService.method.getBrief, part(BriefPart.NET_WORTH))
  const sources = useRpcQuery(HomeService.method.getBrief, part(BriefPart.SOURCES)).data?.sources
  const f = forecast.data?.forecast
  const month = new Intl.DateTimeFormat(intlLocale(locale), {
    month: 'long',
  }).format(new Date())
  // Each part's own figures, in the strip's order: spending and income, free until the month's
  // end, net worth.
  const own = (q: typeof money, keys: readonly KpiKey[]) =>
    (q.data?.kpis ?? []).filter((k) => keys.includes(k.key))
  const kpis: Kpi[] = [
    ...own(money, [KpiKey.SPENDING, KpiKey.INCOME]),
    ...own(forecast, [KpiKey.FREE_UNTIL_MONTH_END]),
    ...own(worth, [KpiKey.NET_WORTH]),
  ].flatMap((k) => kpiOf(k, t, fmt, f))
  const pending = [money, forecast, worth].filter((q) => q.isPending).length
  return (
    <section className={s.panel} aria-label={t('state.title', { month })}>
      <h2 className={s.heading}>{t('state.title', { month })}</h2>
      {kpis.length > 0 && (
        <div className={s.card}>
          <KpiStrip items={kpis} label={t('state.title', { month })} columns={2} />
        </div>
      )}
      {pending > 0 && <Skeleton rows={kpis.length > 0 ? 1 : 3} />}
      {f && f.points.length > 1 && <ForecastCard f={f} />}
      {sources && sources.total > 0 && (
        <p className={s.sources} data-testid="home-sources">
          <span className={s.dot} data-ok={sources.issues.length === 0 ? '' : undefined} />
          <span className={s.grow}>
            {t('sources.line', { ok: sources.ok, total: sources.total })}
            {sources.issues.slice(0, 2).map((i) => (
              <span key={i.source}>
                {' · '}
                {t('sources.issue', {
                  source: sourceLabel(i.source),
                  status: i.status === 'failing' ? t('sources.failing') : t('sources.stale'),
                })}
              </span>
            ))}
          </span>
          {sources.issues.length > 0 && (
            <ButtonLink size="sm" variant="ghost" href={links.hub('system', { tab: 'sources' })}>
              {t('sources.open')}
            </ButtonLink>
          )}
        </p>
      )}
      <NewDocuments />
      <PinnedViews />
    </section>
  )
}

function kpiOf(
  k: BriefKpi,
  t: ReturnType<typeof useT<keyof (typeof messages)['ru']>>,
  fmt: ReturnType<typeof useLocale>['fmt'],
  forecast: Forecast | undefined,
): Kpi[] {
  const v = k.value
  if (!v) return []
  const prev = k.previous ? fmt.money(k.previous.amount, k.previous.currency) : undefined
  switch (k.key) {
    case KpiKey.SPENDING:
      return [
        {
          id: 'spending',
          label: t('kpi.spending'),
          value: <Amount value={v.amount} currency={v.currency} size="lg" tone="none" />,
          ...(prev ? { sub: t('kpi.spendingSub', { prev }) } : {}),
        },
      ]
    case KpiKey.INCOME:
      return [
        {
          id: 'income',
          label: t('kpi.income'),
          value: <Amount value={v.amount} currency={v.currency} size="lg" sign="always" />,
        },
      ]
    case KpiKey.FREE_UNTIL_MONTH_END: {
      const end = forecast?.points.findLast(
        (p) => p.date.slice(0, 7) === forecast.now?.date.slice(0, 7),
      )
      return [
        {
          id: 'free',
          label: t('kpi.free', { date: end ? fmt.date(`${end.date}T12:00:00`).slice(0, 5) : '' }),
          value: <Amount value={v.amount} currency={v.currency} size="lg" tone="none" />,
          sub: t('kpi.freeSub'),
          ...(v.amount.startsWith('-') ? { tone: 'danger' as const } : {}),
        },
      ]
    }
    case KpiKey.NET_WORTH:
      return [
        {
          id: 'worth',
          label: t('kpi.worth'),
          value: <Amount value={v.amount} currency={v.currency} size="lg" tone="none" />,
          // Accounts without a balance are left out of the figure: say so, it is not the whole.
          ...(k.count > 0
            ? { sub: t('kpi.worthExcluded', { n: k.count }) }
            : prev
              ? { sub: t('kpi.worthSub', { prev }) }
              : {}),
        },
      ]
  }
  return []
}

function ForecastCard({ f }: { f: Forecast }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const points = f.points.map((p) => ({ date: p.date, value: Number(p.balance?.amount ?? 0) }))
  const low = f.points.findIndex((p) => p.date === f.low?.date)
  const money = (p: Forecast['now']) =>
    p?.balance ? fmt.money(p.balance.amount, p.balance.currency) : '—'
  const day = (d: string | undefined) => (d ? fmt.date(`${d}T12:00:00`).slice(0, 5) : '')
  // «Сейчас» is the accounts' balances; what is expected today and not booked yet is said apart
  // (the line has it from today on).
  const due = { in: Number(f.dueIn?.amount ?? 0), out: -Number(f.dueOut?.amount ?? 0) }
  const dueAs = dueKind(due)
  return (
    <Card
      title={t('forecast.title')}
      level={3}
      actions={<span className={s.muted}>{t('forecast.days', { n: f.days })}</span>}
    >
      <Suspense fallback={<Skeleton rows={2} />}>
        <Sparkline
          points={points}
          label={t('forecast.label', {
            now: money(f.now),
            low: money(f.low),
            lowDate: day(f.low?.date),
            n: f.days,
            end: money(f.end),
          })}
          nowIndex={0}
          {...(low >= 0 ? { markIndex: low } : {})}
          formatValue={(v) => fmt.money(v, 'EUR')}
          formatDate={(d) => fmt.date(`${d}T12:00:00`)}
        />
      </Suspense>
      <dl className={s.points}>
        <div>
          <dt>{t('forecast.now')}</dt>
          <dd>{money(f.now)}</dd>
        </div>
        <div>
          <dt>{t('forecast.low', { date: day(f.low?.date) })}</dt>
          <dd>{money(f.low)}</dd>
        </div>
        <div>
          <dt>{t('forecast.end', { n: f.days })}</dt>
          <dd>{money(f.end)}</dd>
        </div>
      </dl>
      {dueAs && (
        <p className={s.muted} data-testid="home-forecast-due">
          {t(`forecast.due.${dueAs}`, {
            out: fmt.money(due.out.toFixed(2), 'EUR'),
            in: fmt.money(due.in.toFixed(2), 'EUR'),
          })}
        </p>
      )}
      {f.excludedAccounts > 0 && (
        <p className={s.muted}>{t('forecast.excluded', { n: f.excludedAccounts })}</p>
      )}
      {f.unreliableAccounts.length > 0 && (
        <p className={s.muted} data-testid="home-forecast-unreliable">
          {t('forecast.unreliable', { names: f.unreliableAccounts.join(', ') })}
        </p>
      )}
    </Card>
  )
}

// The documents added since yesterday (the old «Сегодня» card), as one line.
function NewDocuments() {
  const t = useT(messages)
  const q = useRpcQuery(DocumentService.method.listDocuments, {
    scope: listScope.all,
    sort: Sort.ADDED,
    pageSize: DOC_LIMIT,
  })
  const now = new Date()
  const since = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1)
  const n = (q.data?.items ?? []).filter(
    (d) => d.createdAt && timestampDate(d.createdAt) >= since,
  ).length
  if (n === 0) return null
  return (
    <p className={s.sources}>
      <span className={s.grow}>{t('docs.new', { n })}</span>
      <ButtonLink size="sm" variant="ghost" href={links.hub('papers', { tab: 'documents' })}>
        {t('docs.open')}
      </ButtonLink>
    </p>
  )
}
