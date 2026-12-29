import { useMemo, useState } from 'react'
import type {
  Envelope,
  GetBudgetOverviewResponse,
} from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { EmptyState } from '../../ui/kit/QueryState.tsx'
import {
  type ListDensity,
  type RecordGroup,
  RecordList,
  type RecordSort,
} from '../../ui/kit/RecordTracker.tsx'
import type { T } from './BudgetPage.tsx'
import s from './budget.module.css'
import { amt, Level, levelTone, num, sourceName } from './queries.ts'

// A usage bar (ds.css .progress): its fill capped at 100 %, the level's tone.
export function Bar({ percent, level, label }: { percent: number; level: Level; label: string }) {
  const w = Math.max(0, Math.min(100, percent))
  return (
    <span
      className={s.bar}
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={w}
      data-tone={levelTone(level)}
    >
      <i style={{ width: `${w}%` }} />
    </span>
  )
}

const SORTS: Record<string, (e: Envelope) => number | string> = {
  plan: (e) => num(e.limit),
  spent: (e) => num(e.spent),
  progress: (e) => e.percent,
  left: (e) => num(e.remaining),
}

// The envelopes as the mockup's table: Категория · План · Потрачено · Выполнение · Осталось, in
// two groups (the household's shared envelopes, then the caller's own) with their sums; a header
// sorts within the groups. A row opens its drawer, «Изменить» its plan.
export function Envelopes({
  t,
  o,
  name,
  openId,
  onOpen,
  onEdit,
}: {
  t: T
  o: GetBudgetOverviewResponse
  name: (key: string) => string
  openId: string | null
  onOpen: (id: string) => void
  onEdit: (e: Envelope) => void
}) {
  const { fmt } = useLocale()
  const [sort, setSort] = useState<RecordSort | undefined>(undefined)
  const [density, setDensity] = useState<ListDensity>('comfortable')
  const groups = useMemo((): RecordGroup<Envelope>[] => {
    const by = (list: Envelope[]) => {
      if (!sort) return list
      const key =
        sort.column === 'title' ? (e: Envelope) => name(e.categoryKey) : SORTS[sort.column]
      if (!key) return list
      const dir = sort.dir === 'asc' ? 1 : -1
      return [...list].sort((a, b) => {
        const x = key(a)
        const y = key(b)
        return (typeof x === 'string' ? x.localeCompare(String(y)) : x - Number(y)) * dir
      })
    }
    const sum = (list: Envelope[]) =>
      t('group.sum', {
        spent: fmt.money(list.reduce((n, e) => n + num(e.spent), 0).toFixed(2)),
        limit: fmt.money(list.reduce((n, e) => n + num(e.limit), 0).toFixed(2)),
      })
    const shared = o.envelopes.filter((e) => e.isShared)
    const own = o.envelopes.filter((e) => !e.isShared)
    const out: RecordGroup<Envelope>[] = []
    if (shared.length > 0)
      out.push({ id: 'shared', label: t('group.shared'), meta: sum(shared), rows: by(shared) })
    if (own.length > 0)
      out.push({ id: 'mine', label: t('group.mine'), meta: sum(own), rows: by(own) })
    return out
  }, [o.envelopes, sort, name, t, fmt])

  const plan = num(o.totals?.budgeted)
  const spent = num(o.totals?.spent)
  return (
    <RecordList<Envelope>
      label={t('list.label')}
      testId="budget-envelopes"
      rowTestId="budget-envelope"
      rows={o.envelopes}
      groups={groups}
      rowKey={(e) => e.id}
      rowName={(e) => name(e.categoryKey)}
      titleLabel={t('col.category')}
      title={(e) => (
        <span className={s.title}>
          {name(e.categoryKey)}
          {!e.isShared && <Chip tone="private">{t(`env.source.${sourceName(e.source)}`)}</Chip>}
          {e.rollover && <Chip>{t('env.rollover')}</Chip>}
        </span>
      )}
      sub={(e) =>
        num(e.carry) !== 0 ? t('row.carry', { amount: fmt.money(amt(e.carry)) }) : undefined
      }
      columns={[
        {
          id: 'plan',
          label: t('col.plan'),
          align: 'end',
          width: 'md',
          sortable: true,
          render: (e) => <Amount value={amt(e.limit)} tone="muted" />,
        },
        {
          id: 'spent',
          label: t('col.spent'),
          align: 'end',
          width: 'md',
          sortable: true,
          render: (e) => <Amount value={amt(e.spent)} tone="none" />,
        },
        {
          id: 'progress',
          label: t('col.progress'),
          width: 'md',
          priority: 'low',
          sortable: true,
          render: (e) => (
            <span className={s.barCell}>
              <Bar percent={e.percent} level={e.level} label={name(e.categoryKey)} />
              <span className={s.pct} data-tone={levelTone(e.level)}>
                {e.percent} %
              </span>
            </span>
          ),
        },
        {
          id: 'left',
          label: t('col.left'),
          align: 'end',
          width: 'md',
          sortable: true,
          render: (e) => (
            <span className={s.left} data-over={num(e.remaining) < 0 ? '' : undefined}>
              <Amount value={amt(e.remaining)} tone="none" />
            </span>
          ),
        },
      ]}
      decisions={(e) =>
        e.isShared || e.isMine
          ? [{ label: t('row.edit'), onPress: () => onEdit(e), testId: 'budget-envelope-edit' }]
          : undefined
      }
      tone={(e) => (e.level === Level.OVER ? 'attn' : undefined)}
      sort={sort ?? { column: '', dir: 'desc' }}
      onSort={setSort}
      openId={openId}
      onOpen={onOpen}
      density={{ value: density, onChange: setDensity }}
      {...(o.envelopes.length === 0
        ? { status: <EmptyState title={t('env.title')} message={t('env.empty')} inline /> }
        : {})}
      foot={
        <span className={s.foot} data-testid="budget-foot">
          {t('foot', {
            spent: fmt.money(spent.toFixed(2)),
            limit: fmt.money(plan.toFixed(2)),
            left: fmt.money((plan - spent).toFixed(2)),
          })}
        </span>
      }
    />
  )
}
