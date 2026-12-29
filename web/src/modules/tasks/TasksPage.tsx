import { useQuery } from '@connectrpc/connect-query'
import { useEffect, useMemo } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { useDensity } from '../../app/density.tsx'
import { useScope } from '../../app/scope.tsx'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { HubProposals } from '../../components/decisions/HubProposals.tsx'
import { PapersHeader } from '../../components/papers/PapersHeader.tsx'
import { INTL_LOCALE } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import {
  FilterBar,
  FilterChip,
  FilterChips,
  FilterSearch,
  OptionList,
} from '../../ui/FilterBar.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import {
  type RecordDecision,
  type RecordGroup,
  RecordList,
  RecordTracker,
} from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { todayLocalIso } from '../../ui/period.ts'
import { ActivityDrawer } from './ActivityDrawer.tsx'
import { CaseDrawer } from './CaseDrawer.tsx'
import { CaseForm } from './CaseForm.tsx'
import { CasesService, isClosed, kindName, Status, statusName } from './cases.ts'
import { messages } from './i18n.ts'
import { useHouseholdMembers } from './members.ts'
import { HORIZON_DAYS } from './navCount.ts'
import { AssigneeChip, DueChip, OwnerChip } from './parts.tsx'
import {
  addDays,
  isRecurring,
  ListScope,
  TaskPriority,
  TaskService,
  TaskStatus,
  useUpdateTask,
} from './queries.ts'
import { describeRecurrence } from './RecurrencePicker.tsx'
import { recurrenceOf } from './recurrence.ts'
import {
  buildRows,
  fromAgent,
  type GroupKey,
  groupOf,
  groupOrder,
  type KindFilter,
  matches,
  rowId,
  rowOrder,
  rowTitle,
  sourceHref,
  type T,
  type WhoFilter,
  type WorkRow,
} from './rows.ts'
import { Suggestions } from './Suggestions.tsx'
import { TaskDrawer } from './TaskDrawer.tsx'
import { TaskForm } from './TaskForm.tsx'
import s from './tasks.module.css'

// How many open tasks the page reads besides the deadlines (a household has dozens).
const MAX_OPEN = 200
// The plans the agent makes for this page (the manifest's decisionKinds).
export const TASK_PLAN_KINDS = ['task.create', 'tasks.update', 'calendar.create_event'] as const

const KINDS = ['all', 'tasks', 'deadlines', 'cases'] as const
const WHO = ['me', 'partner'] as const
const schema = {
  kind: param.oneOf(KINDS, 'all'),
  q: param.string({ max: 100 }),
  who: param.optionalOneOf(WHO),
  agent: param.flag(),
  closed: param.flag(),
  open: param.open(),
  add: param.optionalOneOf(['task', 'case'] as const),
  view: param.optionalOneOf(['activity'] as const),
}

