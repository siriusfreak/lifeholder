import { skipToken, useQuery } from '@connectrpc/connect-query'
import { useEffect, useMemo, useState } from 'react'
import { useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { PlanHeader } from '../../components/plan/PlanHeader.tsx'
import type {
  Envelope,
  GetBudgetOverviewResponse,
} from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { PeriodPicker } from '../../ui/PeriodPicker.tsx'
import { monthIndex } from '../../ui/period.ts'
import { BUDGET_SOURCES, FreshnessStamps } from '../syshealth/FreshnessStamps.tsx'
import { AllowanceSection } from './Allowance.tsx'
import { Aside } from './Aside.tsx'
import s from './budget.module.css'
import { EnvelopeDrawer } from './EnvelopeDrawer.tsx'
import { Envelopes } from './Envelopes.tsx'
import { EnvelopeForm } from './forms.tsx'
import { messages } from './i18n.ts'
import { BUDGET_PLAN_KINDS } from './kinds.ts'
import { PotDrawer, Pots } from './Pots.tsx'
import {
  anchorOf,
  BudgetService,
  num,
  periodMonth,
  probeDate,
  scopedOverview,
  useCategories,
} from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>

const MONTH = /^(\d{4})-(\d{2})$/

// The period (?period=YYYY-MM, the month it nominally starts in; absent: today's), the envelope
// or pot open in its drawer (?env=, ?pot=) and the new-envelope form (?add=1).
const schema = {
  period: param.string({ max: 7 }),
  env: param.string({ max: 64 }),
  pot: param.string({ max: 64 }),
  add: param.flag(),
}

// «План и капитал → Бюджет» (money/budget.html, PLAN §3 stage 5) on lifeholder.budget.v1: the period
// picked with its anchor (a period from the pay day is named by the month it starts in), the
// period's figures, the envelopes per category with their progress and what is left (each opens a
// drawer with its bookings), the allowance and the saving pots; the forecast and the net worth
// beside them. The period's setup is in the hub's «⚙ Настроить», every edit in a FormDrawer.
export function BudgetPage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const cats = useCategories()
  const today = useQuery(BudgetService.method.getBudgetOverview, {})
  const anchor = anchorOf(today.data?.settings)
  const m = MONTH.exec(p.period)
  const current = today.data ? periodMonth(today.data.period?.start ?? '', anchor) : undefined
  // A period typed into the URL keeps to what the picker offers: a month (not «garbage»), at most
  // one period ahead (a plan for 2030 summed years of rollover).
  const bad =
    p.period !== '' &&
    current !== undefined &&
    (!m ||
      Number(m[2]) < 1 ||
      Number(m[2]) > 12 ||
      monthIndex(Number(m[1]), Number(m[2])) > monthIndex(current.year, current.month) + 1)
  useEffect(() => {
    if (bad) set({ period: '' }, { replace: true })
  }, [bad, set])
  const shown = m && !bad ? { year: Number(m[1]), month: Number(m[2]) } : current
  const date = m && today.data && !bad ? probeDate(Number(m[1]), Number(m[2]), anchor) : undefined
  const other = useQuery(
    BudgetService.method.getBudgetOverview,
    date !== undefined ? { date } : skipToken,
  )
  const q = date !== undefined ? other : today
  const [editing, setEditing] = useState<Envelope | null>(null)
  const period = q.data?.period
  const { scope } = useScope()
  const view = useMemo(() => (q.data ? scopedOverview(q.data, scope) : undefined), [q.data, scope])

  return (
    <div className={s.page} data-testid="budget-page">
      <PlanHeader>
        {shown && (
          <PeriodPicker
            label={t('period.label')}
            value={{ kind: 'month', ...shown }}
            presets={[]}
            anchorDay={anchor}
            future={1}
            {...(current ? { current } : {})}
            {...(period && !bad ? { range: { from: period.start, to: period.lastDay } } : {})}
            onChange={(v) => {
              if (v.kind !== 'month') return
              const same = current && v.year === current.year && v.month === current.month
              set({ period: same ? '' : `${v.year}-${String(v.month).padStart(2, '0')}` })
            }}
            testId="budget-period-picker"
          />
        )}
        <HelpPopover title={t('page.help')} testId="budget-help">
          {t('page.lead')}
        </HelpPopover>
        <Button
          variant="pri"
          icon={<Icon name="plus" size={16} />}
          onPress={() => set({ add: true })}
          data-testid="budget-add"
        >
          {t('env.new')}
        </Button>
      </PlanHeader>
      <FreshnessStamps sources={BUDGET_SOURCES} />
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RecordTracker
          testId="budget-tracker"
          kpis={<Kpis t={t} o={view ?? q.data} />}
          proposals={<HubProposals kinds={BUDGET_PLAN_KINDS} testId="budget-proposals" />}
          list={
            <>
              <Envelopes
                t={t}
                o={view ?? q.data}
                name={cats.name}
                openId={p.env || null}
                onOpen={(id) => set({ env: id, pot: '' })}
                onEdit={setEditing}
              />
              {/* Pocket money is each member's own: not part of «Общие». */}
              {scope !== 'household' && <AllowanceSection t={t} o={view ?? q.data} />}
              <Pots t={t} o={view ?? q.data} onOpen={(id) => set({ pot: id, env: '' })} />
            </>
          }
          aside={<Aside t={t} />}
        />
      )}
      {q.data && (
        <>
          <EnvelopeDrawer
            t={t}
            o={q.data}
            name={cats.name}
            id={p.env || null}
            onMove={(id) => set({ env: id })}
            onClose={() => set({ env: '' })}
            onEdit={setEditing}
          />
          <PotDrawer
            t={t}
            o={q.data}
            id={p.pot || null}
            onMove={(id) => set({ pot: id })}
            onClose={() => set({ pot: '' })}
          />
        </>
      )}
      <EnvelopeForm
        t={t}
        open={p.add || editing !== null}
        envelope={editing ?? undefined}
        categories={cats.expense}
        name={cats.name}
        onClose={() => {
          setEditing(null)
          set({ add: false })
        }}
      />
    </div>
  )
}

