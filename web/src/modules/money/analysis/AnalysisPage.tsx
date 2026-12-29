import './review.css'
import { useQuery } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { Link } from 'react-router'
import { listScope } from '../../../api/listScope.ts'
import { enumName, toRest } from '../../../api/restShape.ts'
import { scopeSearch, useScope } from '../../../app/scope.tsx'
import { param, useUrlState } from '../../../app/useUrlState.ts'
import {
  type FeeKind,
  FeeKindSchema,
  FeeService,
  HintCodeSchema,
} from '../../../gen/lifeholder/fees/v1/fees_pb.ts'
import { FxService } from '../../../gen/lifeholder/fx/v1/fx_pb.ts'
import { PriceService } from '../../../gen/lifeholder/prices/v1/prices_pb.ts'
import {
  GetReviewResponseSchema,
  ReportService,
} from '../../../gen/lifeholder/reports/v1/reports_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { IconButton } from '../../../ui/kit/Button.tsx'
import { Card } from '../../../ui/kit/Card.tsx'
import { KpiStrip } from '../../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { SegmentedControl } from '../../../ui/kit/SegmentedControl.tsx'
import { messages as feeMessages } from '../../fees/i18n.ts'
import { useCats } from '../queries.ts'
import { analysisMessages } from './messages.ts'
import { isFuture, isPeriod, periodKind, shiftPeriod, thisMonth, toggleKind } from './period.ts'
import {
  Changes,
  INTL,
  type Label,
  type Money,
  Months,
  nodeLabel,
  num,
  type Review,
  Spending,
  Subs,
  type T,
  Unusual,
} from './ReviewParts.tsx'
import { reviewMessages } from './reviewMessages.ts'
import { Sankey } from './Sankey.tsx'

const schema = {
  period: param.string({ max: 7 }),
  vs: param.oneOf(['previous', 'last_year'] as const, 'previous'),
  flow: param.oneOf(['scheme', 'table'] as const, 'scheme'),
}

