import { useQuery } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Navigate, useLocation, useNavigate, useParams, useSearchParams } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { useScope } from '../../app/scope.tsx'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { PlanHeader } from '../../components/plan/PlanHeader.tsx'
import { useT } from '../../i18n/I18nProvider.tsx'
import { PeriodPicker } from '../../ui/PeriodPicker.tsx'
import { TabBar } from '../../ui/TabBar.tsx'
import { DividendsView } from './DividendsView.tsx'
import { EventsView } from './EventsView.tsx'
import { ImportView } from './ImportView.tsx'
import { IncomeView } from './IncomeView.tsx'
import { messages } from './i18n.ts'
import s from './invest.module.css'
import { Kpis } from './Kpis.tsx'
import { INVEST_PLAN_KINDS } from './kinds.ts'
import { PositionsView } from './PositionsView.tsx'
import { InvestService } from './queries.ts'
import { SourcesCard, TaxNotesCard } from './SideCards.tsx'
import { UpcomingVestsCard } from './UpcomingVests.tsx'
import './invest.css'

// The tabs of «Инвестиции» (PLAN §3 stage 5: a TabBar instead of the .seg), each its own address so
// Back works: Портфель · Операции · Дивиденды · Налоги и Vorabpauschale · Импорт.
export const VIEWS = ['positions', 'events', 'dividends', 'taxes', 'import'] as const
export type View = (typeof VIEWS)[number]
const BASE = '/plan/invest'
const YEAR_PARAM = 'year'

// The old ?view= values: «Доходы и налоги» is «Налоги», «По годам» lives under «Дивиденды».
const LEGACY: Readonly<Record<string, View>> = {
  positions: 'positions',
  events: 'events',
  income: 'taxes',
  years: 'dividends',
  import: 'import',
}

function viewOf(v: string | undefined): View | null {
  if (v === undefined) return 'positions'
  return (VIEWS as readonly string[]).includes(v) ? (v as View) : null
}

// «План и капитал → Инвестиции» on lifeholder.invest.v1: the hub's head with the year, the tabs,
// the year's figures (value, dividends, realized result, Sparer-Pauschbetrag), the tab's view, and
// beside it the sources (IBKR Flex, the Trade Republic file), the upcoming vests and the tax notes.
// The year (?year=) drives the figures, the operations, the dividends and the taxes alike.
export function InvestPage() {
  const t = useT(messages)
  const { scope } = useScope()
  const { view: param } = useParams()
  const [params, setParams] = useSearchParams()
  const location = useLocation()
  const navigate = useNavigate()
  const view = viewOf(param)
  const thisYear = new Date().getFullYear()
  const yearParam = Number(params.get(YEAR_PARAM))
  const year =
    Number.isInteger(yearParam) && yearParam >= 2000 && yearParam <= thisYear ? yearParam : thisYear
  const legacy = params.get('view')

  // ?view=events (an old link, a broker_event record link) lands on its tab's address.
  useEffect(() => {
    if (legacy === null) return
    const p = new URLSearchParams(params)
    p.delete('view')
    const to = LEGACY[legacy] ?? 'positions'
    const q = p.toString()
    navigate(`${BASE}${to === 'positions' ? '' : `/${to}`}${q ? `?${q}` : ''}`, { replace: true })
  }, [legacy, params, navigate])

  const summary = useQuery(InvestService.method.getInvestSummary, {
    scope: listScope[scope],
    year,
  })
  // The years with data bound the picker; the same query feeds «По годам».
  const years = useQuery(InvestService.method.getInvestYears, { scope: listScope[scope] })
  const firstYear = years.data?.items.at(-1)?.year ?? thisYear

  if (view === null) return <Navigate to={BASE} replace />

  const search = location.search
  const tab = (v: View) => ({
    to: { pathname: v === 'positions' ? BASE : `${BASE}/${v}`, search },
    label: t(`tab.${v}`),
    testId: `invest-view-${v}`,
    end: true,
  })

  return (
    <div className={s.page} data-testid="invest-page">
      <PlanHeader>
        <PeriodPicker
          label={t('year.label')}
          value={{ kind: 'year', year }}
          granularity="year"
          presets={['thisYear', 'lastYear']}
          minYear={Math.min(firstYear, year)}
          testId="invest-year"
          onChange={(v) => {
            if (v.kind !== 'year') return
            setParams((prev) => {
              const p = new URLSearchParams(prev)
              if (v.year === thisYear) p.delete(YEAR_PARAM)
              else p.set(YEAR_PARAM, String(v.year))
              return p
            })
          }}
        />
      </PlanHeader>
      <TabBar label={t('view.label')} items={VIEWS.map(tab)} testId="invest-views" />
      <Kpis summary={summary} />
      <HubProposals kinds={INVEST_PLAN_KINDS} testId="invest-proposals" />
      <div className={s.layout}>
        <div className={s.main}>
          {view === 'positions' && <PositionsView year={year} />}
          {view === 'events' && <EventsView year={year} />}
          {view === 'dividends' && (
            <DividendsView
              year={year}
              years={years}
              onOpenYear={(y) =>
                navigate({
                  pathname: `${BASE}/taxes`,
                  search: (() => {
                    const p = new URLSearchParams(params)
                    if (y === thisYear) p.delete(YEAR_PARAM)
                    else p.set(YEAR_PARAM, String(y))
                    const q = p.toString()
                    return q ? `?${q}` : ''
                  })(),
                })
              }
              onOpenEvent={(id) => {
                const p = new URLSearchParams(params)
                p.set('event', id)
                navigate({ pathname: `${BASE}/events`, search: `?${p}` })
              }}
            />
          )}
          {view === 'taxes' && <IncomeView year={year} />}
          {view === 'import' && <ImportView />}
        </div>
        <aside className={s.aside}>
          <SourcesCard onImport={() => navigate({ pathname: `${BASE}/import`, search })} />
          <UpcomingVestsCard />
          <TaxNotesCard summary={summary.data} />
        </aside>
      </div>
    </div>
  )
}