// План · Потрачено · Осталось · В копилки: the period's figures (money/budget.html .kpis).
function Kpis({ t, o }: { t: T; o: GetBudgetOverviewResponse }) {
  const { fmt } = useLocale()
  const plan = num(o.totals?.budgeted)
  const spent = num(o.totals?.spent)
  const left = plan - spent
  const pct = plan > 0 ? Math.round((spent / plan) * 100) : 0
  const p = o.period
  const when = !p
    ? undefined
    : p.end <= o.today
      ? t('kpi.leftPast', { date: fmt.date(p.lastDay) })
      : p.start > o.today
        ? t('kpi.leftFuture', { date: fmt.date(p.start) })
        : t('kpi.leftDays', { n: p.daysLeft, date: fmt.date(p.lastDay) })
  const active = o.pots.filter((x) => !x.archived && !x.done)
  const items: Kpi[] = [
    {
      id: 'plan',
      label: t('kpi.plan'),
      value: <Amount value={plan.toFixed(2)} tone="none" />,
      ...(p
        ? { sub: t('period.exact', { from: fmt.date(p.start), to: fmt.date(p.lastDay) }) }
        : {}),
    },
    {
      id: 'spent',
      label: t('kpi.spent'),
      value: <Amount value={spent.toFixed(2)} tone="none" />,
      sub: t('kpi.spentOf', { pct }),
      ...(pct >= 100 ? { tone: 'danger' as const } : pct >= 80 ? { tone: 'warn' as const } : {}),
    },
    {
      id: 'left',
      label: left < 0 ? t('kpi.over') : t('kpi.left'),
      value: <Amount value={Math.abs(left).toFixed(2)} tone="none" />,
      ...(when ? { sub: when } : {}),
      ...(left < 0 ? { tone: 'danger' as const } : {}),
    },
    {
      id: 'pots',
      label: t('kpi.pots'),
      value: <Amount value={o.totals?.monthlyNeed?.amount ?? '0'} tone="none" />,
      sub: t('kpi.potsSub', { n: active.length }),
    },
  ]
  return (
    <div data-testid="budget-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}