// Деньги → «Анализ» (money/money-analysis.html): the month or year in review on reports.v1 — the
// key figures with the fees, where the money went (the Sankey, or its table; a list of shares on a
// phone), spending by category against the previous period or last year, what changed, unusual
// spending and subscriptions — beside the bank fees (fees.v1), the prices that moved (prices.v1)
// and how fresh the ECB rates are (fx.v1). The period and the comparison live in the URL, so the
// monthly to-do links straight to its month.
export function AnalysisPage() {
  const t = useT(reviewMessages)
  const ta = useT(analysisMessages)
  const { fmt, locale } = useLocale()
  const errorText = useDescribeError()
  const { scope } = useScope()
  const [url, setUrl] = useUrlState(schema)
  const period = isPeriod(url.period) && !isFuture(url.period) ? url.period : thisMonth()
  const setPeriod = (p: string) => setUrl({ period: p })
  const q = useQuery(ReportService.method.getReview, { period, scope: listScope[scope] })
  const fees = useQuery(FeeService.method.getFees, {})
  const cats = useCats()
  const catLabel: Label = useMemo(
    () => (key: string) => {
      if (key === 'uncategorized') return t('cat.uncategorized')
      if (key === 'more') return t('cat.more')
      if (key === 'income.other' && !cats.list.some((c) => c.key === key)) {
        return t('cat.incomeOther')
      }
      return cats.name(key)
    },
    [cats, t],
  )
  // The parts below the flow read the review in the REST shape (Money as the amount string).
  const r = useMemo(
    () =>
      q.data
        ? (toRest(GetReviewResponseSchema, q.data, { emitDefaults: true }) as Review)
        : undefined,
    [q.data],
  )
  const money: Money = (a) => fmt.money(typeof a === 'number' ? a.toFixed(2) : a)
  const kind = periodKind(period)
  const periodLabel =
    kind === 'year'
      ? period
      : capitalize(
          new Intl.DateTimeFormat(INTL[locale], { month: 'long', year: 'numeric' }).format(
            new Date(Number(period.slice(0, 4)), Number(period.slice(5, 7)) - 1, 1),
          ),
        )
  const feesTotal = fees.data?.total?.paid

  return (
    <div className="rv-page" data-testid="analysis-page">
      <p className="rv-lead">{ta('page.sub')}</p>
      <div className="rv-toolbar">
        <SegmentedControl
          label={t('kind.label')}
          size="sm"
          options={[
            { value: 'month', label: t('kind.month') },
            { value: 'year', label: t('kind.year') },
          ]}
          value={kind}
          onChange={(k) => k !== kind && setPeriod(toggleKind(period))}
        />
        <div className="rv-period">
          <IconButton
            label={t('prev')}
            icon={<Icon name="back" size={16} />}
            onPress={() => setPeriod(shiftPeriod(period, -1))}
          />
          <strong data-testid="review-period">{periodLabel}</strong>
          <IconButton
            label={t('next')}
            icon={<Icon name="right" size={16} />}
            isDisabled={isFuture(shiftPeriod(period, 1))}
            onPress={() => setPeriod(shiftPeriod(period, 1))}
          />
        </div>
        <SegmentedControl
          label={ta('compare.label')}
          size="sm"
          options={[
            { value: 'previous', label: ta('compare.previous') },
            ...(kind === 'month'
              ? [{ value: 'last_year' as const, label: ta('compare.lastYear') }]
              : []),
          ]}
          value={kind === 'year' ? 'previous' : url.vs}
          onChange={(vs) => setUrl({ vs }, { replace: true })}
        />
        <FxStatus />
      </div>
      <p className="muted small rv-scope">{t(`scope.${scope}`)}</p>
      <div className="rv-layout">
        <div className="rv-main">
          {q.isPending ? (
            <Skeleton rows={6} label={ta('loading')} />
          ) : q.isError || !r ? (
            <ErrorState
              error={q.error}
              title={t('error', { reason: errorText(q.error) })}
              onRetry={() => void q.refetch()}
            />
          ) : (
            <ReviewBody
              r={r}
              t={t}
              money={money}
              catLabel={catLabel}
              locale={locale}
              against={kind === 'year' ? 'previous' : url.vs}
              flow={url.flow}
              onFlow={(flow) => setUrl({ flow }, { replace: true })}
              fees={feesTotal}
            />
          )}
        </div>
        <aside className="rv-side">
          <FeesCard />
          <PricesCard />
        </aside>
      </div>
    </div>
  )
}

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1)
}

