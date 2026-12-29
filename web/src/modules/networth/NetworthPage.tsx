import { useMutation, useQuery } from '@connectrpc/connect-query'
import { lazy, Suspense, useId, useMemo, useState } from 'react'
import { useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { PlanHeader } from '../../components/plan/PlanHeader.tsx'
import type {
  GetNetWorthResponse,
  Item,
  Suggestion,
} from '../../gen/lifeholder/networth/v1/networth_pb.ts'
import { intlLocale } from '../../i18n/format.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { HelpPopover } from '../../ui/HelpPopover.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { typographicMinus } from '../../ui/kit/money.ts'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type ActionItem,
  ActionStrip,
  type RecordGroup,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { FreshnessStamps, NETWORTH_SOURCES } from '../syshealth/FreshnessStamps.tsx'
import { AssetForm, LiabilityForm } from './forms.tsx'
import { ItemDrawer } from './ItemDrawer.tsx'
import { messages } from './i18n.ts'
import s from './networth.module.css'
import {
  amt,
  brokerText,
  CLASS_ORDER,
  className,
  exposureRows,
  ItemKind,
  itemId,
  NetWorthService,
  num,
  View,
  viewOf,
} from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>

// The chart code loads after the page.
const LineChart = lazy(() =>
  import('../money/forecast/LineChart.tsx').then((m) => ({ default: m.LineChart })),
)

// The item open in its drawer (?item=<kind>:<id>) and the forms (?add=asset|liability).
const schema = {
  item: param.string({ max: 80 }),
  add: param.optionalOneOf(['asset', 'liability'] as const),
}

// «План и капитал → Капитал» (PLAN §3 stage 5) on lifeholder.networth.v1, whose view follows the
// shell's Мои / Общие / Все instead of a switcher of its own: what looks like an instalment purchase
// in the bookings, the net worth with its assets, debts and the month's change, its monthly
// history as a chart (a table under it), and the accounts, assets and debts it is made of by class;
// each opens a drawer with its shares, the household opt-in, a debt's schedule or a savings
// account's rate. The people's part and the currencies are beside them.
export function NetworthPage() {
  const t = useT(messages)
  const [p, set] = useUrlState(schema)
  const { scope } = useScope()
  const view = viewOf(scope)
  const q = useQuery(NetWorthService.method.getNetWorth, { view })
  const rebuild = useMutation(NetWorthService.method.rebuildNetWorth)
  const [prefill, setPrefill] = useState<Suggestion | null>(null)

  return (
    <div className={s.page} data-testid="networth-page">
      <PlanHeader>
        <HelpPopover title={t('page.help')} testId="networth-help">
          {t('page.helpText')}
        </HelpPopover>
        <Button
          icon={<Icon name="plus" size={16} />}
          onPress={() => {
            setPrefill(null)
            set({ add: 'liability' })
          }}
          data-testid="networth-add-liability"
        >
          {t('liab.add')}
        </Button>
        <Button
          variant="pri"
          icon={<Icon name="plus" size={16} />}
          onPress={() => set({ add: 'asset' })}
          data-testid="networth-add-asset"
        >
          {t('asset.add')}
        </Button>
      </PlanHeader>
      <FreshnessStamps sources={NETWORTH_SOURCES} />
      {q.isPending ? (
        <Skeleton rows={6} label={t('loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RecordTracker
          testId="networth-tracker"
          actions={
            <Suggestions
              t={t}
              o={q.data}
              onAdd={(x) => {
                setPrefill(x)
                set({ add: 'liability' })
              }}
            />
          }
          kpis={<Kpis t={t} o={q.data} />}
          list={
            <>
              <ChartCard t={t} o={q.data} />
              <Items t={t} o={q.data} openId={p.item || null} onOpen={(id) => set({ item: id })} />
              <div className={s.foot}>
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<Icon name="refresh" size={14} />}
                  isDisabled={rebuild.isPending}
                  onPress={() => rebuild.mutate({})}
                  data-testid="networth-rebuild"
                >
                  {rebuild.isSuccess ? t('rebuild.queued') : t('rebuild')}
                </Button>
              </div>
            </>
          }
          aside={
            <div className={s.aside}>
              {q.data.view === View.HOUSEHOLD && <Members t={t} o={q.data} />}
              <Exposure t={t} o={q.data} />
            </div>
          }
        />
      )}
      {q.data && (
        <ItemDrawer
          t={t}
          o={q.data}
          id={p.item || null}
          onMove={(id) => set({ item: id })}
          onClose={() => set({ item: '' })}
        />
      )}
      <AssetForm t={t} open={p.add === 'asset'} onClose={() => set({ add: undefined })} />
      <LiabilityForm
        t={t}
        open={p.add === 'liability'}
        prefill={prefill}
        onClose={() => {
          setPrefill(null)
          set({ add: undefined })
        }}
      />
    </div>
  )
}

// «Похоже на рассрочку»: payments in the bookings that look like an instalment purchase no debt
// covers yet; each opens the debt's form filled in.
function Suggestions({
  t,
  o,
  onAdd,
}: {
  t: T
  o: GetNetWorthResponse
  onAdd: (s: Suggestion) => void
}) {
  const { fmt } = useLocale()
  const items: ActionItem[] = o.suggestions.map((x) => ({
    id: `sugg-${x.matchText}-${x.accountId}`,
    chip: { label: t('liabKind.installment'), tone: 'info' },
    text: (
      <>
        {t('sugg.text', {
          creditor: x.creditor,
          n: x.paid,
          amount: fmt.money(amt(x.installment)),
          date: fmt.date(x.lastPaid),
        })}
        {x.coveredBy && <span className={s.muted}> · {t('sugg.covered')}</span>}
      </>
    ),
    action: { label: t('sugg.add'), onPress: () => onAdd(x) },
  }))
  return <ActionStrip title={t('sugg.title')} items={items} testId="networth-suggestions" />
}

// Чистый капитал · Активы · Долги · За месяц.
function Kpis({ t, o }: { t: T; o: GetNetWorthResponse }) {
  const { fmt } = useLocale()
  const h = o.history
  const last = h.at(-1)
  const prev = h.length > 1 ? h[h.length - 2] : undefined
  const change = last && prev ? num(last.net) - num(prev.net) : undefined
  const items: Kpi[] = [
    {
      id: 'net',
      label: t('kpi.net'),
      value: <Amount value={amt(o.totals?.net)} tone="none" />,
      sub: t('kpi.asOf', { date: fmt.date(o.asOf) }),
    },
    {
      id: 'assets',
      label: t('kpi.assets'),
      value: <Amount value={amt(o.totals?.assetsTotal)} tone="none" />,
    },
    {
      id: 'liabilities',
      label: t('kpi.liabilities'),
      value: <Amount value={amt(o.totals?.liabilities)} tone="none" />,
    },
    {
      id: 'month',
      label: t('kpi.month'),
      value: change === undefined ? '—' : <Amount value={change.toFixed(2)} sign="always" />,
      sub: prev ? t('kpi.monthSub', { date: fmt.date(prev.asOf) }) : t('kpi.monthNone'),
      ...(change !== undefined && change < 0 ? { tone: 'danger' as const } : {}),
    },
  ]
  return (
    <div className={s.kpiBlock}>
      <div data-testid="networth-kpis">
        <KpiStrip label={t('kpi.label')} items={items} />
      </div>
      {(o.excluded > 0 || o.estimated || o.pending) && (
        <div className={s.notes} data-testid="networth-notes">
          {o.excluded > 0 && (
            <p className={s.muted} data-testid="networth-excluded">
              {o.excludedNames.length > 0
                ? t('kpi.excludedNames', { names: o.excludedNames.join(', ') })
                : t('kpi.excluded', { n: o.excluded })}
            </p>
          )}
          {o.estimated && <p className={s.muted}>{t('kpi.estimated')}</p>}
          {o.pending && <p className={s.muted}>{t('kpi.pending')}</p>}
        </div>
      )}
    </div>
  )
}

// wholeMoney drops the «,00» of an amount already rounded to whole euros («278 589,00 €» →
// «278 589 €»), which also leaves the chart's y axis more room.
export function wholeMoney(text: string): string {
  return text.replace(/[.,]00(?=\D*$)/, '')
}

// The net worth by month: the chart (its code loads lazily) and the months as a table under it.
function ChartCard({ t, o }: { t: T; o: GetNetWorthResponse }) {
  const { fmt, locale } = useLocale()
  const id = useId()
  // «11.26»: three axis labels of «нояб. 26 г.» ran into each other on a phone.
  const monthFmt = new Intl.DateTimeFormat(intlLocale(locale), {
    month: '2-digit',
    year: '2-digit',
  })
  const points = o.history.map((h) => ({ date: h.asOf, value: num(h.net) }))
  return (
    <section className={s.card} aria-labelledby={id} data-testid="networth-chart">
      <h2 id={id} className={s.h}>
        {t('chart.title')}
      </h2>
      {points.length === 0 ? (
        <p className={s.muted}>{t('chart.empty')}</p>
      ) : (
        <>
          <Suspense fallback={<div className={s.chartSpace} />}>
            <LineChart
              points={points}
              label={t('chart.title')}
              formatValue={(v) => wholeMoney(fmt.money(Math.round(v)))}
              formatDate={(d) => (d ? monthFmt.format(new Date(`${d}T00:00:00`)) : '')}
              testId="networth-line"
            />
          </Suspense>
          <details className={s.details}>
            <summary>{t('chart.table')}</summary>
            <table className={s.table} data-testid="networth-history-table">
              <thead>
                <tr>
                  <th scope="col">{t('chart.col.month')}</th>
                  <th scope="col" className={s.r}>
                    {t('chart.col.assets')}
                  </th>
                  <th scope="col" className={s.r}>
                    {t('chart.col.liabilities')}
                  </th>
                  <th scope="col" className={s.r}>
                    {t('chart.col.net')}
                  </th>
                </tr>
              </thead>
              <tbody>
                {o.history.map((h) => (
                  <tr key={h.month}>
                    <td>
                      {fmt.date(h.asOf)}
                      {h.estimated && <span className={s.muted}> · {t('chart.estimated')}</span>}
                    </td>
                    <td className={s.r}>
                      <Amount value={amt(h.assets)} tone="none" />
                    </td>
                    <td className={s.r}>
                      <Amount value={amt(h.liabilities)} tone="none" />
                    </td>
                    <td className={s.r}>
                      <Amount value={amt(h.net)} tone="none" />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </details>
        </>
      )}
    </section>
  )
}

// The accounts, assets and debts by class (Счета · Сбережения · Брокер · Имущество · Нам должны ·
// Долги) with each class's sum; a row opens its drawer.
function Items({
  t,
  o,
  openId,
  onOpen,
}: {
  t: T
  o: GetNetWorthResponse
  openId: string | null
  onOpen: (id: string) => void
}) {
  const { fmt } = useLocale()
  const mine = o.view === View.MINE
  const groups = useMemo((): RecordGroup<Item>[] => {
    const out: RecordGroup<Item>[] = []
    for (const c of CLASS_ORDER) {
      const rows = o.items.filter((i) => i.class === c)
      if (rows.length === 0) continue
      const sum = rows.reduce((n, i) => n + num(mine ? i.myValue : i.value), 0)
      out.push({
        id: className(c),
        label: t(`class.${className(c)}`),
        meta: typographicMinus(fmt.money(sum.toFixed(2))),
        rows,
      })
    }
    return out
  }, [o.items, mine, t, fmt])
  return (
    <RecordList<Item>
      label={t('list.label')}
      testId="networth-items"
      rowTestId="networth-item"
      rows={o.items}
      groups={groups}
      rowKey={itemId}
      rowName={(i) => i.name}
      titleLabel={t('col.item')}
      title={(i) => (
        <span className={s.title}>
          {brokerText(t, i, i.name)}
          <Chip tone={i.shared ? 'info' : 'private'}>
            {i.shared ? t('items.shared') : t('items.private')}
          </Chip>
          {i.unreliable && <Chip tone="warn">{t('items.unreliable')}</Chip>}
          {i.estimated && <Chip>{t('items.estimated')}</Chip>}
          {i.cashUnknown && <Chip>{t('items.cashUnknown')}</Chip>}
          {i.covered && <Chip>{t('items.covered')}</Chip>}
          {!i.held && <Chip>{t('items.notHeld')}</Chip>}
          {(i.behind ?? 0) > 0 && (
            <Chip tone="danger">{t('liab.behind', { n: i.behind ?? 0 })}</Chip>
          )}
        </span>
      )}
      sub={(i) => <ItemSub t={t} i={i} />}
      columns={[
        ...(mine
          ? [
              {
                id: 'share',
                label: t('col.share'),
                align: 'end' as const,
                width: 'sm' as const,
                priority: 'low' as const,
                render: (i: Item) => (
                  <span className={s.mono}>{fmt.number(Number(i.myPct), 0)} %</span>
                ),
              },
            ]
          : []),
        {
          id: 'value',
          label: mine ? t('col.mine') : t('col.value'),
          align: 'end',
          width: 'md',
          render: (i) => <Amount value={amt(mine ? i.myValue : i.value)} tone="none" />,
        },
      ]}
      tone={(i) => (i.held ? undefined : 'dim')}
      openId={openId}
      onOpen={onOpen}
      {...(o.items.length === 0
        ? {
            status: (
              <EmptyState
                title={t('items.title')}
                message={
                  o.excludedNames.length > 0
                    ? t('items.emptyExcluded', { names: o.excludedNames.join(', ') })
                    : t('items.empty')
                }
                inline
              />
            ),
          }
        : {})}
    />
  )
}

// The line under an item: where it is, a debt's progress, a foreign currency's rate.
function ItemSub({ t, i }: { t: T; i: Item }) {
  const { fmt } = useLocale()
  const parts: string[] = []
  if (i.detail && i.detail !== i.name) parts.push(brokerText(t, i, i.detail))
  if (i.kind === ItemKind.LIABILITY) {
    parts.push(t('liab.progress', { paid: i.paid ?? 0, n: i.installments ?? 0 }))
    if (num(i.installment) > 0)
      parts.push(t('liab.installment', { amount: fmt.money(amt(i.installment)) }))
    if (i.debtFreeOn) parts.push(t('liab.debtFree', { date: fmt.date(i.debtFreeOn) }))
  }
  if (i.currency && i.nativeValue)
    parts.push(
      t('items.fx', {
        native: fmt.money(amt(i.nativeValue), i.currency),
        amount: fmt.money(amt(i.value)),
        date: i.fxDay ? fmt.date(i.fxDay).slice(0, 5) : '—',
      }),
    )
  return parts.length > 0 ? <span>{parts.join(' · ')}</span> : null
}

// «По людям» (the household): each member's part of the shared items and what they opted in.
function Members({ t, o }: { t: T; o: GetNetWorthResponse }) {
  const { fmt } = useLocale()
  const id = useId()
  if (o.members.length === 0) return null
  return (
    <section className={s.card} aria-labelledby={id} data-testid="networth-members">
      <h2 id={id} className={s.h}>
        {t('members.title')}
      </h2>
      <ul className={s.rows}>
        {o.members.map((m) => (
          <li key={m.userId} className={s.row} data-testid="networth-member">
            <span className={s.col}>
              <strong>
                {m.name.trim() || '—'}
                {m.me && <span className={s.muted}> ({t('members.me')})</span>}
              </strong>
              <span className={s.muted}>
                {t('members.shared', { amount: fmt.money(amt(m.shared)) })}
                {' · '}
                {m.optInKnown && num(m.optIn) !== 0
                  ? t('members.optIn', { amount: fmt.money(amt(m.optIn)) })
                  : t('members.optInUnknown')}
              </span>
            </span>
            <Amount value={amt(m.net)} tone="none" />
          </li>
        ))}
      </ul>
    </section>
  )
}

// «Валюты»: shown once anything is held in another currency.
function Exposure({ t, o }: { t: T; o: GetNetWorthResponse }) {
  const { fmt } = useLocale()
  const id = useId()
  if (!o.exposure.some((e) => e.currency !== 'EUR')) return null
  const rows = exposureRows(o.exposure, (l) => t('fx.other', { list: l }))
  return (
    <section className={s.card} aria-labelledby={id} data-testid="networth-exposure">
      <h2 id={id} className={s.h}>
        {t('fx.title')}
      </h2>
      <p className={s.muted}>{t('fx.lead')}</p>
      <ul className={s.rows}>
        {rows.map((r) => (
          <li key={r.key} className={s.fxRow} data-testid={`networth-exposure-${r.key}`}>
            <span className={s.fxCcy}>{r.label}</span>
            <span className={s.fxBar} aria-hidden="true">
              <i style={{ width: `${Math.max(0, Math.min(100, r.pct))}%` }} />
            </span>
            <span className={s.muted}>{fmt.number(r.pct, 1)} %</span>
            <Amount value={r.value.toFixed(2)} tone="none" />
          </li>
        ))}
      </ul>
    </section>
  )
}