// «Бумаги и дела → Дела и сроки» (papers/tasks.html): tasks, the deadlines other modules know
// (a Kündigung date, a tax year's Abgabefrist) and cases in one list by due date, nearest first,
// with the agent's proposals for them on top. A task and a case open in a drawer (?open=task:<id>,
// ?open=case:<id>); a deadline that is not a task yet opens where it is handled. The header's
// Мои / Общие / Все narrows it; «Кто» is who does it. The template pack is in «⚙ Настроить».
export function TasksPage() {
  const t = useT(messages)
  const navigate = useNavigate()
  const { scope } = useScope()
  const { density, setDensity } = useDensity()
  const [p, set] = useUrlState(schema)
  useLegacyParams()
  const deadlines = useQuery(TaskService.method.listDeadlines, { horizonDays: HORIZON_DAYS })
  const open = useQuery(TaskService.method.listTasks, { scope: ListScope.ALL, pageSize: MAX_OPEN })
  const cases = useQuery(CasesService.method.listCases, {})
  const members = useHouseholdMembers()
  const update = useUpdateTask()
  const today = deadlines.data?.today || todayLocalIso()

  const rows = useMemo(
    () => buildRows(deadlines.data?.items ?? [], open.data?.items ?? [], cases.data?.items ?? []),
    [deadlines.data, open.data, cases.data],
  )
  const caseTitles = useMemo(
    () => new Map((cases.data?.items ?? []).map((c) => [c.id, c.title])),
    [cases.data],
  )
  const filter = { scope, kind: p.kind, q: p.q, who: p.who, agent: p.agent, closed: p.closed }
  const shown = rows.filter((r) => matches(r, filter, rowTitle(t, r)))
  const groups = useGroups(t, shown, today)
  const ordered = groups.flatMap((g) => g.rows)
  const drawerIds = ordered.filter((r) => r.kind !== 'deadline').map((r) => r.id)
  const counts = {
    tasks: rows.filter(
      (r) => r.kind === 'task' && matches(r, { ...filter, kind: 'tasks' }, rowTitle(t, r)),
    ).length,
    deadlines: rows.filter((r) => matches(r, { ...filter, kind: 'deadlines' }, rowTitle(t, r)))
      .length,
    cases: rows.filter((r) => matches(r, { ...filter, kind: 'cases' }, rowTitle(t, r))).length,
  }
  const agentCount = rows.filter(fromAgent).length

  const openId =
    p.open && (p.open.kind === 'task' || p.open.kind === 'case')
      ? rowId(p.open.kind, p.open.id)
      : null
  const openRow = (id: string | null) => {
    if (!id) {
      set({ open: null })
      return
    }
    const at = id.indexOf(':')
    const kind = id.slice(0, at)
    const rest = id.slice(at + 1)
    if (kind === 'task' || kind === 'case') {
      set({ open: { kind, id: rest } })
      return
    }
    const row = rows.find((r) => r.id === id)
    const href =
      row?.deadline && sourceHref(row.deadline.source, row.deadline.category, row.deadline.year)
    if (href) navigate(href)
  }
  const at = openId ? drawerIds.indexOf(openId) : -1
  const nav = {
    onPrev: at > 0 ? () => openRow(drawerIds[at - 1] ?? null) : undefined,
    onNext:
      at >= 0 && at < drawerIds.length - 1 ? () => openRow(drawerIds[at + 1] ?? null) : undefined,
    ...(at >= 0 ? { index: at, total: drawerIds.length } : {}),
  }
  const openTask = p.open?.kind === 'task' ? p.open.id : null
  const openCase = p.open?.kind === 'case' ? p.open.id : null
  const listedTask = openTask ? rows.find((r) => r.task?.id === openTask)?.task : undefined
  const caseTasks = openCase
    ? rows
        .filter(
          (r) => r.task?.source?.subjectKind === 'case' && r.task.source.subjectId === openCase,
        )
        .flatMap((r) => (r.task ? [r.task] : []))
    : []

  const loading = deadlines.isPending || open.isPending || cases.isPending
  const failed = deadlines.error ?? open.error ?? cases.error
  const anyFilter = p.kind !== 'all' || p.q !== '' || p.who !== undefined || p.agent
  const status = loading ? (
    <Skeleton rows={6} label={t('loading')} />
  ) : failed ? (
    <ErrorState
      error={failed}
      onRetry={() => {
        void deadlines.refetch()
        void open.refetch()
        void cases.refetch()
      }}
    />
  ) : shown.length === 0 ? (
    <EmptyState
      inline
      title={anyFilter ? t('list.empty') : t('list.none')}
      {...(anyFilter
        ? {
            actions: (
              <Button
                size="sm"
                onPress={() => set({ kind: 'all', q: '', who: undefined, agent: false })}
              >
                {t('filter.all')}
              </Button>
            ),
          }
        : {})}
    />
  ) : undefined

  const decisions = (r: WorkRow): RecordDecision[] | undefined => {
    const task = r.task
    if (task) {
      return [
        {
          label: t('act.done'),
          primary: true,
          isDisabled: update.isPending,
          testId: 'row-done',
          onPress: () => update.mutate({ id: task.id, status: TaskStatus.DONE }),
        },
        {
          label: t('act.snooze'),
          isDisabled: update.isPending,
          testId: 'row-snooze',
          onPress: () => update.mutate({ id: task.id, snoozedUntil: addDays(today, 7) }),
        },
      ]
    }
    if (r.deadline && sourceHref(r.deadline.source, r.deadline.category, r.deadline.year)) {
      return [{ label: t('act.open'), testId: 'row-open', onPress: () => openRow(r.id) }]
    }
    return undefined
  }

  return (
    <div className={s.page} data-testid="tasks-page">
      <PapersHeader>
        <Button
          variant="ghost"
          onPress={() => set({ view: 'activity' })}
          data-testid="tasks-activity"
        >
          {t('page.activity')}
        </Button>
        <Button onPress={() => set({ add: 'case' })} data-testid="case-new">
          <Icon name="plus" size={16} />
          {t('page.addCase')}
        </Button>
        <Button variant="pri" onPress={() => set({ add: 'task' })} data-testid="task-new">
          <Icon name="plus" size={16} />
          {t('page.addTask')}
        </Button>
      </PapersHeader>
      <p className={s.lead}>{t('page.lead')}</p>
      <RecordTracker
        testId="tasks-tracker"
        proposals={
          <>
            <HubProposals kinds={TASK_PLAN_KINDS} testId="tasks-proposals" />
            <Suggestions t={t} onOpen={(id) => set({ open: { kind: 'case', id } })} />
          </>
        }
        list={
          <RecordList<WorkRow>
            label={t('list.label')}
            testId="tasks-list"
            rowTestId="work-row"
            rows={shown}
            groups={groups}
            rowKey={(r) => r.id}
            rowName={(r) => rowTitle(t, r)}
            titleLabel={t('list.title')}
            title={(r) => rowTitle(t, r)}
            sub={(r) => <Sub t={t} r={r} today={today} caseTitles={caseTitles} />}
            lead={(r) => (
              <Icon
                name={r.kind === 'case' ? 'folder' : r.kind === 'deadline' ? 'calendar' : 'task'}
                size={16}
              />
            )}
            columns={[
              {
                id: 'due',
                label: t('col.due'),
                width: 'md',
                render: (r) =>
                  r.case && isClosed(r.case) ? (
                    <Chip tone="plain">{t('status.closed')}</Chip>
                  ) : r.due ? (
                    <DueChip t={t} due={r.due} today={today} />
                  ) : r.case?.status === Status.WAITING ? (
                    <Chip tone="warn">{t('status.waiting')}</Chip>
                  ) : (
                    <span className={s.muted}>—</span>
                  ),
              },
              {
                id: 'who',
                label: t('col.who'),
                width: 'sm',
                priority: 'low',
                // Who does a shared chore, as a member chip; otherwise whose it is.
                render: (r) =>
                  r.task && r.shared && r.task.assignee !== undefined ? (
                    <AssigneeChip t={t} task={r.task} members={members} />
                  ) : (
                    <OwnerChip
                      t={t}
                      isMine={r.isMine}
                      shared={r.shared}
                      owner={
                        r.task
                          ? members.name(r.task.ownerId)
                          : members.others.length === 1
                            ? members.name(members.others[0]?.id)
                            : undefined
                      }
                    />
                  ),
              },
            ]}
            openId={openId}
            onOpen={openRow}
            decisions={decisions}
            tone={(r) =>
              (r.case && isClosed(r.case)) || (r.task?.snoozedUntil && r.task.snoozedUntil > today)
                ? 'dim'
                : fromAgent(r)
                  ? 'agent'
                  : r.task?.priority === TaskPriority.HIGH
                    ? 'attn'
                    : undefined
            }
            toolbar={
              <Toolbar
                t={t}
                kind={p.kind}
                counts={counts}
                q={p.q}
                who={p.who}
                agent={p.agent}
                agentCount={agentCount}
                closed={p.closed}
                onKind={(kind) => set({ kind })}
                onQ={(q) => set({ q }, { replace: true })}
                onWho={(who) => set({ who })}
                onAgent={(agent) => set({ agent })}
                onClosed={(closed) => set({ closed })}
                onReset={() =>
                  set({ kind: 'all', q: '', who: undefined, agent: false, closed: false })
                }
              />
            }
            density={{ value: density, onChange: setDensity }}
            {...(status ? { status } : {})}
            foot={t('list.foot', counts)}
          />
        }
      />
      <TaskDrawer
        id={openTask}
        listed={listedTask}
        today={today}
        nav={nav}
        onClose={() => set({ open: null })}
      />
      <CaseDrawer
        id={openCase}
        tasks={caseTasks}
        today={today}
        nav={nav}
        onClose={() => set({ open: null })}
      />
      <TaskForm
        open={p.add === 'task'}
        task={null}
        onClose={() => set({ add: undefined })}
        onCreated={(id) => set({ add: undefined, open: { kind: 'task', id } })}
      />
      <CaseForm
        open={p.add === 'case'}
        c={null}
        onClose={() => set({ add: undefined })}
        onCreated={(id) => set({ add: undefined, open: { kind: 'case', id } })}
      />
      <ActivityDrawer
        open={p.view === 'activity'}
        onClose={() => set({ view: undefined })}
        members={members}
      />
    </div>
  )
}