function ReviewBody({
  r,
  t,
  money,
  catLabel,
  locale,
  against,
  flow,
  onFlow,
  fees,
}: {
  r: Review
  t: T
  money: Money
  catLabel: Label
  locale: string
  against: 'previous' | 'last_year'
  flow: 'scheme' | 'table'
  onFlow: (v: 'scheme' | 'table') => void
  fees: { amount: string; currency: string } | undefined
}) {
  const ta = useT(analysisMessages)
  const pct = new Intl.NumberFormat(INTL[locale], { style: 'percent', maximumFractionDigits: 1 })
  const empty =
    num(r.totals.income) === 0 && num(r.totals.spending) === 0 && num(r.totals.invested) === 0
  const nodes = r.sankey.nodes.map((n) => ({
    id: n.id,
    kind: n.kind,
    column: n.column,
    value: num(n.value),
    label: nodeLabel(t, catLabel, n),
  }))
  const links = r.sankey.links.map((l) => ({ ...l, value: num(l.value) }))
  const byId = new Map(nodes.map((n) => [n.id, n.label]))
  const shares = r.payroll.some((p) => num(p.shares) > 0)
  const spendTotal = r.spending.reduce((n, l) => n + num(l.amount), 0)
  const cmp = against === 'previous' ? r.previous : r.last_year
  const delta = (cur: string, field: 'income' | 'spending' | 'saved' | 'invested') => {
    if (!cmp?.covered) return t('kpi.noPrev')
    const d = num(cur) - num(cmp[field])
    return t('kpi.vsPrev', { delta: `${d > 0 ? '+' : ''}${money(d)}` })
  }
  // What went into investments, with its change: the mockup's strip has no column for it, so it
  // rides under «Осталось» whenever there is any, this period or the one compared with.
  const invested =
    num(r.totals.invested) !== 0 || (cmp?.covered && num(cmp.invested) !== 0)
      ? t('kpi.investedSub', {
          amount: money(num(r.totals.invested)),
          delta: delta(r.totals.invested, 'invested'),
        })
      : null
  return (
    <>
      {r.partial && <p className="notice rv-partial">{t('partial')}</p>}
      <KpiStrip
        label={ta('page.label')}
        items={[
          {
            id: 'income',
            label: t('kpi.income'),
            value: <Amount value={r.totals.income} sign="always" size="lg" />,
            sub: delta(r.totals.income, 'income'),
          },
          {
            id: 'spending',
            label: t('kpi.spending'),
            value: <Amount value={r.totals.spending} size="lg" tone="none" />,
            sub: delta(r.totals.spending, 'spending'),
          },
          {
            id: 'saved',
            label: t('kpi.saved'),
            value: <Amount value={r.totals.saved} size="lg" tone="none" />,
            sub: (
              <>
                {r.totals.rate !== undefined
                  ? t('kpi.rate', { rate: pct.format(r.totals.rate / 100) })
                  : delta(r.totals.saved, 'saved')}
                {invested && (
                  <span className="rv-kpi-invested" data-testid="kpi-invested">
                    {invested}
                  </span>
                )}
              </>
            ),
          },
          {
            id: 'fees',
            label: ta('kpi.fees'),
            value: fees ? <Amount value={fees.amount} size="lg" tone="none" /> : '—',
            sub: ta('fees.period'),
          },
        ]}
      />
      {empty ? (
        <p className="muted">{t('empty')}</p>
      ) : (
        <section className="card rv-card" data-testid="review-sankey" aria-labelledby="rv-flow">
          <div className="rv-card-head">
            <h2 className="rv-h" id="rv-flow">
              {t('sankey.title')}
            </h2>
            <span className="rv-flow-view">
              <SegmentedControl
                label={ta('flow.view')}
                size="sm"
                options={[
                  { value: 'scheme', label: ta('flow.scheme') },
                  { value: 'table', label: ta('flow.table') },
                ]}
                value={flow}
                onChange={onFlow}
              />
            </span>
          </div>
          {flow === 'scheme' ? (
            <>
              <div className="rv-flow-scheme">
                <Sankey
                  nodes={nodes}
                  links={links}
                  label={t('sankey.label')}
                  formatValue={(v) => money(v)}
                  formatShare={(v, of) =>
                    t(of === 'gross' ? 'sankey.ofGross' : 'sankey.ofIncome', {
                      share: pct.format(v),
                    })
                  }
                  scrollHint={t('sankey.scrollHint')}
                  testId="sankey"
                />
                <p className="muted small">{t('sankey.note')}</p>
              </div>
              {/* A phone gets the spending as shares instead of the diagram. */}
              <ul className="rv-flow-shares" aria-label={ta('flow.shares')}>
                {r.spending.slice(0, 6).map((l) => (
                  <li key={l.key}>
                    <span className="rv-grow">{catLabel(l.key)}</span>
                    <span className="num">{money(l.amount)}</span>
                    <span
                      className="rv-bar"
                      style={{
                        width: `${spendTotal > 0 ? (num(l.amount) / spendTotal) * 100 : 0}%`,
                      }}
                    />
                  </li>
                ))}
              </ul>
            </>
          ) : (
            <div className="rv-scroll" data-testid="review-flow-table">
              <table className="rv-table">
                <thead>
                  <tr>
                    <th>{t('sankey.from')}</th>
                    <th>{t('sankey.to')}</th>
                    <th className="num">{t('sankey.amount')}</th>
                  </tr>
                </thead>
                <tbody>
                  {links.map((l) => (
                    <tr key={`${l.source}-${l.target}`}>
                      <td>{byId.get(l.source)}</td>
                      <td>{byId.get(l.target)}</td>
                      <td className="num">{money(l.value)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
      <Spending
        r={r}
        t={t}
        money={money}
        catLabel={catLabel}
        against={against}
        labels={{
          title: t('spend.title'),
          share: ta('spend.share'),
          diff: ta('spend.diff'),
          total: ta('spend.total', { n: r.spending.length }),
        }}
      />
      <div className="rv-grid">
        <Changes r={r} t={t} money={money} catLabel={catLabel} />
        <Unusual r={r} t={t} money={money} catLabel={catLabel} locale={locale} />
        <Subs r={r} t={t} money={money} locale={locale} />
        {r.merchants.length > 0 && (
          <section className="card rv-card">
            <h2 className="rv-h">{t('merchants.title')}</h2>
            <ul className="rv-list">
              {r.merchants.map((m) => (
                <li key={m.name}>
                  <span className="rv-grow">{m.name}</span>
                  <span className="muted small">{t('merchants.count', { n: m.count })}</span>
                  <span className="num">{money(m.amount)}</span>
                </li>
              ))}
            </ul>
          </section>
        )}
        {r.income.length > 0 && (
          <section className="card rv-card">
            <h2 className="rv-h">{t('income.title')}</h2>
            <ul className="rv-list">
              {r.income.map((l) => (
                <li key={l.key}>
                  <span className="rv-grow">{catLabel(l.key)}</span>
                  <span className="num">{money(l.amount)}</span>
                </li>
              ))}
            </ul>
            {r.income.some((l) => num(l.amount) < 0) && (
              <p className="muted small" data-testid="review-income-back">
                {t('income.backNote')}
              </p>
            )}
          </section>
        )}
      </div>
      {r.kind === 'year' && <Months r={r} t={t} money={money} locale={locale} />}
      {r.payroll.length > 0 && (
        <section className="card rv-card" data-testid="review-payroll">
          <h2 className="rv-h">{t('payroll.title')}</h2>
          <div className="rv-scroll">
            <table className="rv-table">
              <thead>
                <tr>
                  <th>{t('payroll.who')}</th>
                  <th className="num">{t('payroll.gross')}</th>
                  <th className="num">{t('payroll.taxes')}</th>
                  <th className="num">{t('payroll.social')}</th>
                  <th className="num">{t('payroll.bav')}</th>
                  <th className="num">{t('payroll.net')}</th>
                  {shares && <th className="num">{t('payroll.shares')}</th>}
                </tr>
              </thead>
              <tbody>
                {r.payroll.map((p) => (
                  <tr key={p.is_mine ? 'me' : 'partner'}>
                    <td>{p.is_mine ? t('node.me') : t('node.partner')}</td>
                    <td className="num">{money(p.gross)}</td>
                    <td className="num">{money(p.taxes)}</td>
                    <td className="num">{money(p.social)}</td>
                    <td className="num">{money(p.bav)}</td>
                    <td className="num">{money(p.net)}</td>
                    {shares && <td className="num">{money(p.shares)}</td>}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="muted small">{t('payroll.note')}</p>
          {shares && <p className="muted small">{t('payroll.sharesNote')}</p>}
        </section>
      )}
    </>
  )
}

// «Комиссии банков»: the year's fees by kind and the first saving hint (fees.v1).
function FeesCard() {
  const ta = useT(analysisMessages)
  const tf = useT(feeMessages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const q = useQuery(FeeService.method.getFees, {})
  const total = q.data?.total?.paid
  const kinds = [...(q.data?.categories ?? [])]
    .filter((c) => num(c.paid?.amount) > 0)
    .sort((a, b) => num(b.paid?.amount) - num(a.paid?.amount))
    .slice(0, 4)
  const hint = q.data?.hints.find((h) => !h.dismissed)
  const kindLabel = (k: FeeKind) => tf(`kind.${(enumName(FeeKindSchema, k) || 'other') as 'other'}`)
  return (
    <Card
      title={ta('fees.title')}
      actions={total ? <Amount value={total.amount} currency={total.currency} tone="none" /> : null}
      footer={
        <Link to={{ pathname: '/money/analysis/fees', search: scopeSearch(scope) }}>
          {ta('fees.all')}
        </Link>
      }
    >
      <div data-testid="analysis-fees">
        {q.isPending ? (
          <Skeleton rows={3} />
        ) : kinds.length === 0 ? (
          <p className="muted small">{ta('fees.none')}</p>
        ) : (
          <ul className="rv-list">
            {kinds.map((c) => (
              <li key={c.kind}>
                <span className="rv-grow">{kindLabel(c.kind)}</span>
                <span className="muted small">{ta('fees.count', { n: c.count })}</span>
                <span className="num">
                  <Amount value={c.paid?.amount ?? '0'} tone="none" />
                </span>
              </li>
            ))}
          </ul>
        )}
        {hint && (
          <p className="rv-note" data-testid="analysis-fee-hint">
            {tf(`hint.${(enumName(HintCodeSchema, hint.code) || 'payment') as 'payment'}`, {
              label: hint.accountLabel || '—',
              paid: fmt.money(hint.paid?.amount ?? '0'),
              saving: fmt.money(hint.saving?.amount ?? '0'),
              alt: hint.altLabel,
            })}
          </p>
        )}
      </div>
    </Card>
  )
}

// «Цены»: the products whose price moved most over 12 months (prices.v1).
function PricesCard() {
  const ta = useT(analysisMessages)
  const { scope } = useScope()
  const q = useQuery(PriceService.method.listPriceProducts, { months: 12 })
  const moved = [...(q.data?.items ?? [])]
    .filter((p) => p.periodChangePct !== undefined && Number(p.periodChangePct) !== 0)
    .sort((a, b) => Math.abs(Number(b.periodChangePct)) - Math.abs(Number(a.periodChangePct)))
    .slice(0, 5)
  const inflation = q.data?.summaries?.everyday?.inflationPct
  return (
    <Card
      title={ta('prices.title')}
      count={moved.length}
      actions={
        inflation !== undefined ? (
          <span className="muted small">{ta('prices.inflation', { pct: inflation })}</span>
        ) : null
      }
      footer={
        <Link to={{ pathname: '/money/analysis/prices', search: scopeSearch(scope) }}>
          {ta('prices.all')}
        </Link>
      }
    >
      <div data-testid="analysis-prices">
        {q.isPending ? (
          <Skeleton rows={3} />
        ) : moved.length === 0 ? (
          <p className="muted small">{ta('prices.none')}</p>
        ) : (
          <ul className="rv-list">
            {moved.map((p) => {
              const up = Number(p.periodChangePct) > 0
              return (
                <li key={p.key}>
                  <span className="rv-grow">
                    {p.name}
                    <span className="muted small"> · {p.last?.shop || p.shops[0] || ''}</span>
                  </span>
                  <span className="num muted">
                    {p.firstPrice && <Amount value={p.firstPrice.amount} tone="none" />}
                    {' → '}
                    {p.last?.unitPrice && <Amount value={p.last.unitPrice.amount} tone="none" />}
                  </span>
                  <span className={`num ${up ? 'rv-up' : 'rv-down'}`}>
                    {up ? '+' : ''}
                    {Math.round(Number(p.periodChangePct))}%
                  </span>
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </Card>
  )
}

// «данные на 24.11.»: the day of the latest ECB rates the foreign amounts are converted with.
function FxStatus() {
  const ta = useT(analysisMessages)
  const { fmt } = useLocale()
  const q = useQuery(FxService.method.getFxStatus, {})
  if (!q.data) return null
  const text = !q.data.enabled
    ? ta('fx.off')
    : q.data.latestDay
      ? ta('fx.latest', { date: fmt.date(q.data.latestDay) })
      : ta('fx.none')
  return (
    <span className="rv-fx muted small" title={ta('fx.title')} data-testid="analysis-fx">
      {text}
    </span>
  )
}