// The old addresses of the tasks and cases pages: ?task=<id> and ?case=<id> become ?open=.
function useLegacyParams() {
  const [params, setParams] = useSearchParams()
  const task = params.get('task')
  const c = params.get('case')
  useEffect(() => {
    if (!task && !c) return
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        next.delete('task')
        next.delete('case')
        if (c) next.set('open', `case:${c}`)
        else if (task) next.set('open', `task:${task}`)
        return next
      },
      { replace: true },
    )
  }, [task, c, setParams])
}

function useGroups(t: T, rows: readonly WorkRow[], today: string): RecordGroup<WorkRow>[] {
  const { locale } = useLocale()
  return useMemo(() => {
    const by = new Map<GroupKey, WorkRow[]>()
    for (const r of rows) {
      const k = groupOf(r, today)
      const g = by.get(k)
      if (g) g.push(r)
      else by.set(k, [r])
    }
    const tag = INTL_LOCALE[locale]
    const month = new Intl.DateTimeFormat(tag, { month: 'long', year: 'numeric' })
    const day = new Intl.DateTimeFormat(tag, { day: 'numeric', month: 'long' })
    const label = (k: GroupKey) => {
      if (k.startsWith('m:')) {
        const text = month.format(new Date(`${k.slice(2)}-01T00:00:00`)).replace(/\s?г\.$/, '')
        return text.charAt(0).toLocaleUpperCase() + text.slice(1)
      }
      if (k === 'today')
        return t('group.today', { date: day.format(new Date(`${today}T00:00:00`)) })
      return t(`group.${k as Exclude<GroupKey, `m:${string}`>}`)
    }
    return [...by.entries()]
      .sort(([a], [b]) => groupOrder(a, b))
      .map(([k, list]) => ({
        id: k,
        label: label(k),
        rows: [...list].sort(rowOrder),
      }))
  }, [rows, today, t, locale])
}

function Sub({
  t,
  r,
  today,
  caseTitles,
}: {
  t: T
  r: WorkRow
  today: string
  caseTitles: ReadonlyMap<string, string>
}) {
  const { fmt } = useLocale()
  const parts: string[] = []
  if (r.task) {
    const task = r.task
    parts.push(t('row.task'))
    const src = task.source
    if (src?.subjectKind === 'case') {
      const title = caseTitles.get(src.subjectId)
      if (title) parts.push(t('row.caseOf', { title }))
    } else if (r.deadline || src?.subjectKind) {
      parts.push(t(`cat.${catName(task.category)}`))
    }
    const recur = recurrenceOf(task)
    if (recur && isRecurring(task)) parts.push(`↻ ${describeRecurrence(t, recur)}`)
    if (task.priority === TaskPriority.HIGH) parts.push(t('row.urgent'))
    if (task.snoozedUntil && task.snoozedUntil > today)
      parts.push(t('row.snoozed', { date: fmt.date(task.snoozedUntil) }))
    if (fromAgent(r)) parts.push(t('row.fromAgent'))
  } else if (r.deadline) {
    parts.push(t('row.deadline'), t(`cat.${catName(r.deadline.category)}`), t('row.notTask'))
  } else if (r.case) {
    const c = r.case
    parts.push(t('row.case'), t(`topic.${kindName(c.kind)}`))
    if (c.reference) parts.push(c.reference)
    if (c.status === Status.WAITING && r.due) parts.push(t(`status.${statusName(c.status)}`))
    parts.push(t('row.items', { n: c.items }))
  }
  return <span>{parts.join(' · ')}</span>
}

const CAT_NAMES = ['other', 'document', 'tax', 'subscription', 'invoice', 'other'] as const
function catName(c: number) {
  return CAT_NAMES[c] ?? 'other'
}

function Toolbar({
  t,
  kind,
  counts,
  q,
  who,
  agent,
  agentCount,
  closed,
  onKind,
  onQ,
  onWho,
  onAgent,
  onClosed,
  onReset,
}: {
  t: T
  kind: KindFilter
  counts: { tasks: number; deadlines: number; cases: number }
  q: string
  who: WhoFilter | undefined
  agent: boolean
  agentCount: number
  closed: boolean
  onKind: (k: KindFilter) => void
  onQ: (q: string) => void
  onWho: (w: WhoFilter | undefined) => void
  onAgent: (v: boolean) => void
  onClosed: (v: boolean) => void
  onReset: () => void
}) {
  const active = (q ? 1 : 0) + (who ? 1 : 0) + (agent ? 1 : 0) + (closed ? 1 : 0)
  return (
    <div className={s.toolbar}>
      <SegmentedControl<KindFilter>
        label={t('filter.kind')}
        size="sm"
        value={kind}
        onChange={onKind}
        options={[
          { value: 'all', label: t('filter.all') },
          { value: 'tasks', label: t('filter.tasks'), count: counts.tasks },
          { value: 'deadlines', label: t('filter.deadlines'), count: counts.deadlines },
          { value: 'cases', label: t('filter.cases'), count: counts.cases },
        ]}
      />
      <FilterBar
        label={t('filter.bar')}
        activeCount={active}
        onReset={onReset}
        testId="tasks-filters"
      >
        <FilterSearch
          value={q}
          onChange={onQ}
          placeholder={t('filter.search')}
          testId="tasks-search"
        />
        <FilterChips>
          <FilterChip
            label={t('filter.who')}
            valueLabel={who ? t('filter.whoValue', { name: t(`filter.who.${who}`) }) : undefined}
            testId="filter-who"
            onClear={() => onWho(undefined)}
          >
            {(close) => (
              <OptionList
                options={WHO.map((w) => ({ value: w, label: t(`filter.who.${w}`) }))}
                value={who}
                anyLabel={t('filter.whoAny')}
                testIdPrefix="who-option"
                onPick={(v) => {
                  onWho(v)
                  close()
                }}
              />
            )}
          </FilterChip>
          {(agentCount > 0 || agent) && (
            <ToggleChip
              label={`${t('filter.agent')} ${agentCount}`}
              pressed={agent}
              onChange={onAgent}
              testId="filter-agent"
            />
          )}
          {kind !== 'cases' && (
            <ToggleChip
              label={t('filter.closed')}
              pressed={closed}
              onChange={onClosed}
              testId="filter-closed"
            />
          )}
        </FilterChips>
      </FilterBar>
    </div>
  )
}

// A filter that is on or off («От агента 3»): a pressed chip.
function ToggleChip({
  label,
  pressed,
  onChange,
  testId,
}: {
  label: string
  pressed: boolean
  onChange: (v: boolean) => void
  testId: string
}) {
  return (
    <span className="ui-filter-bar-chip" data-active={pressed || undefined}>
      <button
        type="button"
        className="ui-filter-bar-chip-button"
        aria-pressed={pressed}
        onClick={() => onChange(!pressed)}
        data-testid={testId}
      >
        <span className="ui-filter-bar-chip-text">{label}</span>
      </button>
    </span>
  )
}
